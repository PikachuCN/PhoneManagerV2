package com.mcms.phonemanager.agent.accessibility

import android.accessibilityservice.AccessibilityService
import android.accessibilityservice.AccessibilityServiceInfo
import android.accessibilityservice.GestureDescription
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Path
import android.graphics.Rect
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import android.util.Base64
import android.util.DisplayMetrics
import android.view.Display
import android.view.WindowManager
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import com.mcms.phonemanager.agent.core.DeviceInfoCollector
import com.mcms.phonemanager.agent.core.OemKeepAliveHelper
import com.mcms.phonemanager.agent.core.OtaAutoConfirmMatcher
import com.mcms.phonemanager.agent.core.RingLogBuffer
import com.mcms.phonemanager.agent.ime.AgentInputMethodService
import com.mcms.phonemanager.agent.ime.ClipboardBridge
import com.mcms.phonemanager.agent.ime.ImeController
import com.mcms.phonemanager.agent.projection.ProjectionAutoConfirmMatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/**
 * Full-featured on-demand AccessibilityService (Layer 2 Keep-Alive + Remote Desktop/Control).
 *
 * Zero idle overhead design:
 * - While idle, `serviceInfo.eventTypes = 0` (zero event callbacks, zero CPU/RAM allocation),
 *   yet `system_server` holds a strong Binder binding to keep our process alive on OEM ROMs.
 * - Dynamically activates ONLY during an active remote viewer session (`acc_session_start`)
 *   or a strictly gated OTA installer confirmation window (`armOtaAutoConfirm`).
 */
class AgentAccessibilityService : AccessibilityService() {

    companion object {
        private val instanceRef = AtomicReference<AgentAccessibilityService?>(null)

        fun getInstance(): AgentAccessibilityService? = instanceRef.get()

        fun isRunning(): Boolean = instanceRef.get() != null

        /** Checks both live instance and system Settings.Secure enabled list. */
        fun isEnabledInSettings(context: Context): Boolean {
            if (isRunning()) return true
            return try {
                val enabled = Settings.Secure.getString(
                    context.contentResolver,
                    Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES
                ) ?: return false
                val expected = "${context.packageName}/${AgentAccessibilityService::class.java.name}"
                val shortExpected = "${context.packageName}/.accessibility.AgentAccessibilityService"
                enabled.contains(expected) || enabled.contains(shortExpected)
            } catch (_: Exception) {
                false
            }
        }

        private const val MAX_TREE_DEPTH = 18
        private const val MAX_TREE_NODES = 260
    }

    interface FrameEmitter {
        fun onAccFrame(framePayload: JSONObject)
        fun onAccState(statePayload: JSONObject)
        fun onAccTree(treePayload: JSONObject)
        fun onAccClipboard(clipboardPayload: JSONObject) {}
        fun onAccInputResult(inputResultPayload: JSONObject) {}
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val screenshotExecutor = Executors.newSingleThreadExecutor { r ->
        Thread(r, "pm-acc-shot").apply { isDaemon = true }
    }

    @Volatile
    private var frameEmitter: FrameEmitter? = null
    @Volatile
    private var sessionActive = false
    @Volatile
    private var captureJob: Job? = null
    @Volatile
    private var captureFps = 2
    @Volatile
    private var captureQuality = 55
    @Volatile
    private var captureMaxWidth = 540
    @Volatile
    private var lastFrameHash: Long = 0L

    private val screenshotInFlight = AtomicBoolean(false)

    // Strictly gated OTA installer auto-confirm state
    @Volatile
    private var otaArmedPackage: String? = null
    @Volatile
    private var otaArmExpireMs: Long = 0L
    @Volatile
    private var lastOtaClickMs: Long = 0L
    @Volatile
    private var lastOtaClickCooldownMs: Long = 1_200L
    private var otaTimeoutJob: Job? = null
    private var otaProactiveScanJob: Job? = null

    // Strictly gated MediaProjection consent auto-confirm state (independent from otaArmedPackage)
    @Volatile
    private var projectionAutoConfirmArmed = false
    @Volatile
    private var projectionArmExpireMs: Long = 0L
    @Volatile
    private var lastProjectionClickMs: Long = 0L
    private var projectionTimeoutJob: Job? = null

    override fun onServiceConnected() {
        super.onServiceConnected()
        instanceRef.set(this)
        applyIdleServiceInfo()
        RingLogBuffer.i("Accessibility", "AgentAccessibilityService connected (idle eventTypes=0)")
    }

    override fun onUnbind(intent: android.content.Intent?): Boolean {
        stopRemoteSession()
        disarmOtaAutoConfirm()
        disarmProjectionAutoConfirm()
        instanceRef.compareAndSet(this, null)
        RingLogBuffer.w("Accessibility", "AgentAccessibilityService unbound")
        return super.onUnbind(intent)
    }

    override fun onDestroy() {
        stopRemoteSession()
        disarmOtaAutoConfirm()
        disarmProjectionAutoConfirm()
        instanceRef.compareAndSet(this, null)
        scope.cancel()
        screenshotExecutor.shutdownNow()
        super.onDestroy()
    }

    override fun onInterrupt() {
        // No-op
    }

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {
        if (event == null) return
        val now = System.currentTimeMillis()
        val fgPkg = event.packageName?.toString()

        // 1. Strictly gated 15s MediaProjection auto-confirm window (trusted SystemUI / PermissionController only)
        if (projectionAutoConfirmArmed) {
            if (now > projectionArmExpireMs) {
                disarmProjectionAutoConfirm()
            } else {
                val activeRoot = try { rootInActiveWindow } catch (_: Exception) { null }
                val rootPkg = activeRoot?.packageName?.toString()
                if (activeRoot != null) recycleCompat(activeRoot)
                if (ProjectionAutoConfirmMatcher.isTrustedProjectionPackage(fgPkg) ||
                    ProjectionAutoConfirmMatcher.isTrustedProjectionPackage(rootPkg)
                ) {
                    tryHandleProjectionDialog(now)
                }
            }
        }

        // 2. Strictly gated OTA package installer & security gatekeeper auto-confirm window
        if (otaArmedPackage == null) return
        if (now > otaArmExpireMs) {
            disarmOtaAutoConfirm()
            return
        }
        val shouldInspectOta = OtaAutoConfirmMatcher.isSupportedPackage(fgPkg) ||
            event.eventType == AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED || run {
            val activeRoot = try { rootInActiveWindow } catch (_: Exception) { null }
            val rootPkg = activeRoot?.packageName?.toString()
            if (activeRoot != null) recycleCompat(activeRoot)
            OtaAutoConfirmMatcher.isSupportedPackage(rootPkg)
        }
        if (shouldInspectOta) {
            tryHandleOtaDialog(now)
        }
    }

    private fun hasActiveAutoConfirmWindow(nowMs: Long = System.currentTimeMillis()): Boolean {
        val otaActive = otaArmedPackage != null && nowMs <= otaArmExpireMs
        val projActive = projectionAutoConfirmArmed && nowMs <= projectionArmExpireMs
        return otaActive || projActive
    }

    private fun syncMonitorServiceInfo() {
        if (hasActiveAutoConfirmWindow()) {
            applyOtaMonitorServiceInfo()
        } else {
            applyIdleServiceInfo()
        }
    }

    private fun applyIdleServiceInfo() {
        try {
            val info = serviceInfo ?: AccessibilityServiceInfo()
            info.eventTypes = 0 // Zero event callbacks while idle -> 0% idle CPU/RAM!
            info.feedbackType = AccessibilityServiceInfo.FEEDBACK_GENERIC
            info.notificationTimeout = 200
            info.flags = AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS or
                AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            serviceInfo = info
        } catch (_: Exception) {
        }
    }

    private fun applyOtaMonitorServiceInfo() {
        try {
            val info = serviceInfo ?: AccessibilityServiceInfo()
            info.eventTypes = AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED or
                AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED
            info.feedbackType = AccessibilityServiceInfo.FEEDBACK_GENERIC
            info.notificationTimeout = 150
            info.flags = AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS or
                AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            serviceInfo = info
        } catch (_: Exception) {
        }
    }

    /** Strictly gates OTA confirm click assist to a single package & bounded time window. */
    fun armOtaAutoConfirm(targetPackageName: String, timeoutMs: Long = 45_000L) {
        val clampedMs = timeoutMs.coerceIn(5_000L, 120_000L)
        otaArmedPackage = targetPackageName
        otaArmExpireMs = System.currentTimeMillis() + clampedMs
        lastOtaClickMs = 0L
        lastOtaClickCooldownMs = 1_200L
        syncMonitorServiceInfo()
        RingLogBuffer.i("Accessibility", "Armed gated OTA auto-confirm for $targetPackageName (${clampedMs / 1000}s)")

        otaTimeoutJob?.cancel()
        otaTimeoutJob = scope.launch {
            delay(clampedMs + 500L)
            if (System.currentTimeMillis() >= otaArmExpireMs && otaArmedPackage != null) {
                disarmOtaAutoConfirm()
            }
        }

        // Proactive inspections at 250ms & 900ms in case installer/gatekeeper dialog appeared before events fired
        otaProactiveScanJob?.cancel()
        otaProactiveScanJob = scope.launch {
            delay(250L)
            if (otaArmedPackage != null) {
                tryHandleOtaDialog(System.currentTimeMillis())
            }
            delay(650L) // cumulative 900ms
            if (otaArmedPackage != null) {
                tryHandleOtaDialog(System.currentTimeMillis())
            }
        }
    }

    fun disarmOtaAutoConfirm() {
        otaTimeoutJob?.cancel()
        otaTimeoutJob = null
        otaProactiveScanJob?.cancel()
        otaProactiveScanJob = null
        if (otaArmedPackage != null) {
            otaArmedPackage = null
            otaArmExpireMs = 0L
            syncMonitorServiceInfo()
            RingLogBuffer.i("Accessibility", "Disarmed OTA auto-confirm (idle=${!hasActiveAutoConfirmWindow()})")
        }
    }

    /**
     * Strictly gates MediaProjection consent auto-confirm to trusted SystemUI / PermissionController
     * dialogs for a bounded time window (default 15s). Automatically restores `eventTypes = 0`
     * upon positive confirmation click or timeout without clobbering [otaArmedPackage].
     */
    fun armProjectionAutoConfirm(timeoutMs: Long = 15_000L) {
        val clampedMs = timeoutMs.coerceIn(1_000L, 30_000L)
        projectionAutoConfirmArmed = true
        projectionArmExpireMs = System.currentTimeMillis() + clampedMs
        lastProjectionClickMs = 0L
        syncMonitorServiceInfo()
        RingLogBuffer.i("Accessibility", "Armed gated MediaProjection auto-confirm (${clampedMs / 1000}s)")

        projectionTimeoutJob?.cancel()
        projectionTimeoutJob = scope.launch {
            delay(clampedMs + 300L)
            if (projectionAutoConfirmArmed && System.currentTimeMillis() >= projectionArmExpireMs) {
                disarmProjectionAutoConfirm()
            }
        }
        // Proactive check in case the system dialog is already visible
        scope.launch {
            delay(250L)
            if (projectionAutoConfirmArmed) {
                tryHandleProjectionDialog(System.currentTimeMillis())
            }
        }
    }

    fun disarmProjectionAutoConfirm() {
        projectionTimeoutJob?.cancel()
        projectionTimeoutJob = null
        if (projectionAutoConfirmArmed) {
            projectionAutoConfirmArmed = false
            projectionArmExpireMs = 0L
            syncMonitorServiceInfo()
            RingLogBuffer.i("Accessibility", "Disarmed MediaProjection auto-confirm (idle=${!hasActiveAutoConfirmWindow()})")
        }
    }

    fun startRemoteSession(
        emitter: FrameEmitter,
        fps: Int = 2,
        quality: Int = 55,
        maxWidth: Int = 540
    ) {
        frameEmitter = emitter
        captureFps = fps.coerceIn(1, 10)
        captureQuality = quality.coerceIn(20, 95)
        captureMaxWidth = maxWidth.coerceIn(240, 1080)
        lastFrameHash = 0L
        sessionActive = true

        emitCurrentState()

        captureJob?.cancel()
        captureJob = scope.launch {
            RingLogBuffer.i(
                "Accessibility",
                "Remote session started (fps=$captureFps, quality=$captureQuality, maxWidth=$captureMaxWidth)"
            )
            // Send first frame immediately
            captureOnce(forceEmit = true)
            while (isActive && sessionActive) {
                val intervalMs = (1000L / captureFps.coerceIn(1, 10)).coerceAtLeast(100L)
                delay(intervalMs)
                if (sessionActive) {
                    captureOnce(forceEmit = false)
                }
            }
        }
    }

    fun updateStreamConfig(fps: Int?, quality: Int?, maxWidth: Int?) {
        if (fps != null) captureFps = fps.coerceIn(1, 10)
        if (quality != null) captureQuality = quality.coerceIn(20, 95)
        if (maxWidth != null) captureMaxWidth = maxWidth.coerceIn(240, 1080)
        lastFrameHash = 0L
        if (sessionActive) {
            captureOnce(forceEmit = true)
        }
    }

    fun stopRemoteSession() {
        if (!sessionActive && captureJob == null) return
        sessionActive = false
        captureJob?.cancel()
        captureJob = null
        frameEmitter = null
        lastFrameHash = 0L
        syncMonitorServiceInfo()
        RingLogBuffer.i("Accessibility", "Remote session stopped (zero-idle restored)")
    }

    fun emitCurrentState(message: String = "ready") {
        val (w, h) = getScreenSize()
        val adbPort = DeviceInfoCollector.scanLocalAdbPort()
        val state = JSONObject().apply {
            put("enabled", true)
            put("streaming", sessionActive)
            put("canScreenshot", Build.VERSION.SDK_INT >= Build.VERSION_CODES.R)
            put("screenWidth", w)
            put("screenHeight", h)
            put("fps", captureFps)
            put("quality", captureQuality)
            put("maxWidth", captureMaxWidth)
            put("adbdPort", adbPort)
            put("adbdListening", adbPort > 0)
            put("imeEnabled", ImeController.isImeEnabled(this@AgentAccessibilityService))
            put("imeActive", ImeController.isImeSelected(this@AgentAccessibilityService))
            put("imeAutoSwitch", ImeController.canAutoSwitchIme(this@AgentAccessibilityService))
            put("imeComponent", ImeController.IME_ID)
            put("message", message)
            put("foregroundPackage", try { rootInActiveWindow?.packageName?.toString() ?: "" } catch (_: Exception) { "" })
        }
        frameEmitter?.onAccState(state)
    }

    fun isRemoteSessionActive(): Boolean = sessionActive

    /** Executes an incoming `acc_cmd` JSON payload from the Go Accessibility WS Gateway. */
    fun handleCommand(cmd: JSONObject, fallbackEmitter: FrameEmitter? = null): JSONObject {
        val action = cmd.optString("action", cmd.optString("type", "")).lowercase()
        val res = JSONObject().put("action", action)
        try {
            when (action) {
                "tap", "click" -> {
                    val x = cmd.optDouble("x", -1.0)
                    val y = cmd.optDouble("y", -1.0)
                    val normalized = cmd.optBoolean("normalized", x in 0.0..1.0 && y in 0.0..1.0)
                    val ok = performTap(x, y, normalized)
                    res.put("ok", ok)
                }
                "long_press", "longpress" -> {
                    val x = cmd.optDouble("x", -1.0)
                    val y = cmd.optDouble("y", -1.0)
                    val dur = cmd.optLong("durationMs", cmd.optLong("duration", 700L))
                    val normalized = cmd.optBoolean("normalized", x in 0.0..1.0 && y in 0.0..1.0)
                    val ok = performLongPress(x, y, dur, normalized)
                    res.put("ok", ok)
                }
                "swipe", "drag" -> {
                    val x1 = if (cmd.has("x1")) cmd.optDouble("x1", -1.0) else cmd.optDouble("x", -1.0)
                    val y1 = if (cmd.has("y1")) cmd.optDouble("y1", -1.0) else cmd.optDouble("y", -1.0)
                    val x2 = cmd.optDouble("x2", -1.0)
                    val y2 = cmd.optDouble("y2", -1.0)
                    val dur = cmd.optLong("durationMs", cmd.optLong("duration", 300L))
                    val normalized = cmd.optBoolean(
                        "normalized",
                        x1 in 0.0..1.0 && y1 in 0.0..1.0 && x2 in 0.0..1.0 && y2 in 0.0..1.0
                    )
                    val ok = performSwipe(x1, y1, x2, y2, dur, normalized)
                    res.put("ok", ok)
                }
                "global", "key" -> {
                    val key = cmd.optString("key", cmd.optString("globalAction", "")).lowercase()
                    val ok = performGlobalKey(key)
                    res.put("ok", ok)
                }
                "back", "home", "recents", "notifications", "quick_settings", "lock_screen", "power_dialog" -> {
                    res.put("ok", performGlobalKey(action))
                }
                "text", "input_text", "ime_input", "set_text" -> {
                    executeTextInputAsync(cmd, action, frameEmitter ?: fallbackEmitter)
                    res.put("ok", true)
                }
                "clear_text" -> {
                    executeClearTextAsync(cmd, frameEmitter ?: fallbackEmitter)
                    res.put("ok", true)
                }
                "backspace" -> {
                    executeBackspaceAsync(cmd, frameEmitter ?: fallbackEmitter)
                    res.put("ok", true)
                }
                "editor_action" -> {
                    executeEditorActionAsync(cmd, frameEmitter ?: fallbackEmitter)
                    res.put("ok", true)
                }
                "clipboard_get" -> {
                    executeClipboardGetAsync(frameEmitter ?: fallbackEmitter)
                    res.put("ok", true)
                }
                "clipboard_set" -> {
                    executeClipboardSetAsync(cmd, frameEmitter ?: fallbackEmitter)
                    res.put("ok", true)
                }
                "open_ime_settings" -> {
                    val ok = ImeController.openImeSettings(this)
                    emitCurrentState("已打开手机输入法设置")
                    res.put("ok", ok)
                }
                "show_ime_picker" -> {
                    val ok = ImeController.showImePicker(this)
                    res.put("ok", ok)
                }
                "dump_tree", "get_tree", "tree" -> {
                    val tree = dumpUiTree()
                    (frameEmitter ?: fallbackEmitter)?.onAccTree(tree)
                    res.put("ok", true)
                    res.put("tree", tree)
                }
                "click_node" -> {
                    val nodeId = cmd.optString("resourceId", cmd.optString("viewId", cmd.optString("id", ""))).ifBlank { null }
                    val nodeText = cmd.optString("text", "").ifBlank { null }
                    val boundsArr = cmd.optJSONArray("bounds")
                    val ok = performClickNode(nodeId, nodeText, boundsArr)
                    res.put("ok", ok)
                }
                "screenshot", "frame" -> {
                    captureOnce(forceEmit = true)
                    res.put("ok", true)
                }
                "config", "stream_config", "acc_config" -> {
                    updateStreamConfig(
                        fps = if (cmd.has("fps")) cmd.optInt("fps") else null,
                        quality = if (cmd.has("quality")) cmd.optInt("quality") else null,
                        maxWidth = if (cmd.has("maxWidth")) cmd.optInt("maxWidth") else null
                    )
                    res.put("ok", true)
                }
                "open_wireless_adb", "open_wireless_debug", "open_dev_settings" -> {
                    OemKeepAliveHelper.openWirelessDebuggingSettings(this)
                    val port = DeviceInfoCollector.scanLocalAdbPort()
                    res.put("ok", true)
                    res.put("adbdPort", port)
                }
                "scan_adb" -> {
                    val port = DeviceInfoCollector.scanLocalAdbPort()
                    res.put("ok", true)
                    res.put("adbdPort", port)
                    res.put("adbdListening", port > 0)
                }
                else -> {
                    res.put("ok", false)
                    res.put("error", "Unknown acc_cmd action: $action")
                }
            }
            // Refresh a frame shortly after interactive actions so admin sees immediate feedback
            if (sessionActive && action in setOf(
                    "tap", "click", "long_press", "longpress", "swipe", "drag",
                    "global", "key", "back", "home", "recents", "click_node"
                )
            ) {
                scope.launch {
                    delay(220L)
                    if (sessionActive) captureOnce(forceEmit = true)
                }
            }
        } catch (e: Exception) {
            res.put("ok", false)
            res.put("error", e.message ?: e.javaClass.simpleName)
        }
        return res
    }

    /**
     * Captures a single lightweight WebP thumbnail on demand for the Device Wall (`capture_snapshot`),
     * without starting a continuous remote desktop session and while keeping idle `eventTypes = 0`.
     */
    suspend fun captureSingleSnapshot(
        maxWidth: Int = 360,
        quality: Int = 55
    ): JSONObject {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) {
            throw UnsupportedOperationException("免弹窗截屏需要 Android 11 (API 30) 及以上系统")
        }
        val clampedWidth = maxWidth.coerceIn(180, 1080)
        val clampedQuality = quality.coerceIn(20, 90)

        return suspendCancellableCoroutine { cont ->
            val resumed = AtomicBoolean(false)
            try {
                takeScreenshot(
                    Display.DEFAULT_DISPLAY,
                    screenshotExecutor,
                    object : TakeScreenshotCallback {
                        override fun onSuccess(screenshot: ScreenshotResult) {
                            var hwBitmap: Bitmap? = null
                            var softBitmap: Bitmap? = null
                            var scaledBitmap: Bitmap? = null
                            try {
                                val hb = screenshot.hardwareBuffer
                                val cs = screenshot.colorSpace
                                hwBitmap = Bitmap.wrapHardwareBuffer(hb, cs)
                                hb.close()
                                if (hwBitmap == null) {
                                    if (resumed.compareAndSet(false, true) && cont.isActive) {
                                        cont.resumeWithException(IllegalStateException("wrapHardwareBuffer returned null"))
                                    }
                                    return
                                }

                                softBitmap = hwBitmap.copy(Bitmap.Config.ARGB_8888, false)
                                if (softBitmap == null) {
                                    if (resumed.compareAndSet(false, true) && cont.isActive) {
                                        cont.resumeWithException(IllegalStateException("software bitmap copy failed"))
                                    }
                                    return
                                }

                                val origW = softBitmap.width
                                val origH = softBitmap.height
                                val targetW = minOf(origW, clampedWidth)
                                val targetH = ((origH.toLong() * targetW) / origW.coerceAtLeast(1))
                                    .toInt()
                                    .coerceAtLeast(1)

                                scaledBitmap = if (targetW < origW) {
                                    Bitmap.createScaledBitmap(softBitmap, targetW, targetH, true)
                                } else {
                                    softBitmap
                                }

                                val baos = ByteArrayOutputStream(16 * 1024)
                                val fmt = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                                    Bitmap.CompressFormat.WEBP_LOSSY
                                } else {
                                    @Suppress("DEPRECATION")
                                    Bitmap.CompressFormat.WEBP
                                }
                                scaledBitmap.compress(fmt, clampedQuality, baos)
                                val encoded = Base64.encodeToString(baos.toByteArray(), Base64.NO_WRAP)

                                val payload = JSONObject().apply {
                                    put("format", "webp")
                                    put("width", scaledBitmap.width)
                                    put("height", scaledBitmap.height)
                                    put("screenWidth", origW)
                                    put("screenHeight", origH)
                                    put("data", encoded)
                                    put("ts", System.currentTimeMillis())
                                }
                                if (resumed.compareAndSet(false, true) && cont.isActive) {
                                    cont.resume(payload)
                                }
                            } catch (e: Exception) {
                                if (resumed.compareAndSet(false, true) && cont.isActive) {
                                    cont.resumeWithException(e)
                                }
                            } finally {
                                if (scaledBitmap != null && scaledBitmap !== softBitmap) {
                                    scaledBitmap.recycle()
                                }
                                softBitmap?.recycle()
                                hwBitmap?.recycle()
                            }
                        }

                        override fun onFailure(errorCode: Int) {
                            if (resumed.compareAndSet(false, true) && cont.isActive) {
                                cont.resumeWithException(IllegalStateException("takeScreenshot error code=$errorCode"))
                            }
                        }
                    }
                )
            } catch (e: Exception) {
                if (resumed.compareAndSet(false, true) && cont.isActive) {
                    cont.resumeWithException(e)
                }
            }
        }
    }

    private fun captureOnce(forceEmit: Boolean) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return
        val emitter = frameEmitter ?: return
        if (!screenshotInFlight.compareAndSet(false, true)) return

        try {
            takeScreenshot(
                Display.DEFAULT_DISPLAY,
                screenshotExecutor,
                object : TakeScreenshotCallback {
                    override fun onSuccess(screenshot: ScreenshotResult) {
                        var hwBitmap: Bitmap? = null
                        var softBitmap: Bitmap? = null
                        var scaledBitmap: Bitmap? = null
                        try {
                            val hb = screenshot.hardwareBuffer
                            val cs = screenshot.colorSpace
                            hwBitmap = Bitmap.wrapHardwareBuffer(hb, cs)
                            hb.close()
                            if (hwBitmap == null) return

                            softBitmap = hwBitmap.copy(Bitmap.Config.ARGB_8888, false) ?: return
                            val origW = softBitmap.width
                            val origH = softBitmap.height

                            val targetW = minOf(origW, captureMaxWidth)
                            val targetH = ((origH.toLong() * targetW) / origW.coerceAtLeast(1)).toInt().coerceAtLeast(1)
                            scaledBitmap = if (targetW < origW) {
                                Bitmap.createScaledBitmap(softBitmap, targetW, targetH, true)
                            } else {
                                softBitmap
                            }

                            val frameHash = computeQuickFrameHash(scaledBitmap)
                            if (!forceEmit && frameHash == lastFrameHash) {
                                return // Identical static screen -> skip transmit to save 4G data!
                            }
                            lastFrameHash = frameHash

                            val baos = ByteArrayOutputStream(24 * 1024)
                            val fmt = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                                Bitmap.CompressFormat.WEBP_LOSSY
                            } else {
                                @Suppress("DEPRECATION")
                                Bitmap.CompressFormat.WEBP
                            }
                            scaledBitmap.compress(fmt, captureQuality, baos)
                            val encoded = Base64.encodeToString(baos.toByteArray(), Base64.NO_WRAP)

                            val payload = JSONObject().apply {
                                put("format", "webp")
                                put("width", scaledBitmap.width)
                                put("height", scaledBitmap.height)
                                put("screenWidth", origW)
                                put("screenHeight", origH)
                                put("ts", System.currentTimeMillis())
                                put("data", encoded)
                            }
                            emitter.onAccFrame(payload)
                        } catch (e: Exception) {
                            RingLogBuffer.w("Accessibility", "Frame encode error: ${e.message}")
                        } finally {
                            if (scaledBitmap != null && scaledBitmap !== softBitmap) {
                                scaledBitmap.recycle()
                            }
                            softBitmap?.recycle()
                            hwBitmap?.recycle()
                            screenshotInFlight.set(false)
                        }
                    }

                    override fun onFailure(errorCode: Int) {
                        screenshotInFlight.set(false)
                        // ERROR_TAKE_SCREENSHOT_INTERVAL_TIME_SHORT (3) is normal during burst
                        if (errorCode != ERROR_TAKE_SCREENSHOT_INTERVAL_TIME_SHORT) {
                            RingLogBuffer.w("Accessibility", "takeScreenshot failed code=$errorCode")
                        }
                    }
                }
            )
        } catch (e: Exception) {
            screenshotInFlight.set(false)
            RingLogBuffer.w("Accessibility", "takeScreenshot exception: ${e.message}")
        }
    }

    /** Fast 8x8 grid pixel sample hash to skip duplicate static frames with near-zero CPU. */
    private fun computeQuickFrameHash(bmp: Bitmap): Long {
        val w = bmp.width
        val h = bmp.height
        if (w <= 0 || h <= 0) return 0L
        var hash = 1125899906842597L
        val stepX = (w / 8).coerceAtLeast(1)
        val stepY = (h / 8).coerceAtLeast(1)
        var y = stepY / 2
        while (y < h) {
            var x = stepX / 2
            while (x < w) {
                hash = hash * 31L + bmp.getPixel(x, y).toLong()
                x += stepX
            }
            y += stepY
        }
        return hash
    }

    private fun resolveCoords(x: Double, y: Double, normalized: Boolean): Pair<Float, Float>? {
        if (x < 0.0 || y < 0.0) return null
        val (w, h) = getScreenSize()
        val px = if (normalized) (x * w).toFloat() else x.toFloat()
        val py = if (normalized) (y * h).toFloat() else y.toFloat()
        return Pair(px.coerceIn(0f, (w - 1).coerceAtLeast(0).toFloat()), py.coerceIn(0f, (h - 1).coerceAtLeast(0).toFloat()))
    }

    fun performTap(x: Double, y: Double, normalized: Boolean): Boolean {
        val (px, py) = resolveCoords(x, y, normalized) ?: return false
        val path = Path().apply { moveTo(px, py) }
        val stroke = GestureDescription.StrokeDescription(path, 0L, 60L)
        return dispatchGesture(GestureDescription.Builder().addStroke(stroke).build(), null, null)
    }

    fun performLongPress(x: Double, y: Double, durationMs: Long, normalized: Boolean): Boolean {
        val (px, py) = resolveCoords(x, y, normalized) ?: return false
        val path = Path().apply { moveTo(px, py) }
        val stroke = GestureDescription.StrokeDescription(path, 0L, durationMs.coerceIn(400L, 3000L))
        return dispatchGesture(GestureDescription.Builder().addStroke(stroke).build(), null, null)
    }

    fun performSwipe(x1: Double, y1: Double, x2: Double, y2: Double, durationMs: Long, normalized: Boolean): Boolean {
        val p1 = resolveCoords(x1, y1, normalized) ?: return false
        val p2 = resolveCoords(x2, y2, normalized) ?: return false
        val path = Path().apply {
            moveTo(p1.first, p1.second)
            lineTo(p2.first, p2.second)
        }
        val stroke = GestureDescription.StrokeDescription(path, 0L, durationMs.coerceIn(100L, 2000L))
        return dispatchGesture(GestureDescription.Builder().addStroke(stroke).build(), null, null)
    }

    fun performGlobalKey(key: String): Boolean {
        val code = when (key) {
            "back" -> GLOBAL_ACTION_BACK
            "home" -> GLOBAL_ACTION_HOME
            "recents", "overview" -> GLOBAL_ACTION_RECENTS
            "notifications" -> GLOBAL_ACTION_NOTIFICATIONS
            "quick_settings" -> GLOBAL_ACTION_QUICK_SETTINGS
            "power_dialog" -> GLOBAL_ACTION_POWER_DIALOG
            "lock_screen", "lock" -> {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) GLOBAL_ACTION_LOCK_SCREEN
                else return false
            }
            else -> return false
        }
        return performGlobalAction(code)
    }

    fun performSetText(text: String, resourceId: String?): Boolean {
        val root = rootInActiveWindow ?: return false
        try {
            var target: AccessibilityNodeInfo? = null
            if (resourceId != null) {
                target = root.findAccessibilityNodeInfosByViewId(resourceId)?.firstOrNull()
            }
            if (target == null) {
                target = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT)
            }
            if (target == null) {
                target = findFirstEditable(root)
            }
            if (target == null) return false
            val args = Bundle().apply {
                putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text)
            }
            return target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)
        } finally {
            recycleCompat(root)
        }
    }

    fun performPasteOnFocusedNode(resourceId: String? = null): Boolean {
        val root = rootInActiveWindow ?: return false
        try {
            var target: AccessibilityNodeInfo? = null
            if (resourceId != null) {
                target = root.findAccessibilityNodeInfosByViewId(resourceId)?.firstOrNull()
            }
            if (target == null) {
                target = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT)
            }
            if (target == null) {
                target = findFirstEditable(root)
            }
            if (target == null) return false
            if (!target.isFocused) {
                target.performAction(AccessibilityNodeInfo.ACTION_FOCUS)
            }
            return target.performAction(AccessibilityNodeInfo.ACTION_PASTE)
        } finally {
            recycleCompat(root)
        }
    }

    fun performImeEnterOnFocusedNode(resourceId: String? = null): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return false
        val root = rootInActiveWindow ?: return false
        try {
            var target: AccessibilityNodeInfo? = null
            if (resourceId != null) {
                target = root.findAccessibilityNodeInfosByViewId(resourceId)?.firstOrNull()
            }
            if (target == null) {
                target = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT)
            }
            if (target == null) return false
            return target.performAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_IME_ENTER.id)
        } finally {
            recycleCompat(root)
        }
    }

    fun getFocusedNodeText(): String? {
        val root = try { rootInActiveWindow } catch (_: Exception) { null } ?: return null
        try {
            val focused = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT)
                ?: root.findFocus(AccessibilityNodeInfo.FOCUS_ACCESSIBILITY)
                ?: return null
            val txt = focused.text?.toString()?.trim()
            return if (!txt.isNullOrEmpty()) txt else null
        } catch (_: Exception) {
            return null
        } finally {
            recycleCompat(root)
        }
    }

    private fun focusNodeById(resourceId: String): Boolean {
        val root = try { rootInActiveWindow } catch (_: Exception) { null } ?: return false
        try {
            val node = root.findAccessibilityNodeInfosByViewId(resourceId)?.firstOrNull() ?: return false
            val focused = node.performAction(AccessibilityNodeInfo.ACTION_FOCUS)
            if (focused) return true
            return node.performAction(AccessibilityNodeInfo.ACTION_CLICK)
        } catch (_: Exception) {
            return false
        } finally {
            recycleCompat(root)
        }
    }

    private fun executeTextInputAsync(
        cmd: JSONObject,
        action: String,
        emitter: FrameEmitter?
    ) {
        val text = cmd.optString("text", "")
        val defaultMode = if (action == "set_text") "instant" else "humanized"
        val mode = cmd.optString("mode", defaultMode).trim().lowercase()
        val autoSend = cmd.optBoolean("autoSend", cmd.optBoolean("autoAction", false))
        val replaceExisting = cmd.optBoolean("replaceExisting", action == "set_text")
        val nodeId = cmd.optString("resourceId", cmd.optString("viewId", cmd.optString("nodeId", ""))).ifBlank { null }

        scope.launch {
            if (nodeId != null) {
                focusNodeById(nodeId)
                delay(60L)
            }

            // Ensure Agent IME is selected if WRITE_SECURE_SETTINGS allows automatic switching
            if (!ImeController.isImeSelected(this@AgentAccessibilityService) &&
                ImeController.canAutoSwitchIme(this@AgentAccessibilityService)
            ) {
                ImeController.ensureAgentImeSelected(this@AgentAccessibilityService, "input_text")
                var waited = 0L
                while (waited < 240L && AgentInputMethodService.getInstance()?.hasActiveInputConnection() != true) {
                    delay(40L)
                    waited += 40L
                }
            }

            // Tier 1: Built-in anti-detection AgentInputMethodService (humanized or instant)
            val ime = AgentInputMethodService.getInstance()
            if (ime != null && ime.hasActiveInputConnection()) {
                val imeRes = if (mode == "instant") {
                    ime.commitTextInstant(text, replaceExisting, autoSend)
                } else {
                    ime.commitTextHumanized(text, replaceExisting, autoSend)
                }
                if (imeRes.ok) {
                    emitInputResult(emitter, true, imeRes.channel, imeRes.autoSent, imeRes.message)
                    schedulePostActionFrameRefresh()
                    return@launch
                }
            }

            // Tier 2: System clipboard write + Accessibility ACTION_PASTE
            if (replaceExisting) {
                performSetText("", nodeId)
            }
            val clipWrite = ClipboardBridge.writeClipboard(
                context = this@AgentAccessibilityService,
                text = text,
                sensitive = false,
                autoPaste = false
            )
            if (clipWrite.ok && performPasteOnFocusedNode(nodeId)) {
                var autoSent = false
                if (autoSend) {
                    delay(60L)
                    autoSent = (AgentInputMethodService.getInstance()?.performSmartEditorAction(null) == true) ||
                        performImeEnterOnFocusedNode(nodeId)
                }
                emitInputResult(
                    emitter = emitter,
                    ok = true,
                    channel = "acc_paste",
                    autoSent = autoSent,
                    message = "已通过剪贴板粘贴输入（建议开启防风控输入法）"
                )
                schedulePostActionFrameRefresh()
                return@launch
            }

            // Tier 3: Legacy Accessibility ACTION_SET_TEXT fallback
            val setOk = performSetText(text, nodeId)
            if (setOk) {
                var autoSent = false
                if (autoSend) {
                    delay(60L)
                    autoSent = (AgentInputMethodService.getInstance()?.performSmartEditorAction(null) == true) ||
                        performImeEnterOnFocusedNode(nodeId)
                }
                emitInputResult(
                    emitter = emitter,
                    ok = true,
                    channel = "acc_set_text",
                    autoSent = autoSent,
                    message = "已通过无障碍文本接口填入（回退模式）"
                )
                schedulePostActionFrameRefresh()
            } else {
                emitInputResult(
                    emitter = emitter,
                    ok = false,
                    channel = "none",
                    autoSent = false,
                    message = "未找到聚焦输入框，请先点击屏幕中的文本输入区域"
                )
            }
        }
    }

    private fun executeClearTextAsync(cmd: JSONObject, emitter: FrameEmitter?) {
        val nodeId = cmd.optString("resourceId", cmd.optString("viewId", cmd.optString("nodeId", ""))).ifBlank { null }
        scope.launch {
            val ime = AgentInputMethodService.getInstance()
            if (ime != null && ime.clearFocusedText()) {
                emitInputResult(emitter, true, "ime_clear", false, "已清空当前输入框")
                schedulePostActionFrameRefresh()
                return@launch
            }
            val accOk = performSetText("", nodeId)
            emitInputResult(
                emitter = emitter,
                ok = accOk,
                channel = if (accOk) "acc_clear" else "none",
                autoSent = false,
                message = if (accOk) "已清空当前输入框" else "未找到可清空的输入框"
            )
            if (accOk) schedulePostActionFrameRefresh()
        }
    }

    private fun executeBackspaceAsync(cmd: JSONObject, emitter: FrameEmitter?) {
        val count = cmd.optInt("count", 1).coerceIn(1, 20)
        scope.launch {
            val ime = AgentInputMethodService.getInstance()
            if (ime != null && ime.sendBackspace(count)) {
                emitInputResult(emitter, true, "ime_backspace", false, "已执行退格")
                schedulePostActionFrameRefresh()
                return@launch
            }
            val existing = getFocusedNodeText()
            if (!existing.isNullOrEmpty()) {
                val remaining = dropLastCodePoints(existing, count)
                val ok = performSetText(remaining, null)
                emitInputResult(
                    emitter = emitter,
                    ok = ok,
                    channel = if (ok) "acc_backspace" else "none",
                    autoSent = false,
                    message = if (ok) "已通过无障碍退格" else "退格失败"
                )
                if (ok) schedulePostActionFrameRefresh()
            } else {
                emitInputResult(emitter, false, "none", false, "未检测到可退格的聚焦输入框")
            }
        }
    }

    private fun executeEditorActionAsync(cmd: JSONObject, emitter: FrameEmitter?) {
        val imeAction = cmd.optString("imeAction", "").ifBlank { null }
        scope.launch {
            val ime = AgentInputMethodService.getInstance()
            if (ime != null && ime.performSmartEditorAction(imeAction)) {
                emitInputResult(emitter, true, "ime_action", true, "已触发回车/发送动作")
                schedulePostActionFrameRefresh()
                return@launch
            }
            val accOk = performImeEnterOnFocusedNode(null)
            emitInputResult(
                emitter = emitter,
                ok = accOk,
                channel = if (accOk) "acc_ime_enter" else "none",
                autoSent = accOk,
                message = if (accOk) "已通过无障碍触发输入法回车" else "当前输入框未响应回车，建议启用防风控输入法"
            )
            if (accOk) schedulePostActionFrameRefresh()
        }
    }

    private fun executeClipboardGetAsync(emitter: FrameEmitter?) {
        scope.launch {
            val read = ClipboardBridge.readClipboard(this@AgentAccessibilityService)
            emitter?.onAccClipboard(
                JSONObject().apply {
                    put("direction", "from_phone")
                    put("ok", read.ok)
                    put("text", read.text)
                    put("source", read.source)
                    put("needsIme", read.needsIme)
                    put("autoPasted", false)
                    put("message", read.message)
                    put("ts", System.currentTimeMillis())
                }
            )
        }
    }

    private fun executeClipboardSetAsync(cmd: JSONObject, emitter: FrameEmitter?) {
        val text = cmd.optString("text", "")
        val sensitive = cmd.optBoolean("sensitive", cmd.optBoolean("isSensitive", false))
        val autoPaste = cmd.optBoolean("autoPaste", false)
        scope.launch {
            val wr = ClipboardBridge.writeClipboard(
                context = this@AgentAccessibilityService,
                text = text,
                sensitive = sensitive,
                autoPaste = autoPaste
            )
            emitter?.onAccClipboard(
                JSONObject().apply {
                    put("direction", "to_phone")
                    put("ok", wr.ok)
                    put("text", if (sensitive) "" else text)
                    put("source", wr.channel)
                    put("needsIme", false)
                    put("autoPasted", wr.autoPasted)
                    put("message", wr.message)
                    put("ts", System.currentTimeMillis())
                }
            )
            if (autoPaste && wr.autoPasted) {
                schedulePostActionFrameRefresh()
            }
        }
    }

    private fun emitInputResult(
        emitter: FrameEmitter?,
        ok: Boolean,
        channel: String,
        autoSent: Boolean,
        message: String
    ) {
        emitter?.onAccInputResult(
            JSONObject().apply {
                put("ok", ok)
                put("channel", channel)
                put("autoSent", autoSent)
                put("message", message)
                put("ts", System.currentTimeMillis())
            }
        )
    }

    private fun schedulePostActionFrameRefresh() {
        if (!sessionActive) return
        scope.launch {
            delay(220L)
            if (sessionActive) captureOnce(forceEmit = true)
        }
    }

    private fun dropLastCodePoints(text: String, count: Int): String {
        var end = text.length
        var remaining = count
        while (end > 0 && remaining > 0) {
            val cp = Character.codePointBefore(text, end)
            end -= Character.charCount(cp)
            remaining--
        }
        return text.substring(0, end)
    }

    fun performClickNode(resourceId: String?, text: String?, bounds: JSONArray?): Boolean {
        if (bounds != null && bounds.length() == 4) {
            val cx = (bounds.optInt(0) + bounds.optInt(2)) / 2.0
            val cy = (bounds.optInt(1) + bounds.optInt(3)) / 2.0
            return performTap(cx, cy, normalized = false)
        }
        val root = rootInActiveWindow ?: return false
        try {
            val matches = when {
                resourceId != null -> root.findAccessibilityNodeInfosByViewId(resourceId)
                text != null -> root.findAccessibilityNodeInfosByText(text)
                else -> emptyList()
            }
            val node = matches?.firstOrNull() ?: return false
            if (node.isClickable && node.performAction(AccessibilityNodeInfo.ACTION_CLICK)) {
                return true
            }
            val rect = Rect()
            node.getBoundsInScreen(rect)
            return if (!rect.isEmpty) {
                performTap(rect.exactCenterX().toDouble(), rect.exactCenterY().toDouble(), normalized = false)
            } else {
                false
            }
        } finally {
            recycleCompat(root)
        }
    }

    fun dumpUiTree(): JSONObject {
        val (w, h) = getScreenSize()
        val result = JSONObject().apply {
            put("width", w)
            put("height", h)
            put("screenWidth", w)
            put("screenHeight", h)
            put("ts", System.currentTimeMillis())
        }
        val root = rootInActiveWindow
        if (root == null) {
            result.put("packageName", "")
            result.put("nodes", JSONArray())
            result.put("root", JSONObject.NULL)
            return result
        }
        try {
            result.put("packageName", root.packageName?.toString() ?: "")
            val counter = IntArray(1)
            val rootObj = serializeNode(root, 0, counter)
            result.put("root", rootObj)
            result.put("nodes", JSONArray().put(rootObj))
            result.put("nodeCount", counter[0])
        } finally {
            recycleCompat(root)
        }
        return result
    }

    private fun serializeNode(node: AccessibilityNodeInfo, depth: Int, counter: IntArray): JSONObject {
        counter[0]++
        val rect = Rect()
        node.getBoundsInScreen(rect)
        val obj = JSONObject().apply {
            val id = node.viewIdResourceName
            if (!id.isNullOrEmpty()) {
                put("id", id)
                put("viewId", id)
            }
            val fullCls = node.className?.toString() ?: ""
            val cls = fullCls.substringAfterLast('.')
            if (cls.isNotEmpty()) {
                put("cls", cls)
                put("className", fullCls)
            }
            val txt = node.text?.toString()
            if (!txt.isNullOrEmpty()) put("text", txt.take(120))
            val desc = node.contentDescription?.toString()
            if (!desc.isNullOrEmpty()) {
                put("desc", desc.take(120))
                put("contentDesc", desc.take(120))
            }
            put("bounds", JSONArray().put(rect.left).put(rect.top).put(rect.right).put(rect.bottom))
            if (node.isClickable) put("clickable", true)
            if (node.isEditable) put("editable", true)
            if (node.isScrollable) put("scrollable", true)
            if (node.isChecked) put("checked", true)
            if (node.isFocused) put("focused", true)
        }

        if (depth < MAX_TREE_DEPTH && counter[0] < MAX_TREE_NODES && node.childCount > 0) {
            val children = JSONArray()
            for (i in 0 until node.childCount) {
                if (counter[0] >= MAX_TREE_NODES) break
                val child = node.getChild(i) ?: continue
                try {
                    if (child.isVisibleToUser) {
                        children.put(serializeNode(child, depth + 1, counter))
                    }
                } finally {
                    recycleCompat(child)
                }
            }
            if (children.length() > 0) {
                obj.put("children", children)
            }
        }
        return obj
    }

    private fun findFirstEditable(node: AccessibilityNodeInfo): AccessibilityNodeInfo? {
        if (node.isEditable && node.isVisibleToUser) return node
        for (i in 0 until node.childCount) {
            val child = node.getChild(i) ?: continue
            val found = findFirstEditable(child)
            if (found != null) return found
            recycleCompat(child)
        }
        return null
    }

    private fun tryHandleProjectionDialog(now: Long) {
        if (!projectionAutoConfirmArmed || now > projectionArmExpireMs) {
            disarmProjectionAutoConfirm()
            return
        }
        if (now - lastProjectionClickMs < 350L) return

        val trustedRoots = ArrayList<AccessibilityNodeInfo>(4)
        val allNodes = ArrayList<AccessibilityNodeInfo>(64)
        val queue = ArrayDeque<AccessibilityNodeInfo>()
        try {
            try {
                val allWindows = windows
                if (allWindows != null) {
                    for (win in allWindows) {
                        val r = win.root ?: continue
                        if (ProjectionAutoConfirmMatcher.isTrustedProjectionPackage(r.packageName?.toString())) {
                            trustedRoots.add(r)
                        } else {
                            recycleCompat(r)
                        }
                    }
                }
            } catch (_: Exception) {
            }

            if (trustedRoots.isEmpty()) {
                val activeRoot = rootInActiveWindow
                if (activeRoot != null) {
                    if (ProjectionAutoConfirmMatcher.isTrustedProjectionPackage(activeRoot.packageName?.toString())) {
                        trustedRoots.add(activeRoot)
                    } else {
                        recycleCompat(activeRoot)
                    }
                }
            }

            if (trustedRoots.isEmpty()) return

            val snapshots = ArrayList<ProjectionAutoConfirmMatcher.UiNodeSnapshot>(64)
            for (root in trustedRoots) {
                queue.addLast(root)
            }
            var visited = 0
            while (queue.isNotEmpty() && visited < 220) {
                val cur = queue.removeFirst()
                visited++
                val idx = allNodes.size
                allNodes.add(cur)
                if (cur.isVisibleToUser) {
                    snapshots.add(
                        ProjectionAutoConfirmMatcher.UiNodeSnapshot(
                            index = idx,
                            viewId = cur.viewIdResourceName,
                            text = cur.text?.toString(),
                            contentDesc = cur.contentDescription?.toString(),
                            clickable = cur.isClickable,
                            enabled = cur.isEnabled
                        )
                    )
                }
                for (i in 0 until cur.childCount) {
                    cur.getChild(i)?.let { queue.addLast(it) }
                }
            }

            val decision = ProjectionAutoConfirmMatcher.decideDialogAction(snapshots)
            if (decision.kind == ProjectionAutoConfirmMatcher.ActionKind.NONE ||
                decision.targetIndex !in allNodes.indices
            ) {
                return
            }

            val targetNode = allNodes[decision.targetIndex]
            val clicked = clickNodeOrAncestor(targetNode)
            if (clicked) {
                lastProjectionClickMs = now
                when (decision.kind) {
                    ProjectionAutoConfirmMatcher.ActionKind.OPEN_SPINNER -> {
                        RingLogBuffer.i("Accessibility", "Projection auto-confirm: opened Android 14/15 single-app spinner")
                    }
                    ProjectionAutoConfirmMatcher.ActionKind.SELECT_ENTIRE_SCREEN -> {
                        RingLogBuffer.i("Accessibility", "Projection auto-confirm: selected 'Entire screen' option")
                    }
                    ProjectionAutoConfirmMatcher.ActionKind.CLICK_CONFIRM -> {
                        RingLogBuffer.i("Accessibility", "Projection auto-confirm: clicked positive confirm button -> disarming")
                        disarmProjectionAutoConfirm()
                    }
                    ProjectionAutoConfirmMatcher.ActionKind.NONE -> Unit
                }
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Accessibility", "Projection auto-confirm error: ${e.message}")
        } finally {
            for (node in allNodes) {
                recycleCompat(node)
            }
            while (queue.isNotEmpty()) {
                recycleCompat(queue.removeFirst())
            }
        }
    }

    private fun clickNodeOrAncestor(node: AccessibilityNodeInfo): Boolean {
        if ((node.isClickable || node.isCheckable) && node.isEnabled &&
            node.performAction(AccessibilityNodeInfo.ACTION_CLICK)
        ) {
            return true
        }
        var parent = node.parent
        var hops = 0
        while (parent != null && hops < 3) {
            if (parent.isClickable && parent.isEnabled && parent.performAction(AccessibilityNodeInfo.ACTION_CLICK)) {
                recycleCompat(parent)
                return true
            }
            val next = parent.parent
            recycleCompat(parent)
            parent = next
            hops++
        }
        if (parent != null) {
            recycleCompat(parent)
        }
        val rect = Rect()
        node.getBoundsInScreen(rect)
        return if (!rect.isEmpty) {
            performTap(rect.exactCenterX().toDouble(), rect.exactCenterY().toDouble(), normalized = false)
        } else {
            false
        }
    }

    private fun tryHandleOtaDialog(now: Long) {
        val armedPkg = otaArmedPackage ?: return
        if (now > otaArmExpireMs) {
            disarmOtaAutoConfirm()
            return
        }
        if (lastOtaClickMs > 0L && now - lastOtaClickMs < lastOtaClickCooldownMs) return

        val candidateWindows = ArrayList<Pair<Int, AccessibilityNodeInfo>>(4)
        val seenWindowIds = HashSet<Int>(4)
        try {
            try {
                val allWindows = windows
                if (allWindows != null) {
                    for (win in allWindows) {
                        val r = win.root ?: continue
                        val pkg = r.packageName?.toString()
                        if (OtaAutoConfirmMatcher.isSupportedPackage(pkg)) {
                            candidateWindows.add(win.layer to r)
                            seenWindowIds.add(win.id)
                        } else {
                            recycleCompat(r)
                        }
                    }
                }
            } catch (_: Exception) {
            }

            try {
                val activeRoot = rootInActiveWindow
                if (activeRoot != null) {
                    val pkg = activeRoot.packageName?.toString()
                    val winId = activeRoot.windowId
                    if (OtaAutoConfirmMatcher.isSupportedPackage(pkg) && winId !in seenWindowIds) {
                        candidateWindows.add(Int.MAX_VALUE to activeRoot)
                    } else {
                        recycleCompat(activeRoot)
                    }
                }
            } catch (_: Exception) {
            }

            if (candidateWindows.isEmpty()) return

            // Evaluate topmost interactive overlay/window first (e.g. com.lbe.security.miui over installer)
            candidateWindows.sortByDescending { it.first }

            for (i in candidateWindows.indices) {
                val root = candidateWindows[i].second
                val winPkg = root.packageName?.toString()
                val handled = inspectSingleOtaWindow(root, winPkg, armedPkg, now)
                // Ownership of `root` was consumed and recycled inside inspectSingleOtaWindow
                candidateWindows[i] = -1 to root
                if (handled) {
                    // Recycle remaining uninspected roots
                    for (j in (i + 1) until candidateWindows.size) {
                        recycleCompat(candidateWindows[j].second)
                        candidateWindows[j] = -1 to candidateWindows[j].second
                    }
                    return
                }
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Accessibility", "OTA auto-confirm scan error: ${e.message}")
        } finally {
            for ((layer, node) in candidateWindows) {
                if (layer != -1) {
                    recycleCompat(node)
                }
            }
        }
    }

    private fun inspectSingleOtaWindow(
        root: AccessibilityNodeInfo,
        winPkg: String?,
        armedPkg: String,
        now: Long
    ): Boolean {
        val allNodes = ArrayList<AccessibilityNodeInfo>(64)
        val queue = ArrayDeque<AccessibilityNodeInfo>()
        try {
            val snapshots = ArrayList<OtaAutoConfirmMatcher.UiNodeSnapshot>(64)
            queue.addLast(root)
            var visited = 0
            while (queue.isNotEmpty() && visited < 220) {
                val cur = queue.removeFirst()
                visited++
                val idx = allNodes.size
                allNodes.add(cur)
                if (cur.isVisibleToUser) {
                    snapshots.add(
                        OtaAutoConfirmMatcher.UiNodeSnapshot(
                            index = idx,
                            viewId = cur.viewIdResourceName,
                            text = cur.text?.toString(),
                            contentDesc = cur.contentDescription?.toString(),
                            className = cur.className?.toString(),
                            clickable = cur.isClickable,
                            checkable = cur.isCheckable,
                            checked = cur.isChecked,
                            enabled = cur.isEnabled
                        )
                    )
                }
                for (i in 0 until cur.childCount) {
                    cur.getChild(i)?.let { queue.addLast(it) }
                }
            }

            val decision = OtaAutoConfirmMatcher.decideAction(winPkg, armedPkg, snapshots)
            if (decision.kind == OtaAutoConfirmMatcher.ActionKind.NONE ||
                decision.targetIndex !in allNodes.indices
            ) {
                return false
            }

            val targetNode = allNodes[decision.targetIndex]
            val clicked = clickNodeOrAncestor(targetNode)
            if (clicked) {
                lastOtaClickMs = now
                lastOtaClickCooldownMs = when (decision.kind) {
                    OtaAutoConfirmMatcher.ActionKind.CHECK_RISK_AGREEMENT -> 450L
                    OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM -> 1_200L
                    OtaAutoConfirmMatcher.ActionKind.NONE -> 1_200L
                }
                RingLogBuffer.i(
                    "Accessibility",
                    "Gated OTA auto-confirm [${decision.kind}] pkg=$winPkg target=$armedPkg (${decision.reason})"
                )
                if (decision.kind == OtaAutoConfirmMatcher.ActionKind.CHECK_RISK_AGREEMENT) {
                    scope.launch {
                        delay(550L)
                        if (otaArmedPackage != null) {
                            tryHandleOtaDialog(System.currentTimeMillis())
                        }
                    }
                }
                return true
            }
            return false
        } finally {
            for (node in allNodes) {
                recycleCompat(node)
            }
            while (queue.isNotEmpty()) {
                recycleCompat(queue.removeFirst())
            }
        }
    }

    private fun getScreenSize(): Pair<Int, Int> {
        return try {
            val wm = getSystemService(Context.WINDOW_SERVICE) as WindowManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val b = wm.currentWindowMetrics.bounds
                Pair(b.width(), b.height())
            } else {
                val dm = DisplayMetrics()
                @Suppress("DEPRECATION")
                wm.defaultDisplay.getRealMetrics(dm)
                Pair(dm.widthPixels, dm.heightPixels)
            }
        } catch (_: Exception) {
            Pair(1080, 2400)
        }
    }

    @Suppress("DEPRECATION")
    private fun recycleCompat(node: AccessibilityNodeInfo) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) {
            try {
                node.recycle()
            } catch (_: Exception) {
            }
        }
    }
}

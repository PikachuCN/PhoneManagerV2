package com.mcms.phonemanager.agent.core

import android.app.Activity
import android.app.KeyguardManager
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.content.pm.Signature
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import com.mcms.phonemanager.agent.R
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager
import com.mcms.phonemanager.agent.ui.MainActivity
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONObject
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.IOException
import java.lang.ref.WeakReference
import java.net.URLEncoder
import java.security.MessageDigest
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference

/**
 * Full OTA upgrade & APK dispatch engine with explicit state machine:
 * `IDLE -> WAITING_WIFI -> DOWNLOADING -> DOWNLOADED -> INSTALLING -> INSTALLED / FAILED`.
 *
 * Android 14 / 15 (`targetSdk = 35`) hardened design:
 * - Static explicit [OtaInstallResultReceiver] target for `PackageInstaller.Session.commit`
 *   `PendingIntent.FLAG_MUTABLE` (eliminates Android 14+ `IllegalArgumentException`).
 * - Cloud OSS/R2 primary URL + local server auto-fallback with strict same-origin credential
 *   isolation (`X-Device-UUID` / `X-Device-Secret` are NEVER leaked to third-party CDN/OSS hosts).
 * - Pre-install local signing certificate SHA-256 check to catch `INSTALL_FAILED_UPDATE_INCOMPATIBLE`
 *   upfront with actionable Chinese diagnostics.
 * - Foreground `WeakReference<Activity>` direct launch + background high-priority clickable
 *   notification to overcome Android 15 Background Activity Launch (BAL) restrictions.
 */
class OtaUpgradeManager(
    private val context: Context,
    private val httpClient: OkHttpClient,
    private val scope: CoroutineScope,
    private val onStateReport: (taskId: Long, state: String, message: String) -> Unit,
    private val onUiProgressChanged: () -> Unit = {}
) {
    companion object {
        const val STATE_WAITING_WIFI = "WAITING_WIFI"
        const val STATE_DOWNLOADING = "DOWNLOADING"
        const val STATE_DOWNLOADED = "DOWNLOADED"
        const val STATE_INSTALLING = "INSTALLING"
        const val STATE_INSTALLED = "INSTALLED"
        const val STATE_FAILED = "FAILED"

        const val ACTION_INSTALL_RESULT = "com.mcms.phonemanager.agent.OTA_INSTALL_RESULT"
        const val ACTION_OTA_INSTALL_FROM_NOTIFICATION = "com.mcms.phonemanager.agent.ACTION_OTA_INSTALL_FROM_NOTIFICATION"
        private const val EXTRA_SESSION_ID = "session_id"
        private const val EXTRA_TASK_ID = "task_id"
        private const val EXTRA_APK_PATH = "apk_path"
        private const val EXTRA_PACKAGE_NAME = "package_name"
        private const val EXTRA_VERSION_NAME = "version_name"

        const val OTA_CONFIRM_CHANNEL_ID = "pm2_ota_confirm_channel"
        const val OTA_CONFIRM_CHANNEL_NAME = "客户端升级确认"
        const val OTA_CONFIRM_NOTIF_ID = 2009

        const val SIGNATURE_CONFLICT_MESSAGE =
            "签名冲突 (INSTALL_FAILED_UPDATE_INCOMPATIBLE)：新包签名与手机已装旧版不一致，请在管理后台执行企业统一重签名（或先卸载旧版再安装）"

        const val MISSING_INSTALL_PERMISSION_MESSAGE =
            "新版本已下载就绪，请先开启「允许安装未知应用」权限后立即完成安装"

        private const val SESSION_TIMEOUT_MS = 60_000L
        private const val SCREEN_WAKE_LOCK_TIMEOUT_MS = 30_000L
        private const val OTA_ACCESSIBILITY_ARM_MS = 45_000L

        /**
         * Dual-track install router:
         * - Device Owner (`isDeviceOwner == true`): silent `PackageInstaller.Session`.
         * - Standard non-DO without unknown-sources permission: keep in `STATE_DOWNLOADED`
         *   (`needsInstallPermission = true`) without tripping `STATE_FAILED`.
         * - Standard non-DO with permission granted: directly launch standard `ACTION_VIEW`
         *   system installer (eliminates 60s HyperOS 3.0 `PackageInstaller.Session` hang).
         */
        fun decideInstallTrack(
            isDeviceOwner: Boolean,
            canRequestPackageInstalls: Boolean
        ): InstallTrack {
            if (isDeviceOwner) return InstallTrack.DEVICE_OWNER_SILENT_SESSION
            if (!canRequestPackageInstalls) return InstallTrack.REQUIRE_INSTALL_PERMISSION
            return InstallTrack.DIRECT_VIEW_INSTALLER
        }

        /**
         * Pure transition for non-DO missing unknown-sources permission:
         * keeps task in [STATE_DOWNLOADED] with cached [apkPath] preserved so server's
         * 3-strike circuit breaker NEVER trips.
         */
        fun applyMissingInstallPermissionState(
            task: OtaTaskState,
            apkPath: String,
            seq: Long = updateSeqGen.incrementAndGet()
        ): OtaTaskState = task.copy(
            state = STATE_DOWNLOADED,
            progress = 80,
            message = MISSING_INSTALL_PERMISSION_MESSAGE,
            localFilePath = apkPath,
            awaitingScreenReady = false,
            needsInstallPermission = true,
            updateSeq = seq
        )

        /**
         * Pure transition when user taps "使用流量立即下载" on a paused `WAITING_WIFI` task.
         * Returns null if [task] is not in [STATE_WAITING_WIFI].
         */
        fun applyAllowMeteredTransition(
            task: OtaTaskState,
            seq: Long = updateSeqGen.incrementAndGet()
        ): OtaTaskState? {
            if (task.state != STATE_WAITING_WIFI) return null
            return task.copy(
                allowMetered = true,
                manualTriggered = true,
                updateSeq = seq
            )
        }

        /** Builds an explicit [MainActivity] trampoline Intent for OTA notification taps. */
        fun buildNotificationTrampolineIntent(context: Context): Intent {
            return Intent(context, MainActivity::class.java).apply {
                action = ACTION_OTA_INSTALL_FROM_NOTIFICATION
                addFlags(
                    Intent.FLAG_ACTIVITY_NEW_TASK or
                        Intent.FLAG_ACTIVITY_SINGLE_TOP or
                        Intent.FLAG_ACTIVITY_CLEAR_TOP
                )
            }
        }

        /**
         * Determines whether an OTA install should proceed immediately, briefly wake an unlocked
         * screen-off device, or defer until unlock so non-DO OEM security prompts are never
         * silently aborted behind a lockscreen (avoiding server 3-failure circuit breaks).
         */
        fun decideScreenInstallAction(
            isDeviceOwner: Boolean,
            manualTriggered: Boolean,
            isInteractive: Boolean,
            isKeyguardLocked: Boolean
        ): ScreenInstallAction {
            if (isDeviceOwner || manualTriggered) return ScreenInstallAction.INSTALL_NOW
            if (isKeyguardLocked) return ScreenInstallAction.DEFER_UNTIL_UNLOCKED
            if (!isInteractive) return ScreenInstallAction.WAKE_AND_INSTALL
            return ScreenInstallAction.INSTALL_NOW
        }

        /**
         * Determines whether a `PackageInstaller.Session` failure should automatically downgrade
         * to the standard `ACTION_VIEW` system installer instead of immediately reporting `FAILED`.
         */
        fun shouldAutoFallbackToViewInstaller(
            status: Int,
            isDeviceOwner: Boolean,
            fallbackAttempted: Boolean,
            hasCachedApk: Boolean
        ): Boolean {
            if (isDeviceOwner || fallbackAttempted || !hasCachedApk) return false
            return status == PackageInstaller.STATUS_FAILURE_ABORTED ||
                status == PackageInstaller.STATUS_FAILURE_BLOCKED
        }

        private val foregroundActivityRef = AtomicReference<WeakReference<Activity>?>(null)
        private val updateSeqGen = AtomicLong(0L)

        /** Registers foreground [Activity] strictly via [WeakReference] (must pair with [detachForegroundActivity] in `onStop`). */
        fun attachForegroundActivity(activity: Activity) {
            foregroundActivityRef.set(WeakReference(activity))
        }

        /** Clears foreground [Activity] reference on `onStop` to guarantee zero Activity memory leaks. */
        fun detachForegroundActivity(activity: Activity) {
            val current = foregroundActivityRef.get()?.get()
            if (current == null || current === activity) {
                foregroundActivityRef.set(null)
            }
        }

        internal fun getLiveForegroundActivity(): Activity? {
            val act = foregroundActivityRef.get()?.get() ?: return null
            return if (!act.isFinishing && !act.isDestroyed) act else null
        }

        fun computeFileSha256(file: File): String {
            val md = MessageDigest.getInstance("SHA-256")
            FileInputStream(file).use { fis ->
                val buf = ByteArray(16 * 1024)
                while (true) {
                    val n = fis.read(buf)
                    if (n <= 0) break
                    md.update(buf, 0, n)
                }
            }
            val digest = md.digest()
            val sb = StringBuilder(digest.size * 2)
            for (b in digest) sb.append(String.format("%02x", b))
            return sb.toString()
        }

        /**
         * Returns true ONLY when [targetUrl] shares exact `scheme + host + port` with [serverUrl].
         * Ensures device credentials (`X-Device-UUID`, `X-Device-Secret`) are never sent to OSS/R2/CDN hosts.
         */
        fun isSameOrigin(targetUrl: String, serverUrl: String): Boolean {
            val target = targetUrl.trim().toHttpUrlOrNull() ?: return false
            val server = AgentConfig.normalizeUrl(serverUrl).toHttpUrlOrNull() ?: return false
            return target.scheme.equals(server.scheme, ignoreCase = true) &&
                target.host.equals(server.host, ignoreCase = true) &&
                target.port == server.port
        }

        fun resolveAbsoluteUrl(rawUrl: String, serverUrl: String): String {
            val trimmed = rawUrl.trim()
            if (trimmed.isEmpty()) return ""
            if (trimmed.startsWith("http://", ignoreCase = true) ||
                trimmed.startsWith("https://", ignoreCase = true)
            ) {
                return trimmed
            }
            val base = AgentConfig.normalizeUrl(serverUrl)
            if (base.isEmpty()) return ""
            val path = if (trimmed.startsWith("/")) trimmed else "/$trimmed"
            return "$base$path"
        }

        /**
         * Builds ordered deduplicated download candidates:
         * 1. Primary URL (typically Cloud OSS/R2 accelerated URL or external URL)
         * 2. Explicit `fallbackDownloadUrl` (if distinct from primary)
         * 3. Connected local server URL (`<serverUrl>/api/v1/agent/apk-download/<releaseId>`) whenever
         *    not already covered, protecting against cloud outages or `externalUrl` LAN/WAN mismatch.
         */
        fun resolveDownloadCandidates(
            primaryUrl: String,
            fallbackUrl: String?,
            releaseId: Long,
            serverUrl: String
        ): List<String> {
            val result = LinkedHashSet<String>()
            val resolvedPrimary = resolveAbsoluteUrl(primaryUrl, serverUrl)
            if (resolvedPrimary.isNotEmpty()) {
                result.add(resolvedPrimary)
            }
            val resolvedFallback = resolveAbsoluteUrl(fallbackUrl.orEmpty(), serverUrl)
            if (resolvedFallback.isNotEmpty()) {
                result.add(resolvedFallback)
            }
            val cleanServer = AgentConfig.normalizeUrl(serverUrl)
            if (releaseId > 0L && cleanServer.isNotEmpty()) {
                val localDefault = "$cleanServer/api/v1/agent/apk-download/$releaseId"
                if (resolvedPrimary.isEmpty() || !isSameOrigin(resolvedPrimary, cleanServer) || resolvedPrimary != localDefault) {
                    result.add(localDefault)
                }
            }
            return result.toList()
        }

        /** Builds `GET /api/v1/agent/latest-apk` URL, omitting `channel` when blank so server uses device's assigned channel. */
        fun buildLatestApkUrl(
            serverUrl: String,
            channel: String,
            abi: String,
            currentVersionCode: Int
        ): String {
            val base = AgentConfig.normalizeUrl(serverUrl)
            val params = mutableListOf<String>()
            if (channel.isNotBlank()) {
                params.add("channel=${URLEncoder.encode(channel.trim(), "UTF-8")}")
            }
            if (abi.isNotBlank()) {
                params.add("abi=${URLEncoder.encode(abi.trim(), "UTF-8")}")
            }
            params.add("currentVersionCode=$currentVersionCode")
            return "$base/api/v1/agent/latest-apk?${params.joinToString("&")}"
        }

        /** Checks whether an incoming APK's signing certificates are compatible with the currently installed package. */
        fun areSigningCertsCompatible(
            installedCurrent: Set<String>,
            archiveCurrent: Set<String>,
            archiveHistory: Set<String> = archiveCurrent
        ): Boolean {
            if (installedCurrent.isEmpty() || archiveCurrent.isEmpty()) return true
            if (installedCurrent == archiveCurrent) return true
            return installedCurrent.size == 1 && archiveHistory.contains(installedCurrent.first())
        }

        /** Translates Android [PackageInstaller] failure codes into actionable Chinese diagnostics. */
        fun translateInstallFailure(status: Int, rawMessage: String?): String {
            val raw = rawMessage?.trim().orEmpty()
            val upper = raw.uppercase()
            if (upper.contains("INSTALL_FAILED_UPDATE_INCOMPATIBLE") ||
                upper.contains("SIGNATURES DO NOT MATCH") ||
                upper.contains("INCONSISTENT_CERTIFICATES")
            ) {
                return SIGNATURE_CONFLICT_MESSAGE
            }
            if (upper.contains("INSTALL_FAILED_VERSION_DOWNGRADE")) {
                return "版本降级被拒绝 (INSTALL_FAILED_VERSION_DOWNGRADE)：新包版本号低于手机当前已安装版本"
            }
            val detailSuffix = if (raw.isNotEmpty()) "（$raw）" else ""
            if (upper.contains("USER REJECTED PERMISSIONS") ||
                upper.contains("INSTALL_FAILED_USER_RESTRICTED") ||
                upper.contains("USER_RESTRICTED")
            ) {
                return "安装权限被系统拦截：请在系统设置中开启「安装未知应用 → 始终允许」（小米/OPPO/vivo/华为等国产 ROM 建议同时开启 PhoneManager 无障碍服务自动确认弹窗），然后点击版本栏免重下立即安装$detailSuffix"
            }
            return when (status) {
                PackageInstaller.STATUS_FAILURE_CONFLICT ->
                    "安装冲突 (STATUS_FAILURE_CONFLICT)：新包与手机已装应用存在签名或权限冲突$detailSuffix"
                PackageInstaller.STATUS_FAILURE_INCOMPATIBLE ->
                    "设备不兼容 (STATUS_FAILURE_INCOMPATIBLE)：该 APK 与当前 Android 版本或 CPU 架构不兼容$detailSuffix"
                PackageInstaller.STATUS_FAILURE_STORAGE ->
                    "存储空间不足 (STATUS_FAILURE_STORAGE)：手机剩余存储空间不足，请清理空间后重试$detailSuffix"
                PackageInstaller.STATUS_FAILURE_ABORTED ->
                    "安装已取消或超时被拒 (STATUS_FAILURE_ABORTED)：可能是系统权限弹窗倒计时未确认、锁屏被拦截或用户取消；建议开启「安装未知应用 → 始终允许」与无障碍服务后免重下重试$detailSuffix"
                PackageInstaller.STATUS_FAILURE_INVALID ->
                    "安装包无效或损坏 (STATUS_FAILURE_INVALID)：APK 解析校验失败，请重新下载后重试$detailSuffix"
                PackageInstaller.STATUS_FAILURE_BLOCKED ->
                    "安装被系统拦截 (STATUS_FAILURE_BLOCKED)：请开启「安装未知应用 → 始终允许」并关闭系统安装限制，建议开启无障碍服务后免重下重试$detailSuffix"
                else ->
                    "安装失败 (status=$status)$detailSuffix"
            }
        }

        /**
         * Posts a high-priority clickable notification whose tap ALWAYS targets explicit
         * [MainActivity] (`ACTION_OTA_INSTALL_FROM_NOTIFICATION`), ensuring Android 14/15/16
         * (HyperOS 3.0) brings the app to foreground cleanly to check unknown-sources permission
         * and invoke the system installer without BAL silent drops.
         */
        fun postInstallConfirmNotification(
            context: Context,
            confirmIntent: Intent? = null,
            versionName: String = "",
            packageName: String = "",
            needsPermission: Boolean = false
        ) {
            try {
                val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
                val channel = NotificationChannel(
                    OTA_CONFIRM_CHANNEL_ID,
                    OTA_CONFIRM_CHANNEL_NAME,
                    NotificationManager.IMPORTANCE_HIGH
                ).apply {
                    description = "客户端或企业业务应用新版本下载完成后的安装确认提醒"
                    enableVibration(true)
                    setShowBadge(true)
                }
                nm.createNotificationChannel(channel)

                val launchIntent = buildNotificationTrampolineIntent(context)
                val pi = PendingIntent.getActivity(
                    context,
                    OTA_CONFIRM_NOTIF_ID,
                    launchIntent,
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
                )
                val verSuffix = if (versionName.isNotBlank()) {
                    val v = if (versionName.startsWith("v", ignoreCase = true)) versionName else "v$versionName"
                    " ($v)"
                } else ""
                val title = if (needsPermission) {
                    "新版本待授权安装$verSuffix"
                } else {
                    "新版本已下载就绪$verSuffix"
                }
                val body = when {
                    needsPermission -> "请先开启「允许安装未知应用」权限后立即完成更新"
                    packageName.isNotBlank() && packageName != context.packageName -> "点击立即确认安装 $packageName"
                    else -> "点击立即确认完成 PhoneManager 更新"
                }
                val notif = Notification.Builder(context, OTA_CONFIRM_CHANNEL_ID)
                    .setSmallIcon(R.drawable.ic_shield_status)
                    .setContentTitle(title)
                    .setContentText(body)
                    .setAutoCancel(true)
                    .setCategory(Notification.CATEGORY_STATUS)
                    .setContentIntent(pi)
                    .build()
                nm.notify(OTA_CONFIRM_NOTIF_ID, notif)
            } catch (e: Exception) {
                RingLogBuffer.w("OTA", "Post install-confirm notification failed: ${e.message}")
            }
        }

        fun cancelInstallConfirmNotification(context: Context) {
            try {
                val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
                nm.cancel(OTA_CONFIRM_NOTIF_ID)
            } catch (_: Exception) {
            }
        }

        /** Handles a static receiver callback if [CoreManageService] happens to be restarting. */
        fun handleOrphanInstallResult(context: Context, intent: Intent) {
            val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, -1)
            val versionName = intent.getStringExtra(EXTRA_VERSION_NAME) ?: ""
            val pkgName = intent.getStringExtra(EXTRA_PACKAGE_NAME) ?: ""
            when (status) {
                PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                    val confirmIntent = extractConfirmIntent(intent) ?: return
                    postInstallConfirmNotification(context, confirmIntent, versionName, pkgName)
                    try {
                        val fg = getLiveForegroundActivity()
                        if (fg != null) {
                            Handler(Looper.getMainLooper()).post {
                                try {
                                    fg.startActivity(confirmIntent)
                                } catch (_: Exception) {
                                }
                            }
                        } else {
                            context.startActivity(Intent(confirmIntent).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                        }
                    } catch (_: Exception) {
                    }
                }
                PackageInstaller.STATUS_SUCCESS -> {
                    cancelInstallConfirmNotification(context)
                    RingLogBuffer.i("OTA", "Orphan install result: STATUS_SUCCESS ($pkgName)")
                }
                else -> {
                    cancelInstallConfirmNotification(context)
                    val msg = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
                    RingLogBuffer.e("OTA", "Orphan install failed: ${translateInstallFailure(status, msg)}")
                }
            }
        }

        private fun extractConfirmIntent(intent: Intent): Intent? {
            return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
            } else {
                @Suppress("DEPRECATION")
                intent.getParcelableExtra(Intent.EXTRA_INTENT)
            }
        }
    }

    enum class InstallTrack {
        DEVICE_OWNER_SILENT_SESSION,
        REQUIRE_INSTALL_PERMISSION,
        DIRECT_VIEW_INSTALLER
    }

    enum class ScreenInstallAction {
        INSTALL_NOW,
        WAKE_AND_INSTALL,
        DEFER_UNTIL_UNLOCKED
    }

    data class OtaTaskState(
        val taskId: Long,
        val releaseId: Long,
        val packageName: String,
        val versionCode: Int,
        val versionName: String,
        val downloadUrl: String,
        val fallbackDownloadUrl: String = "",
        val expectedSha256: String,
        val mode: String,         // "silent" | "confirm"
        val allowMetered: Boolean,
        val approved: Boolean,
        val state: String,
        val progress: Int = 0,
        val message: String = "",
        val localFilePath: String = "",
        val manualTriggered: Boolean = false,
        val awaitingScreenReady: Boolean = false,
        val fallbackAttempted: Boolean = false,
        val needsInstallPermission: Boolean = false,
        val updateSeq: Long = 0L
    )

    private val activeTask = AtomicReference<OtaTaskState?>(null)
    private val pendingSessions = ConcurrentHashMap<Int, Runnable>()
    private val mainHandler = Handler(Looper.getMainLooper())
    private val wakeLockGuard = Any()
    private var screenWakeLock: PowerManager.WakeLock? = null

    fun register() {
        // PackageInstaller results are delivered to static explicit OtaInstallResultReceiver
        // declared in AndroidManifest.xml (Android 14/15 FLAG_MUTABLE compliant).
    }

    fun unregister() {
        pendingSessions.values.forEach { mainHandler.removeCallbacks(it) }
        pendingSessions.clear()
        releaseScreenWakeLock()
    }

    fun currentTaskSnapshot(): OtaTaskState? = activeTask.get()

    fun currentPendingApkJson(): JSONObject? {
        val task = activeTask.get() ?: return null
        val progress = when (task.state) {
            STATE_WAITING_WIFI -> 5
            STATE_DOWNLOADING -> task.progress.coerceIn(5, 79)
            STATE_DOWNLOADED -> 80
            STATE_INSTALLING -> task.progress.coerceIn(85, 95)
            STATE_INSTALLED -> 100
            else -> 0
        }
        return JSONObject().apply {
            put("taskId", task.taskId)
            put("phase", task.state)
            put("progress", progress)
            put("error", if (task.state == STATE_FAILED) task.message else "")
        }
    }

    fun currentStatusJson(): JSONObject? {
        val task = activeTask.get() ?: return null
        return JSONObject().apply {
            put("taskId", task.taskId)
            put("releaseId", task.releaseId)
            put("packageName", task.packageName)
            put("versionCode", task.versionCode)
            put("versionName", task.versionName)
            put("state", task.state)
            put("progress", task.progress)
            put("message", task.message)
        }
    }

    /** Triggered by server command (`ota_upgrade` / `install_apk`) or manual check-update. */
    fun startTask(payload: JSONObject) {
        val taskId = payload.optLong("taskId", payload.optLong("id", 0L))
        val releaseId = payload.optLong("releaseId", 0L)
        val pkgName = payload.optString("packageName", "").ifBlank { context.packageName }
        val vCode = payload.optInt("versionCode", 0)
        val vName = payload.optString("versionName", "")
        val rawUrl = payload.optString("downloadUrl", "").ifBlank {
            if (releaseId > 0L) "/api/v1/agent/apk-download/$releaseId" else ""
        }
        val fallbackUrl = payload.optString("fallbackDownloadUrl", "").ifBlank {
            payload.optString("localDownloadUrl", "")
        }
        val sha256 = payload.optString("sha256", "").lowercase()
        val mode = payload.optString("installMode", payload.optString("mode", "silent")).lowercase()
        val allowMetered = payload.optBoolean("allowMetered", false)
        val approved = payload.optBoolean("approved", mode == "silent")
        val manualTriggered = payload.optBoolean("manualTriggered", false)

        if (rawUrl.isBlank() && fallbackUrl.isBlank()) {
            val failed = OtaTaskState(
                taskId = taskId,
                releaseId = releaseId,
                packageName = pkgName,
                versionCode = vCode,
                versionName = vName,
                downloadUrl = "",
                fallbackDownloadUrl = "",
                expectedSha256 = sha256,
                mode = mode,
                allowMetered = allowMetered,
                approved = approved,
                state = STATE_FAILED,
                progress = 0,
                message = "服务端未提供有效的 APK 下载地址",
                manualTriggered = manualTriggered,
                updateSeq = updateSeqGen.incrementAndGet()
            )
            activeTask.set(failed)
            report(taskId, STATE_FAILED, failed.message)
            notifyUiChanged()
            return
        }

        // Fast-path: if this task is already downloaded locally and admin just approved it, install immediately!
        val existing = activeTask.get()
        if (approved && existing != null &&
            (taskId == 0L || existing.taskId == taskId) &&
            existing.releaseId == releaseId &&
            existing.state == STATE_DOWNLOADED &&
            existing.localFilePath.isNotBlank() &&
            File(existing.localFilePath).isFile
        ) {
            val verifiedFile = File(existing.localFilePath)
            if (sha256.isBlank() || computeFileSha256(verifiedFile).equals(sha256, ignoreCase = true)) {
                val approvedTask = existing.copy(
                    approved = true,
                    mode = mode,
                    manualTriggered = manualTriggered || existing.manualTriggered,
                    updateSeq = updateSeqGen.incrementAndGet()
                )
                activeTask.set(approvedTask)
                scope.launch { verifySignatureAndInstall(approvedTask, verifiedFile, autoAssist = true) }
                return
            }
        }

        // Avoid duplicate concurrent download for the exact same background push
        if (!manualTriggered && existing != null &&
            releaseId > 0L && existing.releaseId == releaseId &&
            existing.state == STATE_DOWNLOADING
        ) {
            RingLogBuffer.i("OTA", "Release #$releaseId is already downloading; skipping duplicate push")
            return
        }

        val task = OtaTaskState(
            taskId = taskId,
            releaseId = releaseId,
            packageName = pkgName,
            versionCode = vCode,
            versionName = vName,
            downloadUrl = rawUrl,
            fallbackDownloadUrl = fallbackUrl,
            expectedSha256 = sha256,
            mode = mode,
            allowMetered = allowMetered,
            approved = approved,
            state = STATE_WAITING_WIFI,
            progress = 5,
            manualTriggered = manualTriggered,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        activeTask.set(task)
        notifyUiChanged()

        scope.launch {
            proceedTask(task)
        }
    }

    /** Called when network switches to WiFi to resume a `WAITING_WIFI` task. */
    fun onWifiAvailable() {
        val task = activeTask.get() ?: return
        if (task.state == STATE_WAITING_WIFI) {
            scope.launch { proceedTask(task) }
        }
    }

    /** Allows the currently paused `WAITING_WIFI` OTA task to download immediately over metered mobile data. */
    fun allowMeteredForActiveTask(): Boolean {
        val task = activeTask.get() ?: return false
        val updated = applyAllowMeteredTransition(task) ?: return false
        if (!activeTask.compareAndSet(task, updated)) {
            return false
        }
        notifyUiChanged()
        scope.launch {
            proceedTask(updated)
        }
        return true
    }

    /** Called when admin clicks "Approve Install" (`ota_approve`) for a `DOWNLOADED` task. */
    fun approveInstall(taskId: Long = 0L) {
        val task = activeTask.get() ?: return
        if (taskId > 0L && task.taskId != taskId) return
        if (task.state != STATE_DOWNLOADED && task.state != STATE_FAILED) return
        val file = File(task.localFilePath)
        if (!file.exists()) {
            updateAndReport(task, STATE_FAILED, "已下载的 APK 文件已丢失，请重新推送", progress = 0)
            return
        }
        scope.launch {
            verifySignatureAndInstall(task, file, autoAssist = true)
        }
    }

    /** Called by [PackageEventReceiver] when a package finishes installing/replacing. */
    fun onPackageInstalled(installedPkg: String) {
        val task = activeTask.get() ?: return
        if (task.packageName != installedPkg) return
        releaseScreenWakeLock()
        cancelInstallConfirmNotification(context)
        AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
        updateAndReport(task, STATE_INSTALLED, "应用 $installedPkg 安装成功", progress = 100)
        try {
            if (task.localFilePath.isNotBlank()) File(task.localFilePath).delete()
        } catch (_: Exception) {
        }
    }

    /** Returns true when a verified APK for the current uncompleted OTA task is cached on disk. */
    fun hasVerifiedCachedApk(): Boolean {
        val task = activeTask.get() ?: return false
        if (task.state == STATE_INSTALLED) return false
        if (task.localFilePath.isBlank()) return false
        val file = File(task.localFilePath)
        return file.isFile && file.length() > 0L
    }

    /**
     * Immediately triggers installation of the verified local cached APK without re-downloading.
     * Routes cleanly through the dual-track [installApk] strategy (DO silent session vs.
     * non-DO pre-permission check + direct `ACTION_VIEW` system installer).
     */
    fun installCachedApkNow(): Boolean {
        val task = activeTask.get() ?: return false
        if (!hasVerifiedCachedApk()) return false
        val apkFile = File(task.localFilePath)

        val updatedTask = task.copy(
            approved = true,
            manualTriggered = true,
            awaitingScreenReady = false,
            needsInstallPermission = false,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        activeTask.set(updatedTask)
        notifyUiChanged()

        scope.launch {
            val verified = withContext(Dispatchers.IO) {
                if (!apkFile.isFile || apkFile.length() <= 0L) return@withContext false
                if (updatedTask.expectedSha256.isBlank()) true
                else computeFileSha256(apkFile).equals(updatedTask.expectedSha256, ignoreCase = true)
            }
            if (!verified) {
                updateAndReport(updatedTask, STATE_FAILED, "本地缓存安装包已失效，请重新检查并下载更新", progress = 0)
                return@launch
            }
            val sigError = withContext(Dispatchers.IO) {
                verifySignatureCompatibility(apkFile, updatedTask.packageName)
            }
            if (sigError != null) {
                updateAndReport(updatedTask, STATE_FAILED, sigError, progress = 0)
                return@launch
            }

            installApk(updatedTask, apkFile, autoAssist = true)
        }
        return true
    }

    /**
     * Called on `ACTION_USER_PRESENT` / `ACTION_SCREEN_ON` to automatically resume a deferred
     * non-DO background OTA task as soon as the screen is interactive and unlocked.
     */
    fun onScreenInteractiveOrUnlocked() {
        val task = activeTask.get() ?: return
        if (!task.awaitingScreenReady || task.state != STATE_DOWNLOADED) return
        if (!isScreenInteractiveSafe() || isKeyguardLockedSafe()) return

        if (task.localFilePath.isBlank()) return
        val apkFile = File(task.localFilePath)
        if (!apkFile.isFile || apkFile.length() <= 0L) {
            val cleared = task.copy(awaitingScreenReady = false, updateSeq = updateSeqGen.incrementAndGet())
            activeTask.compareAndSet(task, cleared)
            notifyUiChanged()
            return
        }

        // Atomic CAS prevents duplicate installs when SCREEN_ON and USER_PRESENT fire back-to-back
        val resumedTask = task.copy(
            awaitingScreenReady = false,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        if (!activeTask.compareAndSet(task, resumedTask)) {
            return
        }
        RingLogBuffer.i("OTA", "Screen unlocked & interactive -> auto-resuming deferred OTA task #${resumedTask.taskId}")
        scope.launch {
            verifySignatureAndInstall(resumedTask, apkFile, autoAssist = true)
        }
    }

    /**
     * Checks `GET /api/v1/agent/latest-apk` manually (triggered by UI "检查更新").
     * Defaults to empty [channel] so the server resolves the device's assigned `agentChannel` (`stable`/`beta`).
     */
    suspend fun checkLatestRelease(channel: String = ""): JSONObject? = withContext(Dispatchers.IO) {
        val baseUrl = AgentConfig.getServerUrl(context)
        if (baseUrl.isBlank()) return@withContext null
        val abi = DeviceInfoCollector.getPrimaryAbi()
        val curCode = DeviceInfoCollector.getAgentVersionCode(context)
        val url = buildLatestApkUrl(baseUrl, channel, abi, curCode)
        val req = Request.Builder()
            .url(url)
            .header("X-Device-UUID", AgentConfig.getDeviceUuid(context))
            .header("X-Device-Secret", AgentConfig.getDeviceSecret(context))
            .get()
            .build()
        httpClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) return@withContext null
            val text = resp.body?.string() ?: return@withContext null
            val root = JSONObject(text)
            if (root.optInt("code", -1) != 0) return@withContext null
            root.optJSONObject("data")
        }
    }

    /** Invoked by static [OtaInstallResultReceiver] via [CoreManageService]. */
    fun handleInstallResult(ctx: Context, intent: Intent) {
        val sessionId = intent.getIntExtra(
            EXTRA_SESSION_ID,
            intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, -1)
        )
        val taskId = intent.getLongExtra(EXTRA_TASK_ID, 0L)
        pendingSessions.remove(sessionId)?.let { mainHandler.removeCallbacks(it) }

        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, -1)
        val rawMsg = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE) ?: ""
        val task = activeTask.get()
        val versionName = task?.versionName?.ifBlank { intent.getStringExtra(EXTRA_VERSION_NAME) ?: "" }
            ?: (intent.getStringExtra(EXTRA_VERSION_NAME) ?: "")
        val pkgName = task?.packageName?.ifBlank { intent.getStringExtra(EXTRA_PACKAGE_NAME) ?: "" }
            ?: (intent.getStringExtra(EXTRA_PACKAGE_NAME) ?: "")

        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                val confirmIntent = extractConfirmIntent(intent)
                if (confirmIntent == null) {
                    val err = "系统安装器未返回确认页面 Intent"
                    RingLogBuffer.e("OTA", err)
                    if (task != null) updateAndReport(task, STATE_FAILED, err, progress = 0)
                    else report(taskId, STATE_FAILED, err)
                    return
                }
                val launchedForeground = dispatchConfirmUi(
                    ctx = ctx,
                    confirmIntent = confirmIntent,
                    versionName = versionName,
                    packageName = pkgName
                )
                val statusMsg = if (launchedForeground) {
                    "已弹出系统安装确认，请点击确认完成更新"
                } else {
                    "新版本已下载就绪，请点击系统通知完成安装"
                }
                if (task != null) {
                    updateProgressLocal(task, STATE_INSTALLING, 95, statusMsg)
                }
            }
            PackageInstaller.STATUS_SUCCESS -> {
                releaseScreenWakeLock()
                cancelInstallConfirmNotification(ctx)
                AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                if (task != null) {
                    updateAndReport(task, STATE_INSTALLED, "更新安装成功", progress = 100)
                    try {
                        if (task.localFilePath.isNotBlank()) File(task.localFilePath).delete()
                    } catch (_: Exception) {
                    }
                } else {
                    report(taskId, STATE_INSTALLED, "更新安装成功")
                }
            }
            else -> {
                val isDo = EnterprisePolicyManager.isDeviceOwner(ctx)
                val apkPath = task?.localFilePath?.ifBlank { intent.getStringExtra(EXTRA_APK_PATH).orEmpty() }
                    ?: intent.getStringExtra(EXTRA_APK_PATH).orEmpty()
                val apkFile = if (apkPath.isNotBlank()) File(apkPath) else null
                val hasCachedApk = apkFile != null && apkFile.isFile && apkFile.length() > 0L

                if (task != null && apkFile != null && shouldAutoFallbackToViewInstaller(
                        status = status,
                        isDeviceOwner = isDo,
                        fallbackAttempted = task.fallbackAttempted,
                        hasCachedApk = hasCachedApk
                    )
                ) {
                    val fallbackTask = task.copy(
                        localFilePath = apkFile.absolutePath,
                        fallbackAttempted = true,
                        awaitingScreenReady = false,
                        updateSeq = updateSeqGen.incrementAndGet()
                    )
                    activeTask.set(fallbackTask)
                    notifyUiChanged()
                    RingLogBuffer.w(
                        "OTA",
                        "PackageInstaller Session returned status=$status ($rawMsg); auto-falling back to ACTION_VIEW standard installer"
                    )
                    AgentAccessibilityService.getInstance()?.armOtaAutoConfirm(
                        pkgName.ifBlank { fallbackTask.packageName },
                        OTA_ACCESSIBILITY_ARM_MS
                    )
                    try {
                        launchFallbackInstaller(
                            task = fallbackTask,
                            apkFile = apkFile,
                            fgMessage = "后台会话安装被拦截，已自动切换标准系统安装器，请确认安装",
                            bgMessage = "后台会话安装被拦截，已切换标准系统安装器，请点击系统通知完成安装"
                        )
                    } catch (e: Exception) {
                        releaseScreenWakeLock()
                        AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                        val friendlyErr = translateInstallFailure(status, rawMsg)
                        updateAndReport(fallbackTask, STATE_FAILED, "$friendlyErr（切换标准安装器失败：${e.message}）", progress = 0)
                    }
                    return
                }

                releaseScreenWakeLock()
                cancelInstallConfirmNotification(ctx)
                AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                val friendlyErr = translateInstallFailure(status, rawMsg)
                RingLogBuffer.e("OTA", "Install failed status=$status raw=$rawMsg -> $friendlyErr")
                if (task != null) updateAndReport(task, STATE_FAILED, friendlyErr, progress = 0)
                else report(taskId, STATE_FAILED, friendlyErr)
            }
        }
    }

    private suspend fun proceedTask(initial: OtaTaskState) {
        val unmeteredWifi = isUnmeteredWifi()
        if (!unmeteredWifi) {
            val quota = TrafficStatsTracker.evaluateQuota(context)
            if (quota.circuitOpen && !initial.manualTriggered) {
                updateAndReport(
                    initial,
                    STATE_WAITING_WIFI,
                    "流量配额保护已触发，已阻止移动数据自动下载更新（连接 Wi-Fi 后继续）",
                    progress = 5
                )
                return
            }
            if (!initial.allowMetered) {
                updateAndReport(initial, STATE_WAITING_WIFI, "等待连接 Wi-Fi 后自动下载更新", progress = 5)
                return
            }
        }

        val downloading = updateAndReport(initial, STATE_DOWNLOADING, "正在下载更新...", progress = 5)
        val apkFile = try {
            downloadAndVerify(downloading)
        } catch (e: Exception) {
            updateAndReport(downloading, STATE_FAILED, "下载失败：${e.message ?: e.javaClass.simpleName}", progress = 0)
            return
        }

        val downloaded = downloading.copy(
            state = STATE_DOWNLOADED,
            progress = 80,
            message = "下载并校验完成 (${apkFile.length() / 1024} KB)",
            localFilePath = apkFile.absolutePath,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        activeTask.set(downloaded)
        report(downloaded.taskId, STATE_DOWNLOADED, downloaded.message)
        notifyUiChanged()

        // Local signing certificate pre-check immediately after SHA-256 verification
        val sigError = verifySignatureCompatibility(apkFile, downloaded.packageName)
        if (sigError != null) {
            updateAndReport(downloaded, STATE_FAILED, sigError, progress = 0)
            return
        }

        if (downloaded.mode == "confirm" && !downloaded.approved) {
            RingLogBuffer.i("OTA", "Task #${downloaded.taskId} downloaded; awaiting admin install approval")
            return
        }

        prepareAndInstall(downloaded, apkFile, autoAssist = true)
    }

    private suspend fun verifySignatureAndInstall(task: OtaTaskState, apkFile: File, autoAssist: Boolean) {
        val sigError = withContext(Dispatchers.IO) {
            verifySignatureCompatibility(apkFile, task.packageName)
        }
        if (sigError != null) {
            updateAndReport(task, STATE_FAILED, sigError, progress = 0)
            return
        }
        prepareAndInstall(task, apkFile, autoAssist)
    }

    private suspend fun prepareAndInstall(task: OtaTaskState, apkFile: File, autoAssist: Boolean) {
        val isDo = EnterprisePolicyManager.isDeviceOwner(context)
        val screenAction = decideScreenInstallAction(
            isDeviceOwner = isDo,
            manualTriggered = task.manualTriggered,
            isInteractive = isScreenInteractiveSafe(),
            isKeyguardLocked = isKeyguardLockedSafe()
        )

        when (screenAction) {
            ScreenInstallAction.DEFER_UNTIL_UNLOCKED -> {
                val missingPerm = !isDo && !canRequestPackageInstallsSafe()
                val deferred = task.copy(
                    state = STATE_DOWNLOADED,
                    progress = 80,
                    localFilePath = apkFile.absolutePath,
                    awaitingScreenReady = true,
                    needsInstallPermission = missingPerm,
                    message = if (missingPerm) {
                        MISSING_INSTALL_PERMISSION_MESSAGE
                    } else {
                        "新版本已下载校验就绪（设备锁屏暂缓安装，解锁亮屏后自动续装，或点击通知立即安装）"
                    },
                    updateSeq = updateSeqGen.incrementAndGet()
                )
                activeTask.set(deferred)
                postInstallConfirmNotification(
                    context = context,
                    confirmIntent = buildFallbackViewIntent(apkFile),
                    versionName = deferred.versionName,
                    packageName = deferred.packageName,
                    needsPermission = missingPerm
                )
                report(deferred.taskId, STATE_DOWNLOADED, deferred.message)
                notifyUiChanged()
                RingLogBuffer.i("OTA", "Deferred non-DO background OTA task #${deferred.taskId} while keyguard is locked")
                return
            }
            ScreenInstallAction.WAKE_AND_INSTALL -> {
                acquireBriefScreenWakeLock(SCREEN_WAKE_LOCK_TIMEOUT_MS)
                delay(350L)
            }
            ScreenInstallAction.INSTALL_NOW -> Unit
        }

        val readyTask = if (task.awaitingScreenReady) {
            task.copy(awaitingScreenReady = false, updateSeq = updateSeqGen.incrementAndGet()).also {
                activeTask.set(it)
            }
        } else {
            task
        }
        installApk(readyTask, apkFile, autoAssist)
    }

    private suspend fun downloadAndVerify(task: OtaTaskState): File = withContext(Dispatchers.IO) {
        val baseUrl = AgentConfig.getServerUrl(context)
        val otaDir = File(context.filesDir, "ota").apply { mkdirs() }
        val safeName = "ota_${task.releaseId}_${task.versionCode}.apk"
        val finalFile = File(otaDir, safeName)
        val tmpFile = File(otaDir, "$safeName.tmp")

        // Reuse already verified cached file if SHA-256 matches
        if (finalFile.isFile && task.expectedSha256.isNotBlank()) {
            if (computeFileSha256(finalFile).equals(task.expectedSha256, ignoreCase = true)) {
                RingLogBuffer.i("OTA", "Reusing verified cached APK ${finalFile.name}")
                return@withContext finalFile
            }
        }

        val candidates = resolveDownloadCandidates(
            primaryUrl = task.downloadUrl,
            fallbackUrl = task.fallbackDownloadUrl,
            releaseId = task.releaseId,
            serverUrl = baseUrl
        )
        if (candidates.isEmpty()) {
            throw IOException("缺少有效的 APK 下载地址")
        }

        val errors = mutableListOf<String>()
        for ((index, candidateUrl) in candidates.withIndex()) {
            if (index > 0) {
                RingLogBuffer.w("OTA", "主下载地址失败，自动回退备用源 (${index + 1}/${candidates.size}): $candidateUrl")
                updateProgressLocal(task, STATE_DOWNLOADING, 10, "主链下载失败，切换备用源重试...")
            }
            try {
                return@withContext downloadSingleCandidate(
                    candidateUrl = candidateUrl,
                    baseServerUrl = baseUrl,
                    task = task,
                    tmpFile = tmpFile,
                    finalFile = finalFile
                )
            } catch (e: Exception) {
                try { tmpFile.delete() } catch (_: Exception) {}
                val reason = e.message ?: e.javaClass.simpleName
                RingLogBuffer.w("OTA", "Candidate #${index + 1} failed ($candidateUrl): $reason")
                errors.add(if (candidates.size > 1) "源${index + 1}($reason)" else reason)
            }
        }
        throw IOException(errors.joinToString("；"))
    }

    private fun downloadSingleCandidate(
        candidateUrl: String,
        baseServerUrl: String,
        task: OtaTaskState,
        tmpFile: File,
        finalFile: File
    ): File {
        val reqBuilder = Request.Builder().url(candidateUrl).get()
        // STRICT same-origin credential isolation: NEVER send X-Device-Secret to OSS/R2/CDN hosts!
        if (isSameOrigin(candidateUrl, baseServerUrl)) {
            val uuid = AgentConfig.getDeviceUuid(context)
            val secret = AgentConfig.getDeviceSecret(context)
            if (uuid.isNotBlank()) reqBuilder.header("X-Device-UUID", uuid)
            if (secret.isNotBlank()) reqBuilder.header("X-Device-Secret", secret)
        }

        httpClient.newCall(reqBuilder.build()).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("HTTP ${resp.code}")
            }
            val body = resp.body ?: throw IOException("响应体为空")
            val contentLength = body.contentLength()
            val md = MessageDigest.getInstance("SHA-256")
            var totalBytes = 0L
            var lastReportPct = -1
            var lastReportAtMs = 0L
            try {
                body.byteStream().use { input ->
                    FileOutputStream(tmpFile).use { out ->
                        val buf = ByteArray(16 * 1024)
                        while (true) {
                            val n = input.read(buf)
                            if (n <= 0) break
                            out.write(buf, 0, n)
                            md.update(buf, 0, n)
                            totalBytes += n

                            val now = System.currentTimeMillis()
                            if (contentLength > 0L) {
                                val pct = ((totalBytes * 100L) / contentLength).toInt().coerceIn(0, 100)
                                val mappedProgress = 5 + (pct * 70 / 100)
                                if (pct - lastReportPct >= 5 || now - lastReportAtMs >= 350L) {
                                    lastReportPct = pct
                                    lastReportAtMs = now
                                    updateProgressLocal(
                                        task,
                                        STATE_DOWNLOADING,
                                        mappedProgress,
                                        "正在下载 $pct% (${totalBytes / 1024} / ${contentLength / 1024} KB)..."
                                    )
                                }
                            } else if (now - lastReportAtMs >= 400L) {
                                lastReportAtMs = now
                                updateProgressLocal(
                                    task,
                                    STATE_DOWNLOADING,
                                    40,
                                    "正在下载 (${totalBytes / 1024} KB)..."
                                )
                            }
                        }
                        out.flush()
                    }
                }
            } finally {
                if (totalBytes > 0L) {
                    TrafficStatsTracker.recordOtaBytes(totalBytes)
                }
            }

            val actualSha = md.digest().joinToString("") { "%02x".format(it) }
            val expected = task.expectedSha256.ifBlank { resp.header("X-Apk-Sha256") ?: "" }
            if (expected.isNotBlank() && !actualSha.equals(expected, ignoreCase = true)) {
                tmpFile.delete()
                throw IOException("SHA256 不匹配 (期望=${expected.take(12)} 实际=${actualSha.take(12)})")
            }
            if (finalFile.exists()) finalFile.delete()
            if (!tmpFile.renameTo(finalFile)) {
                tmpFile.copyTo(finalFile, overwrite = true)
                tmpFile.delete()
            }
            RingLogBuffer.i("OTA", "Downloaded & verified ${finalFile.name} (${totalBytes / 1024} KB) from $candidateUrl")
            return finalFile
        }
    }

    /**
     * Compares signing certificates of [apkFile] against the currently installed target package.
     * Returns null if compatible (or target package is not installed yet), or a diagnostic Chinese message on mismatch.
     */
    private fun verifySignatureCompatibility(apkFile: File, expectedPackageName: String): String? {
        return try {
            val archiveInfo = getArchivePackageInfoWithSignatures(apkFile.absolutePath) ?: return null
            val targetPkg = archiveInfo.packageName?.takeIf { it.isNotBlank() } ?: expectedPackageName
            if (targetPkg.isBlank()) return null

            val installedInfo = try {
                getInstalledPackageInfoWithSignatures(targetPkg)
            } catch (_: PackageManager.NameNotFoundException) {
                return null // Fresh installation: no existing package signature to conflict with
            } ?: return null

            val (installedCurrent, _) = extractSigningFingerprints(installedInfo)
            val (archiveCurrent, archiveHistory) = extractSigningFingerprints(archiveInfo)
            if (!areSigningCertsCompatible(installedCurrent, archiveCurrent, archiveHistory)) {
                RingLogBuffer.e(
                    "OTA",
                    "Signature mismatch for $targetPkg: installed=${installedCurrent.firstOrNull()?.take(16)} archive=${archiveCurrent.firstOrNull()?.take(16)}"
                )
                SIGNATURE_CONFLICT_MESSAGE
            } else {
                null
            }
        } catch (e: Exception) {
            RingLogBuffer.w("OTA", "Signature pre-check skipped: ${e.message}")
            null
        }
    }

    @Suppress("DEPRECATION")
    private fun getInstalledPackageInfoWithSignatures(packageName: String): PackageInfo? {
        val pm = context.packageManager
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val info = pm.getPackageInfo(
                packageName,
                PackageManager.PackageInfoFlags.of(PackageManager.GET_SIGNING_CERTIFICATES.toLong())
            )
            if (info.signingInfo != null) info
            else pm.getPackageInfo(
                packageName,
                PackageManager.PackageInfoFlags.of(PackageManager.GET_SIGNATURES.toLong())
            )
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            val info = pm.getPackageInfo(packageName, PackageManager.GET_SIGNING_CERTIFICATES)
            if (info.signingInfo != null) info
            else pm.getPackageInfo(packageName, PackageManager.GET_SIGNATURES)
        } else {
            pm.getPackageInfo(packageName, PackageManager.GET_SIGNATURES)
        }
    }

    @Suppress("DEPRECATION")
    private fun getArchivePackageInfoWithSignatures(apkPath: String): PackageInfo? {
        val pm = context.packageManager
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val info = pm.getPackageArchiveInfo(
                apkPath,
                PackageManager.PackageInfoFlags.of(PackageManager.GET_SIGNING_CERTIFICATES.toLong())
            )
            if (info?.signingInfo != null) info
            else pm.getPackageArchiveInfo(
                apkPath,
                PackageManager.PackageInfoFlags.of(PackageManager.GET_SIGNATURES.toLong())
            ) ?: info
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            val info = pm.getPackageArchiveInfo(apkPath, PackageManager.GET_SIGNING_CERTIFICATES)
            if (info?.signingInfo != null) info
            else pm.getPackageArchiveInfo(apkPath, PackageManager.GET_SIGNATURES) ?: info
        } else {
            pm.getPackageArchiveInfo(apkPath, PackageManager.GET_SIGNATURES)
        }
    }

    private fun extractSigningFingerprints(pkgInfo: PackageInfo): Pair<Set<String>, Set<String>> {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            val si = pkgInfo.signingInfo
            if (si != null) {
                val current = hashSignatures(si.apkContentsSigners)
                val history = if (si.hasMultipleSigners()) {
                    current
                } else {
                    hashSignatures(si.signingCertificateHistory).ifEmpty { current }
                }
                if (current.isNotEmpty()) {
                    return Pair(current, history)
                }
            }
        }
        @Suppress("DEPRECATION")
        val legacy = hashSignatures(pkgInfo.signatures)
        return Pair(legacy, legacy)
    }

    private fun hashSignatures(signatures: Array<Signature>?): Set<String> {
        if (signatures.isNullOrEmpty()) return emptySet()
        val md = MessageDigest.getInstance("SHA-256")
        val out = LinkedHashSet<String>(signatures.size)
        for (sig in signatures) {
            val bytes = sig.toByteArray()
            if (bytes.isNotEmpty()) {
                out.add(md.digest(bytes).joinToString("") { "%02x".format(it) })
            }
        }
        return out
    }

    private suspend fun installApk(task: OtaTaskState, apkFile: File, autoAssist: Boolean) = withContext(Dispatchers.IO) {
        val isDo = EnterprisePolicyManager.isDeviceOwner(context)
        val canInstall = if (isDo) true else canRequestPackageInstallsSafe()

        when (decideInstallTrack(isDeviceOwner = isDo, canRequestPackageInstalls = canInstall)) {
            InstallTrack.DEVICE_OWNER_SILENT_SESSION -> {
                val installing = updateAndReport(
                    task = task.copy(localFilePath = apkFile.absolutePath, needsInstallPermission = false),
                    newState = STATE_INSTALLING,
                    msg = "正在校验并调起安装 (企业静默安装)...",
                    progress = 90,
                    needsInstallPermission = false
                )
                try {
                    commitPackageInstallerSession(installing, apkFile, silent = true)
                } catch (e: Exception) {
                    RingLogBuffer.w("OTA", "DO PackageInstaller session failed, falling back to content URI: ${e.message}")
                    tryFallbackInstaller(installing, apkFile)
                }
            }

            InstallTrack.REQUIRE_INSTALL_PERMISSION -> {
                // Keep task in STATE_DOWNLOADED with verified localFilePath intact so server's
                // 3-strike circuit breaker NEVER trips on missing unknown-sources permission.
                releaseScreenWakeLock()
                AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                val waitingPerm = applyMissingInstallPermissionState(task, apkFile.absolutePath)
                activeTask.set(waitingPerm)
                postInstallConfirmNotification(
                    context = context,
                    versionName = waitingPerm.versionName,
                    packageName = waitingPerm.packageName,
                    needsPermission = true
                )
                report(waitingPerm.taskId, STATE_DOWNLOADED, MISSING_INSTALL_PERMISSION_MESSAGE)
                notifyUiChanged()
                RingLogBuffer.w(
                    "OTA",
                    "Non-DO task #${waitingPerm.taskId} lacks REQUEST_INSTALL_PACKAGES; kept in STATE_DOWNLOADED awaiting user grant"
                )
            }

            InstallTrack.DIRECT_VIEW_INSTALLER -> {
                val tierLabel = if (autoAssist && AgentAccessibilityService.isRunning()) {
                    "无障碍辅助标准安装"
                } else {
                    "标准系统安装器"
                }
                if (autoAssist) {
                    AgentAccessibilityService.getInstance()?.armOtaAutoConfirm(
                        task.packageName,
                        OTA_ACCESSIBILITY_ARM_MS
                    )
                }
                val installing = updateAndReport(
                    task = task.copy(
                        localFilePath = apkFile.absolutePath,
                        fallbackAttempted = true,
                        awaitingScreenReady = false,
                        needsInstallPermission = false
                    ),
                    newState = STATE_INSTALLING,
                    msg = "正在调起$tierLabel...",
                    progress = 90,
                    needsInstallPermission = false
                )
                try {
                    launchFallbackInstaller(
                        task = installing,
                        apkFile = apkFile,
                        fgMessage = "已调起系统安装器，请确认安装",
                        bgMessage = "新版本已下载就绪，请点击系统通知完成安装"
                    )
                } catch (e: Exception) {
                    releaseScreenWakeLock()
                    AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                    updateAndReport(installing, STATE_FAILED, "拉起系统安装器失败：${e.message}", progress = 0)
                }
            }
        }
    }

    private fun tryFallbackInstaller(
        installing: OtaTaskState,
        apkFile: File,
        fgMessage: String = "已调用系统安装器，请确认安装",
        bgMessage: String = "新版本已下载就绪，请点击系统通知完成安装"
    ) {
        val marked = installing.copy(
            localFilePath = apkFile.absolutePath,
            fallbackAttempted = true,
            awaitingScreenReady = false,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        activeTask.set(marked)
        if (!EnterprisePolicyManager.isDeviceOwner(context)) {
            AgentAccessibilityService.getInstance()?.armOtaAutoConfirm(marked.packageName, OTA_ACCESSIBILITY_ARM_MS)
        }
        try {
            launchFallbackInstaller(marked, apkFile, fgMessage, bgMessage)
        } catch (e2: Exception) {
            releaseScreenWakeLock()
            AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
            updateAndReport(marked, STATE_FAILED, "拉起系统安装器失败：${e2.message}", progress = 0)
        }
    }

    private fun commitPackageInstallerSession(task: OtaTaskState, apkFile: File, silent: Boolean) {
        val installer = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
            if (task.packageName.isNotBlank()) {
                setAppPackageName(task.packageName)
            }
            if (apkFile.length() > 0L) {
                setSize(apkFile.length())
            }
            if (silent && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
            }
        }
        val sessionId = installer.createSession(params)
        var session: PackageInstaller.Session? = null
        try {
            session = installer.openSession(sessionId)
            FileInputStream(apkFile).use { input ->
                session.openWrite("base.apk", 0L, apkFile.length()).use { out ->
                    input.copyTo(out, 16 * 1024)
                    session.fsync(out)
                }
            }
            // Explicit static BroadcastReceiver component (Android 14/15 targetSdk=35 compliant!)
            val resultIntent = Intent(context, OtaInstallResultReceiver::class.java).apply {
                action = ACTION_INSTALL_RESULT
                putExtra(EXTRA_SESSION_ID, sessionId)
                putExtra(EXTRA_TASK_ID, task.taskId)
                putExtra(EXTRA_APK_PATH, apkFile.absolutePath)
                putExtra(EXTRA_PACKAGE_NAME, task.packageName)
                putExtra(EXTRA_VERSION_NAME, task.versionName)
            }
            val piFlags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE
            } else {
                PendingIntent.FLAG_UPDATE_CURRENT
            }
            val pi = PendingIntent.getBroadcast(context, sessionId, resultIntent, piFlags)

            val timeoutTask = Runnable {
                pendingSessions.remove(sessionId) ?: return@Runnable
                RingLogBuffer.w("OTA", "Session $sessionId timed out; abandoning and launching fallback installer")
                try { installer.abandonSession(sessionId) } catch (_: Exception) {}
                val curTask = activeTask.get() ?: task
                tryFallbackInstaller(curTask, apkFile)
            }
            pendingSessions[sessionId] = timeoutTask
            mainHandler.postDelayed(timeoutTask, SESSION_TIMEOUT_MS)

            session.commit(pi.intentSender)
        } catch (t: Throwable) {
            pendingSessions.remove(sessionId)?.let { mainHandler.removeCallbacks(it) }
            try { installer.abandonSession(sessionId) } catch (_: Exception) {}
            throw t
        } finally {
            try { session?.close() } catch (_: Exception) {}
        }
    }

    private fun buildFallbackViewIntent(apkFile: File): Intent {
        val uri = OtaApkContentProvider.uriForApk(apkFile.name)
        return Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, OtaApkContentProvider.MIME_APK)
            // Essential on Pixel / Android 14-15 so IntentResolver preserves content:// read grant
            clipData = ClipData.newRawUri("apk", uri)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
    }

    private fun launchFallbackInstaller(
        task: OtaTaskState,
        apkFile: File,
        fgMessage: String = "已调用系统安装器，请确认安装",
        bgMessage: String = "新版本已下载就绪，请点击系统通知完成安装"
    ) {
        val intent = buildFallbackViewIntent(apkFile)
        val launchedFg = dispatchConfirmUi(
            ctx = context,
            confirmIntent = intent,
            versionName = task.versionName,
            packageName = task.packageName
        )
        val msg = if (launchedFg) fgMessage else bgMessage
        updateProgressLocal(task, STATE_INSTALLING, 95, msg)
    }

    /**
     * Launches installer confirmation UI overcoming Android 15 BAL restrictions:
     * 1. If [MainActivity] is in foreground (`WeakReference`), launches directly from that Activity.
     * 2. Otherwise posts a high-priority clickable system notification AND attempts background launch
     *    (for OEM ROMs or active Accessibility auto-confirm).
     */
    private fun dispatchConfirmUi(
        ctx: Context,
        confirmIntent: Intent,
        versionName: String,
        packageName: String
    ): Boolean {
        val fgActivity = getLiveForegroundActivity()
        if (fgActivity != null) {
            val directIntent = Intent(confirmIntent)
            mainHandler.post {
                try {
                    if (!fgActivity.isFinishing && !fgActivity.isDestroyed) {
                        fgActivity.startActivity(directIntent)
                        RingLogBuffer.i("OTA", "Launched installer confirmation UI directly from foreground Activity")
                        return@post
                    }
                } catch (e: Exception) {
                    RingLogBuffer.w("OTA", "Foreground Activity launch failed, falling back to notification: ${e.message}")
                }
                // Fallback if Activity went background right before post ran
                postInstallConfirmNotification(ctx, confirmIntent, versionName, packageName)
                try {
                    ctx.startActivity(Intent(confirmIntent).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                } catch (_: Exception) {
                }
            }
            return true
        }

        // Background state: ALWAYS post clickable high-priority notification so Android 15 BAL never strands updates
        postInstallConfirmNotification(ctx, confirmIntent, versionName, packageName)
        try {
            ctx.startActivity(Intent(confirmIntent).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            RingLogBuffer.i("OTA", "Posted install-confirm notification & attempted background installer launch")
        } catch (e: Exception) {
            RingLogBuffer.w("OTA", "Background installer launch blocked (BAL); awaiting user tap on notification: ${e.message}")
        }
        return false
    }

    private fun isKeyguardLockedSafe(): Boolean {
        return try {
            val km = context.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
            km?.isKeyguardLocked == true
        } catch (_: Exception) {
            false
        }
    }

    private fun isScreenInteractiveSafe(): Boolean {
        return try {
            val pm = context.getSystemService(Context.POWER_SERVICE) as? PowerManager
            pm?.isInteractive ?: true
        } catch (_: Exception) {
            true
        }
    }

    @Suppress("DEPRECATION")
    private fun acquireBriefScreenWakeLock(timeoutMs: Long = SCREEN_WAKE_LOCK_TIMEOUT_MS) {
        synchronized(wakeLockGuard) {
            try {
                releaseScreenWakeLockLocked()
                val pm = context.getSystemService(Context.POWER_SERVICE) as? PowerManager ?: return
                val wl = pm.newWakeLock(
                    PowerManager.SCREEN_DIM_WAKE_LOCK or PowerManager.ACQUIRE_CAUSES_WAKEUP,
                    "pm2:ota_screen_wakeup"
                ).apply {
                    setReferenceCounted(false)
                }
                wl.acquire(timeoutMs.coerceIn(5_000L, SCREEN_WAKE_LOCK_TIMEOUT_MS))
                screenWakeLock = wl
                RingLogBuffer.i("OTA", "Acquired brief screen wake lock (${timeoutMs / 1000}s max) for unlocked screen-off OTA")
            } catch (e: Exception) {
                RingLogBuffer.w("OTA", "Acquire screen wake lock failed: ${e.message}")
            }
        }
    }

    private fun releaseScreenWakeLock() {
        synchronized(wakeLockGuard) {
            releaseScreenWakeLockLocked()
        }
    }

    private fun releaseScreenWakeLockLocked() {
        screenWakeLock?.let { wl ->
            try {
                if (wl.isHeld) wl.release()
            } catch (_: Exception) {
            }
        }
        screenWakeLock = null
    }

    private fun canRequestPackageInstallsSafe(): Boolean {
        return try {
            context.packageManager.canRequestPackageInstalls()
        } catch (_: Exception) {
            true
        }
    }

    private fun isUnmeteredWifi(): Boolean {
        return try {
            val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            val net = cm.activeNetwork ?: return false
            val caps = cm.getNetworkCapabilities(net) ?: return false
            caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
        } catch (_: Exception) {
            false
        }
    }

    private fun updateProgressLocal(task: OtaTaskState, state: String, progress: Int, msg: String) {
        val current = activeTask.get() ?: task
        val updated = current.copy(
            state = state,
            progress = progress,
            message = msg,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        activeTask.set(updated)
        notifyUiChanged()
    }

    private fun updateAndReport(
        task: OtaTaskState,
        newState: String,
        msg: String,
        progress: Int = task.progress,
        needsInstallPermission: Boolean? = null
    ): OtaTaskState {
        val current = activeTask.get()
        val base = if (current != null && current.taskId == task.taskId && current.releaseId == task.releaseId) {
            current
        } else {
            task
        }
        val resolvedNeedsPerm = needsInstallPermission
            ?: if (newState == STATE_INSTALLED) false else task.needsInstallPermission
        val updated = base.copy(
            state = newState,
            progress = progress,
            message = msg,
            localFilePath = task.localFilePath.ifBlank { base.localFilePath },
            fallbackAttempted = base.fallbackAttempted || task.fallbackAttempted,
            awaitingScreenReady = if (newState == STATE_INSTALLING || newState == STATE_INSTALLED) false else task.awaitingScreenReady,
            needsInstallPermission = resolvedNeedsPerm,
            updateSeq = updateSeqGen.incrementAndGet()
        )
        activeTask.set(updated)
        report(updated.taskId, newState, msg)
        notifyUiChanged()
        return updated
    }

    private fun report(taskId: Long, state: String, message: String) {
        RingLogBuffer.i("OTA", "Task #$taskId -> $state: $message")
        try {
            onStateReport(taskId, state, message)
        } catch (_: Exception) {
        }
    }

    private fun notifyUiChanged() {
        try {
            onUiProgressChanged()
        } catch (_: Exception) {
        }
    }
}

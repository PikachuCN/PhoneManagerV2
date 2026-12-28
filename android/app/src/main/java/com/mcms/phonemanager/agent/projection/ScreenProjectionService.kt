package com.mcms.phonemanager.agent.projection

import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.content.res.Configuration
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.MediaMuxer
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.util.DisplayMetrics
import android.view.Surface
import android.view.WindowManager
import com.mcms.phonemanager.agent.R
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.core.CoreManageService
import com.mcms.phonemanager.agent.core.OtaUpgradeManager
import com.mcms.phonemanager.agent.core.RingLogBuffer
import com.mcms.phonemanager.agent.tunnel.SmuxSession
import com.mcms.phonemanager.agent.tunnel.SmuxStream
import com.mcms.phonemanager.agent.ui.MainActivity
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.io.File
import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

/**
 * On-demand MediaProjection Foreground Service (`foregroundServiceType="mediaProjection"`).
 *
 * Key architectural guarantees:
 * 1. Completely separated from boot-started [CoreManageService] (`dataSync|specialUse`), consuming
 *    **0 MB** when neither live H.264 streaming nor background MP4 recording is active.
 * 2. Strict Android 14/15 (`targetSdk = 35`) startup ordering:
 *    `startForeground(NOTIF_ID, notif, FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)` ->
 *    `getMediaProjection(resultCode, data)` -> `registerCallback(cb, handler)` ->
 *    `MediaCodec` -> `createInputSurface()` -> `createVirtualDisplay(...)`.
 * 3. Single hardware H.264 encoder with dual-output Tee:
 *    - Live streaming over Smux v2 `0x04` stream with [ProjectionProtocol.BackpressureGate].
 *    - Local native MP4 recording via [MediaMuxer] (waits for `INFO_OUTPUT_FORMAT_CHANGED` and
 *      first IDR keyframe so every produced MP4 is cleanly seekable).
 * 4. Smooth `onConfigurationChanged` orientation reconfiguration on the existing `MediaProjection`
 *    when not actively recording.
 * 5. Automatic `stopForeground` + `stopSelf()` and full resource/WakeLock cleanup the moment
 *    `liveStreaming == false && activeRecording == false`.
 */
class ScreenProjectionService : Service() {

    companion object {
        private const val CHANNEL_ID = "pm2_projection_channel"
        private const val NOTIF_ID = 2012
        private const val EXTRA_RESULT_CODE = "extra_result_code"
        private const val EXTRA_RESULT_DATA = "extra_result_data"
        private const val CONSENT_WATCHDOG_MS = 16_500L

        private val coordinatorScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        private val coordinatorLock = Any()
        private val instanceRef = AtomicReference<ScreenProjectionService?>(null)

        // Pending state while ProjectionConsentActivity is awaiting user / accessibility consent
        private var consentInFlight = false
        private var consentActivityLaunched = false
        private var serviceStarting = false
        private var consentWatchdogJob: Job? = null
        private var pendingStreamSpec: ProjectionProtocol.StreamSpec? = null
        private var pendingRecordSpec: ProjectionProtocol.RecordSpec? = null

        fun isRunning(): Boolean = instanceRef.get() != null

        fun hasActiveOrPendingRecording(): Boolean {
            val svc = instanceRef.get()
            if (svc != null && svc.isRecordingActive()) return true
            return synchronized(coordinatorLock) { pendingRecordSpec != null }
        }

        fun cleanupOrphanRecordings(context: Context): Int =
            RecordingUploader.cleanupOrphanRecordings(context)

        /**
         * Requests live H.264 streaming over Smux `0x04`.
         * Reuses the active [ScreenProjectionService] if already running, otherwise launches
         * [ProjectionConsentActivity] to obtain a one-shot consent token.
         */
        fun requestStartStreaming(context: Context, spec: ProjectionProtocol.StreamSpec) {
            val svc = instanceRef.get()
            if (svc != null && svc.isProjectionAlive()) {
                svc.enableLiveStreaming(spec)
                return
            }

            var shouldLaunchConsent = false
            synchronized(coordinatorLock) {
                pendingStreamSpec = spec
                if (!consentInFlight && !serviceStarting) {
                    consentInFlight = true
                    consentActivityLaunched = false
                    shouldLaunchConsent = true
                }
            }
            if (shouldLaunchConsent) {
                launchConsentActivity(context, spec.autoConfirm)
            }
        }

        /**
         * Stops live H.264 streaming ONLY (never interrupts an ongoing local MP4 recording).
         */
        fun requestStopStreaming(context: Context? = null) {
            val svc = instanceRef.get()
            if (svc != null) {
                svc.disableLiveStreaming()
                return
            }
            var hadPendingStream = false
            var pendingRecUid = ""
            synchronized(coordinatorLock) {
                if (pendingStreamSpec != null) {
                    hadPendingStream = true
                    pendingStreamSpec = null
                }
                pendingRecUid = pendingRecordSpec?.recordingUid ?: ""
                if (pendingStreamSpec == null && pendingRecordSpec == null && consentInFlight) {
                    consentInFlight = false
                    consentWatchdogJob?.cancel()
                    consentWatchdogJob = null
                    AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
                }
            }
            if (hadPendingStream) {
                CoreManageService.getInstance()?.sendProjectionState(
                    ProjectionProtocol.buildProjStateJson(
                        active = pendingRecUid.isNotEmpty(),
                        streaming = false,
                        recording = pendingRecUid.isNotEmpty(),
                        recordingUid = pendingRecUid,
                        message = "已停止高清投屏"
                    )
                )
            }
        }

        /** Requests an immediate IDR sync frame from the active H.264 encoder. */
        fun requestIdrKeyframe() {
            instanceRef.get()?.requestSyncFrameNow()
        }

        /**
         * Requests background native MP4 recording.
         * Returns `Pair(accepted, message)`.
         */
        fun requestStartRecording(context: Context, spec: ProjectionProtocol.RecordSpec): Pair<Boolean, String> {
            val svc = instanceRef.get()
            if (svc != null && svc.isProjectionAlive()) {
                return svc.startRecording(spec)
            }

            var shouldLaunchConsent = false
            synchronized(coordinatorLock) {
                val existing = pendingRecordSpec
                if (existing != null && existing.recordingUid != spec.recordingUid) {
                    return Pair(false, "已有待授权的录屏任务 (${existing.recordingUid})")
                }
                pendingRecordSpec = spec
                if (!consentInFlight && !serviceStarting) {
                    consentInFlight = true
                    consentActivityLaunched = false
                    shouldLaunchConsent = true
                }
            }
            if (shouldLaunchConsent) {
                launchConsentActivity(context, spec.autoConfirm)
            }
            return Pair(true, "recording consent requested")
        }

        /** Stops active or pending background MP4 recording and triggers upload if already muxing. */
        fun requestStopRecording(context: Context, recordingUid: String = ""): Boolean {
            val svc = instanceRef.get()
            if (svc != null) {
                return svc.stopRecording(recordingUid)
            }

            val canceledSpec: ProjectionProtocol.RecordSpec?
            synchronized(coordinatorLock) {
                val pending = pendingRecordSpec
                if (pending != null && (recordingUid.isBlank() || pending.recordingUid == recordingUid)) {
                    canceledSpec = pending
                    pendingRecordSpec = null
                    if (pendingStreamSpec == null && consentInFlight) {
                        consentInFlight = false
                        consentWatchdogJob?.cancel()
                        consentWatchdogJob = null
                        AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
                    }
                } else {
                    canceledSpec = null
                }
            }
            if (canceledSpec != null) {
                RecordingUploader.reportStatus(
                    context = context,
                    payload = ProjectionProtocol.buildRecordStatusJson(
                        recordingUid = canceledSpec.recordingUid,
                        status = "failed",
                        targetDurationSec = canceledSpec.durationSec,
                        error = "录屏在获得投屏授权前已被取消"
                    )
                )
                return true
            }
            return false
        }

        /** Called on tunnel disconnect: stops live streaming ONLY; active local MP4 recording continues! */
        fun onTunnelDisconnected() {
            instanceRef.get()?.disableLiveStreaming()
        }

        internal fun markConsentActivityLaunched() {
            synchronized(coordinatorLock) {
                consentActivityLaunched = true
            }
        }

        internal fun startWithConsent(context: Context, resultCode: Int, resultData: Intent) {
            val hasWork = synchronized(coordinatorLock) {
                consentInFlight = false
                consentWatchdogJob?.cancel()
                consentWatchdogJob = null
                val work = pendingStreamSpec != null || pendingRecordSpec != null
                if (work) serviceStarting = true
                work
            }
            if (!hasWork) {
                RingLogBuffer.i("Projection", "Consent granted but all pending projection/recording requests were already canceled")
                return
            }

            val intent = Intent(context.applicationContext, ScreenProjectionService::class.java).apply {
                putExtra(EXTRA_RESULT_CODE, resultCode)
                putExtra(EXTRA_RESULT_DATA, resultData)
            }
            try {
                context.applicationContext.startForegroundService(intent)
            } catch (e: Exception) {
                synchronized(coordinatorLock) { serviceStarting = false }
                RingLogBuffer.e("Projection", "startForegroundService failed: ${e.message}")
                onConsentFailed(context, "fgs_start_error", "无法启动投屏前台服务: ${e.message}")
            }
        }

        internal fun onConsentFailed(context: Context, reason: String, message: String) {
            val failedStream: ProjectionProtocol.StreamSpec?
            val failedRecord: ProjectionProtocol.RecordSpec?
            synchronized(coordinatorLock) {
                consentInFlight = false
                consentWatchdogJob?.cancel()
                consentWatchdogJob = null
                failedStream = pendingStreamSpec
                failedRecord = pendingRecordSpec
                pendingStreamSpec = null
                pendingRecordSpec = null
            }
            if (failedStream != null) {
                CoreManageService.getInstance()?.sendProjectionState(
                    ProjectionProtocol.buildProjStateJson(
                        active = false,
                        streaming = false,
                        recording = false,
                        fallback = "webp",
                        reason = reason,
                        message = message
                    )
                )
            }
            if (failedRecord != null) {
                RecordingUploader.reportStatus(
                    context = context,
                    payload = ProjectionProtocol.buildRecordStatusJson(
                        recordingUid = failedRecord.recordingUid,
                        status = "failed",
                        targetDurationSec = failedRecord.durationSec,
                        error = message
                    )
                )
            }
        }

        private fun launchConsentActivity(context: Context, autoConfirm: Boolean) {
            val appCtx = context.applicationContext
            val consentIntent = ProjectionConsentActivity.createLaunchIntent(appCtx, autoConfirm)

            // Launch watchdog so even if Android 14/15 BAL silently drops startActivity, state never deadlocks
            synchronized(coordinatorLock) {
                consentWatchdogJob?.cancel()
                consentWatchdogJob = coordinatorScope.launch {
                    delay(CONSENT_WATCHDOG_MS)
                    val stillWaiting = synchronized(coordinatorLock) { consentInFlight }
                    if (stillWaiting) {
                        val launched = synchronized(coordinatorLock) { consentActivityLaunched }
                        AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
                        val msg = if (launched) {
                            "等待手机端投屏授权超时（15 秒），已自动回退省流截屏"
                        } else {
                            "系统后台限制拦截了投屏授权弹窗，请先点亮手机或通过 USB 配机预授 PROJECT_MEDIA 权限"
                        }
                        RingLogBuffer.w("Projection", "Consent watchdog fired (launched=$launched): $msg")
                        onConsentFailed(appCtx, "consent_timeout", msg)
                    }
                }
            }

            try {
                // Prefer live foreground Activity or bound AccessibilityService context to bypass BAL restrictions
                val fgActivity = OtaUpgradeManager.getLiveForegroundActivity()
                val accSvc = AgentAccessibilityService.getInstance()
                when {
                    fgActivity != null -> fgActivity.startActivity(consentIntent)
                    accSvc != null -> accSvc.startActivity(consentIntent)
                    else -> appCtx.startActivity(consentIntent)
                }
            } catch (e: Exception) {
                RingLogBuffer.e("Projection", "Failed launching ProjectionConsentActivity: ${e.message}")
                onConsentFailed(appCtx, "launch_error", "无法拉起投屏授权界面: ${e.message}")
            }
        }
    }

    private class RecordingSession(
        val spec: ProjectionProtocol.RecordSpec,
        val tempFile: File,
        val startedWallMs: Long = System.currentTimeMillis()
    ) {
        var muxer: MediaMuxer? = null
        var videoTrackIndex: Int = -1
        var muxerStarted: Boolean = false
        var firstPtsUs: Long = -1L
        var lastWrittenPtsUs: Long = -1L
        var approxBytesWritten: Long = 0L
        var framesWritten: Int = 0
        var lastProgressReportMs: Long = 0L
        @Volatile var stopRequested: Boolean = false
    }

    private val mainHandler = Handler(Looper.getMainLooper())
    private val stateLock = Any()
    private val liveLock = Any()
    private val codecLock = Any()
    private val stopping = AtomicBoolean(false)
    private val liveResetPending = AtomicBoolean(false)

    @Volatile private var mediaProjection: MediaProjection? = null
    @Volatile private var virtualDisplay: VirtualDisplay? = null
    @Volatile private var mediaCodec: MediaCodec? = null
    @Volatile private var inputSurface: Surface? = null
    @Volatile private var encoderThread: Thread? = null
    @Volatile private var encoderRunning = false
    @Volatile private var stoppedBySystemCallback = false
    @Volatile private var wakeLock: PowerManager.WakeLock? = null

    @Volatile private var liveStreaming = false
    @Volatile private var currentStreamSpec = ProjectionProtocol.StreamSpec()
    @Volatile private var activeRecording: RecordingSession? = null

    @Volatile private var currentScreenW = 1080
    @Volatile private var currentScreenH = 2400
    @Volatile private var currentVideoW = 720
    @Volatile private var currentVideoH = 1600
    @Volatile private var currentFps = ProjectionProtocol.DEFAULT_STREAM_FPS
    @Volatile private var currentBitrateBps = ProjectionProtocol.DEFAULT_BITRATE_BPS

    @Volatile private var reconfigureRequested = false
    @Volatile private var pendingReconfigureStreamSpec: ProjectionProtocol.StreamSpec? = null

    // liveStream is guarded by liveLock; liveMetaSent / liveConfigSent / backpressureGate are owned exclusively by encoderThread
    @Volatile private var liveStream: SmuxStream? = null
    private var liveMetaSent = false
    private var liveConfigSent = false
    private var cachedSpsPps: ByteArray? = null
    private var currentOutputFormat: MediaFormat? = null
    private val backpressureGate = ProjectionProtocol.BackpressureGate()

    private val projectionCallback = object : MediaProjection.Callback() {
        override fun onStop() {
            if (stopping.get()) return
            stoppedBySystemCallback = true
            RingLogBuffer.w("Projection", "MediaProjection stopped by system/user")
            handleProjectionRevoked()
        }
    }

    override fun onCreate() {
        super.onCreate()
        instanceRef.set(this)
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // STEP 1 (MANDATORY on Android 14/15 targetSdk=35):
        // Enter mediaProjection foreground service BEFORE calling getMediaProjection()!
        try {
            startProjectionForeground()
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "startForeground(mediaProjection) failed: ${e.message}")
            failPendingAndStop("fgs_error", "启动投屏前台服务失败: ${e.message}")
            return START_NOT_STICKY
        }

        val resultCode = intent?.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED) ?: Activity.RESULT_CANCELED
        val resultData: Intent? = if (intent != null) {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableExtra(EXTRA_RESULT_DATA, Intent::class.java)
            } else {
                @Suppress("DEPRECATION")
                intent.getParcelableExtra(EXTRA_RESULT_DATA)
            }
        } else {
            null
        }

        if (resultCode != Activity.RESULT_OK || resultData == null) {
            failPendingAndStop("invalid_token", "缺少有效的投屏授权令牌")
            return START_NOT_STICKY
        }

        val initialStream: ProjectionProtocol.StreamSpec?
        val initialRecord: ProjectionProtocol.RecordSpec?
        synchronized(coordinatorLock) {
            initialStream = pendingStreamSpec
            initialRecord = pendingRecordSpec
            pendingStreamSpec = null
            pendingRecordSpec = null
        }

        if (initialStream == null && initialRecord == null) {
            RingLogBuffer.i("Projection", "No active projection/recording target; stopping immediately")
            stopAndRelease("no_target")
            return START_NOT_STICKY
        }

        // STEP 2: Obtain MediaProjection AFTER startForeground(FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
        val mpm = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as? MediaProjectionManager
        val mp = try {
            mpm?.getMediaProjection(resultCode, resultData)
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "getMediaProjection failed: ${e.message}")
            null
        }
        if (mp == null) {
            reportInitFailure(initialStream, initialRecord, "projection_null", "无法获取 MediaProjection 会话令牌")
            stopAndRelease("projection_null")
            return START_NOT_STICKY
        }
        mediaProjection = mp

        // STEP 3 (MANDATORY on Android 14/15): Register callback BEFORE createVirtualDisplay()!
        try {
            mp.registerCallback(projectionCallback, mainHandler)
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "registerCallback failed: ${e.message}")
            reportInitFailure(initialStream, initialRecord, "callback_error", "注册投屏回调失败: ${e.message}")
            stopAndRelease("callback_error")
            return START_NOT_STICKY
        }

        // Resolve encoder parameters (if recording is requested initially, honor its profile)
        val chosenMaxWidth = initialRecord?.maxWidth ?: initialStream?.maxWidth ?: ProjectionProtocol.DEFAULT_MAX_WIDTH
        val chosenFps = initialRecord?.maxFps ?: initialStream?.maxFps ?: ProjectionProtocol.DEFAULT_STREAM_FPS
        val chosenBitrate = initialRecord?.bitrateBps ?: initialStream?.bitrateBps ?: ProjectionProtocol.DEFAULT_BITRATE_BPS

        if (initialStream != null) {
            currentStreamSpec = initialStream
            liveStreaming = true
        }
        if (initialRecord != null) {
            activeRecording = createRecordingSession(initialRecord)
        }

        acquireSessionWakeLock(
            durationHintMs = if (initialRecord != null) {
                (initialRecord.durationSec + 20) * 1000L
            } else {
                10 * 60_000L
            }
        )

        // STEP 4..7: Configure MediaCodec + InputSurface + VirtualDisplay
        if (!setupEncoderAndVirtualDisplay(chosenMaxWidth, chosenFps, chosenBitrate)) {
            val rec = activeRecording
            activeRecording = null
            liveStreaming = false
            reportInitFailure(initialStream, rec?.spec, "encoder_error", "硬件 H.264 编码器初始化失败，已回退省流截屏")
            stopAndRelease("encoder_error")
            return START_NOT_STICKY
        }

        if (activeRecording != null) {
            val rec = activeRecording!!
            RecordingUploader.reportStatus(
                context = applicationContext,
                payload = ProjectionProtocol.buildRecordStatusJson(
                    recordingUid = rec.spec.recordingUid,
                    status = "recording",
                    durationSec = 0,
                    targetDurationSec = rec.spec.durationSec,
                    width = currentVideoW,
                    height = currentVideoH,
                    bitrateKbps = currentBitrateBps / 1000
                )
            )
        }

        updateNotificationText()
        emitCurrentProjState(message = if (liveStreaming) "高清 H.264 投屏已就绪" else "后台原生录屏进行中")
        startEncoderDrainLoop()

        // Atomically transition out of serviceStarting and absorb any request that raced during startup
        val lateStream: ProjectionProtocol.StreamSpec?
        val lateRecord: ProjectionProtocol.RecordSpec?
        synchronized(coordinatorLock) {
            serviceStarting = false
            lateStream = pendingStreamSpec
            lateRecord = pendingRecordSpec
            pendingStreamSpec = null
            pendingRecordSpec = null
        }
        if (lateStream != null) {
            enableLiveStreaming(lateStream)
        }
        if (lateRecord != null && activeRecording == null) {
            startRecording(lateRecord)
        }
        return START_NOT_STICKY
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        if (stopping.get() || mediaProjection == null) return
        val (sw, sh) = queryScreenSize()
        if (sw != currentScreenW || sh != currentScreenH) {
            RingLogBuffer.i("Projection", "Display rotated: ${currentScreenW}x${currentScreenH} -> ${sw}x${sh}")
            reconfigureRequested = true
        }
    }

    override fun onDestroy() {
        synchronized(coordinatorLock) {
            serviceStarting = false
        }
        stopping.set(true)
        encoderRunning = false
        releaseAllResources()
        instanceRef.compareAndSet(this, null)
        super.onDestroy()
    }

    internal fun isProjectionAlive(): Boolean = !stopping.get() && mediaProjection != null && encoderRunning

    internal fun isRecordingActive(): Boolean = activeRecording != null

    internal fun enableLiveStreaming(spec: ProjectionProtocol.StreamSpec) {
        if (stopping.get() || mediaProjection == null) return
        val paramsChanged = spec.maxWidth != currentStreamSpec.maxWidth ||
            spec.maxFps != currentStreamSpec.maxFps ||
            spec.bitrateBps != currentStreamSpec.bitrateBps

        synchronized(liveLock) {
            currentStreamSpec = spec
            liveStreaming = true
            liveResetPending.set(true)
            if (paramsChanged && activeRecording == null) {
                pendingReconfigureStreamSpec = spec
                reconfigureRequested = true
            }
        }
        requestSyncFrameNow()
        updateNotificationText()
        emitCurrentProjState(message = "高清 H.264 投屏已就绪")
    }

    internal fun disableLiveStreaming(expectedStream: SmuxStream? = null) {
        var shouldStopService = false
        var streamToClose: SmuxStream? = null
        var stateChanged = false
        synchronized(liveLock) {
            if (expectedStream != null && liveStream !== expectedStream) {
                // Ignore stale callback from an already-replaced or closed Smux stream
                return
            }
            if (liveStreaming || liveStream != null) {
                stateChanged = true
                liveStreaming = false
                streamToClose = liveStream
                liveStream = null
            }
            shouldStopService = !liveStreaming && activeRecording == null
        }
        if (streamToClose != null) {
            try { streamToClose!!.close() } catch (_: Exception) {}
        }
        if (shouldStopService) {
            RingLogBuffer.i("Projection", "Live streaming stopped & no active recording -> stopping service")
            encoderRunning = false
        } else if (stateChanged) {
            updateNotificationText()
            emitCurrentProjState(message = "已关闭实时投屏，后台录屏继续中")
        }
    }

    internal fun startRecording(spec: ProjectionProtocol.RecordSpec): Pair<Boolean, String> {
        if (stopping.get() || mediaProjection == null) {
            return Pair(false, "投屏服务正在停止，请重试")
        }
        synchronized(stateLock) {
            val cur = activeRecording
            if (cur != null) {
                return Pair(false, "设备正在执行录屏任务 (${cur.spec.recordingUid})")
            }
            activeRecording = createRecordingSession(spec)
        }
        requestSyncFrameNow()
        updateNotificationText()
        RecordingUploader.reportStatus(
            context = applicationContext,
            payload = ProjectionProtocol.buildRecordStatusJson(
                recordingUid = spec.recordingUid,
                status = "recording",
                durationSec = 0,
                targetDurationSec = spec.durationSec,
                width = currentVideoW,
                height = currentVideoH,
                bitrateKbps = currentBitrateBps / 1000
            )
        )
        emitCurrentProjState(message = "已启动后台原生 MP4 录屏")
        return Pair(true, "recording started on active projection")
    }

    internal fun stopRecording(recordingUid: String = ""): Boolean {
        val rec = activeRecording ?: return false
        if (recordingUid.isNotBlank() && rec.spec.recordingUid != recordingUid) {
            return false
        }
        rec.stopRequested = true
        RingLogBuffer.i("Projection", "Stop requested for recording ${rec.spec.recordingUid}")
        return true
    }

    internal fun requestSyncFrameNow() {
        synchronized(codecLock) {
            val codec = mediaCodec ?: return
            try {
                val bundle = Bundle().apply {
                    putInt(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0)
                }
                codec.setParameters(bundle)
            } catch (_: Exception) {
            }
        }
    }

    private fun createRecordingSession(spec: ProjectionProtocol.RecordSpec): RecordingSession {
        val dir = RecordingUploader.recordingsDir(applicationContext)
        if (!dir.exists()) dir.mkdirs()
        val safeName = spec.recordingUid.replace(Regex("[^a-zA-Z0-9._-]"), "_")
        val file = File(dir, "$safeName.mp4")
        if (file.exists()) file.delete()
        return RecordingSession(spec = spec, tempFile = file)
    }

    private fun setupEncoderAndVirtualDisplay(maxWidth: Int, fps: Int, bitrateBps: Int): Boolean {
        val mp = mediaProjection ?: return false
        val (sw, sh) = queryScreenSize()
        val aligned = ProjectionProtocol.computeAlignedVideoSize(sw, sh, maxWidth, alignment = 16)
        val densityDpi = resources.displayMetrics.densityDpi.coerceIn(120, 640)

        currentScreenW = sw
        currentScreenH = sh
        currentVideoW = aligned.width
        currentVideoH = aligned.height
        currentFps = fps.coerceIn(ProjectionProtocol.MIN_FPS, ProjectionProtocol.MAX_FPS)
        currentBitrateBps = bitrateBps.coerceIn(ProjectionProtocol.MIN_BITRATE_BPS, ProjectionProtocol.MAX_BITRATE_BPS)

        val codec = createAndConfigureAvcEncoder(
            width = currentVideoW,
            height = currentVideoH,
            fps = currentFps,
            bitrateBps = currentBitrateBps
        ) ?: return false

        var surface: Surface? = null
        val vd: VirtualDisplay
        try {
            surface = codec.createInputSurface()
            codec.start()
            vd = mp.createVirtualDisplay(
                "PhoneManagerProjection",
                currentVideoW,
                currentVideoH,
                densityDpi,
                DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
                surface,
                null,
                null
            )
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "Failed creating InputSurface/VirtualDisplay: ${e.message}")
            try { codec.stop() } catch (_: Exception) {}
            try { codec.release() } catch (_: Exception) {}
            try { surface?.release() } catch (_: Exception) {}
            return false
        }

        synchronized(codecLock) {
            mediaCodec = codec
            inputSurface = surface
            virtualDisplay = vd
        }
        cachedSpsPps = null
        currentOutputFormat = null
        liveMetaSent = false
        liveConfigSent = false
        backpressureGate.resetForNewStream()

        RingLogBuffer.i(
            "Projection",
            "H.264 encoder started: ${currentVideoW}x${currentVideoH} (screen=${sw}x${sh}, fps=$currentFps, bitrate=${currentBitrateBps / 1000}kbps)"
        )
        return true
    }

    /**
     * Configures hardware `video/avc` encoder with Baseline profile priority (optimal for both
     * WebCodecs and TinyH264 WASM) and graceful fallback to default profile on strict OEM codecs.
     */
    private fun createAndConfigureAvcEncoder(
        width: Int,
        height: Int,
        fps: Int,
        bitrateBps: Int
    ): MediaCodec? {
        val macroblocks = (width / 16) * (height / 16)
        val avcLevel = when {
            macroblocks <= 3600 -> MediaCodecInfo.CodecProfileLevel.AVCLevel31
            macroblocks <= 8192 -> MediaCodecInfo.CodecProfileLevel.AVCLevel4
            else -> MediaCodecInfo.CodecProfileLevel.AVCLevel42
        }

        val attempts = listOf(
            // Attempt 1: Baseline profile + matched AVC level + VBR + repeat previous frame
            Triple("baseline-vbr", true, true),
            // Attempt 2: Default profile + VBR + repeat previous frame
            Triple("default-vbr", false, true),
            // Attempt 3: Minimal universal AVC format
            Triple("minimal", false, false)
        )

        for ((label, useBaseline, useExtraHints) in attempts) {
            var codec: MediaCodec? = null
            try {
                codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
                val fmt = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, width, height).apply {
                    setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface)
                    setInteger(MediaFormat.KEY_BIT_RATE, bitrateBps)
                    setInteger(MediaFormat.KEY_FRAME_RATE, fps)
                    setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 2)
                    if (useExtraHints) {
                        setLong(MediaFormat.KEY_REPEAT_PREVIOUS_FRAME_AFTER, 100_000L)
                        setInteger(MediaFormat.KEY_BITRATE_MODE, MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_VBR)
                    }
                    if (useBaseline) {
                        setInteger(MediaFormat.KEY_PROFILE, MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline)
                        setInteger(MediaFormat.KEY_LEVEL, avcLevel)
                    }
                }
                codec.configure(fmt, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
                RingLogBuffer.i("Projection", "Configured AVC encoder using tier=$label (${width}x${height})")
                return codec
            } catch (e: Exception) {
                RingLogBuffer.w("Projection", "AVC encoder tier=$label failed: ${e.message}")
                try { codec?.release() } catch (_: Exception) {}
            }
        }
        return null
    }

    private fun startEncoderDrainLoop() {
        encoderRunning = true
        val t = Thread({ runEncoderLoop() }, "pm-proj-encode").apply {
            isDaemon = true
            start()
        }
        encoderThread = t
    }

    private fun runEncoderLoop() {
        val info = MediaCodec.BufferInfo()
        try {
            while (encoderRunning && !stopping.get()) {
                // 1. Check if both live stream and recording are inactive -> exit cleanly
                if (!liveStreaming && activeRecording == null) {
                    break
                }

                // 2. Check recording time/size/stop limits even when screen is static
                checkRecordingStopConditions()
                if (!liveStreaming && activeRecording == null) {
                    break
                }

                // 3. Handle deferred orientation / quality reconfiguration when NOT actively recording
                if (reconfigureRequested && activeRecording == null) {
                    reconfigureRequested = false
                    val newSpec = synchronized(liveLock) {
                        val s = pendingReconfigureStreamSpec ?: currentStreamSpec
                        pendingReconfigureStreamSpec = null
                        s
                    }
                    if (!rebuildEncoderForReconfigure(newSpec)) {
                        emitCurrentProjState(
                            active = false,
                            streaming = false,
                            fallback = "webp",
                            reason = "encoder_reconfigure_error",
                            message = "屏幕旋转后重建编码器失败，已回退省流截屏"
                        )
                        break
                    }
                }

                // Apply any live-stream reset requested by another thread strictly on encoderThread
                if (liveResetPending.getAndSet(false)) {
                    liveMetaSent = false
                    liveConfigSent = false
                    backpressureGate.resetForNewStream()
                }

                val codec = synchronized(codecLock) { mediaCodec } ?: break
                val outIdx = try {
                    codec.dequeueOutputBuffer(info, 20_000L)
                } catch (e: Exception) {
                    if (encoderRunning && !stopping.get()) {
                        RingLogBuffer.e("Projection", "dequeueOutputBuffer error: ${e.message}")
                    }
                    break
                }

                when {
                    outIdx == MediaCodec.INFO_TRY_AGAIN_LATER -> {
                        // On idle tick, if Smux backpressure recovered, request IDR frame
                        val st = synchronized(liveLock) { liveStream }
                        if (liveStreaming && st != null && !st.isClosed()) {
                            if (backpressureGate.shouldRequestIdrOnIdle(st.availableSendWindow(), System.currentTimeMillis())) {
                                requestSyncFrameNow()
                            }
                        }
                    }

                    outIdx == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED -> {
                        val fmt = codec.outputFormat
                        currentOutputFormat = fmt
                        if (cachedSpsPps == null) {
                            extractCsdAnnexB(fmt)?.let { cachedSpsPps = it }
                        }
                        ensureRecordingMuxerStarted(fmt)
                    }

                    outIdx >= 0 -> {
                        var frameBytes: ByteArray? = null
                        val size = info.size
                        val offset = info.offset
                        val ptsUs = info.presentationTimeUs
                        val flags = info.flags
                        try {
                            if (size > 0) {
                                val outBuf = codec.getOutputBuffer(outIdx)
                                if (outBuf != null) {
                                    outBuf.position(offset)
                                    outBuf.limit(offset + size)
                                    val arr = ByteArray(size)
                                    outBuf.get(arr)
                                    frameBytes = arr
                                }
                            }
                        } finally {
                            try {
                                codec.releaseOutputBuffer(outIdx, false)
                            } catch (_: Exception) {
                            }
                        }

                        if (frameBytes != null && frameBytes.isNotEmpty()) {
                            processEncodedBuffer(frameBytes, ptsUs, flags)
                        }
                    }
                }
            }
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "Encoder loop fatal error: ${e.message}")
        } finally {
            // Finalize any active recording cleanly before tearing down MediaProjection
            finalizeActiveRecordingIfAny(reason = if (stoppedBySystemCallback) "system_stop" else "service_stop")
            closeCurrentLiveStream(clearStreamingFlag = true)
            if (!stoppedBySystemCallback) {
                emitCurrentProjState(
                    active = false,
                    streaming = false,
                    recording = false,
                    message = "投屏服务已释放"
                )
            }
            stopAndRelease("loop_exit")
        }
    }

    private fun processEncodedBuffer(data: ByteArray, ptsUs: Long, codecFlags: Int) {
        val isConfig = (codecFlags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0
        val isKeyFrame = (codecFlags and MediaCodec.BUFFER_FLAG_KEY_FRAME) != 0

        if (isConfig) {
            val prev = cachedSpsPps
            val changed = prev == null || !prev.contentEquals(data)
            cachedSpsPps = data.copyOf()
            if (changed) {
                liveConfigSent = false
            }
            if (liveStreaming) {
                sendLiveConfigAndMeta()
            }
            return
        }

        // Branch 1: Live Smux 0x04 streaming with strict non-blocking backpressure
        if (liveStreaming) {
            pushToLiveStream(data, ptsUs, isKeyFrame)
        }

        // Branch 2: Native local MP4 MediaMuxer Tee
        val rec = activeRecording
        if (rec != null) {
            writeToRecordingMuxer(rec, data, ptsUs, isKeyFrame, codecFlags)
        }
    }

    private fun ensureLiveStreamOpen(): SmuxStream? {
        val existing = synchronized(liveLock) { liveStream }
        if (existing != null && !existing.isClosed()) return existing

        val opened = CoreManageService.getInstance()?.openMediaProjectionStream(
            object : SmuxSession.StreamListener {
                override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                    stream.consume(length)
                }

                override fun onRemoteFin(stream: SmuxStream) {
                    RingLogBuffer.i("Projection", "Server closed 0x04 projection stream (sid=${stream.id}, remote FIN)")
                    disableLiveStreaming(expectedStream = stream)
                }

                override fun onReset(stream: SmuxStream) {
                    disableLiveStreaming(expectedStream = stream)
                }
            }
        )

        if (opened == null) {
            RingLogBuffer.w("Projection", "Tunnel unavailable; stopping live streaming only (recording unaffected)")
            disableLiveStreaming()
            return null
        }

        val accepted = synchronized(liveLock) {
            if (!liveStreaming || stopping.get()) {
                false
            } else {
                liveStream = opened
                true
            }
        }
        if (!accepted) {
            try { opened.close() } catch (_: Exception) {}
            return null
        }

        // Reset stream framing & backpressure strictly on encoder thread
        liveResetPending.set(false)
        liveMetaSent = false
        liveConfigSent = false
        backpressureGate.resetForNewStream()
        return opened
    }

    private fun sendLiveConfigAndMeta(): Boolean {
        val stream = ensureLiveStreamOpen() ?: return false
        if (!liveMetaSent) {
            val metaBytes = ProjectionProtocol.buildMetaPayload(
                width = currentVideoW,
                height = currentVideoH,
                screenWidth = currentScreenW,
                screenHeight = currentScreenH,
                fps = currentFps,
                bitrate = currentBitrateBps
            )
            val metaPacket = ProjectionProtocol.encodeFramePacket(ProjectionProtocol.FLAG_META, 0L, metaBytes)
            if (!writeLivePacket(stream, metaPacket, blocking = true)) return false
            liveMetaSent = true
        }
        val spsPps = cachedSpsPps
        if (!liveConfigSent && spsPps != null && spsPps.isNotEmpty()) {
            val cfgPacket = ProjectionProtocol.encodeFramePacket(ProjectionProtocol.FLAG_CONFIG, 0L, spsPps)
            if (!writeLivePacket(stream, cfgPacket, blocking = true)) return false
            liveConfigSent = true
        }
        return true
    }

    private fun pushToLiveStream(payload: ByteArray, ptsUs: Long, isKeyFrame: Boolean) {
        if (payload.size > ProjectionProtocol.MAX_FRAME_PAYLOAD_BYTES) {
            RingLogBuffer.w("Projection", "Skipping oversized frame (${payload.size} bytes)")
            return
        }
        if (!sendLiveConfigAndMeta()) return
        val stream = synchronized(liveLock) { liveStream } ?: return
        if (stream.isClosed()) {
            disableLiveStreaming(expectedStream = stream)
            return
        }

        val frameFlag = if (isKeyFrame) ProjectionProtocol.FLAG_KEYFRAME else ProjectionProtocol.FLAG_DELTA
        val packetLen = ProjectionProtocol.FRAME_HEADER_SIZE + payload.size
        val decision = backpressureGate.evaluate(
            flags = frameFlag,
            packetLen = packetLen,
            availableWindow = stream.availableSendWindow(),
            maxStreamBuffer = SmuxSession.DEFAULT_MAX_STREAM_BUFFER,
            nowMs = System.currentTimeMillis()
        )

        if (decision.requestIdr) {
            requestSyncFrameNow()
        }
        if (!decision.send) {
            return
        }

        val packet = ProjectionProtocol.encodeFramePacket(frameFlag, ptsUs, payload)
        writeLivePacket(stream, packet, blocking = decision.useBlockingWrite)
    }

    private fun writeLivePacket(stream: SmuxStream, packet: ByteArray, blocking: Boolean): Boolean {
        return try {
            if (blocking) {
                stream.writeBlocking(packet, 0, packet.size, timeoutMs = 2_000L)
                true
            } else {
                val written = stream.tryWrite(packet, 0, packet.size)
                if (written == packet.size) {
                    true
                } else if (written < 0) {
                    disableLiveStreaming(expectedStream = stream)
                    false
                } else {
                    // Partial non-blocking write should never occur because we checked availableSendWindow,
                    // but finish cleanly if a concurrent window adjustment happened.
                    stream.writeBlocking(packet, written, packet.size - written, timeoutMs = 1_500L)
                    true
                }
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Projection", "Write to 0x04 stream failed: ${e.message}")
            disableLiveStreaming(expectedStream = stream)
            false
        }
    }

    private fun ensureRecordingMuxerStarted(format: MediaFormat) {
        val rec = activeRecording ?: return
        if (rec.muxerStarted || rec.stopRequested) return
        try {
            rec.tempFile.parentFile?.mkdirs()
            val muxer = MediaMuxer(rec.tempFile.absolutePath, MediaMuxer.OutputFormat.MUXER_OUTPUT_MPEG_4)
            val trackIdx = muxer.addTrack(format)
            muxer.start()
            rec.muxer = muxer
            rec.videoTrackIndex = trackIdx
            rec.muxerStarted = true
            requestSyncFrameNow()
            RingLogBuffer.i("Projection", "MediaMuxer started for ${rec.spec.recordingUid}")
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "MediaMuxer init failed (${rec.spec.recordingUid}): ${e.message}")
            failAndClearRecording(rec, "初始化本地 MP4 封装器失败: ${e.message}")
        }
    }

    private fun writeToRecordingMuxer(
        rec: RecordingSession,
        data: ByteArray,
        ptsUs: Long,
        isKeyFrame: Boolean,
        codecFlags: Int
    ) {
        if (rec.stopRequested) {
            finalizeActiveRecordingIfAny("requested")
            return
        }
        if (!rec.muxerStarted) {
            val fmt = currentOutputFormat
            if (fmt != null) {
                ensureRecordingMuxerStarted(fmt)
            }
            if (!rec.muxerStarted) return
        }

        // Wait for the very first IDR keyframe before writing any sample so MP4 is 100% seekable!
        if (rec.framesWritten == 0) {
            if (!isKeyFrame) {
                requestSyncFrameNow()
                return
            }
            rec.firstPtsUs = ptsUs
        }

        val normalizedPts = (ptsUs - rec.firstPtsUs).let { rel ->
            if (rec.lastWrittenPtsUs >= 0L && rel <= rec.lastWrittenPtsUs) {
                rec.lastWrittenPtsUs + 1L
            } else {
                rel.coerceAtLeast(0L)
            }
        }

        val sampleInfo = MediaCodec.BufferInfo().apply {
            offset = 0
            size = data.size
            presentationTimeUs = normalizedPts
            flags = if (isKeyFrame) MediaCodec.BUFFER_FLAG_KEY_FRAME else (codecFlags and MediaCodec.BUFFER_FLAG_END_OF_STREAM)
        }

        try {
            rec.muxer?.writeSampleData(rec.videoTrackIndex, ByteBuffer.wrap(data), sampleInfo)
            rec.framesWritten++
            rec.approxBytesWritten += data.size.toLong()
            rec.lastWrittenPtsUs = normalizedPts
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "MediaMuxer writeSampleData failed: ${e.message}")
            failAndClearRecording(rec, "写入 MP4 视频帧失败: ${e.message}")
            return
        }

        checkRecordingStopConditions()
    }

    private fun checkRecordingStopConditions() {
        val rec = activeRecording ?: return
        val now = System.currentTimeMillis()
        val elapsedSec = ((now - rec.startedWallMs) / 1000L).toInt().coerceAtLeast(0)
        val maxSec = minOf(rec.spec.durationSec, ProjectionProtocol.MAX_RECORDING_DURATION_SEC)

        if (rec.stopRequested ||
            elapsedSec >= maxSec ||
            rec.approxBytesWritten >= ProjectionProtocol.MAX_RECORDING_FILE_BYTES
        ) {
            val reason = when {
                rec.stopRequested -> "manual_stop"
                rec.approxBytesWritten >= ProjectionProtocol.MAX_RECORDING_FILE_BYTES -> "max_size_50mb"
                else -> "target_duration_reached"
            }
            RingLogBuffer.i(
                "Projection",
                "Stopping recording ${rec.spec.recordingUid} (reason=$reason, elapsed=${elapsedSec}s, bytes=${rec.approxBytesWritten})"
            )
            finalizeActiveRecordingIfAny(reason)
            return
        }

        // Periodic status update every 3 seconds
        if (now - rec.lastProgressReportMs >= 3_000L) {
            rec.lastProgressReportMs = now
            RecordingUploader.reportStatus(
                context = applicationContext,
                payload = ProjectionProtocol.buildRecordStatusJson(
                    recordingUid = rec.spec.recordingUid,
                    status = "recording",
                    durationSec = elapsedSec,
                    targetDurationSec = rec.spec.durationSec,
                    fileSize = rec.approxBytesWritten,
                    width = currentVideoW,
                    height = currentVideoH,
                    bitrateKbps = currentBitrateBps / 1000
                )
            )
        }
    }

    private fun finalizeActiveRecordingIfAny(reason: String) {
        val rec = synchronized(stateLock) {
            val r = activeRecording
            activeRecording = null
            r
        } ?: return

        val muxer = rec.muxer
        rec.muxer = null
        var muxStopOk = false

        if (muxer != null) {
            if (rec.muxerStarted && rec.framesWritten > 0) {
                try {
                    muxer.stop()
                    muxStopOk = true
                } catch (e: Exception) {
                    RingLogBuffer.e("Projection", "MediaMuxer.stop() failed: ${e.message}")
                }
            }
            try {
                muxer.release()
            } catch (_: Exception) {
            }
        }

        val fileReady = muxStopOk && rec.tempFile.exists() && rec.tempFile.length() > 512L
        if (!fileReady) {
            try { rec.tempFile.delete() } catch (_: Exception) {}
            RecordingUploader.reportStatus(
                context = applicationContext,
                payload = ProjectionProtocol.buildRecordStatusJson(
                    recordingUid = rec.spec.recordingUid,
                    status = "failed",
                    targetDurationSec = rec.spec.durationSec,
                    error = if (rec.framesWritten == 0) "未采集到有效视频关键帧，录屏失败" else "MP4 封装失败 ($reason)"
                )
            )
        } else {
            val ptsDurSec = if (rec.lastWrittenPtsUs > 0L) (rec.lastWrittenPtsUs / 1_000_000L).toInt() else 0
            val wallDurSec = ((System.currentTimeMillis() - rec.startedWallMs) / 1000L).toInt()
            val finalDurSec = maxOf(ptsDurSec, wallDurSec, 1).coerceAtMost(ProjectionProtocol.MAX_RECORDING_DURATION_SEC)
            RecordingUploader.enqueueUploadAndDelete(
                context = applicationContext,
                tempFile = rec.tempFile,
                meta = RecordingUploader.UploadMeta(
                    recordingUid = rec.spec.recordingUid,
                    durationSec = finalDurSec,
                    targetDurationSec = rec.spec.durationSec,
                    width = currentVideoW,
                    height = currentVideoH,
                    bitrateKbps = currentBitrateBps / 1000
                )
            )
        }

        updateNotificationText()
        if (liveStreaming) {
            emitCurrentProjState(message = "后台录屏已结束并开始回传")
        }
    }

    private fun failAndClearRecording(rec: RecordingSession, errorMsg: String) {
        synchronized(stateLock) {
            if (activeRecording === rec) {
                activeRecording = null
            }
        }
        try { rec.muxer?.release() } catch (_: Exception) {}
        rec.muxer = null
        try { rec.tempFile.delete() } catch (_: Exception) {}
        RecordingUploader.reportStatus(
            context = applicationContext,
            payload = ProjectionProtocol.buildRecordStatusJson(
                recordingUid = rec.spec.recordingUid,
                status = "failed",
                targetDurationSec = rec.spec.durationSec,
                error = errorMsg
            )
        )
    }

    /**
     * Smoothly reconfigures the H.264 encoder for display rotation or resolution/bitrate changes
     * while strictly REUSING the existing [VirtualDisplay] (`vd.surface = null` -> recreate
     * `MediaCodec` + `Surface` -> `vd.resize(...)` -> `vd.surface = newSurface`).
     *
     * Android 14/15 (`targetSdk = 35`) forbids calling `MediaProjection.createVirtualDisplay()`
     * more than once on the same `MediaProjection` token (throws `SecurityException`).
     */
    private fun rebuildEncoderForReconfigure(spec: ProjectionProtocol.StreamSpec): Boolean {
        val vd = synchronized(codecLock) { virtualDisplay } ?: return false
        val (sw, sh) = queryScreenSize()
        val aligned = ProjectionProtocol.computeAlignedVideoSize(sw, sh, spec.maxWidth, alignment = 16)
        val densityDpi = resources.displayMetrics.densityDpi.coerceIn(120, 640)
        val nextFps = spec.maxFps.coerceIn(ProjectionProtocol.MIN_FPS, ProjectionProtocol.MAX_FPS)
        val nextBitrate = spec.bitrateBps.coerceIn(ProjectionProtocol.MIN_BITRATE_BPS, ProjectionProtocol.MAX_BITRATE_BPS)

        // Detach surface from existing VirtualDisplay FIRST, then release ONLY old MediaCodec & Surface
        synchronized(codecLock) {
            try { vd.surface = null } catch (_: Exception) {}
            try { mediaCodec?.stop() } catch (_: Exception) {}
            try { mediaCodec?.release() } catch (_: Exception) {}
            mediaCodec = null
            try { inputSurface?.release() } catch (_: Exception) {}
            inputSurface = null
        }

        val newCodec = createAndConfigureAvcEncoder(
            width = aligned.width,
            height = aligned.height,
            fps = nextFps,
            bitrateBps = nextBitrate
        ) ?: return false

        var newSurface: Surface? = null
        try {
            newSurface = newCodec.createInputSurface()
            newCodec.start()
            vd.resize(aligned.width, aligned.height, densityDpi)
            vd.surface = newSurface
        } catch (e: Exception) {
            RingLogBuffer.e("Projection", "Reconfigure VirtualDisplay.resize/surface failed: ${e.message}")
            try { vd.surface = null } catch (_: Exception) {}
            try { newCodec.stop() } catch (_: Exception) {}
            try { newCodec.release() } catch (_: Exception) {}
            try { newSurface?.release() } catch (_: Exception) {}
            return false
        }

        synchronized(codecLock) {
            mediaCodec = newCodec
            inputSurface = newSurface
        }
        currentScreenW = sw
        currentScreenH = sh
        currentVideoW = aligned.width
        currentVideoH = aligned.height
        currentFps = nextFps
        currentBitrateBps = nextBitrate
        cachedSpsPps = null
        currentOutputFormat = null
        liveMetaSent = false
        liveConfigSent = false
        liveResetPending.set(false)
        backpressureGate.resetForNewStream()

        RingLogBuffer.i(
            "Projection",
            "Reconfigured H.264 encoder in-place (reused VirtualDisplay): ${currentVideoW}x${currentVideoH} (screen=${sw}x${sh}, fps=$currentFps, bitrate=${currentBitrateBps / 1000}kbps)"
        )
        emitCurrentProjState(message = "投屏参数/画面方向已同步更新")
        return true
    }

    private fun handleProjectionRevoked() {
        encoderRunning = false
        emitCurrentProjState(
            active = false,
            streaming = false,
            recording = false,
            fallback = "webp",
            reason = "projection_revoked",
            message = "系统或用户已终止投屏授权，已回退省流截屏"
        )
    }

    private fun closeCurrentLiveStream(clearStreamingFlag: Boolean) {
        val st: SmuxStream?
        synchronized(liveLock) {
            if (clearStreamingFlag) {
                liveStreaming = false
            }
            st = liveStream
            liveStream = null
        }
        if (st != null) {
            try { st.close() } catch (_: Exception) {}
        }
    }

    private fun releaseEncoderAndVirtualDisplayOnly() {
        synchronized(codecLock) {
            // Strictly release VirtualDisplay BEFORE MediaCodec & Surface to avoid native surface abort
            try { virtualDisplay?.surface = null } catch (_: Exception) {}
            try { virtualDisplay?.release() } catch (_: Exception) {}
            virtualDisplay = null

            try { mediaCodec?.stop() } catch (_: Exception) {}
            try { mediaCodec?.release() } catch (_: Exception) {}
            mediaCodec = null

            try { inputSurface?.release() } catch (_: Exception) {}
            inputSurface = null
        }
    }

    private fun releaseAllResources() {
        releaseEncoderAndVirtualDisplayOnly()
        closeCurrentLiveStream(clearStreamingFlag = true)
        val mp = mediaProjection
        mediaProjection = null
        if (mp != null) {
            try { mp.unregisterCallback(projectionCallback) } catch (_: Exception) {}
            if (!stoppedBySystemCallback) {
                try { mp.stop() } catch (_: Exception) {}
            }
        }
        releaseSessionWakeLock()
    }

    private fun stopAndRelease(reason: String) {
        synchronized(coordinatorLock) {
            serviceStarting = false
        }
        if (!stopping.compareAndSet(false, true)) return
        encoderRunning = false
        RingLogBuffer.i("Projection", "Stopping ScreenProjectionService ($reason)")
        releaseAllResources()
        mainHandler.post {
            try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                    stopForeground(STOP_FOREGROUND_REMOVE)
                } else {
                    @Suppress("DEPRECATION")
                    stopForeground(true)
                }
            } catch (_: Exception) {
            }
            stopSelf()
        }
    }

    private fun failPendingAndStop(reason: String, message: String) {
        val st: ProjectionProtocol.StreamSpec?
        val rec: ProjectionProtocol.RecordSpec?
        synchronized(coordinatorLock) {
            st = pendingStreamSpec
            rec = pendingRecordSpec
            pendingStreamSpec = null
            pendingRecordSpec = null
        }
        reportInitFailure(st, rec, reason, message)
        stopAndRelease(reason)
    }

    private fun reportInitFailure(
        streamSpec: ProjectionProtocol.StreamSpec?,
        recordSpec: ProjectionProtocol.RecordSpec?,
        reason: String,
        message: String
    ) {
        if (streamSpec != null) {
            CoreManageService.getInstance()?.sendProjectionState(
                ProjectionProtocol.buildProjStateJson(
                    active = false,
                    streaming = false,
                    recording = false,
                    fallback = "webp",
                    reason = reason,
                    message = message
                )
            )
        }
        if (recordSpec != null) {
            RecordingUploader.reportStatus(
                context = applicationContext,
                payload = ProjectionProtocol.buildRecordStatusJson(
                    recordingUid = recordSpec.recordingUid,
                    status = "failed",
                    targetDurationSec = recordSpec.durationSec,
                    error = message
                )
            )
        }
    }

    private fun emitCurrentProjState(
        active: Boolean = (liveStreaming || activeRecording != null) && !stopping.get(),
        streaming: Boolean = liveStreaming && !stopping.get(),
        recording: Boolean = activeRecording != null && !stopping.get(),
        fallback: String = "",
        reason: String = "",
        message: String = ""
    ) {
        val recUid = activeRecording?.spec?.recordingUid ?: ""
        CoreManageService.getInstance()?.sendProjectionState(
            ProjectionProtocol.buildProjStateJson(
                active = active,
                streaming = streaming,
                recording = recording,
                recordingUid = recUid,
                width = currentVideoW,
                height = currentVideoH,
                screenWidth = currentScreenW,
                screenHeight = currentScreenH,
                fps = currentFps,
                bitrate = currentBitrateBps,
                fallback = fallback,
                reason = reason,
                message = message
            )
        )
    }

    private fun extractCsdAnnexB(format: MediaFormat): ByteArray? {
        val csd0 = format.getByteBuffer("csd-0")
        val csd1 = format.getByteBuffer("csd-1")
        if (csd0 == null && csd1 == null) return null
        val len0 = csd0?.remaining() ?: 0
        val len1 = csd1?.remaining() ?: 0
        if (len0 + len1 <= 0) return null
        val out = ByteArray(len0 + len1)
        if (csd0 != null && len0 > 0) {
            val dup0 = csd0.duplicate()
            dup0.get(out, 0, len0)
        }
        if (csd1 != null && len1 > 0) {
            val dup1 = csd1.duplicate()
            dup1.get(out, len0, len1)
        }
        return out
    }

    private fun queryScreenSize(): Pair<Int, Int> {
        return try {
            val wm = getSystemService(Context.WINDOW_SERVICE) as WindowManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val b = wm.maximumWindowMetrics.bounds
                Pair(b.width().coerceAtLeast(360), b.height().coerceAtLeast(360))
            } else {
                val dm = DisplayMetrics()
                @Suppress("DEPRECATION")
                wm.defaultDisplay.getRealMetrics(dm)
                Pair(dm.widthPixels.coerceAtLeast(360), dm.heightPixels.coerceAtLeast(360))
            }
        } catch (_: Exception) {
            Pair(1080, 2400)
        }
    }

    private fun acquireSessionWakeLock(durationHintMs: Long) {
        try {
            val pm = getSystemService(Context.POWER_SERVICE) as? PowerManager ?: return
            releaseSessionWakeLock()
            @Suppress("DEPRECATION")
            val wl = pm.newWakeLock(
                PowerManager.SCREEN_DIM_WAKE_LOCK or PowerManager.ACQUIRE_CAUSES_WAKEUP,
                "PhoneManager:ProjectionSession"
            )
            wl.setReferenceCounted(false)
            wl.acquire(durationHintMs.coerceIn(30_000L, 10 * 60_000L))
            wakeLock = wl
        } catch (_: Exception) {
        }
    }

    private fun releaseSessionWakeLock() {
        val wl = wakeLock ?: return
        wakeLock = null
        try {
            if (wl.isHeld) wl.release()
        } catch (_: Exception) {
        }
    }

    private fun startProjectionForeground() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val channel = NotificationChannel(
            CHANNEL_ID,
            "远程高清投屏与录屏",
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            setShowBadge(false)
            enableLights(false)
            enableVibration(false)
        }
        nm.createNotificationChannel(channel)

        val notif = buildProjectionNotification()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
        } else {
            startForeground(NOTIF_ID, notif)
        }
    }

    private fun updateNotificationText() {
        if (stopping.get()) return
        try {
            val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            nm.notify(NOTIF_ID, buildProjectionNotification())
        } catch (_: Exception) {
        }
    }

    private fun buildProjectionNotification(): Notification {
        val openIntent = Intent(this, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val pi = PendingIntent.getActivity(
            this,
            NOTIF_ID,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        val statusText = when {
            liveStreaming && activeRecording != null -> "正在进行高清投屏与后台录屏"
            activeRecording != null -> "正在执行远程后台录屏（完成后自动关闭）"
            liveStreaming -> "正在进行免 ADB 高清 H.264 投屏"
            else -> "正在初始化投屏会话..."
        }
        return Notification.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_shield_status)
            .setContentTitle("PhoneManager 远程屏幕服务")
            .setContentText(statusText)
            .setOngoing(true)
            .setContentIntent(pi)
            .build()
    }
}

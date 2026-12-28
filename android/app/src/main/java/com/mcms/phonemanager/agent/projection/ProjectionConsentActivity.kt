package com.mcms.phonemanager.agent.projection

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.media.projection.MediaProjectionConfig
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.view.WindowManager
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.RingLogBuffer

/**
 * Translucent, excluded-from-recents trampoline Activity that requests a one-shot
 * [android.media.projection.MediaProjection] consent token.
 *
 * Features:
 * - Briefly wakes a sleeping screen (`setShowWhenLocked` / `setTurnScreenOn` + bounded `WakeLock`)
 *   so system permission dialog / `PROJECT_MEDIA` grant executes cleanly even while locked/off.
 * - Arms [AgentAccessibilityService.armProjectionAutoConfirm] for 15 seconds ONLY when BOTH
 *   `projection.autoConfirm` remote config AND the request `autoConfirm` flag are enabled.
 * - On Android 14+ (API 34+), requests `MediaProjectionConfig.createConfigForDefaultDisplay()`
 *   so full-screen capture is pre-selected by default.
 * - Strictly finishes itself and disarms accessibility on `RESULT_OK`, `RESULT_CANCELED`,
 *   or 15-second timeout.
 */
class ProjectionConsentActivity : Activity() {

    companion object {
        private const val REQ_CODE_MEDIA_PROJECTION = 4102
        const val EXTRA_AUTO_CONFIRM = "extra_auto_confirm"

        fun createLaunchIntent(context: Context, autoConfirm: Boolean): Intent {
            return Intent(context.applicationContext, ProjectionConsentActivity::class.java).apply {
                addFlags(
                    Intent.FLAG_ACTIVITY_NEW_TASK or
                        Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS or
                        Intent.FLAG_ACTIVITY_NO_ANIMATION
                )
                putExtra(EXTRA_AUTO_CONFIRM, autoConfirm)
            }
        }
    }

    private val mainHandler = Handler(Looper.getMainLooper())
    private var wakeLock: PowerManager.WakeLock? = null
    private var completed = false

    private val timeoutRunnable = Runnable {
        if (!completed) {
            completed = true
            AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
            RingLogBuffer.w("Projection", "MediaProjection consent timed out after ${ProjectionProtocol.CONSENT_TIMEOUT_MS}ms")
            ScreenProjectionService.onConsentFailed(
                context = applicationContext,
                reason = "consent_timeout",
                message = "等待手机端投屏授权超时（15 秒），已自动回退省流截屏"
            )
            finishSilently()
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        ScreenProjectionService.markConsentActivityLaunched()
        maybeWakeScreenForConsent()

        val requestAutoConfirm = intent?.getBooleanExtra(EXTRA_AUTO_CONFIRM, true) ?: true
        val allowAutoConfirm = ProjectionProtocol.shouldEnableAutoConfirm(
            remoteConfigAutoConfirm = AgentConfig.isProjectionAutoConfirmEnabled(this),
            requestAutoConfirm = requestAutoConfirm
        )
        if (allowAutoConfirm) {
            AgentAccessibilityService.getInstance()?.armProjectionAutoConfirm(ProjectionProtocol.CONSENT_TIMEOUT_MS)
        }

        val mpm = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as? MediaProjectionManager
        if (mpm == null) {
            failImmediately("unavailable", "当前设备不支持 MediaProjection 投屏服务")
            return
        }

        val captureIntent = try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                try {
                    mpm.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
                } catch (_: Throwable) {
                    mpm.createScreenCaptureIntent()
                }
            } else {
                mpm.createScreenCaptureIntent()
            }
        } catch (e: Exception) {
            failImmediately("intent_error", "创建投屏授权请求失败: ${e.message}")
            return
        }

        mainHandler.postDelayed(timeoutRunnable, ProjectionProtocol.CONSENT_TIMEOUT_MS)

        try {
            @Suppress("DEPRECATION")
            startActivityForResult(captureIntent, REQ_CODE_MEDIA_PROJECTION)
        } catch (e: Exception) {
            failImmediately("launch_error", "无法弹出投屏授权窗口: ${e.message}")
        }
    }

    @Deprecated("Framework callback required without androidx ActivityResultRegistry")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQ_CODE_MEDIA_PROJECTION) return

        mainHandler.removeCallbacks(timeoutRunnable)
        AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
        if (completed) {
            finishSilently()
            return
        }
        completed = true

        if (resultCode == RESULT_OK && data != null) {
            RingLogBuffer.i("Projection", "MediaProjection consent granted (RESULT_OK)")
            ScreenProjectionService.startWithConsent(applicationContext, resultCode, data)
        } else {
            RingLogBuffer.w("Projection", "MediaProjection consent denied/canceled (resultCode=$resultCode)")
            ScreenProjectionService.onConsentFailed(
                context = applicationContext,
                reason = "consent_denied",
                message = "手机端取消或拒绝了投屏授权，已回退省流截屏"
            )
        }
        finishSilently()
    }

    override fun onDestroy() {
        mainHandler.removeCallbacks(timeoutRunnable)
        releaseWakeLock()
        if (!completed) {
            completed = true
            AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
            ScreenProjectionService.onConsentFailed(
                context = applicationContext,
                reason = "consent_aborted",
                message = "投屏授权流程被中断"
            )
        }
        super.onDestroy()
    }

    private fun maybeWakeScreenForConsent() {
        try {
            val pm = getSystemService(Context.POWER_SERVICE) as? PowerManager ?: return
            if (!pm.isInteractive) {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
                    setShowWhenLocked(true)
                    setTurnScreenOn(true)
                } else {
                    @Suppress("DEPRECATION")
                    window.addFlags(
                        WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
                            WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON
                    )
                }
                @Suppress("DEPRECATION")
                val wl = pm.newWakeLock(
                    PowerManager.SCREEN_BRIGHT_WAKE_LOCK or
                        PowerManager.ACQUIRE_CAUSES_WAKEUP or
                        PowerManager.ON_AFTER_RELEASE,
                    "PhoneManager:ProjectionConsentWake"
                )
                wl.setReferenceCounted(false)
                wl.acquire(ProjectionProtocol.CONSENT_TIMEOUT_MS + 3_000L)
                wakeLock = wl
                RingLogBuffer.i("Projection", "Screen was off; acquired brief wake lock for consent")
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Projection", "Failed waking screen for consent: ${e.message}")
        }
    }

    private fun releaseWakeLock() {
        val wl = wakeLock ?: return
        wakeLock = null
        try {
            if (wl.isHeld) wl.release()
        } catch (_: Exception) {
        }
    }

    private fun failImmediately(reason: String, message: String) {
        mainHandler.removeCallbacks(timeoutRunnable)
        completed = true
        AgentAccessibilityService.getInstance()?.disarmProjectionAutoConfirm()
        ScreenProjectionService.onConsentFailed(applicationContext, reason, message)
        finishSilently()
    }

    private fun finishSilently() {
        finish()
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            @Suppress("DEPRECATION")
            overridePendingTransition(0, 0)
        }
    }
}

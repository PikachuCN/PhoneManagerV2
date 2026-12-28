package com.mcms.phonemanager.agent.core

import android.app.AlarmManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.PowerManager
import android.os.SystemClock

/**
 * Layer 4 Keep-Alive: Doze-piercing [AlarmManager.setAndAllowWhileIdle] watchdog receiver.
 *
 * Uses an adaptive interval:
 * - Screen OFF: **3 minutes** to quickly detect half-open dead connections in Doze/deep sleep.
 * - Screen ON : **10 minutes** to stay power-efficient while interactive.
 *
 * On each trigger, delivers [CoreManageService.ACTION_WATCHDOG_TICK] so the service proactively
 * probes the Smux v2 tunnel and reconnects immediately if half-open.
 */
class WakeupAlarmReceiver : BroadcastReceiver() {

    companion object {
        private const val ACTION_WAKEUP = "com.mcms.phonemanager.agent.ACTION_KEEPALIVE_WAKEUP"
        private const val REQUEST_CODE = 20042

        const val SCREEN_OFF_INTERVAL_MS = 3L * 60_000L // 3 minutes
        const val SCREEN_ON_INTERVAL_MS = 10L * 60_000L // 10 minutes

        fun resolveIntervalMs(context: Context): Long {
            val interactive = try {
                val pm = context.applicationContext.getSystemService(Context.POWER_SERVICE) as? PowerManager
                pm?.isInteractive ?: true
            } catch (_: Exception) {
                true
            }
            return if (interactive) SCREEN_ON_INTERVAL_MS else SCREEN_OFF_INTERVAL_MS
        }

        fun scheduleForScreenState(context: Context, screenInteractive: Boolean) {
            val interval = if (screenInteractive) SCREEN_ON_INTERVAL_MS else SCREEN_OFF_INTERVAL_MS
            scheduleNext(context, interval)
        }

        fun scheduleNext(context: Context, intervalMs: Long = resolveIntervalMs(context)) {
            try {
                val appCtx = context.applicationContext
                val am = appCtx.getSystemService(Context.ALARM_SERVICE) as? AlarmManager ?: return
                val intent = Intent(appCtx, WakeupAlarmReceiver::class.java).apply {
                    action = ACTION_WAKEUP
                }
                val pi = PendingIntent.getBroadcast(
                    appCtx,
                    REQUEST_CODE,
                    intent,
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
                )
                val triggerAt = SystemClock.elapsedRealtime() + intervalMs.coerceAtLeast(60_000L)
                am.setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, triggerAt, pi)
            } catch (_: Exception) {
            }
        }
    }

    override fun onReceive(context: Context, intent: Intent?) {
        scheduleNext(context)
        try {
            if (AgentConfig.getServerUrl(context).isNotBlank()) {
                CoreManageService.sendWatchdogTick(context)
            }
        } catch (_: Exception) {
        }
    }
}

package com.mcms.phonemanager.agent.core

import android.app.AlarmManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.SystemClock

/**
 * Layer 4 Keep-Alive: Doze-piercing [AlarmManager.setAndAllowWhileIdle] watchdog receiver.
 */
class WakeupAlarmReceiver : BroadcastReceiver() {

    companion object {
        private const val ACTION_WAKEUP = "com.mcms.phonemanager.agent.ACTION_KEEPALIVE_WAKEUP"
        private const val REQUEST_CODE = 20042
        private const val INTERVAL_MS = 10L * 60_000L // 10 minutes

        fun scheduleNext(context: Context, intervalMs: Long = INTERVAL_MS) {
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
                CoreManageService.start(context)
            }
        } catch (_: Exception) {
        }
    }
}

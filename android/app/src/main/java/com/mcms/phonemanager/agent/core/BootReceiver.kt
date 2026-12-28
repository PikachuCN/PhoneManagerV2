package com.mcms.phonemanager.agent.core

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Layer 5 Keep-Alive: `directBootAware="true"` boot/upgrade/unlock auto-start receiver.
 *
 * Uses Device Protected Storage via [AgentConfig], allowing startup immediately on
 * `LOCKED_BOOT_COMPLETED` before the user unlocks the screen!
 */
class BootReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent?) {
        val action = intent?.action ?: return
        when (action) {
            Intent.ACTION_LOCKED_BOOT_COMPLETED,
            Intent.ACTION_BOOT_COMPLETED,
            Intent.ACTION_MY_PACKAGE_REPLACED,
            Intent.ACTION_USER_PRESENT,
            "android.intent.action.QUICKBOOT_POWERON",
            "com.htc.intent.action.QUICKBOOT_POWERON" -> {
                RingLogBuffer.i("Boot", "Auto-start trigger: $action")
                AgentConfig.applyBootstrapIfNeeded(context)
                WakeupAlarmReceiver.scheduleNext(context)
                KeepAliveJobService.scheduleAll(context)
                if (AgentConfig.getServerUrls(context).isNotEmpty()) {
                    CoreManageService.start(context)
                }
                if (action == Intent.ACTION_USER_PRESENT) {
                    CoreManageService.notifyScreenInteractiveOrUnlocked()
                }
            }
        }
    }
}

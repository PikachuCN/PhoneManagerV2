package com.mcms.phonemanager.agent.core

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Monitors package install/replace broadcasts to complete pending OTA tasks promptly.
 */
class PackageEventReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent?) {
        val action = intent?.action ?: return
        if (action != Intent.ACTION_PACKAGE_ADDED && action != Intent.ACTION_PACKAGE_REPLACED) return
        val pkg = intent.data?.schemeSpecificPart ?: return
        RingLogBuffer.i("PkgEvent", "$action: $pkg")
        CoreManageService.notifyPackageInstalled(pkg)
    }
}

package com.mcms.phonemanager.agent.core

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Static explicit [BroadcastReceiver] for `PackageInstaller.Session.commit(...)` callbacks.
 *
 * Android 14 / 15 (`targetSdk = 35`) strictly rejects creating a `PendingIntent.FLAG_MUTABLE`
 * with an implicit `Intent`. Using an explicit component targeting this non-exported static
 * receiver satisfies Android 14/15 security checks while allowing the system PackageInstaller
 * to populate `EXTRA_STATUS`, `EXTRA_STATUS_MESSAGE`, and `Intent.EXTRA_INTENT`.
 */
class OtaInstallResultReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent?) {
        if (intent == null) return
        CoreManageService.handleOtaInstallResult(context.applicationContext ?: context, intent)
    }
}

package com.mcms.phonemanager.agent.core

import android.content.BroadcastReceiver
import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager

/**
 * Read-only ContentProvider for USB WebADB provisioning alignment:
 *
 * `adb shell content query --uri content://com.mcms.phonemanager.agent.provisioning/device`
 * Returns columns: `uuid`, `package`, `version`, `versionCode`, `enrolled`, `enterpriseMode`, `serverUrl`.
 */
class ProvisioningProvider : ContentProvider() {

    companion object {
        const val AUTHORITY = "com.mcms.phonemanager.agent.provisioning"
    }

    override fun onCreate(): Boolean = true

    override fun query(
        uri: Uri,
        projection: Array<out String>?,
        selection: String?,
        selectionArgs: Array<out String>?,
        sortOrder: String?
    ): Cursor? {
        val ctx = context ?: return null
        val cols = arrayOf(
            "uuid",
            "package",
            "version",
            "versionCode",
            "enrolled",
            "enterpriseMode",
            "serverUrl"
        )
        val cursor = MatrixCursor(cols, 1)
        cursor.addRow(
            arrayOf(
                AgentConfig.getDeviceUuid(ctx),
                ctx.packageName,
                DeviceInfoCollector.getAgentVersionName(ctx),
                DeviceInfoCollector.getAgentVersionCode(ctx),
                if (AgentConfig.isEnrolled(ctx)) 1 else 0,
                if (EnterprisePolicyManager.isDeviceOwner(ctx)) 1 else 0,
                AgentConfig.getServerUrl(ctx)
            )
        )
        return cursor
    }

    override fun getType(uri: Uri): String = "vnd.android.cursor.dir/vnd.mcms.phonemanager.device"
    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int = 0
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int = 0
}

/**
 * BroadcastReceiver for silent USB WebADB configuration injection:
 *
 * `adb shell am broadcast -a com.mcms.phonemanager.agent.ACTION_PROVISION \
 *   -n com.mcms.phonemanager.agent/.core.ProvisioningReceiver \
 *   --es serverUrl "https://pm.example.com" \
 *   --es enrollmentToken "YOUR_TOKEN"`
 */
class ProvisioningReceiver : BroadcastReceiver() {

    companion object {
        const val ACTION_PROVISION = "com.mcms.phonemanager.agent.ACTION_PROVISION"
    }

    override fun onReceive(context: Context, intent: Intent?) {
        if (intent?.action != ACTION_PROVISION) return
        val serverUrl = intent.getStringExtra("serverUrl")
            ?: intent.getStringExtra("server_url")
            ?: ""
        val token = intent.getStringExtra("enrollmentToken")
            ?: intent.getStringExtra("enrollment_token")
            ?: ""
        val secret = intent.getStringExtra("deviceSecret") ?: ""
        val deviceName = intent.getStringExtra("deviceName") ?: ""

        if (serverUrl.isBlank()) {
            RingLogBuffer.w("Provision", "ACTION_PROVISION ignored: empty serverUrl")
            return
        }

        AgentConfig.setServerUrl(context, serverUrl)
        if (deviceName.isNotBlank()) {
            AgentConfig.updateDeviceMeta(context, deviceName = deviceName)
        }
        if (secret.isNotBlank()) {
            AgentConfig.saveEnrollment(context, serverUrl, secret, deviceName = deviceName)
        } else if (token.isNotBlank()) {
            // Fresh token injected via USB WebADB -> clear old secret and re-enroll cleanly
            AgentConfig.clearEnrollment(context)
            AgentConfig.setServerUrl(context, serverUrl)
            AgentConfig.setEnrollmentToken(context, token)
        }

        RingLogBuffer.i("Provision", "Injected USB provisioning config (serverUrl=$serverUrl)")
        CoreManageService.start(context, triggerEnroll = true)
    }
}

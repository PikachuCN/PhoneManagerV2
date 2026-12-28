package com.mcms.phonemanager.agent.enterprise

import android.app.admin.DeviceAdminReceiver
import android.app.admin.DevicePolicyManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.PersistableBundle
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.CoreManageService
import com.mcms.phonemanager.agent.core.RingLogBuffer
import com.mcms.phonemanager.agent.core.ServerEndpointSelector
import com.mcms.phonemanager.agent.ui.MainActivity

/**
 * DeviceAdminReceiver handling BOTH:
 * 1. USB WebADB activation (`adb shell dpm set-device-owner com.mcms.phonemanager.agent/.enterprise.EnterpriseAdminReceiver`)
 * 2. Zero-Touch Android Enterprise QR Provisioning (`onProfileProvisioningComplete` receiving
 *    `EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE` with `serverUrl` and `enrollmentToken`).
 */
class EnterpriseAdminReceiver : DeviceAdminReceiver() {

    override fun onEnabled(context: Context, intent: Intent) {
        super.onEnabled(context, intent)
        RingLogBuffer.i("Enterprise", "EnterpriseAdminReceiver enabled (isDO=${EnterprisePolicyManager.isDeviceOwner(context)})")
        if (EnterprisePolicyManager.isDeviceOwner(context)) {
            EnterprisePolicyManager.applyPostProvisioningDefaults(context)
        }
    }

    override fun onDisabled(context: Context, intent: Intent) {
        super.onDisabled(context, intent)
        RingLogBuffer.w("Enterprise", "EnterpriseAdminReceiver disabled")
    }

    override fun onProfileProvisioningComplete(context: Context, intent: Intent) {
        super.onProfileProvisioningComplete(context, intent)
        RingLogBuffer.i("Enterprise", "Android Enterprise QR Provisioning complete")

        val extrasBundle = extractAdminExtras(intent)
        applyProvisioningExtras(context, extrasBundle)

        EnterprisePolicyManager.applyPostProvisioningDefaults(context)
        CoreManageService.start(context, triggerEnroll = true)

        try {
            val launch = Intent(context, MainActivity::class.java).apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            }
            context.startActivity(launch)
        } catch (_: Exception) {
        }
    }

    companion object {
        @Suppress("DEPRECATION")
        fun extractAdminExtras(intent: Intent?): PersistableBundle? {
            if (intent == null) return null
            return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableExtra(
                    DevicePolicyManager.EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE,
                    PersistableBundle::class.java
                )
            } else {
                intent.getParcelableExtra(DevicePolicyManager.EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE)
            }
        }

        fun applyProvisioningExtras(context: Context, bundle: PersistableBundle?): Boolean {
            if (bundle == null) return false
            val rawServerUrls = bundle.getString("serverUrls")
                ?: bundle.getString("server_urls")
                ?: ""
            val serverUrl = bundle.getString("serverUrl")
                ?: bundle.getString("server_url")
                ?: ""
            val enrollmentToken = bundle.getString("enrollmentToken")
                ?: bundle.getString("enrollment_token")
                ?: ""
            val deviceName = bundle.getString("deviceName") ?: ""
            val preferLan: Boolean? = if (bundle.containsKey("preferLan")) {
                val raw = bundle.getString("preferLan")
                if (raw != null) {
                    !raw.trim().equals("false", ignoreCase = true) && raw.trim() != "0"
                } else {
                    bundle.getBoolean("preferLan", true)
                }
            } else {
                null
            }

            val combinedUrls = ServerEndpointSelector.parseServerUrls(
                listOf(rawServerUrls, serverUrl).filter { it.isNotBlank() }.joinToString("\n")
            )

            var changed = false
            if (combinedUrls.isNotEmpty()) {
                AgentConfig.setServerUrls(context, combinedUrls, preferLan)
                changed = true
            }
            if (enrollmentToken.isNotBlank()) {
                AgentConfig.setEnrollmentToken(context, enrollmentToken)
                changed = true
            }
            if (deviceName.isNotBlank()) {
                AgentConfig.updateDeviceMeta(context, deviceName = deviceName)
            }
            if (changed) {
                RingLogBuffer.i(
                    "Enterprise",
                    "Injected Enterprise QR config (urls=${combinedUrls.size}, primary=${combinedUrls.firstOrNull().orEmpty()})"
                )
            }
            return changed
        }
    }
}

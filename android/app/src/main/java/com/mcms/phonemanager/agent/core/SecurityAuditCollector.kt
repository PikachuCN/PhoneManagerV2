package com.mcms.phonemanager.agent.core

import android.app.KeyguardManager
import android.app.admin.DevicePolicyManager
import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import android.provider.Settings
import java.io.File

/**
 * Fast, zero-permission device security compliance audit collector.
 */
object SecurityAuditCollector {

    data class AuditSnapshot(
        val vpnActive: Boolean,
        val adbEnabled: Boolean,
        val devOptionsEnabled: Boolean,
        val screenLockSecure: Boolean,
        val rootLikely: Boolean,
        val isDeviceOwner: Boolean
    )

    fun collect(context: Context): AuditSnapshot = AuditSnapshot(
        vpnActive = isVpnActive(context),
        adbEnabled = isAdbEnabled(context),
        devOptionsEnabled = isDevOptionsEnabled(context),
        screenLockSecure = isScreenLockSecure(context),
        rootLikely = isRootLikely(),
        isDeviceOwner = isDeviceOwner(context)
    )

    private fun isVpnActive(context: Context): Boolean {
        return try {
            val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            @Suppress("DEPRECATION")
            cm.allNetworks.any { net ->
                val caps = cm.getNetworkCapabilities(net)
                caps != null && caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)
            }
        } catch (_: Exception) {
            false
        }
    }

    private fun isAdbEnabled(context: Context): Boolean {
        return try {
            Settings.Global.getInt(context.contentResolver, Settings.Global.ADB_ENABLED, 0) == 1
        } catch (_: Exception) {
            false
        }
    }

    private fun isDevOptionsEnabled(context: Context): Boolean {
        return try {
            Settings.Global.getInt(
                context.contentResolver,
                Settings.Global.DEVELOPMENT_SETTINGS_ENABLED,
                0
            ) == 1
        } catch (_: Exception) {
            false
        }
    }

    private fun isScreenLockSecure(context: Context): Boolean {
        return try {
            val km = context.getSystemService(Context.KEYGUARD_SERVICE) as KeyguardManager
            km.isDeviceSecure
        } catch (_: Exception) {
            false
        }
    }

    private fun isRootLikely(): Boolean {
        return try {
            val tags = Build.TAGS
            if (tags != null && tags.contains("test-keys")) return true
            val suPaths = arrayOf(
                "/system/bin/su",
                "/system/xbin/su",
                "/sbin/su",
                "/system/app/Superuser.apk",
                "/su/bin/su",
                "/data/local/xbin/su",
                "/data/local/bin/su",
                "/vendor/bin/su"
            )
            suPaths.any { File(it).exists() }
        } catch (_: Exception) {
            false
        }
    }

    fun isDeviceOwner(context: Context): Boolean {
        return try {
            val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
            dpm.isDeviceOwnerApp(context.packageName)
        } catch (_: Exception) {
            false
        }
    }
}

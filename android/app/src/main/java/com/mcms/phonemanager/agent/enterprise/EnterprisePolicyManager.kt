package com.mcms.phonemanager.agent.enterprise

import android.Manifest
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.os.Build
import android.os.UserManager
import android.provider.Settings
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.RingLogBuffer
import org.json.JSONObject

/**
 * Optional Enterprise Mode (Android Enterprise Device Owner) controller.
 *
 * Works seamlessly in dual-mode:
 * - Standard Mode: `isDeviceOwner == false`, all enterprise mutations cleanly report unsupported.
 * - Enterprise Mode (Device Owner via QR Provisioning or USB `dpm set-device-owner`):
 *   auto-grants runtime permissions, enforces anti-uninstall / kiosk / compliance policies,
 *   and enables 100% silent `PackageInstaller.Session` OTA upgrades.
 */
object EnterprisePolicyManager {

    fun adminComponent(context: Context): ComponentName =
        ComponentName(context.applicationContext, EnterpriseAdminReceiver::class.java)

    fun isDeviceOwner(context: Context): Boolean {
        return try {
            val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
            dpm.isDeviceOwnerApp(context.packageName)
        } catch (_: Exception) {
            false
        }
    }

    /** Called immediately after QR Provisioning or `dpm set-device-owner` activation. */
    fun applyPostProvisioningDefaults(context: Context) {
        if (!isDeviceOwner(context)) return
        autoGrantRuntimePermissions(context)
        ensureAgentImePermitted(context)
        try {
            val savedJson = AgentConfig.getEnterprisePolicyJson(context)
            val parsed = JSONObject(savedJson)
            if (parsed.length() > 0) {
                applyPolicy(context, parsed)
            } else {
                // Default enterprise safety: block accidental uninstall of the management agent
                val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
                dpm.setUninstallBlocked(adminComponent(context), context.packageName, true)
                RingLogBuffer.i("Enterprise", "Device Owner defaults applied (uninstallBlocked=true)")
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Enterprise", "Post-provisioning default policy error: ${e.message}")
        }
    }

    /**
     * Ensures our Agent package is never excluded when a Device Owner restricts permitted
     * input methods (`null` means all IMEs are permitted and is left untouched).
     */
    fun ensureAgentImePermitted(context: Context) {
        if (!isDeviceOwner(context)) return
        try {
            val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
            val admin = adminComponent(context)
            val permitted = dpm.getPermittedInputMethods(admin)
            if (permitted != null && !permitted.contains(context.packageName)) {
                val updated = ArrayList<String>(permitted.size + 1).apply {
                    addAll(permitted)
                    add(context.packageName)
                }
                dpm.setPermittedInputMethods(admin, updated)
                RingLogBuffer.i("Enterprise", "Included ${context.packageName} in permitted input methods")
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Enterprise", "ensureAgentImePermitted error: ${e.message}")
        }
    }

    /** Silently grants required runtime permissions when running as Device Owner. */
    fun autoGrantRuntimePermissions(context: Context): Int {
        if (!isDeviceOwner(context)) return 0
        val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
        val admin = adminComponent(context)
        val pkg = context.packageName

        val permissions = mutableListOf(
            Manifest.permission.READ_PHONE_STATE,
            Manifest.permission.ACCESS_FINE_LOCATION,
            Manifest.permission.ACCESS_COARSE_LOCATION
        )
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            permissions.add(Manifest.permission.ACCESS_BACKGROUND_LOCATION)
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            permissions.add(Manifest.permission.POST_NOTIFICATIONS)
        }

        var grantedCount = 0
        for (perm in permissions) {
            try {
                val ok = dpm.setPermissionGrantState(
                    admin,
                    pkg,
                    perm,
                    DevicePolicyManager.PERMISSION_GRANT_STATE_GRANTED
                )
                if (ok) grantedCount++
            } catch (e: Exception) {
                RingLogBuffer.w("Enterprise", "autoGrant $perm failed: ${e.message}")
            }
        }
        RingLogBuffer.i("Enterprise", "Auto-granted $grantedCount/${permissions.size} runtime permissions")
        return grantedCount
    }

    /**
     * Applies remote-pushed enterprise compliance policies.
     * Supported keys:
     * - `uninstallBlocked`: Boolean
     * - `disallowFactoryReset`: Boolean
     * - `disallowInstallUnknownSources`: Boolean
     * - `disallowAppsControl`: Boolean
     * - `stayOnWhilePluggedIn`: Boolean
     * - `statusBarDisabled`: Boolean
     * - `lockNow`: Boolean (one-shot action)
     */
    fun applyPolicy(context: Context, policy: JSONObject): JSONObject {
        val result = JSONObject()
        if (!isDeviceOwner(context)) {
            result.put("applied", false)
            result.put("reason", "Device is not in Enterprise (Device Owner) mode")
            return result
        }

        val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
        val admin = adminComponent(context)
        val errors = mutableListOf<String>()

        fun applyRestriction(key: String, restriction: String) {
            if (!policy.has(key)) return
            val enabled = policy.optBoolean(key, false)
            try {
                if (enabled) dpm.addUserRestriction(admin, restriction)
                else dpm.clearUserRestriction(admin, restriction)
            } catch (e: Exception) {
                errors.add("$key: ${e.message}")
            }
        }

        if (policy.has("uninstallBlocked")) {
            try {
                dpm.setUninstallBlocked(admin, context.packageName, policy.optBoolean("uninstallBlocked", false))
            } catch (e: Exception) {
                errors.add("uninstallBlocked: ${e.message}")
            }
        }

        applyRestriction("disallowFactoryReset", UserManager.DISALLOW_FACTORY_RESET)
        applyRestriction("disallowAppsControl", UserManager.DISALLOW_APPS_CONTROL)
        if (policy.has("disallowInstallUnknownSources")) {
            val restriction = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES_GLOBALLY
            } else {
                UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES
            }
            applyRestriction("disallowInstallUnknownSources", restriction)
        }

        if (policy.has("stayOnWhilePluggedIn")) {
            try {
                val stayOn = policy.optBoolean("stayOnWhilePluggedIn", false)
                dpm.setGlobalSetting(
                    admin,
                    Settings.Global.STAY_ON_WHILE_PLUGGED_IN,
                    if (stayOn) "7" else "0" // 7 = AC | USB | WIRELESS
                )
            } catch (e: Exception) {
                errors.add("stayOnWhilePluggedIn: ${e.message}")
            }
        }

        if (policy.has("statusBarDisabled")) {
            try {
                dpm.setStatusBarDisabled(admin, policy.optBoolean("statusBarDisabled", false))
            } catch (e: Exception) {
                errors.add("statusBarDisabled: ${e.message}")
            }
        }

        if (policy.has("permittedInputMethods")) {
            try {
                val arr = policy.optJSONArray("permittedInputMethods")
                if (arr == null) {
                    dpm.setPermittedInputMethods(admin, null)
                } else {
                    val allowed = LinkedHashSet<String>()
                    for (i in 0 until arr.length()) {
                        val pkg = arr.optString(i, "").trim()
                        if (pkg.isNotEmpty()) allowed.add(pkg)
                    }
                    allowed.add(context.packageName)
                    dpm.setPermittedInputMethods(admin, allowed.toList())
                }
            } catch (e: Exception) {
                errors.add("permittedInputMethods: ${e.message}")
            }
        } else {
            ensureAgentImePermitted(context)
        }

        // Persist durable policy fields (excluding one-shot lockNow)
        val persisted = JSONObject(policy.toString())
        persisted.remove("lockNow")
        AgentConfig.setEnterprisePolicyJson(context, persisted.toString())

        if (policy.optBoolean("lockNow", false)) {
            try {
                dpm.lockNow()
            } catch (e: Exception) {
                errors.add("lockNow: ${e.message}")
            }
        }

        RingLogBuffer.i("Enterprise", "Applied enterprise policy (errors=${errors.size})")
        result.put("applied", errors.isEmpty())
        if (errors.isNotEmpty()) {
            result.put("errors", errors.joinToString("; "))
        }
        result.put("snapshot", getCurrentPolicySnapshot(context))
        return result
    }

    fun lockNow(context: Context): Boolean {
        if (!isDeviceOwner(context)) return false
        return try {
            val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
            dpm.lockNow()
            true
        } catch (_: Exception) {
            false
        }
    }

    fun getCurrentPolicySnapshot(context: Context): JSONObject {
        val obj = JSONObject()
        val isDo = isDeviceOwner(context)
        obj.put("isDeviceOwner", isDo)
        if (!isDo) return obj
        try {
            val dpm = context.getSystemService(Context.DEVICE_POLICY_SERVICE) as DevicePolicyManager
            val admin = adminComponent(context)
            obj.put("uninstallBlocked", dpm.isUninstallBlocked(admin, context.packageName))
            val restrictions = dpm.getUserRestrictions(admin)
            obj.put("disallowFactoryReset", restrictions.getBoolean(UserManager.DISALLOW_FACTORY_RESET, false))
            obj.put("disallowAppsControl", restrictions.getBoolean(UserManager.DISALLOW_APPS_CONTROL, false))
            val unknownKey = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES_GLOBALLY
            } else {
                UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES
            }
            obj.put("disallowInstallUnknownSources", restrictions.getBoolean(unknownKey, false))
            val stayOn = try {
                Settings.Global.getInt(context.contentResolver, Settings.Global.STAY_ON_WHILE_PLUGGED_IN, 0) > 0
            } catch (_: Exception) {
                false
            }
            obj.put("stayOnWhilePluggedIn", stayOn)
        } catch (_: Exception) {
        }
        return obj
    }
}

package com.mcms.phonemanager.agent.core

import android.content.Context
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.os.Build
import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest

/**
 * Hash-first installed package collector.
 *
 * - [computeHash] enumerates only packageName + versionCode (no resource label loading) -> very fast.
 * - [collectAppsJson] collects full metadata ONLY when server detects hash mismatch or requests refresh.
 */
object PackageListCollector {

    fun computeHash(context: Context): String {
        return try {
            val pm = context.packageManager
            val packages = getInstalledPackagesCompat(pm)
            val lines = packages
                .map { "${it.packageName}:${versionCodeOf(it)}" }
                .sorted()
            val digest = MessageDigest.getInstance("SHA-256")
            digest.update(lines.joinToString("\n").toByteArray(Charsets.UTF_8))
            val bytes = digest.digest()
            val sb = StringBuilder(32)
            for (i in 0 until 16) {
                sb.append(String.format("%02x", bytes[i]))
            }
            sb.toString()
        } catch (e: Exception) {
            RingLogBuffer.w("Apps", "computeHash failed: ${e.message}")
            ""
        }
    }

    fun collectAppsJson(context: Context): JSONArray {
        val arr = JSONArray()
        try {
            val pm = context.packageManager
            val packages = getInstalledPackagesCompat(pm)
            for (pkg in packages) {
                val ai = pkg.applicationInfo
                val label = try {
                    ai?.loadLabel(pm)?.toString() ?: pkg.packageName
                } catch (_: Exception) {
                    pkg.packageName
                }
                val isSystem = ai != null &&
                    (ai.flags and (ApplicationInfo.FLAG_SYSTEM or ApplicationInfo.FLAG_UPDATED_SYSTEM_APP)) != 0
                val obj = JSONObject().apply {
                    put("packageName", pkg.packageName)
                    put("appName", label)
                    put("versionName", pkg.versionName ?: "")
                    put("versionCode", versionCodeOf(pkg))
                    put("isSystem", isSystem)
                    put("firstInstallTime", pkg.firstInstallTime)
                    put("lastUpdateTime", pkg.lastUpdateTime)
                    put("installerPackage", installerOf(pm, pkg.packageName))
                }
                arr.put(obj)
            }
        } catch (e: Exception) {
            RingLogBuffer.w("Apps", "collectAppsJson failed: ${e.message}")
        }
        return arr
    }

    @Suppress("DEPRECATION")
    private fun getInstalledPackagesCompat(pm: PackageManager): List<PackageInfo> {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.getInstalledPackages(PackageManager.PackageInfoFlags.of(0L))
        } else {
            pm.getInstalledPackages(0)
        }
    }

    @Suppress("DEPRECATION")
    fun versionCodeOf(pkg: PackageInfo): Long {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) pkg.longVersionCode
        else pkg.versionCode.toLong()
    }

    @Suppress("DEPRECATION")
    private fun installerOf(pm: PackageManager, packageName: String): String {
        return try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                pm.getInstallSourceInfo(packageName).installingPackageName ?: ""
            } else {
                pm.getInstallerPackageName(packageName) ?: ""
            }
        } catch (_: Exception) {
            ""
        }
    }
}

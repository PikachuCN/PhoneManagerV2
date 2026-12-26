package com.mcms.phonemanager.agent.core

import android.content.Context
import android.content.SharedPreferences
import android.provider.Settings
import com.mcms.phonemanager.agent.BuildConfig
import org.json.JSONObject
import java.util.UUID

/**
 * DirectBoot-safe configuration store using Device Protected Storage (`createDeviceProtectedStorageContext`).
 *
 * Ensures [BootReceiver] (`directBootAware="true"`) can read server URL, device UUID, and
 * per-device `deviceSecret` immediately at `LOCKED_BOOT_COMPLETED` before the user unlocks the phone!
 */
object AgentConfig {

    private const val PREF_CORE = "pm_agent_core_v2"
    private const val PREF_REMOTE = "pm_agent_remote_cfg_v2"

    private const val K_DEVICE_UUID = "device_uuid"
    private const val K_SERVER_URL = "server_url"
    private const val K_ENROLLMENT_TOKEN = "enrollment_token"
    private const val K_DEVICE_SECRET = "device_secret"
    private const val K_DEVICE_ID = "device_id"
    private const val K_DEVICE_NAME = "device_name"
    private const val K_ASSET_CODE = "asset_code"
    private const val K_GROUP_ID = "group_id"
    private const val K_GROUP_NAME = "group_name"
    private const val K_HEARTBEAT_SEQ = "heartbeat_seq"
    private const val K_REMOTE_CFG_HASH = "remote_cfg_hash"
    private const val K_ENTERPRISE_POLICY = "enterprise_policy_json"
    private const val K_PUBLIC_IP = "cached_public_ip"
    private const val K_PUBLIC_IP_AT = "cached_public_ip_at"
    private const val K_PUBLIC_IP_SRC = "cached_public_ip_src"
    private const val K_SILENT_KEEPALIVE = "silent_keepalive_enabled"

    @Volatile
    private var cachedUuid: String? = null

    /** Always return Device Protected Storage context so DirectBoot never crashes. */
    fun deviceContext(context: Context): Context {
        val appCtx = context.applicationContext ?: context
        return if (appCtx.isDeviceProtectedStorage) appCtx
        else appCtx.createDeviceProtectedStorageContext()
    }

    private fun prefs(context: Context): SharedPreferences =
        deviceContext(context).getSharedPreferences(PREF_CORE, Context.MODE_PRIVATE)

    private fun remotePrefs(context: Context): SharedPreferences =
        deviceContext(context).getSharedPreferences(PREF_REMOTE, Context.MODE_PRIVATE)

    fun getDeviceUuid(context: Context): String {
        cachedUuid?.let { return it }
        val sp = prefs(context)
        var uuid = sp.getString(K_DEVICE_UUID, null)
        if (uuid.isNullOrBlank()) {
            val androidId = try {
                Settings.Secure.getString(context.contentResolver, Settings.Secure.ANDROID_ID)
            } catch (_: Exception) {
                null
            }
            uuid = if (!androidId.isNullOrBlank() && androidId != "9774d56d682e549c") {
                "pm2-$androidId"
            } else {
                "pm2-${UUID.randomUUID().toString().replace("-", "").take(16)}"
            }
            sp.edit().putString(K_DEVICE_UUID, uuid).apply()
        }
        cachedUuid = uuid
        return uuid
    }

    fun getServerUrl(context: Context): String {
        val saved = prefs(context).getString(K_SERVER_URL, null)
        if (!saved.isNullOrBlank()) return normalizeUrl(saved)
        return normalizeUrl(BuildConfig.DEFAULT_SERVER_URL)
    }

    fun setServerUrl(context: Context, url: String) {
        prefs(context).edit().putString(K_SERVER_URL, normalizeUrl(url)).apply()
    }

    fun getEnrollmentToken(context: Context): String {
        val saved = prefs(context).getString(K_ENROLLMENT_TOKEN, null)
        if (!saved.isNullOrBlank()) return saved.trim()
        return BuildConfig.DEFAULT_ENROLLMENT_TOKEN.trim()
    }

    fun setEnrollmentToken(context: Context, token: String) {
        prefs(context).edit().putString(K_ENROLLMENT_TOKEN, token.trim()).apply()
    }

    fun getDeviceSecret(context: Context): String =
        prefs(context).getString(K_DEVICE_SECRET, "") ?: ""

    fun isEnrolled(context: Context): Boolean =
        getServerUrl(context).isNotBlank() && getDeviceSecret(context).isNotBlank()

    fun saveEnrollment(
        context: Context,
        serverUrl: String,
        deviceSecret: String,
        deviceId: Long = 0L,
        deviceName: String = "",
        assetCode: String = "",
        groupId: Long = 0L,
        groupName: String = ""
    ) {
        prefs(context).edit().apply {
            if (serverUrl.isNotBlank()) putString(K_SERVER_URL, normalizeUrl(serverUrl))
            putString(K_DEVICE_SECRET, deviceSecret.trim())
            if (deviceId > 0L) putLong(K_DEVICE_ID, deviceId)
            if (deviceName.isNotBlank()) putString(K_DEVICE_NAME, deviceName)
            if (assetCode.isNotBlank()) putString(K_ASSET_CODE, assetCode)
            if (groupId > 0L) putLong(K_GROUP_ID, groupId)
            if (groupName.isNotBlank()) putString(K_GROUP_NAME, groupName)
        }.apply()
    }

    fun updateDeviceMeta(
        context: Context,
        deviceName: String? = null,
        assetCode: String? = null,
        groupName: String? = null
    ) {
        prefs(context).edit().apply {
            if (!deviceName.isNullOrBlank()) putString(K_DEVICE_NAME, deviceName)
            if (!assetCode.isNullOrBlank()) putString(K_ASSET_CODE, assetCode)
            if (!groupName.isNullOrBlank()) putString(K_GROUP_NAME, groupName)
        }.apply()
    }

    fun clearEnrollment(context: Context) {
        prefs(context).edit()
            .remove(K_DEVICE_SECRET)
            .remove(K_ENROLLMENT_TOKEN)
            .remove(K_DEVICE_ID)
            .remove(K_DEVICE_NAME)
            .remove(K_ASSET_CODE)
            .remove(K_GROUP_ID)
            .remove(K_GROUP_NAME)
            .apply()
    }

    fun getDeviceId(context: Context): Long = prefs(context).getLong(K_DEVICE_ID, 0L)
    fun getDeviceName(context: Context): String = prefs(context).getString(K_DEVICE_NAME, "") ?: ""
    fun getAssetCode(context: Context): String = prefs(context).getString(K_ASSET_CODE, "") ?: ""
    fun getGroupName(context: Context): String = prefs(context).getString(K_GROUP_NAME, "") ?: ""

    @Synchronized
    fun nextHeartbeatSeq(context: Context): Long {
        val sp = prefs(context)
        val next = sp.getLong(K_HEARTBEAT_SEQ, 0L) + 1L
        sp.edit().putLong(K_HEARTBEAT_SEQ, next).apply()
        return next
    }

    fun getRemoteConfigHash(context: Context): String =
        prefs(context).getString(K_REMOTE_CFG_HASH, "") ?: ""

    fun saveRemoteConfig(context: Context, hash: String, values: JSONObject) {
        val editor = remotePrefs(context).edit().clear()
        val keys = values.keys()
        while (keys.hasNext()) {
            val k = keys.next()
            val v = values.opt(k)
            if (v != null && v != JSONObject.NULL) {
                editor.putString(k, v.toString())
            }
        }
        editor.apply()
        prefs(context).edit().putString(K_REMOTE_CFG_HASH, hash).apply()
    }

    fun getRemoteString(context: Context, key: String, default: String): String =
        remotePrefs(context).getString(key, null) ?: default

    fun getRemoteLong(context: Context, key: String, default: Long): Long =
        remotePrefs(context).getString(key, null)?.toLongOrNull() ?: default

    fun getRemoteInt(context: Context, key: String, default: Int): Int =
        remotePrefs(context).getString(key, null)?.toIntOrNull() ?: default

    fun getRemoteBool(context: Context, key: String, default: Boolean): Boolean {
        val raw = remotePrefs(context).getString(key, null)?.lowercase() ?: return default
        return when (raw) {
            "true", "1", "yes", "on" -> true
            "false", "0", "no", "off" -> false
            else -> default
        }
    }

    fun isSilentKeepAliveEnabled(context: Context): Boolean {
        val rp = remotePrefs(context)
        val raw = rp.getString("keepalive.silentAudio", null)
            ?: rp.getString("keepalive.silentEnabled", null)
        if (raw != null) {
            return when (raw.lowercase()) {
                "true", "1", "yes", "on" -> true
                "false", "0", "no", "off" -> false
                else -> prefs(context).getBoolean(K_SILENT_KEEPALIVE, false)
            }
        }
        return prefs(context).getBoolean(K_SILENT_KEEPALIVE, false)
    }

    fun setSilentKeepAliveEnabled(context: Context, enabled: Boolean) {
        prefs(context).edit().putBoolean(K_SILENT_KEEPALIVE, enabled).apply()
    }

    fun getEnterprisePolicyJson(context: Context): String =
        prefs(context).getString(K_ENTERPRISE_POLICY, "{}") ?: "{}"

    fun setEnterprisePolicyJson(context: Context, json: String) {
        prefs(context).edit().putString(K_ENTERPRISE_POLICY, json).apply()
    }

    fun saveCachedPublicIp(context: Context, ip: String, source: String) {
        prefs(context).edit()
            .putString(K_PUBLIC_IP, ip)
            .putLong(K_PUBLIC_IP_AT, System.currentTimeMillis())
            .putString(K_PUBLIC_IP_SRC, source)
            .apply()
    }

    data class PublicIpSnapshot(val ip: String, val atMs: Long, val source: String)

    fun getCachedPublicIp(context: Context): PublicIpSnapshot? {
        val sp = prefs(context)
        val ip = sp.getString(K_PUBLIC_IP, null)?.takeIf { it.isNotBlank() } ?: return null
        return PublicIpSnapshot(
            ip = ip,
            atMs = sp.getLong(K_PUBLIC_IP_AT, 0L),
            source = sp.getString(K_PUBLIC_IP_SRC, "") ?: ""
        )
    }

    /** Converts http(s) server URL to ws(s) tunnel URL cleanly. */
    fun buildTunnelWsUrl(serverUrl: String): String {
        val base = normalizeUrl(serverUrl)
        val wsBase = when {
            base.startsWith("https://", ignoreCase = true) -> "wss://" + base.substring(8)
            base.startsWith("http://", ignoreCase = true) -> "ws://" + base.substring(7)
            base.startsWith("wss://", ignoreCase = true) || base.startsWith("ws://", ignoreCase = true) -> base
            else -> "ws://$base"
        }
        return "$wsBase/api/v1/agent/tunnel"
    }

    fun normalizeUrl(raw: String): String {
        val trimmed = raw.trim().trimEnd('/')
        if (trimmed.isEmpty()) return ""
        return if (trimmed.startsWith("http://", ignoreCase = true) ||
            trimmed.startsWith("https://", ignoreCase = true) ||
            trimmed.startsWith("ws://", ignoreCase = true) ||
            trimmed.startsWith("wss://", ignoreCase = true)
        ) {
            trimmed
        } else {
            "http://$trimmed"
        }
    }
}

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
 * Stage 2 Resilience Guarantees:
 * 1. **Upgrade Preservation**: `getServerUrl` resolves `savedServerUrl` -> `lastConnectedServerUrl` ->
 *    `BuildConfig.DEFAULT_SERVER_URL`. Upgrading to a generic GitHub Release APK (`DEFAULT_SERVER_URL=""`)
 *    100% preserves the existing bound server URL and `deviceSecret` with zero disconnection.
 * 2. **Shadow Verified Server Backup & 5-Failure Auto-Fallback**: Whenever the Smux v2 tunnel reaches
 *    `STATE_CONNECTED`, `markServerConnectionVerified` snapshots the working `serverUrl` + `deviceSecret`
 *    into `last_connected_server_url` + `last_connected_device_secret`. If a newly changed server URL
 *    fails 5 consecutive enrollment/tunnel attempts, `recordConnectionFailureAndMaybeFallback` automatically
 *    restores the verified backup server URL and secret so remote devices never become bricked/unreachable.
 */
object AgentConfig {

    private const val PREF_CORE = "pm_agent_core_v2"
    private const val PREF_REMOTE = "pm_agent_remote_cfg_v2"

    const val FALLBACK_FAILURE_THRESHOLD = 5

    internal const val K_DEVICE_UUID = "device_uuid"
    internal const val K_SERVER_URL = "server_url"
    internal const val K_ENROLLMENT_TOKEN = "enrollment_token"
    internal const val K_DEVICE_SECRET = "device_secret"
    internal const val K_BACKUP_SERVER_URL = "last_connected_server_url"
    internal const val K_BACKUP_DEVICE_SECRET = "last_connected_device_secret"
    internal const val K_BACKUP_CONNECTED_AT = "last_connected_at"
    internal const val K_DEVICE_ID = "device_id"
    internal const val K_DEVICE_NAME = "device_name"
    internal const val K_ASSET_CODE = "asset_code"
    internal const val K_GROUP_ID = "group_id"
    internal const val K_GROUP_NAME = "group_name"
    internal const val K_HEARTBEAT_SEQ = "heartbeat_seq"
    internal const val K_REMOTE_CFG_HASH = "remote_cfg_hash"
    internal const val K_ENTERPRISE_POLICY = "enterprise_policy_json"
    internal const val K_PUBLIC_IP = "cached_public_ip"
    internal const val K_PUBLIC_IP_AT = "cached_public_ip_at"
    internal const val K_PUBLIC_IP_SRC = "cached_public_ip_src"
    internal const val K_SILENT_KEEPALIVE = "silent_keepalive_enabled"

    /** Lightweight KV interface so unit tests can exercise real [AgentConfig] logic in pure JVM. */
    internal interface KeyValueStore {
        fun getString(key: String, def: String? = null): String?
        fun putString(key: String, value: String)
        fun getLong(key: String, def: Long = 0L): Long
        fun putLong(key: String, value: Long)
        fun getBoolean(key: String, def: Boolean = false): Boolean
        fun putBoolean(key: String, value: Boolean)
        fun remove(key: String)
        fun clear()
    }

    private class SharedPrefsStore(private val sp: SharedPreferences) : KeyValueStore {
        override fun getString(key: String, def: String?): String? = sp.getString(key, def)
        override fun putString(key: String, value: String) = sp.edit().putString(key, value).apply()
        override fun getLong(key: String, def: Long): Long = sp.getLong(key, def)
        override fun putLong(key: String, value: Long) = sp.edit().putLong(key, value).apply()
        override fun getBoolean(key: String, def: Boolean): Boolean = sp.getBoolean(key, def)
        override fun putBoolean(key: String, value: Boolean) = sp.edit().putBoolean(key, value).apply()
        override fun remove(key: String) = sp.edit().remove(key).apply()
        override fun clear() = sp.edit().clear().apply()
    }

    @Volatile private var cachedUuid: String? = null
    @Volatile internal var testCoreStore: KeyValueStore? = null
    @Volatile internal var testRemoteStore: KeyValueStore? = null
    @Volatile internal var testDefaultServerUrlOverride: String? = null
    @Volatile internal var testDefaultTokenOverride: String? = null

    private val fallbackLock = Any()
    private var consecutiveNewServerFailures = 0

    internal fun resetTestOverrides() {
        testCoreStore = null
        testRemoteStore = null
        testDefaultServerUrlOverride = null
        testDefaultTokenOverride = null
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    /** Always return Device Protected Storage context so DirectBoot never crashes. */
    fun deviceContext(context: Context): Context {
        val appCtx = context.applicationContext ?: context
        return if (appCtx.isDeviceProtectedStorage) appCtx
        else appCtx.createDeviceProtectedStorageContext()
    }

    private fun coreStore(context: Context?): KeyValueStore {
        testCoreStore?.let { return it }
        val ctx = requireNotNull(context) { "Context required when testCoreStore is not set" }
        return SharedPrefsStore(deviceContext(ctx).getSharedPreferences(PREF_CORE, Context.MODE_PRIVATE))
    }

    private fun remoteStore(context: Context?): KeyValueStore {
        testRemoteStore?.let { return it }
        val ctx = requireNotNull(context) { "Context required when testRemoteStore is not set" }
        return SharedPrefsStore(deviceContext(ctx).getSharedPreferences(PREF_REMOTE, Context.MODE_PRIVATE))
    }

    private fun compileDefaultServerUrl(): String =
        testDefaultServerUrlOverride ?: BuildConfig.DEFAULT_SERVER_URL

    private fun compileDefaultEnrollToken(): String =
        testDefaultTokenOverride ?: BuildConfig.DEFAULT_ENROLLMENT_TOKEN

    fun getDeviceUuid(context: Context): String {
        cachedUuid?.let { return it }
        val store = coreStore(context)
        var uuid = store.getString(K_DEVICE_UUID, null)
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
            store.putString(K_DEVICE_UUID, uuid)
        }
        cachedUuid = uuid
        return uuid
    }

    /**
     * Resolves active server URL in strict priority order:
     * 1. Explicitly saved `server_url`
     * 2. Previously verified `last_connected_server_url`
     * 3. Compile-time `BuildConfig.DEFAULT_SERVER_URL`
     */
    fun getServerUrl(context: Context?): String {
        val store = coreStore(context)
        val saved = store.getString(K_SERVER_URL, null)
        if (!saved.isNullOrBlank()) return normalizeUrl(saved)
        val backup = store.getString(K_BACKUP_SERVER_URL, null)
        if (!backup.isNullOrBlank()) return normalizeUrl(backup)
        return normalizeUrl(compileDefaultServerUrl())
    }

    fun setServerUrl(context: Context?, url: String) {
        coreStore(context).putString(K_SERVER_URL, normalizeUrl(url))
    }

    fun getBackupServerUrl(context: Context?): String =
        normalizeUrl(coreStore(context).getString(K_BACKUP_SERVER_URL, "") ?: "")

    fun getBackupDeviceSecret(context: Context?): String =
        (coreStore(context).getString(K_BACKUP_DEVICE_SECRET, "") ?: "").trim()

    fun getBackupConnectedAt(context: Context?): Long =
        coreStore(context).getLong(K_BACKUP_CONNECTED_AT, 0L)

    fun getEnrollmentToken(context: Context?): String {
        val saved = coreStore(context).getString(K_ENROLLMENT_TOKEN, null)
        if (!saved.isNullOrBlank()) return saved.trim()
        return compileDefaultEnrollToken().trim()
    }

    fun setEnrollmentToken(context: Context?, token: String) {
        coreStore(context).putString(K_ENROLLMENT_TOKEN, token.trim())
    }

    fun getDeviceSecret(context: Context?): String =
        (coreStore(context).getString(K_DEVICE_SECRET, "") ?: "").trim()

    fun isEnrolled(context: Context?): Boolean =
        getServerUrl(context).isNotBlank() && getDeviceSecret(context).isNotBlank()

    fun saveEnrollment(
        context: Context?,
        serverUrl: String,
        deviceSecret: String,
        deviceId: Long = 0L,
        deviceName: String = "",
        assetCode: String = "",
        groupId: Long = 0L,
        groupName: String = ""
    ) {
        val store = coreStore(context)
        val cleanUrl = normalizeUrl(serverUrl)
        if (cleanUrl.isNotBlank()) store.putString(K_SERVER_URL, cleanUrl)
        store.putString(K_DEVICE_SECRET, deviceSecret.trim())
        if (deviceId > 0L) store.putLong(K_DEVICE_ID, deviceId)
        if (deviceName.isNotBlank()) store.putString(K_DEVICE_NAME, deviceName)
        if (assetCode.isNotBlank()) store.putString(K_ASSET_CODE, assetCode)
        if (groupId > 0L) store.putLong(K_GROUP_ID, groupId)
        if (groupName.isNotBlank()) store.putString(K_GROUP_NAME, groupName)
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    /**
     * Called whenever the Smux v2 tunnel reaches `STATE_CONNECTED`.
     * Persists both active `server_url` and the verified fallback slot (`last_connected_server_url` +
     * `last_connected_device_secret`) so future upgrades or misconfigured URL migrations never lose contact.
     */
    fun markServerConnectionVerified(
        context: Context?,
        serverUrl: String,
        deviceSecret: String,
        nowMs: Long = System.currentTimeMillis()
    ) {
        val cleanUrl = normalizeUrl(serverUrl)
        val cleanSecret = deviceSecret.trim()
        if (cleanUrl.isBlank() || cleanSecret.isBlank()) return
        val store = coreStore(context)
        store.putString(K_SERVER_URL, cleanUrl)
        store.putString(K_BACKUP_SERVER_URL, cleanUrl)
        store.putString(K_BACKUP_DEVICE_SECRET, cleanSecret)
        store.putLong(K_BACKUP_CONNECTED_AT, nowMs)
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    /**
     * Switches to [newUrl] while preserving the previously working `serverUrl` + `deviceSecret`
     * in the shadow fallback slot so the agent can automatically revert if [newUrl] is unreachable.
     */
    fun changeServerUrlWithFallback(
        context: Context?,
        newUrl: String,
        newEnrollToken: String = ""
    ) {
        val cleanNew = normalizeUrl(newUrl)
        if (cleanNew.isBlank()) return
        val store = coreStore(context)
        val curUrl = getServerUrl(context)
        val curSecret = getDeviceSecret(context)
        val existingBackupUrl = getBackupServerUrl(context)

        // Snapshot current working credentials into backup slot before mutating
        if (curUrl.isNotBlank() && curSecret.isNotBlank() &&
            (existingBackupUrl.isBlank() || existingBackupUrl == curUrl)
        ) {
            store.putString(K_BACKUP_SERVER_URL, curUrl)
            store.putString(K_BACKUP_DEVICE_SECRET, curSecret)
        }

        if (cleanNew != curUrl) {
            store.remove(K_DEVICE_SECRET)
            store.putString(K_SERVER_URL, cleanNew)
        }
        if (newEnrollToken.isNotBlank()) {
            store.putString(K_ENROLLMENT_TOKEN, newEnrollToken.trim())
        }
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    /** True when a distinct verified backup server URL exists to fall back to. */
    fun canFallbackToLastConnectedServer(context: Context?): Boolean {
        val cur = getServerUrl(context)
        val bak = getBackupServerUrl(context)
        return bak.isNotBlank() && bak != cur
    }

    /** Restores `last_connected_server_url` and `last_connected_device_secret` as the active target. */
    fun fallbackToLastConnectedServer(context: Context?): Boolean {
        val store = coreStore(context)
        val bakUrl = getBackupServerUrl(context)
        if (bakUrl.isBlank()) return false
        val bakSecret = getBackupDeviceSecret(context)
        store.putString(K_SERVER_URL, bakUrl)
        if (bakSecret.isNotBlank()) {
            store.putString(K_DEVICE_SECRET, bakSecret)
        }
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
        return true
    }

    /**
     * Records a failed enrollment or tunnel connection attempt against a newly configured server URL.
     * Automatically triggers [fallbackToLastConnectedServer] and returns `true` once [threshold]
     * consecutive failures occur while `currentServerUrl != backupServerUrl`.
     */
    fun recordConnectionFailureAndMaybeFallback(
        context: Context?,
        threshold: Int = FALLBACK_FAILURE_THRESHOLD
    ): Boolean {
        synchronized(fallbackLock) {
            if (!canFallbackToLastConnectedServer(context)) {
                consecutiveNewServerFailures = 0
                return false
            }
            consecutiveNewServerFailures++
            if (consecutiveNewServerFailures >= threshold) {
                consecutiveNewServerFailures = 0
                return fallbackToLastConnectedServer(context)
            }
            return false
        }
    }

    fun consecutiveFailureCount(): Int = synchronized(fallbackLock) { consecutiveNewServerFailures }

    fun updateDeviceMeta(
        context: Context?,
        deviceName: String? = null,
        assetCode: String? = null,
        groupName: String? = null
    ) {
        val store = coreStore(context)
        if (!deviceName.isNullOrBlank()) {
            store.putString(K_DEVICE_NAME, deviceName.trim())
        }
        if (assetCode != null) {
            val clean = assetCode.trim()
            if (clean.isEmpty()) store.remove(K_ASSET_CODE) else store.putString(K_ASSET_CODE, clean)
        }
        if (groupName != null) {
            val clean = groupName.trim()
            if (clean.isEmpty()) store.remove(K_GROUP_NAME) else store.putString(K_GROUP_NAME, clean)
        }
    }

    /** Explicit manual unbind by an operator clears both active and backup credentials. */
    fun clearEnrollment(context: Context?) {
        val store = coreStore(context)
        store.remove(K_DEVICE_SECRET)
        store.remove(K_ENROLLMENT_TOKEN)
        store.remove(K_BACKUP_SERVER_URL)
        store.remove(K_BACKUP_DEVICE_SECRET)
        store.remove(K_BACKUP_CONNECTED_AT)
        store.remove(K_DEVICE_ID)
        store.remove(K_DEVICE_NAME)
        store.remove(K_ASSET_CODE)
        store.remove(K_GROUP_ID)
        store.remove(K_GROUP_NAME)
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    fun getDeviceId(context: Context?): Long = coreStore(context).getLong(K_DEVICE_ID, 0L)
    fun getDeviceName(context: Context?): String = coreStore(context).getString(K_DEVICE_NAME, "") ?: ""
    fun getAssetCode(context: Context?): String = coreStore(context).getString(K_ASSET_CODE, "") ?: ""
    fun getGroupName(context: Context?): String = coreStore(context).getString(K_GROUP_NAME, "") ?: ""

    @Synchronized
    fun nextHeartbeatSeq(context: Context?): Long {
        val store = coreStore(context)
        val next = store.getLong(K_HEARTBEAT_SEQ, 0L) + 1L
        store.putLong(K_HEARTBEAT_SEQ, next)
        return next
    }

    fun getRemoteConfigHash(context: Context?): String =
        coreStore(context).getString(K_REMOTE_CFG_HASH, "") ?: ""

    fun saveRemoteConfig(context: Context?, hash: String, values: JSONObject) {
        val rStore = remoteStore(context)
        rStore.clear()
        val keys = values.keys()
        while (keys.hasNext()) {
            val k = keys.next()
            val v = values.opt(k)
            if (v != null && v != JSONObject.NULL) {
                rStore.putString(k, v.toString())
            }
        }
        coreStore(context).putString(K_REMOTE_CFG_HASH, hash)
    }

    fun getRemoteString(context: Context?, key: String, default: String): String =
        remoteStore(context).getString(key, null) ?: default

    fun getRemoteLong(context: Context?, key: String, default: Long): Long =
        remoteStore(context).getString(key, null)?.toLongOrNull() ?: default

    fun getRemoteInt(context: Context?, key: String, default: Int): Int =
        remoteStore(context).getString(key, null)?.toIntOrNull() ?: default

    fun getRemoteBool(context: Context?, key: String, default: Boolean): Boolean {
        val raw = remoteStore(context).getString(key, null)?.lowercase() ?: return default
        return when (raw) {
            "true", "1", "yes", "on" -> true
            "false", "0", "no", "off" -> false
            else -> default
        }
    }

    fun isSilentKeepAliveEnabled(context: Context?): Boolean {
        val rp = remoteStore(context)
        val raw = rp.getString("keepalive.silentAudio", null)
            ?: rp.getString("keepalive.silentEnabled", null)
        if (raw != null) {
            return when (raw.lowercase()) {
                "true", "1", "yes", "on" -> true
                "false", "0", "no", "off" -> false
                else -> coreStore(context).getBoolean(K_SILENT_KEEPALIVE, false)
            }
        }
        return coreStore(context).getBoolean(K_SILENT_KEEPALIVE, false)
    }

    fun setSilentKeepAliveEnabled(context: Context?, enabled: Boolean) {
        coreStore(context).putBoolean(K_SILENT_KEEPALIVE, enabled)
    }

    /**
     * Caches a detected public IP while enforcing `PublicIPPreference`:
     * once a valid globally routable public IP is cached, never overwrite it with a private/CGNAT IP.
     */
    fun saveCachedPublicIp(context: Context?, ip: String, source: String) {
        val trimmed = ip.trim()
        if (!PublicIpProber.isPublicIp(trimmed)) {
            return
        }
        val store = coreStore(context)
        store.putString(K_PUBLIC_IP, trimmed)
        store.putLong(K_PUBLIC_IP_AT, System.currentTimeMillis())
        store.putString(K_PUBLIC_IP_SRC, source)
    }

    data class PublicIpSnapshot(val ip: String, val atMs: Long, val source: String)

    fun getCachedPublicIp(context: Context?): PublicIpSnapshot? {
        val store = coreStore(context)
        val ip = store.getString(K_PUBLIC_IP, null)?.takeIf { PublicIpProber.isPublicIp(it) } ?: return null
        return PublicIpSnapshot(
            ip = ip,
            atMs = store.getLong(K_PUBLIC_IP_AT, 0L),
            source = store.getString(K_PUBLIC_IP_SRC, "") ?: ""
        )
    }

    fun getEnterprisePolicyJson(context: Context?): String =
        coreStore(context).getString(K_ENTERPRISE_POLICY, "{}") ?: "{}"

    fun setEnterprisePolicyJson(context: Context?, json: String) {
        coreStore(context).putString(K_ENTERPRISE_POLICY, json)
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

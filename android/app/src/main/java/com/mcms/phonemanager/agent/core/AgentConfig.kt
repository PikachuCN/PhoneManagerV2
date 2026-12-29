package com.mcms.phonemanager.agent.core

import android.content.Context
import android.content.SharedPreferences
import android.provider.Settings
import com.mcms.phonemanager.agent.BuildConfig
import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import java.util.Locale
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
    const val REMOTE_KEY_SERVER_URLS = "server.urls"
    const val REMOTE_KEY_PREFER_LAN = "server.preferLan"

    internal const val K_DEVICE_UUID = "device_uuid"
    internal const val K_SERVER_URL = "server_url"
    internal const val K_SERVER_URLS = "server_urls"
    internal const val K_PREFER_LAN = "prefer_lan"
    internal const val K_APPLIED_BOOTSTRAP_ID = "applied_bootstrap_id"
    internal const val K_BOOTSTRAP_OPS_PASSWORD_HASH = "bootstrap_ops_password_hash"
    internal const val K_REJECTED_REMOTE_URLS_HASH = "rejected_remote_urls_hash"
    internal const val K_ENROLLMENT_TOKEN = "enrollment_token"
    internal const val K_DEVICE_SECRET = "device_secret"
    internal const val K_BACKUP_SERVER_URL = "last_connected_server_url"
    internal const val K_BACKUP_SERVER_URLS = "last_connected_server_urls"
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
    internal const val K_DEVICE_PROFILE_JSON = "device_profile_json"
    internal const val K_SAVED_PREVIOUS_IME_ID = "saved_previous_ime_id"

    const val MAX_CUSTOM_FIELDS = 12

    data class CustomField(
        val label: String,
        val value: String
    )

    data class DeviceProfile(
        val deviceName: String = "",
        val marketName: String = "",
        val assetCode: String = "",
        val groupName: String = "",
        val ownerName: String = "",
        val wechatAccount: String = "",
        val phoneNumber: String = "",
        val remark: String = "",
        val proxyPort: Int = 0,
        val proxyPortEnabled: Boolean = false,
        val publicIpLocation: String = "",
        val publicIpIsp: String = "",
        val customFields: List<CustomField> = emptyList()
    )

    data class SyncBundleResult(
        val profileChanged: Boolean,
        val remoteConfigChanged: Boolean,
        val quotaSynced: Boolean,
        val serverUrlsChanged: Boolean = false,
        val activeServerChanged: Boolean = false
    )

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
        fun replaceAll(entries: Map<String, String>)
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
        override fun replaceAll(entries: Map<String, String>) {
            sp.edit().apply {
                clear()
                entries.forEach { (k, v) -> putString(k, v) }
            }.apply()
        }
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
        AgentBootstrap.resetForTest()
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

    internal fun openPrefStore(context: Context, prefName: String): KeyValueStore =
        SharedPrefsStore(deviceContext(context).getSharedPreferences(prefName, Context.MODE_PRIVATE))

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
     * Applies pre-provisioned `assets/pm_bootstrap.json` idempotently per `bootstrapId`.
     *
     * Safety invariants:
     * - Clean OTA APKs without `pm_bootstrap.json` return `false` and change nothing.
     * - Already-enrolled devices NEVER lose their `deviceSecret`, active `server_url`, or backup
     *   server slot; newly supplied candidate URLs are merged cleanly without duplicates.
     * - Unenrolled devices populate `serverUrls`, `preferLan`, `enrollmentToken`, and primary `server_url`.
     */
    fun applyBootstrapIfNeeded(context: Context?): Boolean {
        val boot = AgentBootstrap.load(context) ?: return false
        val store = coreStore(context)
        val effectiveId = boot.bootstrapId.ifBlank { "auto" }
        val prevAppliedId = store.getString(K_APPLIED_BOOTSTRAP_ID, "")?.trim().orEmpty()
        if (prevAppliedId == effectiveId) {
            return false
        }

        // Update APK bootstrap admin password hash slot (never overwrites remote config directly)
        if (OpsPasswordGuard.isValidHashFormat(boot.opsPasswordHash)) {
            store.putString(K_BOOTSTRAP_OPS_PASSWORD_HASH, boot.opsPasswordHash.trim())
        } else if (boot.opsPasswordHash.isBlank() && prevAppliedId.isNotBlank()) {
            store.remove(K_BOOTSTRAP_OPS_PASSWORD_HASH)
        }

        val bootUrls = ServerEndpointSelector.parseServerUrls(boot.serverUrls)
        val alreadyEnrolled = isEnrolled(context)
        if (!alreadyEnrolled) {
            store.putBoolean(K_PREFER_LAN, boot.preferLan)
            if (bootUrls.isNotEmpty()) {
                saveUrlListToStore(store, K_SERVER_URLS, bootUrls)
                val primary = ServerEndpointSelector.orderCandidates(bootUrls, boot.preferLan).first()
                store.putString(K_SERVER_URL, primary)
            }
            if (boot.enrollmentToken.isNotBlank()) {
                store.putString(K_ENROLLMENT_TOKEN, boot.enrollmentToken.trim())
            }
        } else {
            // Preserve deviceSecret, active serverUrl, and backup slot; merge newly added candidate URLs cleanly
            val merged = LinkedHashSet<String>()
            val existingLocal = getStoredLocalServerUrls(context)
            val curActive = getServerUrl(context)
            if (existingLocal.isNotEmpty()) {
                merged.addAll(existingLocal)
            }
            if (curActive.isNotBlank()) {
                merged.add(curActive)
            }
            merged.addAll(bootUrls)
            if (merged.isNotEmpty()) {
                saveUrlListToStore(store, K_SERVER_URLS, merged.toList())
            }
            if (boot.enrollmentToken.isNotBlank() &&
                store.getString(K_ENROLLMENT_TOKEN, "").isNullOrBlank()
            ) {
                store.putString(K_ENROLLMENT_TOKEN, boot.enrollmentToken.trim())
            }
        }

        store.putString(K_APPLIED_BOOTSTRAP_ID, effectiveId)
        RingLogBuffer.i(
            "Bootstrap",
            "Applied bootstrapId=$effectiveId (enrolled=$alreadyEnrolled, urls=${bootUrls.size}, preferLan=${boot.preferLan}, hasPwdHash=${boot.hasValidOpsPasswordHash})"
        )
        return true
    }

    /** Returns the APK-embedded salted SHA-256 admin password hash (empty if absent). */
    fun getBootstrapOpsPasswordHash(context: Context?): String {
        val stored = coreStore(context).getString(K_BOOTSTRAP_OPS_PASSWORD_HASH, "")?.trim().orEmpty()
        if (stored.isNotEmpty()) return stored
        return AgentBootstrap.load(context)?.opsPasswordHash?.trim().orEmpty()
    }

    /** True when the installed APK carries pre-provisioned server URLs + enrollment token. */
    fun hasBootstrapAutoConnect(context: Context?): Boolean =
        AgentBootstrap.load(context)?.hasAutoConnectConfig == true

    /** Whether LAN/private endpoints should be prioritized over WAN endpoints (default `true`). */
    fun isPreferLan(context: Context?): Boolean {
        val remoteRaw = remoteStore(context).getString(REMOTE_KEY_PREFER_LAN, null)?.trim()?.lowercase(Locale.US)
        if (remoteRaw != null) {
            when (remoteRaw) {
                "true", "1", "yes", "on" -> return true
                "false", "0", "no", "off" -> return false
            }
        }
        return coreStore(context).getBoolean(K_PREFER_LAN, true)
    }

    /**
     * Resolves ordered candidate server URLs in strict priority:
     * 1. Valid non-rejected remote config `server.urls`
     * 2. Local persisted `K_SERVER_URLS`
     * 3. Active `K_SERVER_URL` / Backup `K_BACKUP_SERVER_URL`
     * 4. Bootstrap `pm_bootstrap.json` `serverUrls`
     * 5. Compile-time `BuildConfig.DEFAULT_SERVER_URL`
     */
    fun getServerUrls(context: Context?): List<String> {
        val preferLan = isPreferLan(context)
        val remoteUrls = getActiveRemoteServerUrls(context)
        if (remoteUrls.isNotEmpty()) {
            return ServerEndpointSelector.orderCandidates(remoteUrls, preferLan)
        }
        val localUrls = getStoredLocalServerUrls(context)
        if (localUrls.isNotEmpty()) {
            return ServerEndpointSelector.orderCandidates(localUrls, preferLan)
        }
        val store = coreStore(context)
        val saved = store.getString(K_SERVER_URL, null)?.let { normalizeUrl(it) }.orEmpty()
        if (saved.isNotBlank()) return listOf(saved)
        val backup = store.getString(K_BACKUP_SERVER_URL, null)?.let { normalizeUrl(it) }.orEmpty()
        if (backup.isNotBlank()) return listOf(backup)
        val bootUrls = AgentBootstrap.load(context)?.serverUrls.orEmpty()
        if (bootUrls.isNotEmpty()) {
            return ServerEndpointSelector.orderCandidates(bootUrls, preferLan)
        }
        val compileUrls = ServerEndpointSelector.parseServerUrls(compileDefaultServerUrl())
        return ServerEndpointSelector.orderCandidates(compileUrls, preferLan)
    }

    /** Saves an ordered list of candidate server URLs and optional LAN preference. */
    fun setServerUrls(context: Context?, urls: List<String>, preferLan: Boolean? = null) {
        val clean = ServerEndpointSelector.parseServerUrls(urls)
        val store = coreStore(context)
        if (preferLan != null) {
            store.putBoolean(K_PREFER_LAN, preferLan)
        }
        if (clean.isEmpty()) return
        saveUrlListToStore(store, K_SERVER_URLS, clean)
        val effectivePreferLan = preferLan ?: isPreferLan(context)
        val ordered = ServerEndpointSelector.orderCandidates(clean, effectivePreferLan)
        val cur = store.getString(K_SERVER_URL, null)?.let { normalizeUrl(it) }.orEmpty()
        if (cur.isBlank() || !clean.any { it.equals(cur, ignoreCase = true) }) {
            store.putString(K_SERVER_URL, ordered.first())
        }
    }

    /**
     * Switches the active `server_url` between candidate URLs of the same server instance
     * (e.g. LAN <-> WAN failover/failback) WITHOUT clearing `device_secret` or candidate list.
     */
    fun setActiveServerUrlWithoutClearingSecret(context: Context?, url: String) {
        val clean = normalizeUrl(url)
        if (clean.isBlank()) return
        coreStore(context).putString(K_SERVER_URL, clean)
    }

    /**
     * Resolves active server URL in strict priority order:
     * 1. Explicitly saved `server_url`
     * 2. First ordered local `server_urls` (if any)
     * 3. Previously verified `last_connected_server_url`
     * 4. Compile-time `BuildConfig.DEFAULT_SERVER_URL`
     */
    fun getServerUrl(context: Context?): String {
        val store = coreStore(context)
        val saved = store.getString(K_SERVER_URL, null)
        if (!saved.isNullOrBlank()) return normalizeUrl(saved)
        val localUrls = getStoredLocalServerUrls(context)
        if (localUrls.isNotEmpty()) {
            return ServerEndpointSelector.orderCandidates(localUrls, isPreferLan(context)).first()
        }
        val backup = store.getString(K_BACKUP_SERVER_URL, null)
        if (!backup.isNullOrBlank()) return normalizeUrl(backup)
        return normalizeUrl(compileDefaultServerUrl())
    }

    fun setServerUrl(context: Context?, url: String) {
        val clean = normalizeUrl(url)
        val store = coreStore(context)
        store.putString(K_SERVER_URL, clean)
        if (clean.isNotBlank()) {
            saveUrlListToStore(store, K_SERVER_URLS, listOf(clean))
        } else {
            store.remove(K_SERVER_URLS)
        }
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
        val curUrls = getServerUrls(context)
        if (curUrls.isNotEmpty()) {
            saveUrlListToStore(store, K_BACKUP_SERVER_URLS, curUrls)
        }
        // If connected successfully using a URL from remote server.urls, clear any prior rejection
        val rawRemote = ServerEndpointSelector.parseServerUrls(
            remoteStore(context).getString(REMOTE_KEY_SERVER_URLS, "").orEmpty()
        )
        if (rawRemote.any { it.equals(cleanUrl, ignoreCase = true) }) {
            store.remove(K_REJECTED_REMOTE_URLS_HASH)
        }
        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    /**
     * Switches to a multi-URL list while preserving the previously working `serverUrl` +
     * `deviceSecret` + URL list in shadow fallback slots for 5-failure auto-recovery.
     */
    fun changeServerUrlsWithFallback(
        context: Context?,
        urls: List<String>,
        newEnrollToken: String = "",
        preferLan: Boolean? = null
    ) {
        val cleanUrls = ServerEndpointSelector.parseServerUrls(urls)
        if (cleanUrls.isEmpty()) return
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
            val prevUrls = getStoredLocalServerUrls(context).ifEmpty { listOf(curUrl) }
            saveUrlListToStore(store, K_BACKUP_SERVER_URLS, prevUrls)
        }

        if (preferLan != null) {
            store.putBoolean(K_PREFER_LAN, preferLan)
        }
        saveUrlListToStore(store, K_SERVER_URLS, cleanUrls)
        val ordered = ServerEndpointSelector.orderCandidates(cleanUrls, preferLan ?: isPreferLan(context))
        val curStillIncluded = curUrl.isNotBlank() && cleanUrls.any { it.equals(curUrl, ignoreCase = true) }

        if (newEnrollToken.isNotBlank()) {
            store.remove(K_DEVICE_SECRET)
            store.putString(K_ENROLLMENT_TOKEN, newEnrollToken.trim())
            store.putString(K_SERVER_URL, ordered.first())
        } else if (!curStillIncluded) {
            store.remove(K_DEVICE_SECRET)
            store.putString(K_SERVER_URL, ordered.first())
        } else if (curUrl.isBlank()) {
            store.putString(K_SERVER_URL, ordered.first())
        }

        synchronized(fallbackLock) {
            consecutiveNewServerFailures = 0
        }
    }

    /**
     * Switches to [newUrl] (or newline/comma-separated URLs) while preserving the previously
     * working `serverUrl` + `deviceSecret` in the shadow fallback slot.
     */
    fun changeServerUrlWithFallback(
        context: Context?,
        newUrl: String,
        newEnrollToken: String = ""
    ) {
        val parsed = ServerEndpointSelector.parseServerUrls(newUrl)
        if (parsed.isNotEmpty()) {
            changeServerUrlsWithFallback(context, parsed, newEnrollToken)
            return
        }
        val cleanNew = normalizeUrl(newUrl)
        if (cleanNew.isBlank()) return
        val store = coreStore(context)
        val curUrl = getServerUrl(context)
        val curSecret = getDeviceSecret(context)
        val existingBackupUrl = getBackupServerUrl(context)

        if (curUrl.isNotBlank() && curSecret.isNotBlank() &&
            (existingBackupUrl.isBlank() || existingBackupUrl == curUrl)
        ) {
            store.putString(K_BACKUP_SERVER_URL, curUrl)
            store.putString(K_BACKUP_DEVICE_SECRET, curSecret)
        }

        if (cleanNew != curUrl) {
            store.remove(K_DEVICE_SECRET)
            store.putString(K_SERVER_URL, cleanNew)
            saveUrlListToStore(store, K_SERVER_URLS, listOf(cleanNew))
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

        // If a remote `server.urls` migrated away from bakUrl and failed 5 times, reject that bad hash
        val rawRemoteUrls = ServerEndpointSelector.parseServerUrls(
            remoteStore(context).getString(REMOTE_KEY_SERVER_URLS, "").orEmpty()
        )
        if (rawRemoteUrls.isNotEmpty() && !rawRemoteUrls.any { it.equals(bakUrl, ignoreCase = true) }) {
            store.putString(K_REJECTED_REMOTE_URLS_HASH, computeUrlsHash(rawRemoteUrls))
        }

        store.putString(K_SERVER_URL, bakUrl)
        if (bakSecret.isNotBlank()) {
            store.putString(K_DEVICE_SECRET, bakSecret)
        }
        val backupUrls = readUrlListFromStore(store, K_BACKUP_SERVER_URLS)
        if (backupUrls.isNotEmpty() && backupUrls.any { it.equals(bakUrl, ignoreCase = true) }) {
            saveUrlListToStore(store, K_SERVER_URLS, backupUrls)
        } else {
            saveUrlListToStore(store, K_SERVER_URLS, listOf(bakUrl))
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
        val existingProfileRaw = store.getString(K_DEVICE_PROFILE_JSON, null)
        if (!existingProfileRaw.isNullOrBlank()) {
            val cur = getDeviceProfile(context)
            val updated = cur.copy(
                deviceName = if (!deviceName.isNullOrBlank()) deviceName.trim() else cur.deviceName,
                assetCode = if (assetCode != null) assetCode.trim() else cur.assetCode,
                groupName = if (groupName != null) groupName.trim() else cur.groupName
            )
            store.putString(K_DEVICE_PROFILE_JSON, serializeDeviceProfile(updated).toString())
        }
    }

    /** Persists the full server-managed business profile in Device Protected Storage. */
    fun saveDeviceProfile(context: Context?, profile: DeviceProfile) {
        val store = coreStore(context)
        val cleanFields = profile.customFields
            .map { CustomField(it.label.trim(), it.value.trim()) }
            .filter { it.label.isNotEmpty() && it.value.isNotEmpty() }
            .take(MAX_CUSTOM_FIELDS)
        val normalized = profile.copy(
            deviceName = profile.deviceName.trim(),
            marketName = profile.marketName.trim(),
            assetCode = profile.assetCode.trim(),
            groupName = profile.groupName.trim(),
            ownerName = profile.ownerName.trim(),
            wechatAccount = profile.wechatAccount.trim(),
            phoneNumber = profile.phoneNumber.trim(),
            remark = profile.remark.trim(),
            proxyPort = profile.proxyPort.coerceAtLeast(0),
            publicIpLocation = profile.publicIpLocation.trim(),
            publicIpIsp = profile.publicIpIsp.trim(),
            customFields = cleanFields
        )
        store.putString(K_DEVICE_PROFILE_JSON, serializeDeviceProfile(normalized).toString())

        if (normalized.deviceName.isNotEmpty()) {
            store.putString(K_DEVICE_NAME, normalized.deviceName)
        }
        if (normalized.assetCode.isEmpty()) {
            store.remove(K_ASSET_CODE)
        } else {
            store.putString(K_ASSET_CODE, normalized.assetCode)
        }
        if (normalized.groupName.isEmpty()) {
            store.remove(K_GROUP_NAME)
        } else {
            store.putString(K_GROUP_NAME, normalized.groupName)
        }
    }

    /** Loads the persisted [DeviceProfile], falling back to legacy name/asset/group keys if absent. */
    fun getDeviceProfile(context: Context?): DeviceProfile {
        val store = coreStore(context)
        val raw = store.getString(K_DEVICE_PROFILE_JSON, null)
        val fallbackName = store.getString(K_DEVICE_NAME, "") ?: ""
        val fallbackAsset = store.getString(K_ASSET_CODE, "") ?: ""
        val fallbackGroup = store.getString(K_GROUP_NAME, "") ?: ""
        if (raw.isNullOrBlank()) {
            return DeviceProfile(
                deviceName = fallbackName,
                assetCode = fallbackAsset,
                groupName = fallbackGroup
            )
        }
        return try {
            parseDeviceProfile(
                json = JSONObject(raw),
                fallbackDeviceName = fallbackName,
                fallbackAssetCode = fallbackAsset,
                fallbackGroupName = fallbackGroup
            )
        } catch (_: Exception) {
            DeviceProfile(
                deviceName = fallbackName,
                assetCode = fallbackAsset,
                groupName = fallbackGroup
            )
        }
    }

    fun parseDeviceProfile(
        json: JSONObject,
        fallbackDeviceName: String = "",
        fallbackAssetCode: String = "",
        fallbackGroupName: String = ""
    ): DeviceProfile {
        val deviceName = json.optString("deviceName", "")
            .ifBlank { json.optString("name", "") }
            .trim()
            .ifBlank { fallbackDeviceName.trim() }
        val assetCode = when {
            json.has("assetCode") -> json.optString("assetCode", "").trim()
                .ifBlank { json.optString("mcmsAssetCode", "").trim() }
            json.has("mcmsAssetCode") -> json.optString("mcmsAssetCode", "").trim()
            else -> fallbackAssetCode.trim()
        }
        val groupName = if (json.has("groupName")) {
            json.optString("groupName", "").trim()
        } else {
            fallbackGroupName.trim()
        }
        val ownerName = json.optString("ownerName", "")
            .ifBlank { json.optString("mcmsCustodianName", "") }
            .trim()
        val customFields = parseCustomFields(json.opt("customFields"))
        return DeviceProfile(
            deviceName = deviceName,
            marketName = json.optString("marketName", "").trim(),
            assetCode = assetCode,
            groupName = groupName,
            ownerName = ownerName,
            wechatAccount = json.optString("wechatAccount", "").trim(),
            phoneNumber = json.optString("phoneNumber", "").trim(),
            remark = json.optString("remark", "").trim(),
            proxyPort = json.optInt("proxyPort", 0).coerceAtLeast(0),
            proxyPortEnabled = json.optBoolean("proxyPortEnabled", false),
            publicIpLocation = json.optString("publicIpLocation", "").trim(),
            publicIpIsp = json.optString("publicIpIsp", "").trim(),
            customFields = customFields
        )
    }

    private fun parseCustomFields(raw: Any?): List<CustomField> {
        val arr: JSONArray = when (raw) {
            is JSONArray -> raw
            is String -> {
                val trimmed = raw.trim()
                if (trimmed.isEmpty() || trimmed == "null") return emptyList()
                try {
                    JSONArray(trimmed)
                } catch (_: Exception) {
                    return emptyList()
                }
            }
            else -> return emptyList()
        }
        val out = ArrayList<CustomField>(minOf(arr.length(), MAX_CUSTOM_FIELDS))
        for (i in 0 until arr.length()) {
            if (out.size >= MAX_CUSTOM_FIELDS) break
            val item = arr.optJSONObject(i) ?: continue
            val label = item.optString("label", "").trim()
            val value = item.optString("value", "").trim()
            if (label.isNotEmpty() && value.isNotEmpty()) {
                out.add(CustomField(label = label, value = value))
            }
        }
        return out
    }

    private fun serializeDeviceProfile(profile: DeviceProfile): JSONObject {
        val cfArr = JSONArray()
        for (cf in profile.customFields) {
            cfArr.put(
                JSONObject()
                    .put("label", cf.label)
                    .put("value", cf.value)
            )
        }
        return JSONObject().apply {
            put("deviceName", profile.deviceName)
            put("marketName", profile.marketName)
            put("assetCode", profile.assetCode)
            put("groupName", profile.groupName)
            put("ownerName", profile.ownerName)
            put("wechatAccount", profile.wechatAccount)
            put("phoneNumber", profile.phoneNumber)
            put("remark", profile.remark)
            put("proxyPort", profile.proxyPort)
            put("proxyPortEnabled", profile.proxyPortEnabled)
            put("publicIpLocation", profile.publicIpLocation)
            put("publicIpIsp", profile.publicIpIsp)
            put("customFields", cfArr)
        }
    }

    /**
     * Parses and persists `deviceProfile`, `trafficQuota`, and `remoteConfig` returned by both
     * `POST /api/v1/agent/enroll` (`data`) and `CONTROL_RPC heartbeat_ack` (`payload`).
     */
    fun applyServerSyncBundle(context: Context?, payload: JSONObject): SyncBundleResult {
        val prevProfile = getDeviceProfile(context)
        val profileObj = payload.optJSONObject("deviceProfile")
        if (profileObj != null) {
            val profileDeviceId = profileObj.optLong("deviceId", 0L)
            if (profileDeviceId > 0L) {
                coreStore(context).putLong(K_DEVICE_ID, profileDeviceId)
            }
            val parsed = parseDeviceProfile(
                json = profileObj,
                fallbackDeviceName = payload.optString("deviceName", "").ifBlank { payload.optString("name", "") },
                fallbackAssetCode = payload.optString("assetCode", "").ifBlank { payload.optString("mcmsAssetCode", "") },
                fallbackGroupName = payload.optString("groupName", "")
            )
            saveDeviceProfile(context, parsed)
        } else {
            val ackName = payload.optString("deviceName", "").ifBlank { payload.optString("name", "") }.trim().ifBlank { null }
            val ackAsset = when {
                payload.has("assetCode") -> payload.optString("assetCode", "").trim()
                payload.has("mcmsAssetCode") -> payload.optString("mcmsAssetCode", "").trim()
                else -> null
            }
            val ackGroup = if (payload.has("groupName")) payload.optString("groupName", "").trim() else null
            updateDeviceMeta(
                context = context,
                deviceName = ackName,
                assetCode = ackAsset,
                groupName = ackGroup
            )
        }
        val profileChanged = prevProfile != getDeviceProfile(context)

        var remoteConfigChanged = false
        var serverUrlsChanged = false
        var activeServerChanged = false
        val rc = payload.optJSONObject("remoteConfig")
        if (rc != null) {
            val hash = rc.optString("hash", "")
            val values = rc.optJSONObject("values")
            if (values != null || (hash.isNotBlank() && hash != getRemoteConfigHash(context))) {
                val prevUrls = getServerUrls(context)
                val prevActive = getServerUrl(context)
                saveRemoteConfig(context, hash, values ?: JSONObject())
                remoteConfigChanged = true
                val (urlsChanged, activeChanged) = applyRemoteServerUrlsIfPresent(context, prevUrls, prevActive)
                serverUrlsChanged = urlsChanged || getServerUrls(context) != prevUrls
                activeServerChanged = activeChanged
            }
        }

        var quotaSynced = false
        val quotaObj = payload.optJSONObject("trafficQuota")
        if (quotaObj != null) {
            TrafficStatsTracker.syncFromServer(context, quotaObj)
            quotaSynced = true
        }

        return SyncBundleResult(
            profileChanged = profileChanged,
            remoteConfigChanged = remoteConfigChanged,
            quotaSynced = quotaSynced,
            serverUrlsChanged = serverUrlsChanged,
            activeServerChanged = activeServerChanged
        )
    }

    private fun applyRemoteServerUrlsIfPresent(
        context: Context?,
        prevUrls: List<String>,
        prevActive: String
    ): Pair<Boolean, Boolean> {
        val remoteUrls = getActiveRemoteServerUrls(context)
        if (remoteUrls.isEmpty()) return Pair(false, false)
        val store = coreStore(context)
        val curSecret = getDeviceSecret(context)
        val existingBackupUrl = getBackupServerUrl(context)

        // Ensure current working server is snapshotted in backup slot before adopting new remote URLs
        if (prevActive.isNotBlank() && curSecret.isNotBlank() &&
            (existingBackupUrl.isBlank() || existingBackupUrl == prevActive)
        ) {
            store.putString(K_BACKUP_SERVER_URL, prevActive)
            store.putString(K_BACKUP_DEVICE_SECRET, curSecret)
            saveUrlListToStore(store, K_BACKUP_SERVER_URLS, prevUrls.ifEmpty { listOf(prevActive) })
        }

        saveUrlListToStore(store, K_SERVER_URLS, remoteUrls)
        val ordered = ServerEndpointSelector.orderCandidates(remoteUrls, isPreferLan(context))
        val activeStillIncluded = prevActive.isNotBlank() &&
            remoteUrls.any { it.equals(prevActive, ignoreCase = true) }

        if (!activeStillIncluded) {
            // Preserve deviceSecret (same server cluster/NAT/domain migration) while switching target
            store.putString(K_SERVER_URL, ordered.first())
            synchronized(fallbackLock) {
                consecutiveNewServerFailures = 0
            }
            return Pair(true, true)
        }
        return Pair(ordered != prevUrls, false)
    }

    private fun getActiveRemoteServerUrls(context: Context?): List<String> {
        val raw = remoteStore(context).getString(REMOTE_KEY_SERVER_URLS, null)?.trim().orEmpty()
        if (raw.isEmpty()) return emptyList()
        val parsed = ServerEndpointSelector.parseServerUrls(raw)
        if (parsed.isEmpty()) return emptyList()
        val rejectedHash = coreStore(context).getString(K_REJECTED_REMOTE_URLS_HASH, "")?.trim().orEmpty()
        if (rejectedHash.isNotEmpty() && computeUrlsHash(parsed) == rejectedHash) {
            return emptyList()
        }
        return parsed
    }

    internal fun getRejectedRemoteUrlsHash(context: Context?): String =
        coreStore(context).getString(K_REJECTED_REMOTE_URLS_HASH, "")?.trim().orEmpty()

    private fun getStoredLocalServerUrls(context: Context?): List<String> =
        readUrlListFromStore(coreStore(context), K_SERVER_URLS)

    private fun readUrlListFromStore(store: KeyValueStore, key: String): List<String> {
        val raw = store.getString(key, null)?.trim().orEmpty()
        if (raw.isEmpty()) return emptyList()
        return try {
            if (raw.startsWith("[")) {
                val arr = JSONArray(raw)
                val items = ArrayList<String>(arr.length())
                for (i in 0 until arr.length()) {
                    val v = arr.optString(i, "")
                    if (v.isNotBlank()) items.add(v)
                }
                ServerEndpointSelector.parseServerUrls(items)
            } else {
                ServerEndpointSelector.parseServerUrls(raw)
            }
        } catch (_: Exception) {
            ServerEndpointSelector.parseServerUrls(raw)
        }
    }

    private fun saveUrlListToStore(store: KeyValueStore, key: String, urls: List<String>) {
        val arr = JSONArray()
        for (u in urls) arr.put(u)
        store.putString(key, arr.toString())
    }

    internal fun computeUrlsHash(urls: List<String>): String {
        val canonical = urls.joinToString("\n") { it.trim().lowercase(Locale.US) }
        val digest = MessageDigest.getInstance("SHA-256").digest(canonical.toByteArray(Charsets.UTF_8))
        val digits = "0123456789abcdef"
        val chars = CharArray(digest.size * 2)
        for (i in digest.indices) {
            val v = digest[i].toInt() and 0xFF
            chars[i * 2] = digits[v ushr 4]
            chars[i * 2 + 1] = digits[v and 0x0F]
        }
        return String(chars)
    }

    /** Explicit manual unbind by an operator clears both active and backup credentials. */
    fun clearEnrollment(context: Context?) {
        val store = coreStore(context)
        store.remove(K_DEVICE_SECRET)
        store.remove(K_ENROLLMENT_TOKEN)
        store.remove(K_BACKUP_SERVER_URL)
        store.remove(K_BACKUP_SERVER_URLS)
        store.remove(K_BACKUP_DEVICE_SECRET)
        store.remove(K_BACKUP_CONNECTED_AT)
        store.remove(K_REJECTED_REMOTE_URLS_HASH)
        store.remove(K_DEVICE_ID)
        store.remove(K_DEVICE_NAME)
        store.remove(K_ASSET_CODE)
        store.remove(K_GROUP_ID)
        store.remove(K_GROUP_NAME)
        store.remove(K_DEVICE_PROFILE_JSON)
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
        val entries = LinkedHashMap<String, String>(values.length())
        val keys = values.keys()
        while (keys.hasNext()) {
            val k = keys.next()
            val v = values.opt(k)
            if (v != null && v != JSONObject.NULL) {
                entries[k] = v.toString()
            }
        }
        remoteStore(context).replaceAll(entries)
        coreStore(context).putString(K_REMOTE_CFG_HASH, hash)
    }

    fun getLockedScreenPolicy(context: Context?): LockedScreenPolicy =
        LockedScreenPolicy.parse(getRemoteString(context, LockedScreenPolicy.KEY_LOCKED_SCREEN_CONFIG, ""))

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

    fun getKeepAliveMode(context: Context?): String =
        ScreenKeepAliveCoordinator.normalizeMode(
            getRemoteString(context, ScreenKeepAliveCoordinator.KEY_KEEPALIVE_MODE, ScreenKeepAliveCoordinator.MODE_SMART)
        )

    fun isTunnelCellularFailoverEnabled(context: Context?): Boolean =
        getRemoteBool(context, ScreenKeepAliveCoordinator.KEY_TUNNEL_CELLULAR_FAILOVER, true)

    fun isShowPublicIp(context: Context?): Boolean =
        getRemoteBool(context, "ui.showPublicIp", true)

    fun isShowProxyPort(context: Context?): Boolean =
        getRemoteBool(context, "ui.showProxyPort", true)

    fun isShowHardwareIds(context: Context?): Boolean =
        getRemoteBool(context, "ui.showHardwareIds", true)

    fun isProjectionAutoConfirmEnabled(context: Context?): Boolean =
        getRemoteBool(context, "projection.autoConfirm", true)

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

    fun getSavedPreviousImeId(context: Context?): String =
        (coreStore(context).getString(K_SAVED_PREVIOUS_IME_ID, "") ?: "").trim()

    fun setSavedPreviousImeId(context: Context?, imeId: String) {
        val clean = imeId.trim()
        if (clean.isEmpty()) {
            coreStore(context).remove(K_SAVED_PREVIOUS_IME_ID)
        } else {
            coreStore(context).putString(K_SAVED_PREVIOUS_IME_ID, clean)
        }
    }

    fun clearSavedPreviousImeId(context: Context?) {
        coreStore(context).remove(K_SAVED_PREVIOUS_IME_ID)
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

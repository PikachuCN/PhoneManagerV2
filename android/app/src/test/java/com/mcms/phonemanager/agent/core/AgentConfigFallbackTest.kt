package com.mcms.phonemanager.agent.core

import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.concurrent.ConcurrentHashMap

class AgentConfigFallbackTest {

    private class InMemoryStore : AgentConfig.KeyValueStore {
        private val map = ConcurrentHashMap<String, Any>()
        override fun getString(key: String, def: String?): String? = (map[key] as? String) ?: def
        override fun putString(key: String, value: String) { map[key] = value }
        override fun getLong(key: String, def: Long): Long = (map[key] as? Long) ?: def
        override fun putLong(key: String, value: Long) { map[key] = value }
        override fun getBoolean(key: String, def: Boolean): Boolean = (map[key] as? Boolean) ?: def
        override fun putBoolean(key: String, value: Boolean) { map[key] = value }
        override fun remove(key: String) { map.remove(key) }
        override fun clear() { map.clear() }
    }

    private lateinit var coreStore: InMemoryStore
    private lateinit var remoteStore: InMemoryStore

    @Before
    fun setUp() {
        RingLogBuffer.androidLogcatEnabled = false
        AgentConfig.resetTestOverrides()
        coreStore = InMemoryStore()
        remoteStore = InMemoryStore()
        AgentConfig.testCoreStore = coreStore
        AgentConfig.testRemoteStore = remoteStore
        AgentConfig.testDefaultServerUrlOverride = ""
        AgentConfig.testDefaultTokenOverride = ""
    }

    @After
    fun tearDown() {
        AgentConfig.resetTestOverrides()
    }

    @Test
    fun `URL priority resolves savedUrl then backupUrl then compile-time BuildConfig default`() {
        AgentConfig.testDefaultServerUrlOverride = "https://compile-default.example.com/"
        assertEquals("https://compile-default.example.com", AgentConfig.getServerUrl(null))

        // Backup slot overrides compile-time default
        coreStore.putString(AgentConfig.K_BACKUP_SERVER_URL, "https://backup.example.com/")
        assertEquals("https://backup.example.com", AgentConfig.getServerUrl(null))

        // Active saved server_url overrides both backup and compile-time default
        AgentConfig.setServerUrl(null, "https://active.example.com/")
        assertEquals("https://active.example.com", AgentConfig.getServerUrl(null))
    }

    @Test
    fun `upgrading to generic GitHub APK with empty DEFAULT_SERVER_URL preserves bound server and secret`() {
        // Initial local install with embedded server URL
        AgentConfig.testDefaultServerUrlOverride = "http://192.168.10.50:5000"
        AgentConfig.saveEnrollment(
            context = null,
            serverUrl = AgentConfig.getServerUrl(null),
            deviceSecret = "pms_secret_v20",
            deviceId = 8L,
            deviceName = "Xiaomi 14"
        )
        AgentConfig.markServerConnectionVerified(null, "http://192.168.10.50:5000", "pms_secret_v20")

        // Simulate OTA upgrade to generic GitHub Release APK where BuildConfig.DEFAULT_SERVER_URL == ""
        AgentConfig.testDefaultServerUrlOverride = ""
        AgentConfig.testDefaultTokenOverride = ""

        assertTrue(AgentConfig.isEnrolled(null))
        assertEquals("http://192.168.10.50:5000", AgentConfig.getServerUrl(null))
        assertEquals("pms_secret_v20", AgentConfig.getDeviceSecret(null))
        assertEquals("http://192.168.10.50:5000", AgentConfig.getBackupServerUrl(null))
    }

    @Test
    fun `5 consecutive connection failures on new server auto-fallback to previous verified server and secret`() {
        // 1. Device is bound and verified against original server A
        AgentConfig.saveEnrollment(null, "https://pm-prod-a.company.com", "pms_verified_a")
        AgentConfig.markServerConnectionVerified(null, "https://pm-prod-a.company.com", "pms_verified_a", nowMs = 123456L)
        assertFalse(AgentConfig.canFallbackToLastConnectedServer(null))

        // 2. Operator switches server to unreachable server B (with fallback protection)
        AgentConfig.changeServerUrlWithFallback(null, "https://pm-broken-b.company.com:8443", "PM-NEW-TOKEN")
        assertEquals("https://pm-broken-b.company.com:8443", AgentConfig.getServerUrl(null))
        assertEquals("", AgentConfig.getDeviceSecret(null))
        assertEquals("https://pm-prod-a.company.com", AgentConfig.getBackupServerUrl(null))
        assertEquals("pms_verified_a", AgentConfig.getBackupDeviceSecret(null))
        assertTrue(AgentConfig.canFallbackToLastConnectedServer(null))

        // 3. First 4 failures do NOT revert yet
        for (attempt in 1..4) {
            assertFalse(
                "Attempt $attempt should not fallback before threshold=5",
                AgentConfig.recordConnectionFailureAndMaybeFallback(null)
            )
            assertEquals(attempt, AgentConfig.consecutiveFailureCount())
            assertEquals("https://pm-broken-b.company.com:8443", AgentConfig.getServerUrl(null))
        }

        // 4. 5th consecutive failure triggers automatic fallback to verified server A + original secret!
        assertTrue(AgentConfig.recordConnectionFailureAndMaybeFallback(null))
        assertEquals(0, AgentConfig.consecutiveFailureCount())
        assertEquals("https://pm-prod-a.company.com", AgentConfig.getServerUrl(null))
        assertEquals("pms_verified_a", AgentConfig.getDeviceSecret(null))
        assertTrue(AgentConfig.isEnrolled(null))
        assertFalse(AgentConfig.canFallbackToLastConnectedServer(null))
    }

    @Test
    fun `successful tunnel connection on new server promotes new server into verified backup slot`() {
        AgentConfig.saveEnrollment(null, "https://old.company.com", "pms_old")
        AgentConfig.markServerConnectionVerified(null, "https://old.company.com", "pms_old")

        AgentConfig.changeServerUrlWithFallback(null, "https://new.company.com", "TOK-2")
        // Simulate 2 transient failures before new server comes online
        assertFalse(AgentConfig.recordConnectionFailureAndMaybeFallback(null))
        assertFalse(AgentConfig.recordConnectionFailureAndMaybeFallback(null))

        // New server enrolls & connects successfully
        AgentConfig.saveEnrollment(null, "https://new.company.com", "pms_new")
        AgentConfig.markServerConnectionVerified(null, "https://new.company.com", "pms_new")

        assertEquals(0, AgentConfig.consecutiveFailureCount())
        assertEquals("https://new.company.com", AgentConfig.getBackupServerUrl(null))
        assertEquals("pms_new", AgentConfig.getBackupDeviceSecret(null))
        assertFalse(AgentConfig.canFallbackToLastConnectedServer(null))
    }

    @Test
    fun `saveCachedPublicIp enforces PublicIPPreference against private and CGNAT overwrite`() {
        AgentConfig.saveCachedPublicIp(null, "223.104.63.18", "https://4.ipw.cn")
        assertEquals("223.104.63.18", AgentConfig.getCachedPublicIp(null)?.ip)

        // Attempt to overwrite with CGNAT, RFC1918, or garbage -> must be ignored!
        AgentConfig.saveCachedPublicIp(null, "100.64.12.9", "cgnat")
        AgentConfig.saveCachedPublicIp(null, "192.168.1.100", "wifi")
        AgentConfig.saveCachedPublicIp(null, "<html>portal</html>", "portal")
        assertEquals("223.104.63.18", AgentConfig.getCachedPublicIp(null)?.ip)

        // New valid public IP rotates cleanly
        AgentConfig.saveCachedPublicIp(null, "117.136.40.88", "https://myip.ipip.net/ip")
        assertEquals("117.136.40.88", AgentConfig.getCachedPublicIp(null)?.ip)

        // Empty cache still rejects non-public IPs
        coreStore.clear()
        AgentConfig.saveCachedPublicIp(null, "100.100.1.1", "cgnat")
        assertNull(AgentConfig.getCachedPublicIp(null))
    }
}

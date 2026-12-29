package com.mcms.phonemanager.agent.core

import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong

class AgentBootstrapAndLockTest {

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
        override fun replaceAll(entries: Map<String, String>) {
            map.clear()
            map.putAll(entries)
        }
    }

    private lateinit var coreStore: InMemoryStore
    private lateinit var remoteStore: InMemoryStore
    private val fakeClock = AtomicLong(500_000L)

    @Before
    fun setUp() {
        RingLogBuffer.androidLogcatEnabled = false
        AgentConfig.resetTestOverrides()
        AgentBootstrap.resetForTest()
        OpsPasswordGuard.resetForTest()
        AdminViewLockManager.resetForTest()

        coreStore = InMemoryStore()
        remoteStore = InMemoryStore()
        AgentConfig.testCoreStore = coreStore
        AgentConfig.testRemoteStore = remoteStore
        AgentConfig.testDefaultServerUrlOverride = ""
        AgentConfig.testDefaultTokenOverride = ""

        OpsPasswordGuard.monotonicClockMs = { fakeClock.get() }
        AdminViewLockManager.monotonicClockMs = { fakeClock.get() }
    }

    @After
    fun tearDown() {
        AdminViewLockManager.resetForTest()
        OpsPasswordGuard.resetForTest()
        AgentBootstrap.resetForTest()
        AgentConfig.resetTestOverrides()
    }

    @Test
    fun `AgentBootstrap parseJson parses exact server schema cleanly`() {
        val hash = OpsPasswordGuard.computeSaltedHash("0102030405060708", "Admin@2026")
        val raw = """
            {
              "schemaVersion": 1,
              "bootstrapId": "bs_20260401_001",
              "serverUrls": ["https://pm.company.com/", "http://192.168.10.20:5000/"],
              "preferLan": true,
              "enrollmentToken": "PM-TOKEN-001",
              "opsPasswordHash": "$hash",
              "generatedAt": "2026-04-01T10:00:00Z"
            }
        """.trimIndent()

        val cfg = AgentBootstrap.parseJson(raw)
        assertNotNull(cfg)
        assertEquals(1, cfg!!.schemaVersion)
        assertEquals("bs_20260401_001", cfg.bootstrapId)
        assertEquals(
            listOf("https://pm.company.com", "http://192.168.10.20:5000"),
            cfg.serverUrls
        )
        assertTrue(cfg.preferLan)
        assertEquals("PM-TOKEN-001", cfg.enrollmentToken)
        assertEquals(hash, cfg.opsPasswordHash)
        assertTrue(cfg.hasAutoConnectConfig)
        assertTrue(cfg.hasValidOpsPasswordHash)

        assertNull(AgentBootstrap.parseJson(""))
        assertNull(AgentBootstrap.parseJson("{invalid json"))
        assertNull(AgentBootstrap.parseJson("{}"))
    }

    @Test
    fun `applyBootstrapIfNeeded initializes unenrolled device idempotently with LAN-first primary`() {
        val pwdHash = OpsPasswordGuard.computeSaltedHash("aabbccddeeff0011", "888866")
        AgentBootstrap.testBootstrapOverride = AgentBootstrap.BootstrapConfig(
            schemaVersion = 1,
            bootstrapId = "boot-001",
            serverUrls = listOf("https://pm.example.com", "http://192.168.1.50:5000"),
            preferLan = true,
            enrollmentToken = "ENROLL-LAN-1",
            opsPasswordHash = pwdHash,
            generatedAt = "2026-04-01T00:00:00Z"
        )

        assertTrue(AgentConfig.hasBootstrapAutoConnect(null))
        assertTrue(AgentConfig.applyBootstrapIfNeeded(null))
        // Second call with same bootstrapId is idempotent no-op
        assertFalse(AgentConfig.applyBootstrapIfNeeded(null))

        assertEquals("http://192.168.1.50:5000", AgentConfig.getServerUrl(null))
        assertEquals(
            listOf("http://192.168.1.50:5000", "https://pm.example.com"),
            AgentConfig.getServerUrls(null)
        )
        assertEquals("ENROLL-LAN-1", AgentConfig.getEnrollmentToken(null))
        assertEquals(pwdHash, AgentConfig.getBootstrapOpsPasswordHash(null))
        assertTrue(AgentConfig.isPreferLan(null))
    }

    @Test
    fun `applyBootstrapIfNeeded on enrolled device preserves deviceSecret and backup while merging URLs`() {
        AgentConfig.saveEnrollment(null, "http://192.168.1.10:5000", "pms_secret_keep")
        AgentConfig.markServerConnectionVerified(null, "http://192.168.1.10:5000", "pms_secret_keep")

        val newHash = OpsPasswordGuard.computeSaltedHash("1122334455667788", "NewAdmin#1")
        AgentBootstrap.testBootstrapOverride = AgentBootstrap.BootstrapConfig(
            schemaVersion = 1,
            bootstrapId = "boot-upgrade-002",
            serverUrls = listOf("http://192.168.1.10:5000", "https://pm-backup.example.com"),
            preferLan = true,
            enrollmentToken = "NEW-TOKEN-IGNORED-FOR-SECRET",
            opsPasswordHash = newHash
        )

        assertTrue(AgentConfig.applyBootstrapIfNeeded(null))
        assertEquals("pms_secret_keep", AgentConfig.getDeviceSecret(null))
        assertEquals("http://192.168.1.10:5000", AgentConfig.getServerUrl(null))
        assertEquals("http://192.168.1.10:5000", AgentConfig.getBackupServerUrl(null))
        assertEquals("pms_secret_keep", AgentConfig.getBackupDeviceSecret(null))
        assertEquals(
            listOf("http://192.168.1.10:5000", "https://pm-backup.example.com"),
            AgentConfig.getServerUrls(null)
        )
        assertEquals(newHash, AgentConfig.getBootstrapOpsPasswordHash(null))
    }

    @Test
    fun `clean OTA APK without pm bootstrap json changes nothing on enrolled device`() {
        AgentConfig.saveEnrollment(null, "http://10.0.0.10:5000", "pms_ota_keep")
        AgentConfig.markServerConnectionVerified(null, "http://10.0.0.10:5000", "pms_ota_keep")
        AgentConfig.setServerUrls(null, listOf("http://10.0.0.10:5000", "https://ota.example.com"), preferLan = true)

        // Simulate clean OTA APK with no pm_bootstrap.json
        AgentBootstrap.testBootstrapOverride = null
        assertFalse(AgentConfig.hasBootstrapAutoConnect(null))
        assertFalse(AgentConfig.applyBootstrapIfNeeded(null))

        assertTrue(AgentConfig.isEnrolled(null))
        assertEquals("pms_ota_keep", AgentConfig.getDeviceSecret(null))
        assertEquals("http://10.0.0.10:5000", AgentConfig.getServerUrl(null))
        assertEquals(listOf("http://10.0.0.10:5000", "https://ota.example.com"), AgentConfig.getServerUrls(null))
    }

    @Test
    fun `setActiveServerUrlWithoutClearingSecret preserves deviceSecret and candidate list across LAN WAN switch`() {
        AgentConfig.setServerUrls(null, listOf("http://192.168.1.10:5000", "https://pm.example.com"), preferLan = true)
        AgentConfig.saveEnrollment(null, "http://192.168.1.10:5000", "pms_shared_secret")

        // Failover from LAN to WAN
        AgentConfig.setActiveServerUrlWithoutClearingSecret(null, "https://pm.example.com")
        assertEquals("https://pm.example.com", AgentConfig.getServerUrl(null))
        assertEquals("pms_shared_secret", AgentConfig.getDeviceSecret(null))
        assertEquals(listOf("http://192.168.1.10:5000", "https://pm.example.com"), AgentConfig.getServerUrls(null))

        // Failback from WAN to LAN
        AgentConfig.setActiveServerUrlWithoutClearingSecret(null, "http://192.168.1.10:5000")
        assertEquals("http://192.168.1.10:5000", AgentConfig.getServerUrl(null))
        assertEquals("pms_shared_secret", AgentConfig.getDeviceSecret(null))
    }

    @Test
    fun `bad remote server urls triggers 5-failure auto-fallback and rejects bad hash until server updates`() {
        AgentConfig.saveEnrollment(null, "http://192.168.1.10:5000", "pms_good_secret")
        AgentConfig.markServerConnectionVerified(null, "http://192.168.1.10:5000", "pms_good_secret")

        // Push bad remote server.urls via heartbeat_ack
        val badSync = JSONObject().put(
            "remoteConfig",
            JSONObject()
                .put("hash", "rc-bad-1")
                .put(
                    "values",
                    JSONObject()
                        .put("server.urls", "http://10.99.99.99:5000\nhttps://broken.example.com")
                        .put("server.preferLan", "true")
                )
        )
        val res = AgentConfig.applyServerSyncBundle(null, badSync)
        assertTrue(res.remoteConfigChanged)
        assertTrue(res.serverUrlsChanged)
        assertTrue(res.activeServerChanged)
        assertEquals("http://10.99.99.99:5000", AgentConfig.getServerUrl(null))
        assertEquals("pms_good_secret", AgentConfig.getDeviceSecret(null))
        assertTrue(AgentConfig.canFallbackToLastConnectedServer(null))

        // 5 consecutive connection failures -> auto-fallback to verified server and reject bad remote hash
        for (i in 1..4) {
            assertFalse(AgentConfig.recordConnectionFailureAndMaybeFallback(null))
        }
        assertTrue(AgentConfig.recordConnectionFailureAndMaybeFallback(null))
        assertEquals("http://192.168.1.10:5000", AgentConfig.getServerUrl(null))
        assertEquals("pms_good_secret", AgentConfig.getDeviceSecret(null))
        assertEquals(listOf("http://192.168.1.10:5000"), AgentConfig.getServerUrls(null))
        assertTrue(AgentConfig.getRejectedRemoteUrlsHash(null).isNotEmpty())

        // Re-receiving the exact same bad remote server.urls does NOT re-brick the device
        val repeatBadSync = JSONObject().put(
            "remoteConfig",
            JSONObject()
                .put("hash", "rc-bad-2")
                .put(
                    "values",
                    JSONObject()
                        .put("server.urls", "http://10.99.99.99:5000\nhttps://broken.example.com")
                        .put("server.preferLan", "true")
                )
        )
        val resRepeat = AgentConfig.applyServerSyncBundle(null, repeatBadSync)
        assertFalse(resRepeat.serverUrlsChanged)
        assertFalse(resRepeat.activeServerChanged)
        assertEquals("http://192.168.1.10:5000", AgentConfig.getServerUrl(null))

        // Receiving a corrected remote server.urls (new hash) that still includes active URL:
        // serverUrlsChanged=true (new candidate added), activeServerChanged=false (no forced drop)
        val fixedSync = JSONObject().put(
            "remoteConfig",
            JSONObject()
                .put("hash", "rc-good-3")
                .put(
                    "values",
                    JSONObject()
                        .put("server.urls", "http://192.168.1.10:5000\nhttps://good-wan.example.com")
                        .put("server.preferLan", "true")
                )
        )
        val resFixed = AgentConfig.applyServerSyncBundle(null, fixedSync)
        assertTrue(resFixed.serverUrlsChanged)
        assertFalse(resFixed.activeServerChanged)
        assertEquals(
            listOf("http://192.168.1.10:5000", "https://good-wan.example.com"),
            AgentConfig.getServerUrls(null)
        )
    }

    @Test
    fun `remote server urls migration sets activeServerChanged true only when active server is replaced`() {
        AgentConfig.saveEnrollment(null, "https://old-wan.example.com", "pms_secret_live")
        AgentConfig.markServerConnectionVerified(null, "https://old-wan.example.com", "pms_secret_live")

        // Case 1: Remote adds a LAN partner URL while keeping old-wan -> activeServerChanged=false, serverUrlsChanged=true
        val appendSync = JSONObject().put(
            "remoteConfig",
            JSONObject()
                .put("hash", "rc-append-1")
                .put(
                    "values",
                    JSONObject()
                        .put("server.urls", "http://192.168.1.20:5000\nhttps://old-wan.example.com")
                        .put("server.preferLan", "true")
                )
        )
        val appendRes = AgentConfig.applyServerSyncBundle(null, appendSync)
        assertTrue(appendRes.serverUrlsChanged)
        assertFalse(appendRes.activeServerChanged)
        assertEquals("https://old-wan.example.com", AgentConfig.getServerUrl(null))
        assertEquals(
            listOf("http://192.168.1.20:5000", "https://old-wan.example.com"),
            AgentConfig.getServerUrls(null)
        )

        // Case 2: Remote migrates away from old-wan completely -> activeServerChanged=true so live tunnel reconnects!
        val migrateSync = JSONObject().put(
            "remoteConfig",
            JSONObject()
                .put("hash", "rc-migrate-2")
                .put(
                    "values",
                    JSONObject()
                        .put("server.urls", "http://10.10.10.8:5000\nhttps://new-wan.example.com")
                        .put("server.preferLan", "true")
                )
        )
        val migrateRes = AgentConfig.applyServerSyncBundle(null, migrateSync)
        assertTrue(migrateRes.serverUrlsChanged)
        assertTrue(migrateRes.activeServerChanged)
        assertEquals("http://10.10.10.8:5000", AgentConfig.getServerUrl(null))
        assertEquals("pms_secret_live", AgentConfig.getDeviceSecret(null))
        assertEquals("https://old-wan.example.com", AgentConfig.getBackupServerUrl(null))
    }

    @Test
    fun `OpsPasswordGuard enforces bootstrap hash offline before enrollment and respects remote override`() {
        val bootHash = OpsPasswordGuard.computeSaltedHash("0102030405060708", "BootPass1")
        val remoteHash = OpsPasswordGuard.computeSaltedHash("8877665544332211", "RemotePass2")

        AgentBootstrap.testBootstrapOverride = AgentBootstrap.BootstrapConfig(
            schemaVersion = 1,
            bootstrapId = "boot-sec-1",
            serverUrls = listOf("http://192.168.1.10:5000"),
            enrollmentToken = "TOK",
            opsPasswordHash = bootHash
        )
        AgentConfig.applyBootstrapIfNeeded(null)

        // 1. Offline & unenrolled -> bootstrap password is active IMMEDIATELY!
        assertFalse(AgentConfig.isEnrolled(null))
        assertTrue(OpsPasswordGuard.isPasswordRequired(null))
        assertFalse(OpsPasswordGuard.verify(null, "wrong").ok)
        assertTrue(OpsPasswordGuard.verify(null, "BootPass1").ok)

        // 2. Enrolled + remote config provides a new hash -> remote overrides bootstrap!
        AgentConfig.saveEnrollment(null, "http://192.168.1.10:5000", "pms_sec")
        AgentConfig.saveRemoteConfig(
            null,
            "h-remote-1",
            JSONObject()
                .put(OpsPasswordGuard.KEY_PASSWORD_REQUIRED, "true")
                .put(OpsPasswordGuard.KEY_PASSWORD_HASH, remoteHash)
        )
        assertTrue(OpsPasswordGuard.isPasswordRequired(null))
        assertFalse(OpsPasswordGuard.verify(null, "BootPass1").ok)
        assertTrue(OpsPasswordGuard.verify(null, "RemotePass2").ok)

        // 3. Enrolled + remote enables flag with blank remote hash -> falls back to bootstrap hash
        AgentConfig.saveRemoteConfig(
            null,
            "h-remote-2",
            JSONObject()
                .put(OpsPasswordGuard.KEY_PASSWORD_REQUIRED, "true")
                .put(OpsPasswordGuard.KEY_PASSWORD_HASH, "")
        )
        assertTrue(OpsPasswordGuard.isPasswordRequired(null))
        assertTrue(OpsPasswordGuard.verify(null, "BootPass1").ok)

        // 4. Remote explicitly disables password (`false`) -> overrides bootstrap hash!
        AgentConfig.saveRemoteConfig(
            null,
            "h-remote-3",
            JSONObject()
                .put(OpsPasswordGuard.KEY_PASSWORD_REQUIRED, "false")
                .put(OpsPasswordGuard.KEY_PASSWORD_HASH, remoteHash)
        )
        assertFalse(OpsPasswordGuard.isPasswordRequired(null))
        assertTrue(OpsPasswordGuard.verify(null, "anything").ok)
    }

    @Test
    fun `AdminViewLockManager starts locked keeps unlock under 3 min and auto-relocks at 3 min`() {
        // Cold start: locked
        assertFalse(AdminViewLockManager.isUnlocked())
        assertFalse(AdminViewLockManager.onActivityStarted())

        // Unlock -> active
        AdminViewLockManager.unlock()
        assertTrue(AdminViewLockManager.isUnlocked())

        // Leave to System Settings for 2 min 59.999s (< 180_000ms) -> stays unlocked
        AdminViewLockManager.onActivityStopped()
        fakeClock.addAndGet(AdminViewLockManager.AUTO_RELOCK_TIMEOUT_MS - 1L)
        assertTrue(AdminViewLockManager.isUnlocked())
        assertFalse(AdminViewLockManager.onActivityStarted())
        assertTrue(AdminViewLockManager.isUnlocked())

        // Leave / screen-off for exactly 3 minutes (180_000ms) -> auto-relocks!
        AdminViewLockManager.onActivityStopped()
        fakeClock.addAndGet(AdminViewLockManager.AUTO_RELOCK_TIMEOUT_MS)
        assertFalse(AdminViewLockManager.isUnlocked())
        assertTrue(AdminViewLockManager.onActivityStarted())
        assertFalse(AdminViewLockManager.isUnlocked())

        // Subsequent onActivityStarted returns false (already relocked)
        assertFalse(AdminViewLockManager.onActivityStarted())

        // Manual lock works immediately
        AdminViewLockManager.unlock()
        assertTrue(AdminViewLockManager.isUnlocked())
        AdminViewLockManager.lock()
        assertFalse(AdminViewLockManager.isUnlocked())
    }
}

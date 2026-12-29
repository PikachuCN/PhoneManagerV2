package com.mcms.phonemanager.agent.core

import org.json.JSONArray
import org.json.JSONObject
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
        var putStringCalls = 0
        var clearCalls = 0
        var replaceAllCalls = 0

        override fun getString(key: String, def: String?): String? = (map[key] as? String) ?: def
        override fun putString(key: String, value: String) {
            putStringCalls++
            map[key] = value
        }
        override fun getLong(key: String, def: Long): Long = (map[key] as? Long) ?: def
        override fun putLong(key: String, value: Long) { map[key] = value }
        override fun getBoolean(key: String, def: Boolean): Boolean = (map[key] as? Boolean) ?: def
        override fun putBoolean(key: String, value: Boolean) { map[key] = value }
        override fun remove(key: String) { map.remove(key) }
        override fun clear() {
            clearCalls++
            map.clear()
        }
        override fun replaceAll(entries: Map<String, String>) {
            replaceAllCalls++
            map.clear()
            map.putAll(entries)
        }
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

    @Test
    fun `persists DeviceProfile and applies enroll or heartbeat_ack sync bundle accurately`() {
        val trafficStore = InMemoryStore()
        TrafficStatsTracker.resetForTest()
        TrafficStatsTracker.testStore = trafficStore
        try {
            val payload = JSONObject().apply {
                put("deviceName", "业务机-01")
                put("assetCode", "SJ-2026-001")
                put("groupName", "华东一部")
                put(
                    "deviceProfile",
                    JSONObject().apply {
                        put("deviceId", 42L)
                        put("deviceName", "业务机-01")
                        put("marketName", "Xiaomi 14")
                        put("assetCode", "SJ-2026-001")
                        put("groupName", "华东一部")
                        put("ownerName", "李四")
                        put("wechatAccount", "wx_east_01")
                        put("phoneNumber", "13800138000")
                        put("remark", "华东直播主力机")
                        put("proxyPort", 10042)
                        put("proxyPortEnabled", true)
                        put("publicIpLocation", "广东深圳")
                        put("publicIpIsp", "中国移动")
                        put(
                            "customFields",
                            JSONArray()
                                .put(JSONObject().put("label", "抖音号").put("value", "dy_01"))
                                .put(JSONObject().put("label", "空值项").put("value", "  "))
                                .put(JSONObject().put("label", "工位").put("value", "A-12"))
                        )
                    }
                )
                put(
                    "trafficQuota",
                    JSONObject().apply {
                        put("todayAgentBytes", 20L * 1024 * 1024)
                        put("todayProxyBytes", 15L * 1024 * 1024)
                        put("todayCellularBytes", 15L * 1024 * 1024)
                        put("monthAgentBytes", 100L * 1024 * 1024)
                        put("monthProxyBytes", 80L * 1024 * 1024)
                        put("monthCellularBytes", 80L * 1024 * 1024)
                        put("dailyQuotaMb", 500L)
                        put("monthlyQuotaMb", 5000L)
                        put("autoCircuitBreak", true)
                        put("quotaMetric", "cellular_and_proxy")
                    }
                )
                put(
                    "remoteConfig",
                    JSONObject().apply {
                        put("hash", "abc12345")
                        put(
                            "values",
                            JSONObject()
                                .put("keepalive.mode", "aggressive")
                                .put("keepalive.tunnelCellularFailover", "false")
                                .put("ui.showPublicIp", "false")
                                .put("ui.showProxyPort", "true")
                                .put("ui.showHardwareIds", "false")
                        )
                    }
                )
            }

            val res = AgentConfig.applyServerSyncBundle(null, payload)
            assertTrue(res.profileChanged)
            assertTrue(res.remoteConfigChanged)
            assertTrue(res.quotaSynced)

            val profile = AgentConfig.getDeviceProfile(null)
            assertEquals(42L, AgentConfig.getDeviceId(null))
            assertEquals("业务机-01", profile.deviceName)
            assertEquals("Xiaomi 14", profile.marketName)
            assertEquals("SJ-2026-001", profile.assetCode)
            assertEquals("华东一部", profile.groupName)
            assertEquals("李四", profile.ownerName)
            assertEquals("wx_east_01", profile.wechatAccount)
            assertEquals("13800138000", profile.phoneNumber)
            assertEquals("华东直播主力机", profile.remark)
            assertEquals(10042, profile.proxyPort)
            assertTrue(profile.proxyPortEnabled)
            assertEquals("广东深圳", profile.publicIpLocation)
            assertEquals("中国移动", profile.publicIpIsp)
            assertEquals(
                listOf(
                    AgentConfig.CustomField("抖音号", "dy_01"),
                    AgentConfig.CustomField("工位", "A-12")
                ),
                profile.customFields
            )

            assertEquals("aggressive", AgentConfig.getKeepAliveMode(null))
            assertFalse(AgentConfig.isTunnelCellularFailoverEnabled(null))
            assertFalse(AgentConfig.isShowPublicIp(null))
            assertTrue(AgentConfig.isShowProxyPort(null))
            assertFalse(AgentConfig.isShowHardwareIds(null))

            val quota = TrafficStatsTracker.evaluateQuota(null)
            assertEquals(500L, quota.dailyQuotaMb)
            assertEquals(5000L, quota.monthlyQuotaMb)
            assertEquals(15L * 1024 * 1024, quota.todayProxyBytes)

            // Subsequent heartbeat_ack with same remoteConfig hash and omitted values preserves cached config
            val unchangedAck = JSONObject().put("remoteConfig", JSONObject().put("hash", "abc12345"))
            val res2 = AgentConfig.applyServerSyncBundle(null, unchangedAck)
            assertFalse(res2.remoteConfigChanged)
            assertEquals("aggressive", AgentConfig.getKeepAliveMode(null))

            // Unbinding clears persisted profile
            AgentConfig.clearEnrollment(null)
            val cleared = AgentConfig.getDeviceProfile(null)
            assertEquals("", cleared.ownerName)
            assertEquals("", cleared.wechatAccount)
            assertTrue(cleared.customFields.isEmpty())
        } finally {
            TrafficStatsTracker.resetForTest()
        }
    }

    @Test
    fun `saveRemoteConfig atomically calls replaceAll once and getLockedScreenPolicy parses policy`() {
        // Seed stale key to confirm replaceAll removes obsolete keys cleanly
        remoteStore.putString("obsolete.key", "stale")
        remoteStore.putStringCalls = 0
        remoteStore.clearCalls = 0
        remoteStore.replaceAllCalls = 0

        val policyJson = JSONObject().apply {
            put("preset", "minimal_stealth")
            put("header", JSONObject().put("titleTemplate", "企业终端").put("showOnlineStatus", false))
            put("notice", JSONObject().put("enabled", true).put("title", "公告").put("tone", "danger"))
            put("footer", JSONObject().put("showVersion", false).put("showUnlockButton", false))
        }.toString()

        val values = JSONObject().apply {
            put(NotificationTemplateRenderer.KEY_TITLE_TEMPLATE, "星河 · {deviceName}")
            put(NotificationTemplateRenderer.KEY_SUB_TEXT_TEMPLATE, "{groupName}")
            put(LockedScreenPolicy.KEY_LOCKED_SCREEN_CONFIG, policyJson)
            put("null.ignored", JSONObject.NULL)
        }

        AgentConfig.saveRemoteConfig(null, "hash_v250", values)

        assertEquals(1, remoteStore.replaceAllCalls)
        assertEquals(0, remoteStore.putStringCalls)
        assertEquals(0, remoteStore.clearCalls)
        assertEquals("hash_v250", AgentConfig.getRemoteConfigHash(null))
        assertEquals("default", AgentConfig.getRemoteString(null, "obsolete.key", "default"))
        assertEquals("default", AgentConfig.getRemoteString(null, "null.ignored", "default"))
        assertEquals("星河 · {deviceName}", AgentConfig.getRemoteString(null, NotificationTemplateRenderer.KEY_TITLE_TEMPLATE, ""))
        assertEquals("{groupName}", AgentConfig.getRemoteString(null, NotificationTemplateRenderer.KEY_SUB_TEXT_TEMPLATE, ""))

        val policy = AgentConfig.getLockedScreenPolicy(null)
        assertEquals("minimal_stealth", policy.preset)
        assertEquals("企业终端", policy.headerTitleTemplate)
        assertFalse(policy.showOnlineStatus)
        assertTrue(policy.noticeEnabled)
        assertEquals("danger", policy.noticeTone)
        assertFalse(policy.showFooterVersion)
        assertFalse(policy.showFooterUnlockButton)

        // Malformed lockedScreenConfig safely falls back to default
        AgentConfig.saveRemoteConfig(
            null,
            "hash_bad",
            JSONObject().put(LockedScreenPolicy.KEY_LOCKED_SCREEN_CONFIG, "{not-valid")
        )
        assertEquals(LockedScreenPolicy.DEFAULT, AgentConfig.getLockedScreenPolicy(null))
    }
}

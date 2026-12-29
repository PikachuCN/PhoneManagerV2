package com.mcms.phonemanager.agent.core

import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong

class OpsPasswordGuardTest {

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
    private val fakeClock = AtomicLong(100_000L)

    @Before
    fun setUp() {
        RingLogBuffer.androidLogcatEnabled = false
        AgentConfig.resetTestOverrides()
        OpsPasswordGuard.resetForTest()
        coreStore = InMemoryStore()
        remoteStore = InMemoryStore()
        AgentConfig.testCoreStore = coreStore
        AgentConfig.testRemoteStore = remoteStore
        AgentConfig.testDefaultServerUrlOverride = ""
        AgentConfig.testDefaultTokenOverride = ""
        OpsPasswordGuard.monotonicClockMs = { fakeClock.get() }
    }

    @After
    fun tearDown() {
        OpsPasswordGuard.resetForTest()
        AgentConfig.resetTestOverrides()
    }

    private fun enrollWithPassword(required: Boolean, hash: String) {
        AgentConfig.saveEnrollment(null, "https://pm.example.com", "secret_abc")
        val cfg = JSONObject()
            .put(OpsPasswordGuard.KEY_PASSWORD_REQUIRED, required.toString())
            .put(OpsPasswordGuard.KEY_PASSWORD_HASH, hash)
        AgentConfig.saveRemoteConfig(null, "hash1", cfg)
    }

    @Test
    fun `unbound device never requires ops password even if remote config enables it`() {
        val validHash = OpsPasswordGuard.computeSaltedHash("0102030405060708", "886699")
        val cfg = JSONObject()
            .put(OpsPasswordGuard.KEY_PASSWORD_REQUIRED, "true")
            .put(OpsPasswordGuard.KEY_PASSWORD_HASH, validHash)
        AgentConfig.saveRemoteConfig(null, "hash1", cfg)

        assertFalse(AgentConfig.isEnrolled(null))
        assertFalse(OpsPasswordGuard.isPasswordRequired(null))

        val res = OpsPasswordGuard.verify(null, "anything")
        assertTrue(res.ok)
        assertEquals(0L, res.lockedRemainingSec)
    }

    @Test
    fun `enrolled device requires password only when flag enabled and hash format valid`() {
        val validHash = OpsPasswordGuard.computeSaltedHash("a1b2c3d4e5f60708", "ops@2026")

        enrollWithPassword(required = false, hash = validHash)
        assertFalse(OpsPasswordGuard.isPasswordRequired(null))

        enrollWithPassword(required = true, hash = "")
        assertFalse(OpsPasswordGuard.isPasswordRequired(null))

        enrollWithPassword(required = true, hash = "plaintext_not_hashed")
        assertFalse(OpsPasswordGuard.isPasswordRequired(null))

        enrollWithPassword(required = true, hash = "sha256\$nothex!\$1234")
        assertFalse(OpsPasswordGuard.isPasswordRequired(null))

        enrollWithPassword(required = true, hash = validHash)
        assertTrue(OpsPasswordGuard.isPasswordRequired(null))
    }

    @Test
    fun `constant-time salted sha256 verification matches server format and rejects wrong password`() {
        // Cross-check SHA-256("0102030405060708:886699")
        val hash = OpsPasswordGuard.computeSaltedHash("0102030405060708", "886699")
        assertTrue(hash.startsWith("sha256\$0102030405060708\$"))
        assertEquals(7 + 16 + 1 + 64, hash.length)
        assertTrue(OpsPasswordGuard.isValidHashFormat(hash))

        enrollWithPassword(required = true, hash = hash)

        assertFalse(OpsPasswordGuard.verify(null, "886698").ok)
        assertFalse(OpsPasswordGuard.verify(null, "").ok)

        val okRes = OpsPasswordGuard.verify(null, "886699")
        assertTrue(okRes.ok)
        assertEquals(0L, okRes.lockedRemainingSec)
        assertEquals(OpsPasswordGuard.MAX_FAILED_ATTEMPTS, okRes.remainingAttempts)
    }

    @Test
    fun `5 consecutive wrong attempts lock for 30s on monotonic clock and unlock after cooldown`() {
        val hash = OpsPasswordGuard.computeSaltedHash("deadbeefcafebabe", "Pass1234")
        enrollWithPassword(required = true, hash = hash)

        for (attempt in 1..4) {
            val res = OpsPasswordGuard.verify(null, "wrong-$attempt")
            assertFalse(res.ok)
            assertEquals(0L, res.lockedRemainingSec)
            assertEquals(OpsPasswordGuard.MAX_FAILED_ATTEMPTS - attempt, res.remainingAttempts)
            assertEquals(0L, OpsPasswordGuard.checkLockoutRemainingSec(null))
        }

        // 5th failure triggers 30s lockout
        val lockRes = OpsPasswordGuard.verify(null, "wrong-5")
        assertFalse(lockRes.ok)
        assertEquals(30L, lockRes.lockedRemainingSec)
        assertEquals(0, lockRes.remainingAttempts)
        assertEquals(30L, OpsPasswordGuard.checkLockoutRemainingSec(null))

        // Advance 10s -> still locked (20s remaining), even correct password must fail
        fakeClock.addAndGet(10_000L)
        assertEquals(20L, OpsPasswordGuard.checkLockoutRemainingSec(null))
        val lockedCorrect = OpsPasswordGuard.verify(null, "Pass1234")
        assertFalse(lockedCorrect.ok)
        assertEquals(20L, lockedCorrect.lockedRemainingSec)

        // Advance another 19.5s (total 29.5s) -> still 1s remaining (ceiling)
        fakeClock.addAndGet(19_500L)
        assertEquals(1L, OpsPasswordGuard.checkLockoutRemainingSec(null))

        // Advance past 30s -> unlocked and correct password succeeds!
        fakeClock.addAndGet(600L)
        assertEquals(0L, OpsPasswordGuard.checkLockoutRemainingSec(null))
        val unlockedRes = OpsPasswordGuard.verify(null, "Pass1234")
        assertTrue(unlockedRes.ok)
        assertEquals(0L, unlockedRes.lockedRemainingSec)
    }

    @Test
    fun `ScreenKeepAliveCoordinator policy rules evaluate smart aggressive standard and legacy audio`() {
        assertEquals("smart", ScreenKeepAliveCoordinator.normalizeMode(null))
        assertEquals("smart", ScreenKeepAliveCoordinator.normalizeMode("unknown"))
        assertEquals("aggressive", ScreenKeepAliveCoordinator.normalizeMode("AGGRESSIVE"))
        assertEquals("standard", ScreenKeepAliveCoordinator.normalizeMode("standard"))

        // Aggressive OEM detection
        assertTrue(ScreenKeepAliveCoordinator.isAggressiveOem("Xiaomi", "Redmi"))
        assertTrue(ScreenKeepAliveCoordinator.isAggressiveOem("OPPO", "Realme"))
        assertTrue(ScreenKeepAliveCoordinator.isAggressiveOem("OnePlus", "OnePlus"))
        assertTrue(ScreenKeepAliveCoordinator.isAggressiveOem("vivo", "iQOO"))
        assertTrue(ScreenKeepAliveCoordinator.isAggressiveOem("HUAWEI", "HONOR"))
        assertTrue(ScreenKeepAliveCoordinator.isAggressiveOem("Meizu", "meizu"))
        assertFalse(ScreenKeepAliveCoordinator.isAggressiveOem("Google", "google"))

        // Smart mode: active ONLY on screen off AND (charging OR aggressive OEM)
        assertFalse(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "smart",
                legacySilentAudio = false,
                screenInteractive = true,
                charging = true,
                aggressiveOem = true,
                enrolled = true
            )
        )
        assertTrue(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "smart",
                legacySilentAudio = false,
                screenInteractive = false,
                charging = false,
                aggressiveOem = true,
                enrolled = true
            )
        )
        assertTrue(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "smart",
                legacySilentAudio = false,
                screenInteractive = false,
                charging = true,
                aggressiveOem = false,
                enrolled = true
            )
        )
        assertFalse(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "smart",
                legacySilentAudio = false,
                screenInteractive = false,
                charging = false,
                aggressiveOem = false,
                enrolled = true
            )
        )

        // Aggressive mode: 24/7 while enrolled, never when unbound
        assertTrue(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "aggressive",
                legacySilentAudio = false,
                screenInteractive = true,
                charging = false,
                aggressiveOem = false,
                enrolled = true
            )
        )
        assertFalse(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "aggressive",
                legacySilentAudio = false,
                screenInteractive = false,
                charging = true,
                aggressiveOem = true,
                enrolled = false
            )
        )

        // Standard mode: off unless legacy keepalive.silentAudio=true
        assertFalse(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "standard",
                legacySilentAudio = false,
                screenInteractive = false,
                charging = true,
                aggressiveOem = true,
                enrolled = true
            )
        )
        assertTrue(
            ScreenKeepAliveCoordinator.shouldRunSilentAudio(
                mode = "standard",
                legacySilentAudio = true,
                screenInteractive = true,
                charging = false,
                aggressiveOem = false,
                enrolled = true
            )
        )
    }
}

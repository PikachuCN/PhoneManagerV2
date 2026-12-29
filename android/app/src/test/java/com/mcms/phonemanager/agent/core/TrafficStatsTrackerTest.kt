package com.mcms.phonemanager.agent.core

import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.concurrent.ConcurrentHashMap

class TrafficStatsTrackerTest {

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
    private lateinit var trafficStore: InMemoryStore

    private var currentDay = "2026-12-28"
    private var currentBoot = "boot-1000"
    private var rawCounters = TrafficStatsTracker.RawCounters(0L, 0L, 0L, 0L, 0L, 0L)

    private val mb = 1024L * 1024L

    @Before
    fun setUp() {
        RingLogBuffer.androidLogcatEnabled = false
        AgentConfig.resetTestOverrides()
        TrafficStatsTracker.resetForTest()

        coreStore = InMemoryStore()
        remoteStore = InMemoryStore()
        trafficStore = InMemoryStore()
        AgentConfig.testCoreStore = coreStore
        AgentConfig.testRemoteStore = remoteStore
        TrafficStatsTracker.testStore = trafficStore

        currentDay = "2026-12-28"
        currentBoot = "boot-1000"
        rawCounters = TrafficStatsTracker.RawCounters(1000L, 2000L, 5000L, 6000L, 10000L, 12000L)
        TrafficStatsTracker.todayProvider = { currentDay }
        TrafficStatsTracker.bootIdProvider = { currentBoot }
        TrafficStatsTracker.rawCounterProvider = { rawCounters }
    }

    @After
    fun tearDown() {
        TrafficStatsTracker.resetForTest()
        AgentConfig.resetTestOverrides()
    }

    @Test
    fun `persists daily and monthly totals across reboot without spike or clearing`() {
        // Tick 1: initializes baseline -> deltas 0
        val init = TrafficStatsTracker.snapshotDeltas(null, 0L, 0L, onCellularTransport = false)
        assertEquals(0L, init.agentTxDelta)
        assertEquals(0L, init.agentCellularDelta)

        // Tick 2: 2 MB agent traffic (1 MB proxy on 4G + 1 MB tunnel on Wi-Fi)
        rawCounters = TrafficStatsTracker.RawCounters(
            agentTx = 1000L + 1 * mb,
            agentRx = 2000L + 1 * mb,
            mobileTx = 5000L + 512 * 1024L,
            mobileRx = 6000L + 512 * 1024L,
            totalTx = 10000L + 1 * mb,
            totalRx = 12000L + 1 * mb
        )
        val d2 = TrafficStatsTracker.snapshotDeltas(null, 512 * 1024L, 512 * 1024L, onCellularTransport = false)
        assertEquals(1 * mb, d2.agentTxDelta)
        assertEquals(1 * mb, d2.agentRxDelta)
        assertEquals(1 * mb, d2.agentCellularDelta)

        val qBeforeReboot = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(2 * mb, qBeforeReboot.todayAgentBytes)
        assertEquals(1 * mb, qBeforeReboot.todayProxyBytes)
        assertEquals(1 * mb, qBeforeReboot.todayCellularBytes)
        assertEquals(1 * mb, qBeforeReboot.todayControlOtaBytes)
        assertEquals(2 * mb, qBeforeReboot.monthAgentBytes)

        // Simulate OS reboot: new boot_id and kernel counters reset near 0
        currentBoot = "boot-2000"
        rawCounters = TrafficStatsTracker.RawCounters(500L, 500L, 800L, 800L, 1200L, 1200L)
        TrafficStatsTracker.simulateProcessRestartForTest()

        val afterRebootInit = TrafficStatsTracker.snapshotDeltas(null, 0L, 0L, onCellularTransport = true)
        assertEquals(0L, afterRebootInit.agentTxDelta)
        assertEquals(0L, afterRebootInit.agentRxDelta)
        assertEquals(0L, afterRebootInit.agentCellularDelta)

        // Daily & monthly accumulated totals MUST survive reboot intact!
        val qAfterReboot = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(2 * mb, qAfterReboot.todayAgentBytes)
        assertEquals(1 * mb, qAfterReboot.todayCellularBytes)
        assertEquals(2 * mb, qAfterReboot.monthAgentBytes)

        // Tick 4 on cellular-only transport: 3 MB agent traffic -> full 3 MB attributed to cellular!
        rawCounters = TrafficStatsTracker.RawCounters(
            agentTx = 500L + 1 * mb,
            agentRx = 500L + 2 * mb,
            mobileTx = 800L + 1 * mb,
            mobileRx = 800L + 2 * mb,
            totalTx = 1200L + 1 * mb,
            totalRx = 1200L + 2 * mb
        )
        val d4 = TrafficStatsTracker.snapshotDeltas(null, 512 * 1024L, 512 * 1024L, onCellularTransport = true)
        assertEquals(3 * mb, d4.agentCellularDelta)

        val qFinal = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(5 * mb, qFinal.todayAgentBytes)
        assertEquals(4 * mb, qFinal.todayCellularBytes)
        assertEquals(5 * mb, qFinal.monthAgentBytes)
    }

    @Test
    fun `cross-day and cross-month rollovers reset only the expired bucket`() {
        TrafficStatsTracker.syncFromServer(
            context = null,
            todayAgentBytes = 10 * mb,
            todayProxyBytes = 8 * mb,
            todayCellularBytes = 8 * mb,
            monthAgentBytes = 50 * mb,
            monthProxyBytes = 40 * mb,
            monthCellularBytes = 40 * mb,
            dailyQuotaMb = 5L,
            monthlyQuotaMb = 100L,
            autoCircuitBreak = true,
            serverQuotaExceeded = true,
            serverQuotaReason = "今日超额"
        )
        val day1 = TrafficStatsTracker.evaluateQuota(null)
        assertTrue(day1.exceeded)
        assertTrue(day1.circuitOpen)
        assertEquals(100, day1.dailyPercent)
        assertEquals(40, day1.monthlyPercent)

        // Next day in same month -> today resets to 0 & daily circuit clears, month stays 40/50 MB!
        currentDay = "2026-12-29"
        val day2 = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(0L, day2.todayAgentBytes)
        assertEquals(0L, day2.todayProxyBytes)
        assertEquals(0L, day2.todayCellularBytes)
        assertEquals(50 * mb, day2.monthAgentBytes)
        assertEquals(40 * mb, day2.monthCellularBytes)
        assertFalse(day2.exceeded)
        assertFalse(day2.circuitOpen)

        // Next month -> both today and month reset to 0!
        currentDay = "2027-01-01"
        val nextMonth = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(0L, nextMonth.todayAgentBytes)
        assertEquals(0L, nextMonth.monthAgentBytes)
        assertEquals(0L, nextMonth.monthCellularBytes)
        assertEquals(0, nextMonth.monthlyPercent)
        assertFalse(nextMonth.exceeded)
    }

    @Test
    fun `evaluates 80 percent warning, 100 percent circuit break, metric modes, and admin bypass`() {
        // 80% warning threshold (8 MB / 10 MB)
        TrafficStatsTracker.syncFromServer(
            context = null,
            todayAgentBytes = 9 * mb,
            todayProxyBytes = 8 * mb,
            todayCellularBytes = 8 * mb,
            monthAgentBytes = 9 * mb,
            monthProxyBytes = 8 * mb,
            monthCellularBytes = 8 * mb,
            dailyQuotaMb = 10L,
            monthlyQuotaMb = 100L,
            autoCircuitBreak = true
        )
        val warn = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(80, warn.dailyPercent)
        assertTrue(warn.warning)
        assertFalse(warn.exceeded)
        assertFalse(warn.circuitOpen)

        // Cross 100% -> circuitOpen = true
        TrafficStatsTracker.syncFromServer(
            context = null,
            todayAgentBytes = 12 * mb,
            todayProxyBytes = 10 * mb,
            todayCellularBytes = 10 * mb,
            monthAgentBytes = 12 * mb,
            monthProxyBytes = 10 * mb,
            monthCellularBytes = 10 * mb,
            dailyQuotaMb = 10L,
            monthlyQuotaMb = 100L,
            autoCircuitBreak = true
        )
        val tripped = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(100, tripped.dailyPercent)
        assertFalse(tripped.warning)
        assertTrue(tripped.exceeded)
        assertTrue(tripped.circuitOpen)
        assertTrue(tripped.reason.contains("暂停"))

        // Admin grants today bypass ("2026-12-28") -> circuit closes immediately
        TrafficStatsTracker.syncFromServer(
            context = null,
            trafficQuota = JSONObject()
                .put("todayAgentBytes", 12 * mb)
                .put("todayProxyBytes", 10 * mb)
                .put("todayCellularBytes", 10 * mb)
                .put("monthAgentBytes", 12 * mb)
                .put("monthProxyBytes", 10 * mb)
                .put("monthCellularBytes", 10 * mb)
                .put("dailyQuotaMb", 10L)
                .put("monthlyQuotaMb", 100L)
                .put("autoCircuitBreak", true)
                .put("quotaMetric", TrafficStatsTracker.METRIC_CELLULAR_AND_PROXY)
                .put("quotaBypassPeriod", "2026-12-28")
                .put("quotaExceeded", false)
        )
        val bypassed = TrafficStatsTracker.evaluateQuota(null)
        assertFalse(bypassed.exceeded)
        assertFalse(bypassed.circuitOpen)

        // Switch metric to agent_total with autoCircuitBreak = false -> exceeded=true, circuitOpen=false
        TrafficStatsTracker.syncFromServer(
            context = null,
            todayAgentBytes = 15 * mb,
            todayProxyBytes = 2 * mb,
            todayCellularBytes = 2 * mb,
            monthAgentBytes = 15 * mb,
            monthProxyBytes = 2 * mb,
            monthCellularBytes = 2 * mb,
            dailyQuotaMb = 12L,
            monthlyQuotaMb = 0L,
            autoCircuitBreak = false,
            quotaMetric = TrafficStatsTracker.METRIC_AGENT_TOTAL,
            quotaBypassPeriod = ""
        )
        val agentTotalStatus = TrafficStatsTracker.evaluateQuota(null)
        assertEquals(15 * mb, agentTotalStatus.dailyUsedBytes)
        assertTrue(agentTotalStatus.exceeded)
        assertFalse(agentTotalStatus.circuitOpen)
    }

    @Test
    fun `formatBytes renders human readable units`() {
        assertEquals("0 B", TrafficStatsTracker.formatBytes(0L))
        assertEquals("512 B", TrafficStatsTracker.formatBytes(512L))
        assertEquals("1.5 KB", TrafficStatsTracker.formatBytes(1536L))
        assertEquals("10.0 MB", TrafficStatsTracker.formatBytes(10 * mb))
        assertEquals("1.50 GB", TrafficStatsTracker.formatBytes(1536 * mb))
    }
}

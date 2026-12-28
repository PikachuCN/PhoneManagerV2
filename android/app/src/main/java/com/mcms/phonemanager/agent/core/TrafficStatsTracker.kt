package com.mcms.phonemanager.agent.core

import android.content.Context
import android.net.TrafficStats
import android.os.Process
import android.os.SystemClock
import org.json.JSONObject
import java.time.LocalDate
import java.util.Locale
import java.util.concurrent.atomic.AtomicLong

/**
 * Persisted `TrafficStats` delta tracker, daily/monthly accumulator, and quota circuit evaluator.
 *
 * Guarantees:
 * - Uses Device Protected Storage (`createDeviceProtectedStorageContext`) for DirectBoot safety.
 * - Detects OS reboots via `boot_id` so kernel counter resets never produce inflated spikes AND
 *   never clear accumulated daily (`YYYY-MM-DD`) / monthly (`YYYY-MM`) totals.
 * - Reconciles with server `trafficQuota` snapshots via `max(local, server)` so app reinstall /
 *   data clear never loses already-consumed daily/monthly traffic.
 * - Evaluates daily & monthly quotas (supporting `cellular_and_proxy` and `agent_total` metrics
 *   plus admin temporary `quotaBypassPeriod` matching `YYYY-MM-DD` or `YYYY-MM`).
 */
object TrafficStatsTracker {

    private const val PREF_TRAFFIC = "pm_traffic_baseline_v2"
    private const val K_AGENT_TX = "agent_tx"
    private const val K_AGENT_RX = "agent_rx"
    private const val K_MOBILE_TX = "mobile_tx"
    private const val K_MOBILE_RX = "mobile_rx"
    private const val K_TOTAL_TX = "total_tx"
    private const val K_TOTAL_RX = "total_rx"
    private const val K_BOOT_ID = "boot_id"

    private const val K_DAY_KEY = "day_key"
    private const val K_TODAY_AGENT = "today_agent_bytes"
    private const val K_TODAY_PROXY = "today_proxy_bytes"
    private const val K_TODAY_CELLULAR = "today_cellular_bytes"
    private const val K_TODAY_CONTROL_OTA = "today_control_ota_bytes"

    private const val K_MONTH_KEY = "month_key"
    private const val K_MONTH_AGENT = "month_agent_bytes"
    private const val K_MONTH_PROXY = "month_proxy_bytes"
    private const val K_MONTH_CELLULAR = "month_cellular_bytes"
    private const val K_MONTH_CONTROL_OTA = "month_control_ota_bytes"

    private const val K_QUOTA_SYNCED = "quota_synced"
    private const val K_QUOTA_SYNCED_DAY = "quota_synced_day"
    private const val K_QUOTA_DAILY_MB = "quota_daily_mb"
    private const val K_QUOTA_MONTHLY_MB = "quota_monthly_mb"
    private const val K_QUOTA_AUTO_CIRCUIT = "quota_auto_circuit_break"
    private const val K_QUOTA_METRIC = "quota_metric"
    private const val K_QUOTA_BYPASS_PERIOD = "quota_bypass_period"
    private const val K_QUOTA_SERVER_EXCEEDED = "quota_server_exceeded"
    private const val K_QUOTA_SERVER_REASON = "quota_server_reason"

    const val METRIC_CELLULAR_AND_PROXY = "cellular_and_proxy"
    const val METRIC_AGENT_TOTAL = "agent_total"

    private const val BYTES_PER_MB = 1024L * 1024L
    private const val WARNING_PERCENT = 80

    internal data class RawCounters(
        val agentTx: Long,
        val agentRx: Long,
        val mobileTx: Long,
        val mobileRx: Long,
        val totalTx: Long,
        val totalRx: Long
    )

    data class TrafficDeltas(
        val agentTxDelta: Long,
        val agentRxDelta: Long,
        val agentCellularDelta: Long,
        val mobileTxDelta: Long,
        val mobileRxDelta: Long,
        val wifiTxDelta: Long,
        val wifiRxDelta: Long,
        val proxyTxDelta: Long,
        val proxyRxDelta: Long,
        val otaBytesDelta: Long,
        val logBytesDelta: Long
    )

    data class QuotaStatus(
        val todayAgentBytes: Long = 0L,
        val todayProxyBytes: Long = 0L,
        val todayCellularBytes: Long = 0L,
        val todayControlOtaBytes: Long = 0L,
        val monthAgentBytes: Long = 0L,
        val monthProxyBytes: Long = 0L,
        val monthCellularBytes: Long = 0L,
        val monthControlOtaBytes: Long = 0L,
        val dailyQuotaMb: Long = 0L,
        val monthlyQuotaMb: Long = 0L,
        val dailyUsedBytes: Long = 0L,
        val monthlyUsedBytes: Long = 0L,
        val dailyPercent: Int = 0,
        val monthlyPercent: Int = 0,
        val warning: Boolean = false,
        val exceeded: Boolean = false,
        val circuitOpen: Boolean = false,
        val reason: String = ""
    )

    private val defaultBootId: String by lazy {
        val elapsed = try {
            SystemClock.elapsedRealtime()
        } catch (_: Throwable) {
            0L
        }
        val bootSec = (System.currentTimeMillis() - elapsed) / 1000L
        "boot-$bootSec"
    }

    @Volatile internal var testStore: AgentConfig.KeyValueStore? = null
    @Volatile internal var todayProvider: () -> String = { LocalDate.now().toString() }
    @Volatile internal var bootIdProvider: () -> String = { defaultBootId }
    @Volatile internal var rawCounterProvider: () -> RawCounters = { readSystemCounters() }

    @Volatile private var baselineLoaded = false
    @Volatile private var lastAgentTx = 0L
    @Volatile private var lastAgentRx = 0L
    @Volatile private var lastMobileTx = 0L
    @Volatile private var lastMobileRx = 0L
    @Volatile private var lastTotalTx = 0L
    @Volatile private var lastTotalRx = 0L

    // In-process cumulative counters for SOCKS5 proxy breakdown
    @Volatile private var lastProxyIn = 0L
    @Volatile private var lastProxyOut = 0L

    private val otaDownloadBytes = AtomicLong(0L)
    private val logUploadBytes = AtomicLong(0L)

    @Synchronized
    internal fun resetForTest() {
        testStore = null
        todayProvider = { LocalDate.now().toString() }
        bootIdProvider = { defaultBootId }
        rawCounterProvider = { readSystemCounters() }
        baselineLoaded = false
        lastAgentTx = 0L
        lastAgentRx = 0L
        lastMobileTx = 0L
        lastMobileRx = 0L
        lastTotalTx = 0L
        lastTotalRx = 0L
        lastProxyIn = 0L
        lastProxyOut = 0L
        otaDownloadBytes.set(0L)
        logUploadBytes.set(0L)
    }

    @Synchronized
    internal fun simulateProcessRestartForTest() {
        baselineLoaded = false
        lastProxyIn = 0L
        lastProxyOut = 0L
    }

    fun recordOtaBytes(bytes: Long) {
        if (bytes > 0L) otaDownloadBytes.addAndGet(bytes)
    }

    fun recordLogBytes(bytes: Long) {
        if (bytes > 0L) logUploadBytes.addAndGet(bytes)
    }

    @Synchronized
    fun snapshotDeltas(
        context: Context?,
        totalProxyBytesIn: Long,
        totalProxyBytesOut: Long,
        onCellularTransport: Boolean = false
    ): TrafficDeltas {
        val counters = rawCounterProvider()
        val store = trafficStore(context)
        val curBootId = bootIdProvider()

        if (!baselineLoaded) {
            val savedBoot = store.getString(K_BOOT_ID, null)
            if (savedBoot == null || savedBoot != curBootId) {
                lastAgentTx = counters.agentTx
                lastAgentRx = counters.agentRx
                lastMobileTx = counters.mobileTx
                lastMobileRx = counters.mobileRx
                lastTotalTx = counters.totalTx
                lastTotalRx = counters.totalRx
                RingLogBuffer.traceLocal("Traffic", "Baseline initialized (boot=$curBootId)")
            } else {
                lastAgentTx = store.getLong(K_AGENT_TX, counters.agentTx)
                lastAgentRx = store.getLong(K_AGENT_RX, counters.agentRx)
                lastMobileTx = store.getLong(K_MOBILE_TX, counters.mobileTx)
                lastMobileRx = store.getLong(K_MOBILE_RX, counters.mobileRx)
                lastTotalTx = store.getLong(K_TOTAL_TX, counters.totalTx)
                lastTotalRx = store.getLong(K_TOTAL_RX, counters.totalRx)
            }
            baselineLoaded = true
        }

        val agentTxDelta = safeDelta(counters.agentTx, lastAgentTx)
        val agentRxDelta = safeDelta(counters.agentRx, lastAgentRx)
        val mobileTxDelta = safeDelta(counters.mobileTx, lastMobileTx)
        val mobileRxDelta = safeDelta(counters.mobileRx, lastMobileRx)
        val totalTxDelta = safeDelta(counters.totalTx, lastTotalTx)
        val totalRxDelta = safeDelta(counters.totalRx, lastTotalRx)
        val wifiTxDelta = (totalTxDelta - mobileTxDelta).coerceAtLeast(0L)
        val wifiRxDelta = (totalRxDelta - mobileRxDelta).coerceAtLeast(0L)

        lastAgentTx = counters.agentTx
        lastAgentRx = counters.agentRx
        lastMobileTx = counters.mobileTx
        lastMobileRx = counters.mobileRx
        lastTotalTx = counters.totalTx
        lastTotalRx = counters.totalRx

        store.putLong(K_AGENT_TX, counters.agentTx)
        store.putLong(K_AGENT_RX, counters.agentRx)
        store.putLong(K_MOBILE_TX, counters.mobileTx)
        store.putLong(K_MOBILE_RX, counters.mobileRx)
        store.putLong(K_TOTAL_TX, counters.totalTx)
        store.putLong(K_TOTAL_RX, counters.totalRx)
        store.putString(K_BOOT_ID, curBootId)

        val proxyTxDelta = safeDelta(totalProxyBytesIn, lastProxyIn)
        val proxyRxDelta = safeDelta(totalProxyBytesOut, lastProxyOut)
        lastProxyIn = totalProxyBytesIn
        lastProxyOut = totalProxyBytesOut

        val otaDelta = otaDownloadBytes.getAndSet(0L)
        val logDelta = logUploadBytes.getAndSet(0L)

        val agentTotalDelta = agentTxDelta + agentRxDelta
        val proxyTotalDelta = proxyTxDelta + proxyRxDelta
        val mobileTotalDelta = mobileTxDelta + mobileRxDelta
        val wifiTotalDelta = wifiTxDelta + wifiRxDelta

        val agentCellularDelta = when {
            onCellularTransport -> maxOf(agentTotalDelta, proxyTotalDelta)
            wifiTotalDelta == 0L && mobileTotalDelta > 0L ->
                maxOf(proxyTotalDelta, minOf(agentTotalDelta, mobileTotalDelta))
            else -> proxyTotalDelta
        }
        val controlOtaDelta = maxOf((agentTotalDelta - proxyTotalDelta).coerceAtLeast(0L), otaDelta + logDelta)
        val effectiveAgentDelta = maxOf(agentTotalDelta, proxyTotalDelta + otaDelta + logDelta)

        // Accumulate into persisted daily & monthly buckets (surviving reboots on same day/month)
        val today = todayProvider()
        ensurePeriodRolloverLocked(store, today)

        if (effectiveAgentDelta > 0L || proxyTotalDelta > 0L || agentCellularDelta > 0L || controlOtaDelta > 0L) {
            store.putLong(K_TODAY_AGENT, store.getLong(K_TODAY_AGENT, 0L) + effectiveAgentDelta)
            store.putLong(K_TODAY_PROXY, store.getLong(K_TODAY_PROXY, 0L) + proxyTotalDelta)
            store.putLong(K_TODAY_CELLULAR, store.getLong(K_TODAY_CELLULAR, 0L) + agentCellularDelta)
            store.putLong(K_TODAY_CONTROL_OTA, store.getLong(K_TODAY_CONTROL_OTA, 0L) + controlOtaDelta)

            store.putLong(K_MONTH_AGENT, store.getLong(K_MONTH_AGENT, 0L) + effectiveAgentDelta)
            store.putLong(K_MONTH_PROXY, store.getLong(K_MONTH_PROXY, 0L) + proxyTotalDelta)
            store.putLong(K_MONTH_CELLULAR, store.getLong(K_MONTH_CELLULAR, 0L) + agentCellularDelta)
            store.putLong(K_MONTH_CONTROL_OTA, store.getLong(K_MONTH_CONTROL_OTA, 0L) + controlOtaDelta)
        }

        return TrafficDeltas(
            agentTxDelta = agentTxDelta,
            agentRxDelta = agentRxDelta,
            agentCellularDelta = agentCellularDelta,
            mobileTxDelta = mobileTxDelta,
            mobileRxDelta = mobileRxDelta,
            wifiTxDelta = wifiTxDelta,
            wifiRxDelta = wifiRxDelta,
            proxyTxDelta = proxyTxDelta,
            proxyRxDelta = proxyRxDelta,
            otaBytesDelta = otaDelta,
            logBytesDelta = logDelta
        )
    }

    /** Reconciles persisted daily/monthly counters and quota settings from server `trafficQuota` JSON. */
    @Synchronized
    fun syncFromServer(context: Context?, trafficQuota: JSONObject?) {
        if (trafficQuota == null) return
        syncFromServer(
            context = context,
            todayAgentBytes = trafficQuota.optLong("todayAgentBytes", 0L),
            todayProxyBytes = trafficQuota.optLong("todayProxyBytes", 0L),
            todayCellularBytes = trafficQuota.optLong("todayCellularBytes", 0L),
            monthAgentBytes = trafficQuota.optLong("monthAgentBytes", 0L),
            monthProxyBytes = trafficQuota.optLong("monthProxyBytes", 0L),
            monthCellularBytes = trafficQuota.optLong("monthCellularBytes", 0L),
            dailyQuotaMb = trafficQuota.optLong("dailyQuotaMb", 0L),
            monthlyQuotaMb = trafficQuota.optLong("monthlyQuotaMb", 0L),
            autoCircuitBreak = trafficQuota.optBoolean("autoCircuitBreak", true),
            quotaMetric = trafficQuota.optString("quotaMetric", METRIC_CELLULAR_AND_PROXY),
            quotaBypassPeriod = trafficQuota.optString("quotaBypassPeriod", ""),
            serverQuotaExceeded = trafficQuota.optBoolean("quotaExceeded", false),
            serverQuotaReason = trafficQuota.optString("quotaReason", "")
        )
    }

    /** Reconciles persisted daily/monthly counters and quota policy from server values. */
    @Synchronized
    fun syncFromServer(
        context: Context?,
        todayAgentBytes: Long = 0L,
        todayProxyBytes: Long = 0L,
        todayCellularBytes: Long = 0L,
        monthAgentBytes: Long = 0L,
        monthProxyBytes: Long = 0L,
        monthCellularBytes: Long = 0L,
        dailyQuotaMb: Long = 0L,
        monthlyQuotaMb: Long = 0L,
        autoCircuitBreak: Boolean = true,
        quotaMetric: String = METRIC_CELLULAR_AND_PROXY,
        quotaBypassPeriod: String = "",
        serverQuotaExceeded: Boolean = false,
        serverQuotaReason: String = ""
    ) {
        val store = trafficStore(context)
        val today = todayProvider()
        ensurePeriodRolloverLocked(store, today)

        val mergedTodayAgent = maxOf(store.getLong(K_TODAY_AGENT, 0L), todayAgentBytes.coerceAtLeast(0L))
        val mergedTodayProxy = maxOf(store.getLong(K_TODAY_PROXY, 0L), todayProxyBytes.coerceAtLeast(0L))
        val mergedTodayCell = maxOf(store.getLong(K_TODAY_CELLULAR, 0L), todayCellularBytes.coerceAtLeast(0L))
        val mergedTodayCtrl = maxOf(
            store.getLong(K_TODAY_CONTROL_OTA, 0L),
            (mergedTodayAgent - mergedTodayProxy).coerceAtLeast(0L)
        )

        val mergedMonthAgent = maxOf(store.getLong(K_MONTH_AGENT, 0L), monthAgentBytes.coerceAtLeast(0L), mergedTodayAgent)
        val mergedMonthProxy = maxOf(store.getLong(K_MONTH_PROXY, 0L), monthProxyBytes.coerceAtLeast(0L), mergedTodayProxy)
        val mergedMonthCell = maxOf(store.getLong(K_MONTH_CELLULAR, 0L), monthCellularBytes.coerceAtLeast(0L), mergedTodayCell)
        val mergedMonthCtrl = maxOf(
            store.getLong(K_MONTH_CONTROL_OTA, 0L),
            (mergedMonthAgent - mergedMonthProxy).coerceAtLeast(0L),
            mergedTodayCtrl
        )

        store.putLong(K_TODAY_AGENT, mergedTodayAgent)
        store.putLong(K_TODAY_PROXY, mergedTodayProxy)
        store.putLong(K_TODAY_CELLULAR, mergedTodayCell)
        store.putLong(K_TODAY_CONTROL_OTA, mergedTodayCtrl)

        store.putLong(K_MONTH_AGENT, mergedMonthAgent)
        store.putLong(K_MONTH_PROXY, mergedMonthProxy)
        store.putLong(K_MONTH_CELLULAR, mergedMonthCell)
        store.putLong(K_MONTH_CONTROL_OTA, mergedMonthCtrl)

        store.putBoolean(K_QUOTA_SYNCED, true)
        store.putString(K_QUOTA_SYNCED_DAY, today)
        store.putLong(K_QUOTA_DAILY_MB, dailyQuotaMb.coerceAtLeast(0L))
        store.putLong(K_QUOTA_MONTHLY_MB, monthlyQuotaMb.coerceAtLeast(0L))
        store.putBoolean(K_QUOTA_AUTO_CIRCUIT, autoCircuitBreak)
        store.putString(K_QUOTA_METRIC, normalizeMetric(quotaMetric))
        store.putString(K_QUOTA_BYPASS_PERIOD, quotaBypassPeriod.trim())
        store.putBoolean(K_QUOTA_SERVER_EXCEEDED, serverQuotaExceeded)
        store.putString(K_QUOTA_SERVER_REASON, serverQuotaReason.trim())
    }

    /** Clears server-synced quota/exceeded overrides when a device is manually unbound. */
    @Synchronized
    fun clearServerQuotaState(context: Context?) {
        val store = trafficStore(context)
        store.remove(K_QUOTA_SYNCED)
        store.remove(K_QUOTA_SYNCED_DAY)
        store.remove(K_QUOTA_DAILY_MB)
        store.remove(K_QUOTA_MONTHLY_MB)
        store.remove(K_QUOTA_AUTO_CIRCUIT)
        store.remove(K_QUOTA_METRIC)
        store.remove(K_QUOTA_BYPASS_PERIOD)
        store.remove(K_QUOTA_SERVER_EXCEEDED)
        store.remove(K_QUOTA_SERVER_REASON)
    }

    /** Evaluates current daily & monthly usage against active quotas and computes circuit-breaker status. */
    @Synchronized
    fun evaluateQuota(context: Context?): QuotaStatus {
        val store = trafficStore(context)
        val today = todayProvider()
        val month = today.take(7)
        ensurePeriodRolloverLocked(store, today)

        val todayAgent = store.getLong(K_TODAY_AGENT, 0L)
        val todayProxy = store.getLong(K_TODAY_PROXY, 0L)
        val todayCell = store.getLong(K_TODAY_CELLULAR, 0L)
        val todayCtrl = store.getLong(K_TODAY_CONTROL_OTA, 0L)

        val monthAgent = store.getLong(K_MONTH_AGENT, 0L)
        val monthProxy = store.getLong(K_MONTH_PROXY, 0L)
        val monthCell = store.getLong(K_MONTH_CELLULAR, 0L)
        val monthCtrl = store.getLong(K_MONTH_CONTROL_OTA, 0L)

        val synced = store.getBoolean(K_QUOTA_SYNCED, false)
        val syncedDay = store.getString(K_QUOTA_SYNCED_DAY, "") ?: ""
        val dailyQuotaMb = if (synced) {
            store.getLong(K_QUOTA_DAILY_MB, 0L).coerceAtLeast(0L)
        } else {
            AgentConfig.getRemoteLong(context, "traffic.dailyQuotaMb", 0L).coerceAtLeast(0L)
        }
        val monthlyQuotaMb = if (synced) {
            store.getLong(K_QUOTA_MONTHLY_MB, 0L).coerceAtLeast(0L)
        } else {
            AgentConfig.getRemoteLong(context, "traffic.monthlyQuotaMb", 0L).coerceAtLeast(0L)
        }
        val autoCircuitBreak = if (synced) {
            store.getBoolean(K_QUOTA_AUTO_CIRCUIT, true)
        } else {
            AgentConfig.getRemoteBool(context, "traffic.autoCircuitBreak", true)
        }
        val metric = if (synced) {
            normalizeMetric(store.getString(K_QUOTA_METRIC, METRIC_CELLULAR_AND_PROXY))
        } else {
            normalizeMetric(AgentConfig.getRemoteString(context, "traffic.quotaMetric", METRIC_CELLULAR_AND_PROXY))
        }
        val bypassPeriod = (store.getString(K_QUOTA_BYPASS_PERIOD, "") ?: "").trim()
        val serverExceeded = synced && syncedDay == today && store.getBoolean(K_QUOTA_SERVER_EXCEEDED, false)
        val serverReason = if (synced && syncedDay == today) {
            (store.getString(K_QUOTA_SERVER_REASON, "") ?: "").trim()
        } else {
            ""
        }

        val dailyUsedBytes = if (metric == METRIC_AGENT_TOTAL) {
            todayAgent
        } else {
            maxOf(todayCell, todayProxy)
        }
        val monthlyUsedBytes = if (metric == METRIC_AGENT_TOTAL) {
            monthAgent
        } else {
            maxOf(monthCell, monthProxy)
        }

        val dailyLimitBytes = dailyQuotaMb * BYTES_PER_MB
        val monthlyLimitBytes = monthlyQuotaMb * BYTES_PER_MB

        val dailyPercent = computePercent(dailyUsedBytes, dailyLimitBytes)
        val monthlyPercent = computePercent(monthlyUsedBytes, monthlyLimitBytes)

        val bypassed = bypassPeriod.isNotEmpty() && (bypassPeriod == today || bypassPeriod == month)
        val dailyHit = dailyQuotaMb > 0L && dailyUsedBytes >= dailyLimitBytes
        val monthlyHit = monthlyQuotaMb > 0L && monthlyUsedBytes >= monthlyLimitBytes

        val exceeded = !bypassed && (dailyHit || monthlyHit || serverExceeded)
        val warning = !exceeded && (
            (dailyQuotaMb > 0L && dailyPercent >= WARNING_PERCENT) ||
                (monthlyQuotaMb > 0L && monthlyPercent >= WARNING_PERCENT)
            )
        val circuitOpen = exceeded && autoCircuitBreak

        val reason = when {
            exceeded -> {
                val base = when {
                    dailyHit && monthlyHit -> "今日(${dailyQuotaMb}MB)与本月(${monthlyQuotaMb}MB)流量均已达上限"
                    dailyHit -> "今日流量已达上限 (${dailyQuotaMb} MB)"
                    monthlyHit -> "本月流量已达上限 (${monthlyQuotaMb} MB)"
                    serverReason.isNotEmpty() -> serverReason
                    else -> "流量已达配额上限"
                }
                if (circuitOpen && !base.contains("暂停")) {
                    "$base，已自动暂停 4G 代理保护"
                } else {
                    base
                }
            }
            warning -> {
                if (dailyQuotaMb > 0L && dailyPercent >= WARNING_PERCENT) {
                    "今日流量已使用 ${dailyPercent}%"
                } else {
                    "本月流量已使用 ${monthlyPercent}%"
                }
            }
            bypassed && (dailyHit || monthlyHit) -> "管理员已临时解除限流 ($bypassPeriod)"
            else -> ""
        }

        return QuotaStatus(
            todayAgentBytes = todayAgent,
            todayProxyBytes = todayProxy,
            todayCellularBytes = todayCell,
            todayControlOtaBytes = todayCtrl,
            monthAgentBytes = monthAgent,
            monthProxyBytes = monthProxy,
            monthCellularBytes = monthCell,
            monthControlOtaBytes = monthCtrl,
            dailyQuotaMb = dailyQuotaMb,
            monthlyQuotaMb = monthlyQuotaMb,
            dailyUsedBytes = dailyUsedBytes,
            monthlyUsedBytes = monthlyUsedBytes,
            dailyPercent = dailyPercent,
            monthlyPercent = monthlyPercent,
            warning = warning,
            exceeded = exceeded,
            circuitOpen = circuitOpen,
            reason = reason
        )
    }

    fun formatBytes(bytes: Long): String {
        val v = bytes.coerceAtLeast(0L)
        return when {
            v < 1024L -> "$v B"
            v < 1024L * 1024L -> String.format(Locale.US, "%.1f KB", v / 1024.0)
            v < 1024L * 1024L * 1024L -> String.format(Locale.US, "%.1f MB", v / (1024.0 * 1024.0))
            else -> String.format(Locale.US, "%.2f GB", v / (1024.0 * 1024.0 * 1024.0))
        }
    }

    fun safeDelta(cur: Long, last: Long): Long = if (cur >= last) cur - last else 0L

    private fun ensurePeriodRolloverLocked(store: AgentConfig.KeyValueStore, today: String) {
        val month = today.take(7)
        val savedDay = store.getString(K_DAY_KEY, null)
        val savedMonth = store.getString(K_MONTH_KEY, null)

        if (savedDay != today) {
            store.putString(K_DAY_KEY, today)
            store.putLong(K_TODAY_AGENT, 0L)
            store.putLong(K_TODAY_PROXY, 0L)
            store.putLong(K_TODAY_CELLULAR, 0L)
            store.putLong(K_TODAY_CONTROL_OTA, 0L)
            if (savedDay != null) {
                store.putBoolean(K_QUOTA_SERVER_EXCEEDED, false)
                store.putString(K_QUOTA_SERVER_REASON, "")
            }
        }
        if (savedMonth != month) {
            store.putString(K_MONTH_KEY, month)
            store.putLong(K_MONTH_AGENT, 0L)
            store.putLong(K_MONTH_PROXY, 0L)
            store.putLong(K_MONTH_CELLULAR, 0L)
            store.putLong(K_MONTH_CONTROL_OTA, 0L)
            if (savedMonth != null) {
                store.putBoolean(K_QUOTA_SERVER_EXCEEDED, false)
                store.putString(K_QUOTA_SERVER_REASON, "")
            }
        }
    }

    private fun computePercent(usedBytes: Long, limitBytes: Long): Int {
        if (limitBytes <= 0L || usedBytes <= 0L) return 0
        if (usedBytes >= limitBytes) return 100
        return ((usedBytes * 100L) / limitBytes).toInt().coerceIn(0, 99)
    }

    private fun normalizeMetric(raw: String?): String = when (raw?.trim()?.lowercase()) {
        METRIC_AGENT_TOTAL -> METRIC_AGENT_TOTAL
        else -> METRIC_CELLULAR_AND_PROXY
    }

    private fun trafficStore(context: Context?): AgentConfig.KeyValueStore {
        testStore?.let { return it }
        val ctx = requireNotNull(context) { "Context required when testStore is not set" }
        return AgentConfig.openPrefStore(ctx, PREF_TRAFFIC)
    }

    private fun readSystemCounters(): RawCounters {
        val uid = try {
            Process.myUid()
        } catch (_: Throwable) {
            0
        }
        return RawCounters(
            agentTx = safeBytes(try { TrafficStats.getUidTxBytes(uid) } catch (_: Throwable) { 0L }),
            agentRx = safeBytes(try { TrafficStats.getUidRxBytes(uid) } catch (_: Throwable) { 0L }),
            mobileTx = safeBytes(try { TrafficStats.getMobileTxBytes() } catch (_: Throwable) { 0L }),
            mobileRx = safeBytes(try { TrafficStats.getMobileRxBytes() } catch (_: Throwable) { 0L }),
            totalTx = safeBytes(try { TrafficStats.getTotalTxBytes() } catch (_: Throwable) { 0L }),
            totalRx = safeBytes(try { TrafficStats.getTotalRxBytes() } catch (_: Throwable) { 0L })
        )
    }

    private fun safeBytes(v: Long): Long = if (v < 0L) 0L else v
}

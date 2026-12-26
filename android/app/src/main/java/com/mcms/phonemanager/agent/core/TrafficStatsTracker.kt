package com.mcms.phonemanager.agent.core

import android.content.Context
import android.net.TrafficStats
import android.os.Process
import android.os.SystemClock
import java.util.concurrent.atomic.AtomicLong

/**
 * Persisted `TrafficStats` delta tracker with `boot_id` reboot detection.
 *
 * Prevents inflated traffic spikes when the Agent process restarts or the phone reboots.
 * Uses Device Protected Storage for DirectBoot safety.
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

    private val currentBootId: String by lazy {
        val bootSec = (System.currentTimeMillis() - SystemClock.elapsedRealtime()) / 1000L
        "boot-$bootSec"
    }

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

    data class TrafficDeltas(
        val agentTxDelta: Long,
        val agentRxDelta: Long,
        val mobileTxDelta: Long,
        val mobileRxDelta: Long,
        val wifiTxDelta: Long,
        val wifiRxDelta: Long,
        val proxyTxDelta: Long,
        val proxyRxDelta: Long,
        val otaBytesDelta: Long,
        val logBytesDelta: Long
    )

    fun recordOtaBytes(bytes: Long) {
        if (bytes > 0) otaDownloadBytes.addAndGet(bytes)
    }

    fun recordLogBytes(bytes: Long) {
        if (bytes > 0) logUploadBytes.addAndGet(bytes)
    }

    @Synchronized
    fun snapshotDeltas(
        context: Context,
        totalProxyBytesIn: Long,
        totalProxyBytesOut: Long
    ): TrafficDeltas {
        val uid = Process.myUid()
        val curAgentTx = safeBytes(TrafficStats.getUidTxBytes(uid))
        val curAgentRx = safeBytes(TrafficStats.getUidRxBytes(uid))
        val curMobileTx = safeBytes(TrafficStats.getMobileTxBytes())
        val curMobileRx = safeBytes(TrafficStats.getMobileRxBytes())
        val curTotalTx = safeBytes(TrafficStats.getTotalTxBytes())
        val curTotalRx = safeBytes(TrafficStats.getTotalRxBytes())

        val sp = AgentConfig.deviceContext(context)
            .getSharedPreferences(PREF_TRAFFIC, Context.MODE_PRIVATE)

        if (!baselineLoaded) {
            val savedBoot = sp.getString(K_BOOT_ID, null)
            if (savedBoot == null || savedBoot != currentBootId) {
                lastAgentTx = curAgentTx
                lastAgentRx = curAgentRx
                lastMobileTx = curMobileTx
                lastMobileRx = curMobileRx
                lastTotalTx = curTotalTx
                lastTotalRx = curTotalRx
                RingLogBuffer.traceLocal("Traffic", "Baseline initialized (boot=$currentBootId)")
            } else {
                lastAgentTx = sp.getLong(K_AGENT_TX, curAgentTx)
                lastAgentRx = sp.getLong(K_AGENT_RX, curAgentRx)
                lastMobileTx = sp.getLong(K_MOBILE_TX, curMobileTx)
                lastMobileRx = sp.getLong(K_MOBILE_RX, curMobileRx)
                lastTotalTx = sp.getLong(K_TOTAL_TX, curTotalTx)
                lastTotalRx = sp.getLong(K_TOTAL_RX, curTotalRx)
            }
            baselineLoaded = true
        }

        val agentTxDelta = safeDelta(curAgentTx, lastAgentTx)
        val agentRxDelta = safeDelta(curAgentRx, lastAgentRx)
        val mobileTxDelta = safeDelta(curMobileTx, lastMobileTx)
        val mobileRxDelta = safeDelta(curMobileRx, lastMobileRx)
        val totalTxDelta = safeDelta(curTotalTx, lastTotalTx)
        val totalRxDelta = safeDelta(curTotalRx, lastTotalRx)
        val wifiTxDelta = (totalTxDelta - mobileTxDelta).coerceAtLeast(0L)
        val wifiRxDelta = (totalRxDelta - mobileRxDelta).coerceAtLeast(0L)

        lastAgentTx = curAgentTx
        lastAgentRx = curAgentRx
        lastMobileTx = curMobileTx
        lastMobileRx = curMobileRx
        lastTotalTx = curTotalTx
        lastTotalRx = curTotalRx

        sp.edit()
            .putLong(K_AGENT_TX, curAgentTx)
            .putLong(K_AGENT_RX, curAgentRx)
            .putLong(K_MOBILE_TX, curMobileTx)
            .putLong(K_MOBILE_RX, curMobileRx)
            .putLong(K_TOTAL_TX, curTotalTx)
            .putLong(K_TOTAL_RX, curTotalRx)
            .putString(K_BOOT_ID, currentBootId)
            .apply()

        val proxyTxDelta = safeDelta(totalProxyBytesIn, lastProxyIn)
        val proxyRxDelta = safeDelta(totalProxyBytesOut, lastProxyOut)
        lastProxyIn = totalProxyBytesIn
        lastProxyOut = totalProxyBytesOut

        return TrafficDeltas(
            agentTxDelta = agentTxDelta,
            agentRxDelta = agentRxDelta,
            mobileTxDelta = mobileTxDelta,
            mobileRxDelta = mobileRxDelta,
            wifiTxDelta = wifiTxDelta,
            wifiRxDelta = wifiRxDelta,
            proxyTxDelta = proxyTxDelta,
            proxyRxDelta = proxyRxDelta,
            otaBytesDelta = otaDownloadBytes.getAndSet(0L),
            logBytesDelta = logUploadBytes.getAndSet(0L)
        )
    }

    fun safeDelta(cur: Long, last: Long): Long = if (cur >= last) cur - last else 0L

    private fun safeBytes(v: Long): Long = if (v < 0L) 0L else v
}

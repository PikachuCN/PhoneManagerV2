package com.mcms.phonemanager.agent.core

import java.time.LocalTime

/**
 * Adaptive telemetry heartbeat interval policy.
 *
 * Online status is tracked instantaneously via the persistent Smux v2 tunnel,
 * so telemetry heartbeats can dynamically slow down during night / screen-off / low-battery
 * states to preserve battery and minimize mobile data overhead.
 */
object PowerPolicy {

    private const val CHARGING_SCREEN_ON_MS = 60_000L
    private const val CHARGING_SCREEN_OFF_MS = 300_000L
    private const val DAY_SCREEN_ON_MS = 120_000L
    private const val DAY_SCREEN_OFF_MS = 180_000L
    private const val NIGHT_MS = 600_000L

    const val SERVER_OVERRIDE_MIN_MS = 30_000L
    const val SERVER_OVERRIDE_MAX_MS = 30L * 60_000L
    private const val HARD_MAX_MS = 600_000L

    private fun isNight(now: LocalTime): Boolean = now.hour >= 23 || now.hour < 7

    fun computeReportInterval(
        now: LocalTime,
        batteryPct: Int,
        screenOn: Boolean,
        charging: Boolean,
        serverOverrideMs: Long = 0L
    ): Long {
        if (serverOverrideMs > 0L) {
            return clampServerOverride(serverOverrideMs)
        }
        val base = when {
            charging && screenOn -> CHARGING_SCREEN_ON_MS
            charging && !screenOn -> CHARGING_SCREEN_OFF_MS
            isNight(now) -> NIGHT_MS
            screenOn -> DAY_SCREEN_ON_MS
            else -> DAY_SCREEN_OFF_MS
        }
        val batteryScaled = when {
            batteryPct in 0..9 -> base * 2
            batteryPct in 10..19 -> base * 3 / 2
            else -> base
        }
        return batteryScaled.coerceAtMost(HARD_MAX_MS)
    }

    fun clampServerOverride(ms: Long): Long =
        ms.coerceIn(SERVER_OVERRIDE_MIN_MS, SERVER_OVERRIDE_MAX_MS)
}

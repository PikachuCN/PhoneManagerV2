package com.mcms.phonemanager.agent.core

import com.mcms.phonemanager.agent.tunnel.ByteBufferPool
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.LocalTime

class PowerPolicyAndPoolTest {

    @Test
    fun `ByteBufferPool enforces hard cap and reuses released buffers`() {
        val pool = ByteBufferPool(bufferSize = 4096, maxBuffers = 2)
        val b1 = pool.acquire()
        val b2 = pool.acquire()
        val b3 = pool.acquire() // overflow temporary buffer
        assertEquals(3, pool.activeInUse())
        assertEquals(0, pool.pooledCount())

        pool.release(b1)
        pool.release(b2)
        pool.release(b3) // should not exceed maxBuffers=2
        assertEquals(0, pool.activeInUse())
        assertEquals(2, pool.pooledCount())

        val reused = pool.acquire()
        assertEquals(4096, reused.capacity())
        assertEquals(1, pool.pooledCount())
        pool.release(reused)
        pool.clear()
        assertEquals(0, pool.pooledCount())
    }

    @Test
    fun `PowerPolicy computes adaptive intervals and clamps server override`() {
        val noon = LocalTime.of(12, 0)
        val night = LocalTime.of(2, 0)

        assertEquals(60_000L, PowerPolicy.computeReportInterval(noon, 80, screenOn = true, charging = true))
        assertEquals(300_000L, PowerPolicy.computeReportInterval(noon, 80, screenOn = false, charging = true))
        assertEquals(120_000L, PowerPolicy.computeReportInterval(noon, 80, screenOn = true, charging = false))
        assertEquals(180_000L, PowerPolicy.computeReportInterval(noon, 80, screenOn = false, charging = false))
        assertEquals(600_000L, PowerPolicy.computeReportInterval(night, 80, screenOn = false, charging = false))

        // Low battery (<10%) doubles interval, capped at 600s
        assertEquals(240_000L, PowerPolicy.computeReportInterval(noon, 8, screenOn = true, charging = false))

        // Server override clamping [30s, 30m]
        assertEquals(30_000L, PowerPolicy.computeReportInterval(noon, 80, true, false, serverOverrideMs = 5_000L))
        assertEquals(1_800_000L, PowerPolicy.computeReportInterval(noon, 80, true, false, serverOverrideMs = 9_999_999L))
        assertEquals(90_000L, PowerPolicy.computeReportInterval(noon, 80, true, false, serverOverrideMs = 90_000L))
    }

    @Test
    fun `TrafficStatsTracker safeDelta returns zero on reboot counter reset`() {
        assertEquals(500L, TrafficStatsTracker.safeDelta(1500L, 1000L))
        assertEquals(0L, TrafficStatsTracker.safeDelta(200L, 1000L))
        assertTrue(TrafficStatsTracker.safeDelta(0L, 0L) == 0L)
    }
}

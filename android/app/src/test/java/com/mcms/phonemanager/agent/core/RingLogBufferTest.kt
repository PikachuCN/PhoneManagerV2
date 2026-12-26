package com.mcms.phonemanager.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class RingLogBufferTest {

    private var fakeClockMs = 1_000_000L

    @Before
    fun setUp() {
        RingLogBuffer.androidLogcatEnabled = false
        RingLogBuffer.clockProvider = { fakeClockMs }
        RingLogBuffer.resetForTest(ringCap = 5, uploadCap = 4)
    }

    @Test
    fun `circular buffer overwrites oldest entries in O1 while preserving chronological order`() {
        for (i in 1..8) {
            fakeClockMs += 100L
            RingLogBuffer.i("Test", "msg-$i")
        }
        assertEquals(5, RingLogBuffer.size())
        val snap = RingLogBuffer.snapshot()
        assertEquals(listOf("msg-4", "msg-5", "msg-6", "msg-7", "msg-8"), snap.map { it.message })
    }

    @Test
    fun `60 second dedup suppresses duplicates and reports repeatCount after window`() {
        RingLogBuffer.w("Net", "connect refused")
        fakeClockMs += 5_000L
        RingLogBuffer.w("Net", "connect refused")
        fakeClockMs += 10_000L
        RingLogBuffer.w("Net", "connect refused")

        assertEquals(1, RingLogBuffer.size())
        assertEquals(1, RingLogBuffer.snapshot().first().repeatCount)

        // Advance beyond 60s window
        fakeClockMs += 61_000L
        RingLogBuffer.w("Net", "connect refused")
        assertEquals(2, RingLogBuffer.size())
        val latest = RingLogBuffer.snapshot().last()
        assertEquals(3, latest.repeatCount) // 2 suppressed + 1 current
    }

    @Test
    fun `upload queue protects ERROR entries against INFO flood and supports requeue`() {
        RingLogBuffer.e("Tunnel", "fatal auth error")
        RingLogBuffer.i("Info", "info-1")
        RingLogBuffer.i("Info", "info-2")
        RingLogBuffer.i("Info", "info-3")
        // Flood past uploadCap=4 with non-error logs
        RingLogBuffer.i("Info", "info-4")
        RingLogBuffer.w("Warn", "warn-5")

        val batch = RingLogBuffer.drainUploadBatch(10)
        assertEquals(4, batch.size)
        assertTrue(batch.any { it.level == RingLogBuffer.LEVEL_ERROR && it.message == "fatal auth error" })
        assertEquals(0, RingLogBuffer.pendingUploadCount())

        // Requeue failed batch preserves entries
        RingLogBuffer.requeueFailedBatch(batch)
        assertEquals(4, RingLogBuffer.pendingUploadCount())
    }
}

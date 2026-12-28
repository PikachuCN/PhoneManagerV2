package com.mcms.phonemanager.agent.tunnel

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.ByteArrayOutputStream
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

class SmuxSessionTest {

    private class RecordingTransport : SmuxSession.SmuxTransport {
        val frames = CopyOnWriteArrayList<ByteArray>()
        var closed = false
        var peer: SmuxSession? = null
        var chunkSize = 0 // >0 simulates arbitrary byte fragmentation on receive

        override fun sendFrame(data: ByteArray): Boolean {
            if (closed) return false
            frames.add(data.copyOf())
            val p = peer
            if (p != null) {
                if (chunkSize > 0) {
                    var pos = 0
                    while (pos < data.size) {
                        val take = minOf(chunkSize, data.size - pos)
                        p.onIncomingBytes(data, pos, take)
                        pos += take
                    }
                } else {
                    p.onIncomingBytes(data, 0, data.size)
                }
            }
            return true
        }

        override fun close() {
            closed = true
        }
    }

    @Test
    fun `wire header matches xtaci smux v2 little-endian layout and stream parity`() {
        val clientTx = RecordingTransport()
        val client = SmuxSession(clientTx, isClient = true)

        val s1 = client.openStream()
        val s2 = client.openStream()
        assertEquals(3, s1.id) // Client odd stream IDs start at 3
        assertEquals(5, s2.id)

        // Verify SYN frame for sid=3: ver=2, cmd=0(SYN), len=0 (LE), sid=3 (LE)
        val syn = clientTx.frames[0]
        assertEquals(8, syn.size)
        assertEquals(2.toByte(), syn[0])
        assertEquals(SmuxSession.CMD_SYN, syn[1])
        assertEquals(0.toByte(), syn[2])
        assertEquals(0.toByte(), syn[3])
        assertEquals(3.toByte(), syn[4])
        assertEquals(0.toByte(), syn[5])
        assertEquals(0.toByte(), syn[6])
        assertEquals(0.toByte(), syn[7])

        // Verify PSH frame length uint16 LE (e.g. 300 = 0x012C -> [0x2C, 0x01])
        val payload = ByteArray(300) { (it and 0xFF).toByte() }
        val sent = s1.tryWrite(payload)
        assertEquals(300, sent)
        val psh = clientTx.frames[2]
        assertEquals(8 + 300, psh.size)
        assertEquals(2.toByte(), psh[0])
        assertEquals(SmuxSession.CMD_PSH, psh[1])
        assertEquals(0x2C.toByte(), psh[2])
        assertEquals(0x01.toByte(), psh[3])
        assertEquals(3.toByte(), psh[4])

        // Verify NOP frame
        assertTrue(client.sendKeepAlive())
        val nop = clientTx.frames[3]
        assertEquals(8, nop.size)
        assertEquals(2.toByte(), nop[0])
        assertEquals(SmuxSession.CMD_NOP, nop[1])
        assertEquals(0.toByte(), nop[4])

        // Server parity: even stream IDs start at 2
        val serverTx = RecordingTransport()
        val server = SmuxSession(serverTx, isClient = false)
        assertEquals(2, server.openStream().id)
        assertEquals(4, server.openStream().id)
    }

    @Test
    fun `v2 sliding window backpressure blocks at 262144 and resumes after CMD_UPD`() {
        val clientTx = RecordingTransport()
        val serverTx = RecordingTransport()

        val serverReceived = ByteArrayOutputStream()
        var serverStream: SmuxStream? = null
        val windowNotifiedCount = AtomicInteger(0)

        val server = SmuxSession(
            transport = serverTx,
            isClient = false,
            onIncomingStream = { st ->
                serverStream = st
                st.setListener(object : SmuxSession.StreamListener {
                    override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                        serverReceived.write(data, offset, length)
                    }
                    override fun onRemoteFin(stream: SmuxStream) {}
                })
            }
        )
        val client = SmuxSession(transport = clientTx, isClient = true)
        clientTx.peer = server
        serverTx.peer = client

        val cStream = client.openStream(object : SmuxSession.StreamListener {
            override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {}
            override fun onWindowUpdated(stream: SmuxStream) {
                windowNotifiedCount.incrementAndGet()
            }
            override fun onRemoteFin(stream: SmuxStream) {}
        })
        assertNotNull(serverStream)
        assertEquals(SmuxSession.DEFAULT_MAX_STREAM_BUFFER, cStream.availableSendWindow())

        // Attempt to write 300 KB without server consuming -> should cap exactly at 262,144 bytes!
        val bigPayload = ByteArray(300_000) { ((it * 7) and 0xFF).toByte() }
        val firstSent = cStream.tryWrite(bigPayload, 0, bigPayload.size)
        assertEquals(262_144, firstSent)
        assertEquals(0, cStream.availableSendWindow())
        assertEquals(0, cStream.tryWrite(bigPayload, firstSent, bigPayload.size - firstSent))

        // Now server consumes 131,072 bytes (initial + threshold) -> emits CMD_UPD(consumed=131072, window=262144)
        serverStream!!.consume(131_072)
        assertTrue(windowNotifiedCount.get() >= 1)
        assertEquals(131_072, cStream.availableSendWindow())

        // Verify exact CMD_UPD wire payload emitted by server
        val updFrame = serverTx.frames.last()
        assertEquals(16, updFrame.size)
        assertEquals(SmuxSession.VERSION, updFrame[0])
        assertEquals(SmuxSession.CMD_UPD, updFrame[1])
        assertEquals(8.toByte(), updFrame[2])
        assertEquals(0.toByte(), updFrame[3])
        // consumed = 131072 = 0x00020000 -> LE [00, 00, 02, 00]
        assertEquals(0x00.toByte(), updFrame[8])
        assertEquals(0x00.toByte(), updFrame[9])
        assertEquals(0x02.toByte(), updFrame[10])
        assertEquals(0x00.toByte(), updFrame[11])
        // window = 262144 = 0x00040000 -> LE [00, 00, 04, 00]
        assertEquals(0x00.toByte(), updFrame[12])
        assertEquals(0x00.toByte(), updFrame[13])
        assertEquals(0x04.toByte(), updFrame[14])
        assertEquals(0x00.toByte(), updFrame[15])

        // Remaining bytes now transmit cleanly!
        val restSent = cStream.tryWrite(bigPayload, firstSent, bigPayload.size - firstSent)
        assertEquals(bigPayload.size - firstSent, restSent)
        assertArrayEquals(bigPayload, serverReceived.toByteArray())
    }

    @Test
    fun `streaming reassembler handles extreme 3-byte fragmentation and remote FIN`() {
        val clientTx = RecordingTransport().apply { chunkSize = 3 }
        val serverTx = RecordingTransport().apply { chunkSize = 5 }

        val serverBuf = ByteArrayOutputStream()
        val remoteFinSeen = AtomicBoolean(false)

        val server = SmuxSession(
            transport = serverTx,
            isClient = false,
            onIncomingStream = { st ->
                st.setListener(object : SmuxSession.StreamListener {
                    override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                        serverBuf.write(data, offset, length)
                        stream.consume(length)
                    }
                    override fun onRemoteFin(stream: SmuxStream) {
                        remoteFinSeen.set(true)
                        stream.close()
                    }
                })
            }
        )
        val client = SmuxSession(transport = clientTx, isClient = true)
        clientTx.peer = server
        serverTx.peer = client

        val stream = client.openStream()
        val msg = "PhoneManager v2 Smux fragmented payload verification 1234567890!".toByteArray()
        assertEquals(msg.size, stream.tryWrite(msg))
        stream.close()

        assertArrayEquals(msg, serverBuf.toByteArray())
        assertTrue(remoteFinSeen.get())
        assertFalse(client.isClosed())
        assertEquals(0, client.activeStreamCount())
        assertEquals(0, server.activeStreamCount())
    }

    @Test
    fun `synchronous CMD_UPD during tryWrite never underflows availableSendWindow`() {
        val clientTx = RecordingTransport()
        val serverTx = RecordingTransport()

        val serverReceived = ByteArrayOutputStream()
        val windowUpdates = AtomicInteger(0)
        val minWindowSeen = AtomicInteger(Int.MAX_VALUE)

        val server = SmuxSession(
            transport = serverTx,
            isClient = false,
            onIncomingStream = { st ->
                st.setListener(object : SmuxSession.StreamListener {
                    override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                        serverReceived.write(data, offset, length)
                        // Consuming synchronously inside onData triggers CMD_UPD while sender's tryWrite is still on stack
                        stream.consume(length)
                    }
                    override fun onRemoteFin(stream: SmuxStream) {}
                })
            }
        )
        val client = SmuxSession(transport = clientTx, isClient = true)
        clientTx.peer = server
        serverTx.peer = client

        val cStream = client.openStream(object : SmuxSession.StreamListener {
            override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {}
            override fun onWindowUpdated(stream: SmuxStream) {
                windowUpdates.incrementAndGet()
                val avail = stream.availableSendWindow()
                minWindowSeen.accumulateAndGet(avail, ::minOf)
            }
            override fun onRemoteFin(stream: SmuxStream) {}
        })

        val payload = ByteArray(300_000) { ((it * 11 + 3) and 0xFF).toByte() }
        val sent = cStream.tryWrite(payload)
        assertEquals(payload.size, sent)
        assertArrayEquals(payload, serverReceived.toByteArray())
        assertTrue("Expected at least one synchronous CMD_UPD callback", windowUpdates.get() >= 1)
        assertEquals(SmuxSession.DEFAULT_MAX_STREAM_BUFFER, minWindowSeen.get())
        // Remaining bytes below updThreshold stay counted in-flight until next CMD_UPD
        val expectedUnreported = payload.size - (SmuxSession.DEFAULT_MAX_FRAME_SIZE + 2 * SmuxSession.DEFAULT_UPD_THRESHOLD)
        assertEquals(SmuxSession.DEFAULT_MAX_STREAM_BUFFER - expectedUnreported, cStream.availableSendWindow())
    }

    @Test
    fun `injectable monotonic clock governs idle timeout accurately and resets on incoming frames`() {
        var virtualNowMs = 50_000L
        val clientTx = RecordingTransport()
        val session = SmuxSession(
            transport = clientTx,
            isClient = true,
            clockMs = { virtualNowMs }
        )

        assertEquals(50_000L, session.lastReceiveTimeMs.get())
        assertEquals(0L, session.idleDurationMs())
        assertFalse(session.isIdleTimedOut())

        // Advance 45 seconds -> not timed out at default 75s, matches 45s verify threshold
        virtualNowMs += 45_000L
        assertEquals(45_000L, session.idleDurationMs())
        assertFalse(session.isIdleTimedOut(SmuxSession.KEEP_ALIVE_TIMEOUT_MS))
        assertTrue(session.idleDurationMs() >= TunnelClient.VERIFY_PROBE_IDLE_MS)

        // Advance to exactly 75,000ms -> still within boundary; +1ms -> timed out
        virtualNowMs += 30_000L
        assertFalse(session.isIdleTimedOut(SmuxSession.KEEP_ALIVE_TIMEOUT_MS))
        virtualNowMs += 1L
        assertTrue(session.isIdleTimedOut(SmuxSession.KEEP_ALIVE_TIMEOUT_MS))

        // Receiving a NOP frame updates monotonic lastReceiveTimeMs and clears idle timeout
        val nopFrame = byteArrayOf(
            SmuxSession.VERSION,
            SmuxSession.CMD_NOP,
            0, 0,
            0, 0, 0, 0
        )
        session.onIncomingBytes(nopFrame, 0, nopFrame.size)
        assertEquals(virtualNowMs, session.lastReceiveTimeMs.get())
        assertEquals(0L, session.idleDurationMs())
        assertFalse(session.isIdleTimedOut(SmuxSession.KEEP_ALIVE_TIMEOUT_MS))
    }
}

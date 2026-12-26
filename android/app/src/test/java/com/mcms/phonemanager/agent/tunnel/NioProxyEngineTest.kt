package com.mcms.phonemanager.agent.tunnel

import android.net.Network
import com.mcms.phonemanager.agent.core.RingLogBuffer
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.io.ByteArrayOutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

/**
 * Live loopback end-to-end tests verifying [NioProxyEngine] single-thread Selector +
 * [SmuxSession] v2 + [ByteBufferPool] + cellular strict policy rejection.
 */
class NioProxyEngineTest {

    private class FakeNetworkBinder(var cellularAvailable: Boolean) : ProxyNetworkBinder {
        override fun isCellularReady(): Boolean = cellularAvailable

        override fun bindSocket(socket: Socket, policy: Int): Network? {
            if (policy == CellularNetworkBinder.POLICY_CELLULAR_STRICT && !cellularAvailable) {
                throw CellularNetworkBinder.CellularUnavailableException("no cellular")
            }
            return null
        }

        override fun resolveHost(host: String, policy: Int): Array<InetAddress> {
            if (policy == CellularNetworkBinder.POLICY_CELLULAR_STRICT && !cellularAvailable) {
                throw CellularNetworkBinder.CellularUnavailableException("no cellular dns")
            }
            return arrayOf(InetAddress.getByName(host))
        }
    }

    private class DirectTransport : SmuxSession.SmuxTransport {
        @Volatile var peer: SmuxSession? = null
        override fun sendFrame(data: ByteArray): Boolean {
            peer?.onIncomingBytes(data, 0, data.size)
            return true
        }
        override fun close() {}
    }

    private lateinit var echoServer: ServerSocket
    private lateinit var echoThread: Thread
    private val echoRunning = AtomicBoolean(true)

    @Before
    fun setUp() {
        RingLogBuffer.androidLogcatEnabled = false
        echoServer = ServerSocket(0, 50, InetAddress.getLoopbackAddress())
        echoThread = Thread {
            while (echoRunning.get()) {
                val sock = try { echoServer.accept() } catch (_: Exception) { break }
                Thread {
                    sock.use { s ->
                        val inp = s.getInputStream()
                        val out = s.getOutputStream()
                        val buf = ByteArray(16 * 1024)
                        while (true) {
                            val n = inp.read(buf)
                            if (n <= 0) break
                            out.write(buf, 0, n)
                            out.flush()
                        }
                    }
                }.start()
            }
        }.apply { isDaemon = true; start() }
    }

    @After
    fun tearDown() {
        echoRunning.set(false)
        try { echoServer.close() } catch (_: Exception) {}
    }

    @Test
    fun `cellular_strict rejects immediately with 0x02 when cellular network is absent`() {
        val binder = FakeNetworkBinder(cellularAvailable = false)
        val engine = NioProxyEngine(binder).apply { start() }
        try {
            val sTx = DirectTransport()
            val aTx = DirectTransport()
            val agentSmux = SmuxSession(aTx, isClient = true, onIncomingStream = { engine.handleIncomingStream(it) })
            val serverSmux = SmuxSession(sTx, isClient = false)
            sTx.peer = agentSmux
            aTx.peer = serverSmux

            val replyLatch = CountDownLatch(1)
            val replyBuf = ByteArrayOutputStream()
            val stream = serverSmux.openStream(object : SmuxSession.StreamListener {
                override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                    replyBuf.write(data, offset, length)
                    replyLatch.countDown()
                }
                override fun onRemoteFin(stream: SmuxStream) {}
            })

            val hostBytes = "127.0.0.1".toByteArray()
            val port = echoServer.localPort
            val hdr = ByteArray(3 + hostBytes.size + 2)
            hdr[0] = NioProxyEngine.STREAM_TYPE_PROXY_TCP
            hdr[1] = CellularNetworkBinder.POLICY_CELLULAR_STRICT.toByte()
            hdr[2] = hostBytes.size.toByte()
            System.arraycopy(hostBytes, 0, hdr, 3, hostBytes.size)
            hdr[3 + hostBytes.size] = ((port ushr 8) and 0xFF).toByte()
            hdr[4 + hostBytes.size] = (port and 0xFF).toByte()

            stream.writeBlocking(hdr)
            assertTrue("Expected 0x02 reply", replyLatch.await(3, TimeUnit.SECONDS))
            assertEquals(NioProxyEngine.REPLY_CELLULAR_UNAVAILABLE, replyBuf.toByteArray()[0])
        } finally {
            engine.shutdown()
        }
    }

    @Test
    fun `PROXY_TCP relays 400KB across single-thread NIO Selector with Smux v2 window updates`() {
        val binder = FakeNetworkBinder(cellularAvailable = true)
        val engine = NioProxyEngine(binder).apply { start() }
        try {
            val sTx = DirectTransport()
            val aTx = DirectTransport()
            val agentSmux = SmuxSession(aTx, isClient = true, onIncomingStream = { engine.handleIncomingStream(it) })
            val serverSmux = SmuxSession(sTx, isClient = false)
            sTx.peer = agentSmux
            aTx.peer = serverSmux

            val payloadSize = 400_000 // Exceeds 262,144 window -> exercises live CMD_UPD backpressure!
            val expectedPayload = ByteArray(payloadSize) { ((it * 13 + 5) and 0xFF).toByte() }
            val received = ByteArrayOutputStream(payloadSize + 1)
            val replyLatch = CountDownLatch(1)
            val doneLatch = CountDownLatch(1)
            val bytesOutOnFinalChunk = AtomicLong(-1L)

            val stream = serverSmux.openStream(object : SmuxSession.StreamListener {
                override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                    synchronized(received) {
                        received.write(data, offset, length)
                        stream.consume(length)
                        if (received.size() >= 1) replyLatch.countDown()
                        if (received.size() >= 1 + payloadSize) {
                            bytesOutOnFinalChunk.compareAndSet(-1L, engine.proxyBytesOut.get())
                            doneLatch.countDown()
                        }
                    }
                }
                override fun onRemoteFin(stream: SmuxStream) {}
            })

            val hostBytes = "127.0.0.1".toByteArray()
            val port = echoServer.localPort
            val hdr = ByteArray(3 + hostBytes.size + 2)
            hdr[0] = NioProxyEngine.STREAM_TYPE_PROXY_TCP
            hdr[1] = CellularNetworkBinder.POLICY_CELLULAR_STRICT.toByte()
            hdr[2] = hostBytes.size.toByte()
            System.arraycopy(hostBytes, 0, hdr, 3, hostBytes.size)
            hdr[3 + hostBytes.size] = ((port ushr 8) and 0xFF).toByte()
            hdr[4 + hostBytes.size] = (port and 0xFF).toByte()

            stream.writeBlocking(hdr)
            assertTrue("Expected 0x00 OK reply", replyLatch.await(5, TimeUnit.SECONDS))
            assertEquals(NioProxyEngine.REPLY_OK, received.toByteArray()[0])

            stream.writeBlocking(expectedPayload, 0, expectedPayload.size, timeoutMs = 15_000L)
            assertTrue("Expected full 400KB echo", doneLatch.await(15, TimeUnit.SECONDS))

            val allBytes = received.toByteArray()
            val echoed = allBytes.copyOfRange(1, allBytes.size)
            assertArrayEquals(expectedPayload, echoed)
            assertTrue(
                "Expected proxyBytesIn (${engine.proxyBytesIn.get()}) >= $payloadSize",
                engine.proxyBytesIn.get() >= payloadSize
            )
            assertTrue(
                "Expected proxyBytesOut on final chunk (${bytesOutOnFinalChunk.get()}) >= $payloadSize",
                bytesOutOnFinalChunk.get() >= payloadSize
            )
            assertTrue(
                "Expected proxyBytesOut (${engine.proxyBytesOut.get()}) >= $payloadSize",
                engine.proxyBytesOut.get() >= payloadSize
            )
            stream.close()
        } finally {
            engine.shutdown()
        }
    }

    @Test
    fun `LOCAL_ADB stream bridges loopback port cleanly`() {
        val binder = FakeNetworkBinder(cellularAvailable = false) // ADB must work even without 4G!
        val engine = NioProxyEngine(binder).apply { start() }
        try {
            val sTx = DirectTransport()
            val aTx = DirectTransport()
            val agentSmux = SmuxSession(aTx, isClient = true, onIncomingStream = { engine.handleIncomingStream(it) })
            val serverSmux = SmuxSession(sTx, isClient = false)
            sTx.peer = agentSmux
            aTx.peer = serverSmux

            val payload = "CNXN\u0000\u0000\u0000\u0001host::webadb".toByteArray()
            val received = ByteArrayOutputStream()
            val doneLatch = CountDownLatch(1)

            val stream = serverSmux.openStream(object : SmuxSession.StreamListener {
                override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                    synchronized(received) {
                        received.write(data, offset, length)
                        stream.consume(length)
                        if (received.size() >= 1 + payload.size) doneLatch.countDown()
                    }
                }
                override fun onRemoteFin(stream: SmuxStream) {}
            })

            val port = echoServer.localPort
            val hdr = byteArrayOf(
                NioProxyEngine.STREAM_TYPE_LOCAL_ADB,
                ((port ushr 8) and 0xFF).toByte(),
                (port and 0xFF).toByte()
            )
            stream.writeBlocking(hdr)
            stream.writeBlocking(payload)

            assertTrue("Expected LOCAL_ADB echo", doneLatch.await(5, TimeUnit.SECONDS))
            val out = received.toByteArray()
            assertEquals(NioProxyEngine.REPLY_OK, out[0])
            assertArrayEquals(payload, out.copyOfRange(1, out.size))
            stream.close()
        } finally {
            engine.shutdown()
        }
    }
}

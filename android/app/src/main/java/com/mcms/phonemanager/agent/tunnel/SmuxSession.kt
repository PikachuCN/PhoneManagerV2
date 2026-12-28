package com.mcms.phonemanager.agent.tunnel

import android.os.SystemClock
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

/**
 * Pure Kotlin wire-compatible implementation of `github.com/xtaci/smux` v2.
 *
 * Frame layout (8-byte little-endian header):
 *   byte 0     : ver (uint8 = 2)
 *   byte 1     : cmd (0=SYN, 1=FIN, 2=PSH, 3=NOP, 4=UPD)
 *   bytes 2..3 : length (uint16 LE)
 *   bytes 4..7 : sid (uint32 LE)
 *
 * CMD_UPD payload (8 bytes, v2 stream-level sliding window):
 *   bytes 0..3 : consumed (uint32 LE, cumulative total bytes consumed by reader)
 *   bytes 4..7 : window   (uint32 LE, receiver window capacity)
 *
 * Stream ID parity (matches xtaci/smux):
 * - Client opens odd stream IDs: 3, 5, 7, ...
 * - Server opens even stream IDs: 2, 4, 6, ...
 */
class SmuxSession(
    private val transport: SmuxTransport,
    val isClient: Boolean = true,
    val maxFrameSize: Int = DEFAULT_MAX_FRAME_SIZE,
    val maxStreamBuffer: Int = DEFAULT_MAX_STREAM_BUFFER,
    val updThreshold: Int = DEFAULT_UPD_THRESHOLD,
    private val onIncomingStream: (SmuxStream) -> Unit = {},
    private val onSessionClosed: (Throwable?) -> Unit = {},
    private val clockMs: () -> Long = { defaultMonotonicClockMs() }
) {
    companion object {
        const val VERSION: Byte = 2
        const val HEADER_SIZE = 8

        const val CMD_SYN: Byte = 0
        const val CMD_FIN: Byte = 1
        const val CMD_PSH: Byte = 2
        const val CMD_NOP: Byte = 3
        const val CMD_UPD: Byte = 4

        const val DEFAULT_MAX_FRAME_SIZE = 16_384
        const val DEFAULT_MAX_STREAM_BUFFER = 262_144
        const val DEFAULT_UPD_THRESHOLD = 131_072
        const val KEEP_ALIVE_INTERVAL_MS = 25_000L
        const val KEEP_ALIVE_TIMEOUT_MS = 75_000L

        /**
         * Monotonic clock safe for both Android (includes deep-sleep time via [SystemClock.elapsedRealtime])
         * and pure JVM unit tests (falls back to `System.nanoTime() / 1_000_000L` when stubbed to 0).
         */
        fun defaultMonotonicClockMs(): Long {
            val elapsed = try {
                SystemClock.elapsedRealtime()
            } catch (_: Throwable) {
                0L
            }
            return if (elapsed > 0L) elapsed else System.nanoTime() / 1_000_000L
        }
    }

    interface SmuxTransport {
        fun sendFrame(data: ByteArray): Boolean
        fun close()
    }

    interface StreamListener {
        fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int)
        fun onWindowUpdated(stream: SmuxStream) {}
        fun onRemoteFin(stream: SmuxStream)
        fun onReset(stream: SmuxStream) {}
    }

    private val closed = AtomicBoolean(false)
    private val sendLock = Any()
    private val parseLock = Any()

    // Matches xtaci/smux: client starts at 1 (+2 -> first is 3), server starts at 0 (+2 -> first is 2)
    private val nextStreamId = AtomicInteger(if (isClient) 1 else 0)
    private val streams = ConcurrentHashMap<Int, SmuxStream>()

    val lastReceiveTimeMs = AtomicLong(clockMs())
    val framesSent = AtomicLong(0L)
    val framesReceived = AtomicLong(0L)

    // Streaming frame reassembler (supports arbitrary WS chunk splitting or frame coalescing)
    private val headerBuf = ByteArray(HEADER_SIZE)
    private var headerFilled = 0
    private var expectedBodyLen = -1
    private var currentVer: Byte = 0
    private var currentCmd: Byte = 0
    private var currentSid: Int = 0
    private var bodyBuf = ByteArray(0)
    private var bodyFilled = 0

    fun isClosed(): Boolean = closed.get()

    fun activeStreamCount(): Int = streams.size

    fun getStream(sid: Int): SmuxStream? = streams[sid]

    /** Open a new outbound stream (odd sid for client: 3, 5, ...; even for server: 2, 4, ...). */
    fun openStream(listener: StreamListener? = null): SmuxStream {
        if (closed.get()) throw IOException("SmuxSession is closed")
        val sid = nextStreamId.addAndGet(2)
        val stream = SmuxStream(this, sid, maxStreamBuffer, updThreshold).apply {
            if (listener != null) setListener(listener)
        }
        streams[sid] = stream
        sendControlFrame(CMD_SYN, sid, null)
        return stream
    }

    /** Send a v2 keepalive NOP frame. */
    fun sendKeepAlive(): Boolean {
        if (closed.get()) return false
        return sendControlFrame(CMD_NOP, 0, null)
    }

    internal fun nowMs(): Long = clockMs()

    /** Elapsed monotonic milliseconds since the last incoming byte/frame arrived. */
    fun idleDurationMs(): Long = (clockMs() - lastReceiveTimeMs.get()).coerceAtLeast(0L)

    /** Returns true if no frame has arrived within [timeoutMs] on the monotonic clock. */
    fun isIdleTimedOut(timeoutMs: Long = KEEP_ALIVE_TIMEOUT_MS): Boolean {
        return idleDurationMs() > timeoutMs
    }

    /** Feed raw incoming bytes from the underlying WebSocket/TCP transport. */
    fun onIncomingBytes(data: ByteArray, offset: Int = 0, length: Int = data.size) {
        if (closed.get() || length <= 0) return
        lastReceiveTimeMs.set(clockMs())

        synchronized(parseLock) {
            var pos = offset
            val end = offset + length

            while (pos < end && !closed.get()) {
                if (expectedBodyLen < 0) {
                    val need = HEADER_SIZE - headerFilled
                    val take = minOf(need, end - pos)
                    System.arraycopy(data, pos, headerBuf, headerFilled, take)
                    headerFilled += take
                    pos += take

                    if (headerFilled == HEADER_SIZE) {
                        currentVer = headerBuf[0]
                        currentCmd = headerBuf[1]
                        expectedBodyLen = readUint16LE(headerBuf, 2)
                        currentSid = readInt32LE(headerBuf, 4)

                        if (currentVer != VERSION) {
                            close(IOException("Unsupported Smux version: $currentVer"))
                            return
                        }

                        if (expectedBodyLen == 0) {
                            dispatchFrame(currentCmd, currentSid, EMPTY_BYTES, 0, 0)
                            resetParser()
                        } else {
                            if (bodyBuf.size < expectedBodyLen) {
                                bodyBuf = ByteArray(expectedBodyLen)
                            }
                            bodyFilled = 0
                        }
                    }
                } else {
                    val need = expectedBodyLen - bodyFilled
                    val take = minOf(need, end - pos)
                    System.arraycopy(data, pos, bodyBuf, bodyFilled, take)
                    bodyFilled += take
                    pos += take

                    if (bodyFilled == expectedBodyLen) {
                        val payloadCopy = bodyBuf.copyOf(expectedBodyLen)
                        val cmd = currentCmd
                        val sid = currentSid
                        val len = expectedBodyLen
                        resetParser()
                        dispatchFrame(cmd, sid, payloadCopy, 0, len)
                    }
                }
            }
        }
    }

    private fun resetParser() {
        headerFilled = 0
        expectedBodyLen = -1
        bodyFilled = 0
    }

    private fun dispatchFrame(cmd: Byte, sid: Int, payload: ByteArray, offset: Int, len: Int) {
        framesReceived.incrementAndGet()
        when (cmd) {
            CMD_NOP -> {
                // Keepalive received; lastReceiveTimeMs already updated.
            }
            CMD_SYN -> {
                if (!streams.containsKey(sid)) {
                    val stream = SmuxStream(this, sid, maxStreamBuffer, updThreshold)
                    streams[sid] = stream
                    try {
                        onIncomingStream(stream)
                    } catch (e: Exception) {
                        stream.close()
                    }
                }
            }
            CMD_FIN -> {
                val stream = streams[sid]
                if (stream != null) {
                    stream.handleRemoteFin()
                }
            }
            CMD_PSH -> {
                val stream = streams[sid]
                if (stream != null && len > 0) {
                    stream.handleIncomingData(payload, offset, len)
                }
            }
            CMD_UPD -> {
                if (len >= 8) {
                    val consumed = readInt32LE(payload, offset)
                    val window = readInt32LE(payload, offset + 4)
                    val stream = streams[sid]
                    stream?.handleWindowUpdate(consumed, window)
                }
            }
            else -> {
                close(IOException("Unknown Smux command: $cmd"))
            }
        }
    }

    internal fun sendControlFrame(cmd: Byte, sid: Int, payload: ByteArray?): Boolean {
        if (closed.get()) return false
        val bodyLen = payload?.size ?: 0
        val frame = ByteArray(HEADER_SIZE + bodyLen)
        writeHeader(frame, cmd, bodyLen, sid)
        if (payload != null && bodyLen > 0) {
            System.arraycopy(payload, 0, frame, HEADER_SIZE, bodyLen)
        }
        return transmit(frame)
    }

    internal fun sendPushFrame(sid: Int, data: ByteArray, offset: Int, length: Int): Boolean {
        if (closed.get()) return false
        val frame = ByteArray(HEADER_SIZE + length)
        writeHeader(frame, CMD_PSH, length, sid)
        System.arraycopy(data, offset, frame, HEADER_SIZE, length)
        return transmit(frame)
    }

    internal fun sendWindowUpdate(sid: Int, consumed: Int, window: Int): Boolean {
        if (closed.get()) return false
        val frame = ByteArray(HEADER_SIZE + 8)
        writeHeader(frame, CMD_UPD, 8, sid)
        writeInt32LE(frame, HEADER_SIZE, consumed)
        writeInt32LE(frame, HEADER_SIZE + 4, window)
        return transmit(frame)
    }

    private fun transmit(frame: ByteArray): Boolean {
        synchronized(sendLock) {
            if (closed.get()) return false
            val ok = try {
                transport.sendFrame(frame)
            } catch (e: Exception) {
                close(e)
                return false
            }
            if (ok) {
                framesSent.incrementAndGet()
            } else {
                close(IOException("Underlying transport rejected frame"))
            }
            return ok
        }
    }

    internal fun removeStream(sid: Int) {
        streams.remove(sid)
    }

    fun close(cause: Throwable? = null) {
        if (!closed.compareAndSet(false, true)) return
        val active = streams.values.toList()
        streams.clear()
        for (stream in active) {
            stream.handleSessionReset()
        }
        try {
            transport.close()
        } catch (_: Exception) {
        }
        try {
            onSessionClosed(cause)
        } catch (_: Exception) {
        }
    }

    private fun writeHeader(dst: ByteArray, cmd: Byte, length: Int, sid: Int) {
        dst[0] = VERSION
        dst[1] = cmd
        dst[2] = (length and 0xFF).toByte()
        dst[3] = ((length ushr 8) and 0xFF).toByte()
        writeInt32LE(dst, 4, sid)
    }

    private fun readUint16LE(src: ByteArray, offset: Int): Int {
        return (src[offset].toInt() and 0xFF) or
            ((src[offset + 1].toInt() and 0xFF) shl 8)
    }

    private fun readInt32LE(src: ByteArray, offset: Int): Int {
        return (src[offset].toInt() and 0xFF) or
            ((src[offset + 1].toInt() and 0xFF) shl 8) or
            ((src[offset + 2].toInt() and 0xFF) shl 16) or
            ((src[offset + 3].toInt() and 0xFF) shl 24)
    }

    private fun writeInt32LE(dst: ByteArray, offset: Int, value: Int) {
        dst[offset] = (value and 0xFF).toByte()
        dst[offset + 1] = ((value ushr 8) and 0xFF).toByte()
        dst[offset + 2] = ((value ushr 16) and 0xFF).toByte()
        dst[offset + 3] = ((value ushr 24) and 0xFF).toByte()
    }

    private val EMPTY_BYTES = ByteArray(0)
}

/**
 * Single bidirectional multiplexed stream inside a [SmuxSession] with v2 sliding-window flow control.
 */
class SmuxStream internal constructor(
    private val session: SmuxSession,
    val id: Int,
    private val maxStreamBuffer: Int,
    private val updThreshold: Int
) {
    private val stateLock = Any()
    private val windowMonitor = Object()

    // Outbound (local -> remote) v2 sliding window state (unsigned 32-bit semantics)
    private var numWritten: UInt = 0u
    private var peerConsumed: UInt = 0u
    private var peerWindow: UInt = maxStreamBuffer.toUInt()

    // Inbound (remote -> local) consumed tracking for sending CMD_UPD
    private var numRead: UInt = 0u
    private var unreportedConsumed: Int = 0
    private var initialUpdSent: Boolean = false

    private var localFinSent = false
    private var remoteFinReceived = false
    private var closed = false

    @Volatile
    private var listener: SmuxSession.StreamListener? = null

    // Temporary buffer for frames arriving between CMD_SYN and listener attachment
    private var earlyChunks: MutableList<ByteArray>? = null

    fun setListener(newListener: SmuxSession.StreamListener) {
        val pendingData: List<ByteArray>?
        val alreadyFin: Boolean
        val alreadyClosed: Boolean
        synchronized(stateLock) {
            listener = newListener
            pendingData = earlyChunks
            earlyChunks = null
            alreadyFin = remoteFinReceived
            alreadyClosed = closed
        }
        if (pendingData != null) {
            for (chunk in pendingData) {
                newListener.onData(this, chunk, 0, chunk.size)
            }
        }
        if (alreadyFin) {
            newListener.onRemoteFin(this)
        }
        if (alreadyClosed) {
            newListener.onReset(this)
        }
    }

    fun isClosed(): Boolean = synchronized(stateLock) { closed || session.isClosed() }

    /**
     * Current available peer send window in bytes.
     * NIO Selector checks this before reading from target SocketChannel; when 0, clears OP_READ.
     */
    fun availableSendWindow(): Int = synchronized(stateLock) {
        if (closed || localFinSent || session.isClosed()) return 0
        val inflight = numWritten - peerConsumed // Unsigned 32-bit wrap-safe subtraction
        if (inflight >= peerWindow) 0 else (peerWindow - inflight).toInt().coerceAtLeast(0)
    }

    /**
     * Non-blocking write constrained by the peer's v2 send window.
     * Returns number of bytes sent (0 if peer window is exhausted, -1 if closed).
     */
    fun tryWrite(data: ByteArray, offset: Int = 0, length: Int = data.size - offset): Int {
        if (length <= 0) return 0
        var totalSent = 0
        while (totalSent < length) {
            val chunkLen = synchronized(stateLock) {
                if (closed || localFinSent || session.isClosed()) return -1
                val inflight = numWritten - peerConsumed
                val avail = if (inflight >= peerWindow) 0 else (peerWindow - inflight).toInt()
                val take = if (avail <= 0) 0 else minOf(length - totalSent, session.maxFrameSize, avail)
                if (take > 0) {
                    // Reserve peer send window before transmitting so a fast/synchronous CMD_UPD
                    // cannot advance peerConsumed past numWritten and cause UInt underflow.
                    numWritten += take.toUInt()
                }
                take
            }
            if (chunkLen <= 0) break

            val ok = session.sendPushFrame(id, data, offset + totalSent, chunkLen)
            if (!ok) {
                close()
                return -1
            }
            totalSent += chunkLen
        }
        return totalSent
    }

    /**
     * Blocking write for control RPC streams; waits up to [timeoutMs] for CMD_UPD window credit.
     */
    @Throws(IOException::class)
    fun writeBlocking(
        data: ByteArray,
        offset: Int = 0,
        length: Int = data.size - offset,
        timeoutMs: Long = 30_000L
    ) {
        var sent = 0
        val deadline = session.nowMs() + timeoutMs
        while (sent < length) {
            val n = tryWrite(data, offset + sent, length - sent)
            if (n < 0) throw IOException("Stream $id closed during write")
            if (n > 0) {
                sent += n
            } else {
                val remain = deadline - session.nowMs()
                if (remain <= 0) throw IOException("Stream $id write timed out waiting for peer window")
                synchronized(windowMonitor) {
                    if (availableSendWindow() == 0 && !isClosed()) {
                        try {
                            windowMonitor.wait(minOf(remain, 500L))
                        } catch (_: InterruptedException) {
                            Thread.currentThread().interrupt()
                            throw IOException("Interrupted waiting for stream window")
                        }
                    }
                }
            }
        }
    }

    /**
     * Report that the local consumer has drained [bytes] from this stream.
     * Emits `CMD_UPD` automatically once consumed delta reaches [updThreshold].
     */
    fun consume(bytes: Int) {
        if (bytes <= 0) return
        val consumedToSend: Int? = synchronized(stateLock) {
            if (closed || session.isClosed()) return
            numRead += bytes.toUInt()
            unreportedConsumed += bytes
            if (unreportedConsumed >= updThreshold || !initialUpdSent) {
                initialUpdSent = true
                unreportedConsumed = 0
                numRead.toInt()
            } else {
                null
            }
        }
        if (consumedToSend != null) {
            session.sendWindowUpdate(id, consumedToSend, maxStreamBuffer)
        }
    }

    /** Send FIN and close this stream cleanly. */
    fun close() {
        val shouldSendFin: Boolean
        synchronized(stateLock) {
            if (closed) return
            closed = true
            shouldSendFin = !localFinSent && !session.isClosed()
            localFinSent = true
            earlyChunks = null
        }
        session.removeStream(id)
        if (shouldSendFin) {
            session.sendControlFrame(SmuxSession.CMD_FIN, id, null)
        }
        synchronized(windowMonitor) {
            windowMonitor.notifyAll()
        }
    }

    internal fun handleIncomingData(data: ByteArray, offset: Int, length: Int) {
        val target: SmuxSession.StreamListener?
        synchronized(stateLock) {
            if (closed) return
            target = listener
            if (target == null) {
                val list = earlyChunks ?: mutableListOf<ByteArray>().also { earlyChunks = it }
                list.add(data.copyOfRange(offset, offset + length))
                return
            }
        }
        target?.onData(this, data, offset, length)
    }

    internal fun handleWindowUpdate(consumed: Int, window: Int) {
        val target: SmuxSession.StreamListener?
        synchronized(stateLock) {
            if (closed) return
            peerConsumed = consumed.toUInt()
            peerWindow = window.toUInt()
            target = listener
        }
        synchronized(windowMonitor) {
            windowMonitor.notifyAll()
        }
        target?.onWindowUpdated(this)
    }

    internal fun handleRemoteFin() {
        val target: SmuxSession.StreamListener?
        synchronized(stateLock) {
            if (remoteFinReceived) return
            remoteFinReceived = true
            target = listener
        }
        target?.onRemoteFin(this)
    }

    internal fun handleSessionReset() {
        val target: SmuxSession.StreamListener?
        synchronized(stateLock) {
            if (closed) return
            closed = true
            earlyChunks = null
            target = listener
        }
        synchronized(windowMonitor) {
            windowMonitor.notifyAll()
        }
        target?.onReset(this)
    }
}

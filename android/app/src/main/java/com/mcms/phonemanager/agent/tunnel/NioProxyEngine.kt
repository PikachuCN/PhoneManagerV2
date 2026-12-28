package com.mcms.phonemanager.agent.tunnel

import com.mcms.phonemanager.agent.core.DeviceInfoCollector
import com.mcms.phonemanager.agent.core.RingLogBuffer
import com.mcms.phonemanager.agent.core.WirelessAdbDiscoverer
import java.io.IOException
import java.net.InetAddress
import java.net.InetSocketAddress
import java.nio.ByteBuffer
import java.nio.channels.SelectionKey
import java.nio.channels.Selector
import java.nio.channels.SocketChannel
import java.util.ArrayDeque
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.ConcurrentLinkedQueue
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

/**
 * Single-thread Java NIO [Selector] proxy engine managing ALL `PROXY_TCP` (0x01)
 * and `LOCAL_ADB` (0x02) multiplexed streams.
 *
 * Guarantees:
 * - Zero `Dispatchers.IO` starvation: 500+ concurrent proxy connections run on 1 selector thread.
 * - Bounded memory: fixed [ByteBufferPool] (1 MB cap) + Smux v2 `CMD_UPD` backpressure
 *   dynamically toggles `OP_READ` whenever peer window hits 0.
 * - Strict 4G/5G cellular binding via [CellularNetworkBinder] for `PROXY_TCP`, loopback for `LOCAL_ADB`.
 */
class NioProxyEngine(
    private val cellularBinder: ProxyNetworkBinder,
    private val bufferPool: ByteBufferPool = ByteBufferPool(),
    private val localIpv4Provider: () -> String = { DeviceInfoCollector.getLocalIpv4() }
) {
    companion object {
        const val STREAM_TYPE_PROXY_TCP: Byte = 0x01
        const val STREAM_TYPE_LOCAL_ADB: Byte = 0x02
        const val STREAM_TYPE_CONTROL_RPC: Byte = 0x03
        const val STREAM_TYPE_MEDIA_PROJECTION: Byte = 0x04

        const val REPLY_OK: Byte = 0x00
        const val REPLY_GENERAL_ERROR: Byte = 0x01
        const val REPLY_CELLULAR_UNAVAILABLE: Byte = 0x02
        const val REPLY_DNS_FAILED: Byte = 0x03
        const val REPLY_CONNECT_FAILED: Byte = 0x04
        const val REPLY_INVALID_HEADER: Byte = 0x05
        const val REPLY_QUOTA_EXCEEDED: Byte = 0x06

        private const val CONNECT_TIMEOUT_MS = 12_000L
        private const val PROXY_IDLE_TIMEOUT_MS = 5 * 60_000L
        private const val ADB_IDLE_TIMEOUT_MS = 30 * 60_000L
        private const val MAX_HEADER_BUF = 300
    }

    private enum class ConnState {
        READING_HEADER,
        DIALING,
        CONNECTING,
        ESTABLISHED,
        CLOSED
    }

    val activeConnections = AtomicInteger(0)
    val totalConnections = AtomicLong(0L)
    val proxyBytesIn = AtomicLong(0L)  // Server -> Target
    val proxyBytesOut = AtomicLong(0L) // Target -> Server
    val adbConnections = AtomicInteger(0)
    val quotaCircuitOpen = AtomicBoolean(false)

    private val running = AtomicBoolean(false)
    private var selector: Selector? = null
    private var selectorThread: Thread? = null
    private val pendingTasks = ConcurrentLinkedQueue<Runnable>()
    private val connections = ConcurrentHashMap<Int, ProxyConnection>()

    // Tiny bounded pool solely for non-blocking cellular DNS lookup + socket bind/connect init
    private val dnsExecutor = Executors.newFixedThreadPool(2) { r ->
        Thread(r, "pm-dns-dial").apply { isDaemon = true }
    }

    fun start() {
        if (!running.compareAndSet(false, true)) return
        val sel = Selector.open()
        selector = sel
        selectorThread = Thread({ runSelectorLoop(sel) }, "pm-nio-proxy").apply {
            isDaemon = true
            start()
        }
        RingLogBuffer.i("NioProxy", "Single-thread NIO Selector engine started")
    }

    fun stop() {
        if (!running.compareAndSet(true, false)) return
        selector?.wakeup()
        try {
            selectorThread?.join(2000)
        } catch (_: InterruptedException) {
        }
        closeAllConnections()
        try {
            selector?.close()
        } catch (_: Exception) {
        }
        selector = null
        selectorThread = null
        bufferPool.clear()
        RingLogBuffer.i("NioProxy", "NIO Selector engine stopped")
    }

    fun shutdown() {
        stop()
        dnsExecutor.shutdownNow()
    }

    /** Called by [SmuxSession] when the Go server opens a new even stream (`PROXY_TCP` or `LOCAL_ADB`). */
    fun handleIncomingStream(stream: SmuxStream) {
        if (!running.get()) {
            stream.close()
            return
        }
        val conn = ProxyConnection(stream)
        connections[stream.id] = conn
        stream.setListener(conn)
    }

    fun closeAllConnections() {
        val snapshot = connections.values.toList()
        connections.clear()
        for (conn in snapshot) {
            conn.closeQuietly()
        }
        activeConnections.set(0)
        adbConnections.set(0)
    }

    private fun postToSelector(task: Runnable) {
        pendingTasks.offer(task)
        selector?.wakeup()
    }

    private fun runSelectorLoop(sel: Selector) {
        var lastSweepMs = System.currentTimeMillis()
        while (running.get()) {
            try {
                drainPendingTasks()
                sel.select(1000L)
                drainPendingTasks()

                val iter = sel.selectedKeys().iterator()
                while (iter.hasNext()) {
                    val key = iter.next()
                    iter.remove()
                    if (!key.isValid) continue
                    val conn = key.attachment() as? ProxyConnection ?: continue
                    try {
                        if (key.isConnectable) {
                            conn.onSelectorConnectable(key)
                        }
                        if (key.isValid && key.isReadable) {
                            conn.onSelectorReadable(key)
                        }
                        if (key.isValid && key.isWritable) {
                            conn.onSelectorWritable(key)
                        }
                    } catch (_: Exception) {
                        conn.closeQuietly()
                    }
                }

                val now = System.currentTimeMillis()
                if (now - lastSweepMs >= 1000L) {
                    lastSweepMs = now
                    sweepTimeouts(now)
                }
            } catch (e: Exception) {
                if (running.get()) {
                    RingLogBuffer.w("NioProxy", "Selector loop error: ${e.message}")
                }
            }
        }
    }

    private fun drainPendingTasks() {
        while (true) {
            val task = pendingTasks.poll() ?: break
            try {
                task.run()
            } catch (_: Exception) {
            }
        }
    }

    private fun sweepTimeouts(now: Long) {
        for (conn in connections.values) {
            conn.checkTimeout(now)
        }
    }

    private inner class ProxyConnection(
        val stream: SmuxStream
    ) : SmuxSession.StreamListener {

        @Volatile
        private var state = ConnState.READING_HEADER
        @Volatile
        private var isAdb = false
        @Volatile
        private var remoteFin = false
        private var adbTargetPort: Int = 0
        private var adbLocalIpFallbackTried: Boolean = false

        private var headerAcc = ByteArray(0)
        private var channel: SocketChannel? = null
        private var selectionKey: SelectionKey? = null
        private val writeQueue = ArrayDeque<ByteBuffer>()

        private val createdAtMs = System.currentTimeMillis()
        @Volatile
        private var lastActivityMs = createdAtMs
        @Volatile
        private var countedActive = false

        override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
            if (state == ConnState.CLOSED || length <= 0) return
            lastActivityMs = System.currentTimeMillis()

            if (state == ConnState.READING_HEADER) {
                parseHeaderIncremental(data, offset, length)
                return
            }

            enqueueOutbound(data, offset, length)
        }

        override fun onWindowUpdated(stream: SmuxStream) {
            if (state != ConnState.ESTABLISHED) return
            postToSelector {
                val key = selectionKey
                if (state == ConnState.ESTABLISHED && key != null && key.isValid &&
                    stream.availableSendWindow() > 0
                ) {
                    val ops = key.interestOps()
                    if ((ops and SelectionKey.OP_READ) == 0) {
                        key.interestOps(ops or SelectionKey.OP_READ)
                    }
                }
            }
        }

        override fun onRemoteFin(stream: SmuxStream) {
            remoteFin = true
            postToSelector {
                if (state == ConnState.ESTABLISHED && writeQueue.isEmpty()) {
                    closeQuietly()
                } else if (state == ConnState.READING_HEADER || state == ConnState.DIALING) {
                    closeQuietly()
                }
            }
        }

        override fun onReset(stream: SmuxStream) {
            postToSelector { closeQuietly() }
        }

        private fun parseHeaderIncremental(data: ByteArray, offset: Int, length: Int) {
            val combinedLen = headerAcc.size + length
            if (headerAcc.size >= MAX_HEADER_BUF) {
                replyAndClose(REPLY_GENERAL_ERROR)
                return
            }
            val next = ByteArray(combinedLen)
            if (headerAcc.isNotEmpty()) {
                System.arraycopy(headerAcc, 0, next, 0, headerAcc.size)
            }
            System.arraycopy(data, offset, next, headerAcc.size, length)
            headerAcc = next

            val streamType = headerAcc[0]
            when (streamType) {
                STREAM_TYPE_PROXY_TCP -> {
                    if (headerAcc.size < 3) return
                    val netPolicy = headerAcc[1].toInt() and 0xFF
                    val hostLen = headerAcc[2].toInt() and 0xFF
                    val totalHdr = 3 + hostLen + 2
                    if (hostLen == 0) {
                        replyAndClose(REPLY_INVALID_HEADER)
                        return
                    }
                    if (headerAcc.size < totalHdr) return

                    val host = String(headerAcc, 3, hostLen, Charsets.UTF_8)
                    val port = ((headerAcc[3 + hostLen].toInt() and 0xFF) shl 8) or
                        (headerAcc[4 + hostLen].toInt() and 0xFF)
                    val trailing = if (headerAcc.size > totalHdr) {
                        headerAcc.copyOfRange(totalHdr, headerAcc.size)
                    } else null
                    headerAcc = ByteArray(0)

                    // Account for consumed header bytes in Smux flow control
                    stream.consume(totalHdr)

                    if (port !in 1..65535) {
                        replyAndClose(REPLY_INVALID_HEADER)
                        return
                    }
                    if (quotaCircuitOpen.get()) {
                        replyAndClose(REPLY_QUOTA_EXCEEDED)
                        return
                    }
                    if (netPolicy == CellularNetworkBinder.POLICY_CELLULAR_STRICT &&
                        !cellularBinder.isCellularReady()
                    ) {
                        replyAndClose(REPLY_CELLULAR_UNAVAILABLE)
                        return
                    }

                    state = ConnState.DIALING
                    if (trailing != null && trailing.isNotEmpty()) {
                        enqueueOutbound(trailing, 0, trailing.size)
                    }
                    startProxyDial(netPolicy, host, port)
                }

                STREAM_TYPE_LOCAL_ADB -> {
                    if (headerAcc.size < 3) return
                    val port = ((headerAcc[1].toInt() and 0xFF) shl 8) or
                        (headerAcc[2].toInt() and 0xFF)
                    val trailing = if (headerAcc.size > 3) {
                        headerAcc.copyOfRange(3, headerAcc.size)
                    } else null
                    headerAcc = ByteArray(0)
                    stream.consume(3)

                    if (port !in 1..65535) {
                        replyAndClose(REPLY_INVALID_HEADER)
                        return
                    }
                    isAdb = true
                    state = ConnState.DIALING
                    if (trailing != null && trailing.isNotEmpty()) {
                        enqueueOutbound(trailing, 0, trailing.size)
                    }
                    startLocalAdbDial(port)
                }

                else -> {
                    replyAndClose(REPLY_INVALID_HEADER)
                }
            }
        }

        private fun startProxyDial(netPolicy: Int, host: String, port: Int) {
            dnsExecutor.execute {
                if (state == ConnState.CLOSED || stream.isClosed()) {
                    closeQuietly()
                    return@execute
                }
                val addresses: Array<InetAddress> = try {
                    cellularBinder.resolveHost(host, netPolicy)
                } catch (_: CellularNetworkBinder.CellularUnavailableException) {
                    replyAndClose(REPLY_CELLULAR_UNAVAILABLE)
                    return@execute
                } catch (_: Exception) {
                    replyAndClose(REPLY_DNS_FAILED)
                    return@execute
                }

                if (state == ConnState.CLOSED || stream.isClosed()) {
                    closeQuietly()
                    return@execute
                }

                var ch: SocketChannel? = null
                try {
                    ch = SocketChannel.open()
                    ch.configureBlocking(false)
                    try {
                        ch.socket().tcpNoDelay = true
                    } catch (_: Exception) {
                    }
                    cellularBinder.bindSocket(ch.socket(), netPolicy)
                    val connectedImmediately = ch.connect(InetSocketAddress(addresses[0], port))
                    val openedChannel = ch
                    postToSelector {
                        registerConnectedOrConnecting(openedChannel, connectedImmediately)
                    }
                } catch (_: CellularNetworkBinder.CellularUnavailableException) {
                    try { ch?.close() } catch (_: Exception) {}
                    replyAndClose(REPLY_CELLULAR_UNAVAILABLE)
                } catch (_: Exception) {
                    try { ch?.close() } catch (_: Exception) {}
                    replyAndClose(REPLY_CONNECT_FAILED)
                }
            }
        }

        private fun startLocalAdbDial(port: Int) {
            adbTargetPort = port
            adbLocalIpFallbackTried = false
            postToSelector {
                if (state == ConnState.CLOSED || stream.isClosed()) {
                    closeQuietly()
                    return@postToSelector
                }
                if (!dialLocalAdbAddress(InetAddress.getLoopbackAddress(), port)) {
                    if (!tryLocalAdbIpv4Fallback()) {
                        replyAndClose(REPLY_CONNECT_FAILED)
                    }
                }
            }
        }

        private fun dialLocalAdbAddress(addr: InetAddress, port: Int): Boolean {
            var ch: SocketChannel? = null
            return try {
                ch = SocketChannel.open()
                ch.configureBlocking(false)
                try {
                    ch.socket().tcpNoDelay = true
                } catch (_: Exception) {
                }
                val connectedImmediately = ch.connect(InetSocketAddress(addr, port))
                registerConnectedOrConnecting(ch, connectedImmediately)
                true
            } catch (_: Exception) {
                try { ch?.close() } catch (_: Exception) {}
                false
            }
        }

        /**
         * Fallback strictly to THIS device's own local IPv4 on the same NIO Selector when
         * `127.0.0.1:<port>` is refused (handles ROMs where wireless `adbd` binds only to Wi-Fi IP).
         * Never resolves hostnames or connects to external addresses.
         */
        private fun tryLocalAdbIpv4Fallback(): Boolean {
            if (!isAdb || adbLocalIpFallbackTried || state == ConnState.CLOSED || stream.isClosed()) {
                return false
            }
            val port = adbTargetPort
            if (port !in 1..65535) return false
            adbLocalIpFallbackTried = true

            val rawLocalIp = try {
                localIpv4Provider().trim()
            } catch (_: Exception) {
                ""
            }
            if (rawLocalIp.isEmpty() || rawLocalIp == "127.0.0.1" || !WirelessAdbDiscoverer.isNumericIpv4(rawLocalIp)) {
                return false
            }
            val localIps = WirelessAdbDiscoverer.collectLocalIpAddresses()
            if (localIps.isNotEmpty() && !localIps.contains(rawLocalIp)) {
                return false
            }
            val addr = try {
                InetAddress.getByName(rawLocalIp)
            } catch (_: Exception) {
                return false
            }
            if (addr.isAnyLocalAddress || addr.isMulticastAddress) {
                return false
            }

            try { selectionKey?.cancel() } catch (_: Exception) {}
            selectionKey = null
            try { channel?.close() } catch (_: Exception) {}
            channel = null

            RingLogBuffer.d("NioProxy", "LOCAL_ADB 127.0.0.1:$port refused; trying device local IPv4 $rawLocalIp:$port")
            return dialLocalAdbAddress(addr, port)
        }

        private fun registerConnectedOrConnecting(ch: SocketChannel, connectedImmediately: Boolean) {
            val sel = selector
            if (!running.get() || sel == null || state == ConnState.CLOSED || stream.isClosed()) {
                try { ch.close() } catch (_: Exception) {}
                closeQuietly()
                return
            }
            channel = ch
            try {
                if (connectedImmediately) {
                    selectionKey = ch.register(sel, SelectionKey.OP_READ, this)
                    onEstablished(selectionKey!!)
                } else {
                    state = ConnState.CONNECTING
                    selectionKey = ch.register(sel, SelectionKey.OP_CONNECT, this)
                }
            } catch (_: Exception) {
                replyAndClose(REPLY_CONNECT_FAILED)
            }
        }

        fun onSelectorConnectable(key: SelectionKey) {
            val ch = channel ?: return
            try {
                if (ch.finishConnect()) {
                    onEstablished(key)
                }
            } catch (_: Exception) {
                if (isAdb && tryLocalAdbIpv4Fallback()) {
                    return
                }
                replyAndClose(REPLY_CONNECT_FAILED)
            }
        }

        private fun onEstablished(key: SelectionKey) {
            val okSent = stream.tryWrite(byteArrayOf(REPLY_OK), 0, 1)
            if (okSent != 1) {
                closeQuietly()
                return
            }
            state = ConnState.ESTABLISHED
            lastActivityMs = System.currentTimeMillis()
            if (!countedActive) {
                countedActive = true
                activeConnections.incrementAndGet()
                totalConnections.incrementAndGet()
                if (isAdb) adbConnections.incrementAndGet()
            }
            var ops = if (stream.availableSendWindow() > 0) SelectionKey.OP_READ else 0
            if (writeQueue.isNotEmpty()) {
                ops = ops or SelectionKey.OP_WRITE
            }
            key.interestOps(ops)
        }

        fun onSelectorReadable(key: SelectionKey) {
            val ch = channel ?: return
            val availWindow = stream.availableSendWindow()
            if (availWindow <= 0) {
                // Backpressure: pause reads until peer sends CMD_UPD
                key.interestOps(key.interestOps() and SelectionKey.OP_READ.inv())
                return
            }

            val buf = bufferPool.acquire()
            try {
                val maxRead = minOf(buf.capacity(), availWindow, SmuxSession.DEFAULT_MAX_FRAME_SIZE)
                buf.limit(maxRead)
                val readBytes = ch.read(buf)
                if (readBytes > 0) {
                    lastActivityMs = System.currentTimeMillis()
                    if (!isAdb) {
                        // Account outbound bytes before handing the frame to Smux so consumers
                        // observing the delivered frame always see consistent traffic counters.
                        proxyBytesOut.addAndGet(readBytes.toLong())
                    }
                    val written = stream.tryWrite(buf.array(), 0, readBytes)
                    if (written < 0) {
                        if (!isAdb) {
                            proxyBytesOut.addAndGet(-readBytes.toLong())
                        }
                        closeQuietly()
                        return
                    }
                    if (!isAdb && written != readBytes) {
                        proxyBytesOut.addAndGet((written - readBytes).toLong())
                    }
                    if (stream.availableSendWindow() <= 0 && key.isValid) {
                        key.interestOps(key.interestOps() and SelectionKey.OP_READ.inv())
                    }
                } else if (readBytes < 0) {
                    // Target closed TCP stream cleanly
                    closeQuietly()
                }
            } catch (_: IOException) {
                closeQuietly()
            } finally {
                bufferPool.release(buf)
            }
        }

        fun onSelectorWritable(key: SelectionKey) {
            val ch = channel ?: return
            var totalWritten = 0
            try {
                while (writeQueue.isNotEmpty()) {
                    val buf = writeQueue.peekFirst() ?: break
                    val n = ch.write(buf)
                    if (n > 0) {
                        totalWritten += n
                    }
                    if (buf.hasRemaining()) {
                        // Kernel socket send buffer full; wait for next OP_WRITE
                        break
                    } else {
                        writeQueue.removeFirst()
                        bufferPool.release(buf)
                    }
                }
            } catch (_: IOException) {
                closeQuietly()
                return
            }

            if (totalWritten > 0) {
                lastActivityMs = System.currentTimeMillis()
                if (!isAdb) {
                    proxyBytesIn.addAndGet(totalWritten.toLong())
                }
                // True end-to-end backpressure: credit Smux receive window ONLY after socket drain!
                stream.consume(totalWritten)
            }

            if (writeQueue.isEmpty()) {
                if (remoteFin) {
                    closeQuietly()
                } else if (key.isValid) {
                    key.interestOps(key.interestOps() and SelectionKey.OP_WRITE.inv())
                }
            }
        }

        private fun enqueueOutbound(data: ByteArray, offset: Int, length: Int) {
            // Split into pooled chunks so bufferPool owns outbound buffers cleanly
            val chunks = ArrayList<ByteBuffer>((length / bufferPool.bufferSize) + 1)
            var pos = offset
            val end = offset + length
            while (pos < end) {
                val buf = bufferPool.acquire()
                val take = minOf(buf.capacity(), end - pos)
                buf.put(data, pos, take)
                buf.flip()
                chunks.add(buf)
                pos += take
            }

            postToSelector {
                if (state == ConnState.CLOSED) {
                    for (b in chunks) bufferPool.release(b)
                    return@postToSelector
                }
                for (b in chunks) writeQueue.addLast(b)
                val key = selectionKey
                if (state == ConnState.ESTABLISHED && key != null && key.isValid) {
                    val ops = key.interestOps()
                    if ((ops and SelectionKey.OP_WRITE) == 0) {
                        key.interestOps(ops or SelectionKey.OP_WRITE)
                    }
                }
            }
        }

        fun checkTimeout(now: Long) {
            when (state) {
                ConnState.READING_HEADER, ConnState.DIALING, ConnState.CONNECTING -> {
                    if (now - createdAtMs > CONNECT_TIMEOUT_MS) {
                        replyAndClose(REPLY_CONNECT_FAILED)
                    }
                }
                ConnState.ESTABLISHED -> {
                    val idleLimit = if (isAdb) ADB_IDLE_TIMEOUT_MS else PROXY_IDLE_TIMEOUT_MS
                    if (now - lastActivityMs > idleLimit) {
                        closeQuietly()
                    }
                }
                ConnState.CLOSED -> Unit
            }
        }

        private fun replyAndClose(code: Byte) {
            if (state != ConnState.ESTABLISHED && state != ConnState.CLOSED) {
                try {
                    stream.tryWrite(byteArrayOf(code), 0, 1)
                } catch (_: Exception) {
                }
            }
            postToSelector { closeQuietly() }
        }

        fun closeQuietly() {
            if (state == ConnState.CLOSED) return
            state = ConnState.CLOSED
            connections.remove(stream.id)
            if (countedActive) {
                countedActive = false
                activeConnections.decrementAndGet()
                if (isAdb) adbConnections.decrementAndGet()
            }
            try {
                selectionKey?.cancel()
            } catch (_: Exception) {
            }
            selectionKey = null
            try {
                channel?.close()
            } catch (_: Exception) {
            }
            channel = null
            while (writeQueue.isNotEmpty()) {
                bufferPool.release(writeQueue.removeFirst())
            }
            stream.close()
        }
    }
}

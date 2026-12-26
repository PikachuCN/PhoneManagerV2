package com.mcms.phonemanager.agent.tunnel

import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.RingLogBuffer
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference
import kotlin.random.Random

/**
 * Persistent WebSocket + Smux v2 reverse tunnel client.
 *
 * Connects to `/api/v1/agent/tunnel` with `X-Device-UUID` and `X-Device-Secret`,
 * opens odd stream `sid=3` with first byte `0x03` (`CONTROL_RPC`), exchanges
 * `[uint32 BE len][UTF-8 JSON]` control frames, and hands all server-opened even streams
 * (`0x01 PROXY_TCP`, `0x02 LOCAL_ADB`) directly to [NioProxyEngine].
 */
class TunnelClient(
    private val httpClient: OkHttpClient,
    private val proxyEngine: NioProxyEngine,
    private val scope: CoroutineScope,
    private val listener: TunnelListener
) {
    companion object {
        const val STATE_DISCONNECTED = "disconnected"
        const val STATE_CONNECTING = "connecting"
        const val STATE_CONNECTED = "connected"

        private const val MAX_CONTROL_FRAME = 16 * 1024 * 1024
        private const val MIN_BACKOFF_MS = 2_000L
        private const val MAX_BACKOFF_MS = 60_000L
    }

    interface TunnelListener {
        fun onTunnelStateChanged(state: String, reason: String = "")
        fun onControlMessage(type: String, id: String, payload: JSONObject)
        fun onAuthRejected(httpCode: Int)
        fun onConnectAttemptFailed(reason: String) {}
    }

    private val running = AtomicBoolean(false)
    private val stateRef = AtomicReference(STATE_DISCONNECTED)
    private val backoffAttempt = AtomicInteger(0)
    private val controlWriteLock = Any()

    @Volatile private var wsUrl: String = ""
    @Volatile private var deviceUuid: String = ""
    @Volatile private var deviceSecret: String = ""

    @Volatile private var activeWs: WebSocket? = null
    @Volatile private var activeSession: SmuxSession? = null
    @Volatile private var controlStream: SmuxStream? = null

    private var reconnectJob: Job? = null
    private var keepAliveJob: Job? = null

    fun currentState(): String = stateRef.get()
    fun isConnected(): Boolean = stateRef.get() == STATE_CONNECTED && activeSession?.isClosed() == false
    fun activeStreamCount(): Int = activeSession?.activeStreamCount() ?: 0

    fun start(serverUrl: String, uuid: String, secret: String) {
        wsUrl = AgentConfig.buildTunnelWsUrl(serverUrl)
        deviceUuid = uuid
        deviceSecret = secret
        if (wsUrl.isBlank() || uuid.isBlank() || secret.isBlank()) {
            setState(STATE_DISCONNECTED, "Missing credentials")
            return
        }
        running.set(true)
        backoffAttempt.set(0)
        reconnectNow()
    }

    fun stop() {
        running.set(false)
        reconnectJob?.cancel()
        reconnectJob = null
        keepAliveJob?.cancel()
        keepAliveJob = null
        teardownActive("stopped")
        setState(STATE_DISCONNECTED, "stopped")
    }

    /** Immediately resets backoff and attempts a fresh connection (e.g. on network change). */
    fun reconnectNow() {
        if (!running.get()) return
        reconnectJob?.cancel()
        teardownActive("reconnect")
        backoffAttempt.set(0)
        connectInternal()
    }

    /**
     * Sends a `{type, id, ts, payload}` JSON frame over the `0x03 CONTROL_RPC` stream.
     * Frame format: `[uint32 BE len][UTF-8 JSON]`.
     */
    fun sendControlMessage(type: String, id: String = "", payload: JSONObject? = null): Boolean {
        val stream = controlStream ?: return false
        if (stream.isClosed()) return false

        val envelope = JSONObject().apply {
            put("type", type)
            if (id.isNotEmpty()) put("id", id)
            put("ts", System.currentTimeMillis())
            if (payload != null) put("payload", payload)
        }
        val jsonBytes = envelope.toString().toByteArray(Charsets.UTF_8)
        val framed = ByteArray(4 + jsonBytes.size)
        val n = jsonBytes.size
        framed[0] = ((n ushr 24) and 0xFF).toByte()
        framed[1] = ((n ushr 16) and 0xFF).toByte()
        framed[2] = ((n ushr 8) and 0xFF).toByte()
        framed[3] = (n and 0xFF).toByte()
        System.arraycopy(jsonBytes, 0, framed, 4, n)

        return synchronized(controlWriteLock) {
            try {
                stream.writeBlocking(framed, 0, framed.size, timeoutMs = 15_000L)
                true
            } catch (e: Exception) {
                RingLogBuffer.w("Tunnel", "sendControlMessage($type) failed: ${e.message}")
                false
            }
        }
    }

    private fun connectInternal() {
        if (!running.get()) return
        val url = wsUrl
        val uuid = deviceUuid
        val secret = deviceSecret
        if (url.isBlank() || uuid.isBlank() || secret.isBlank()) return

        setState(STATE_CONNECTING)
        RingLogBuffer.i("Tunnel", "Dialing Smux v2 WS tunnel: $url")

        val request = Request.Builder()
            .url(url)
            .header("X-Device-UUID", uuid)
            .header("X-Device-Secret", secret)
            .build()

        val wsListener = object : WebSocketListener() {
            private var session: SmuxSession? = null

            override fun onOpen(webSocket: WebSocket, response: Response) {
                if (activeWs !== webSocket || !running.get()) {
                    webSocket.close(1000, "superseded")
                    return
                }
                backoffAttempt.set(0)

                val transport = object : SmuxSession.SmuxTransport {
                    override fun sendFrame(data: ByteArray): Boolean {
                        return webSocket.send(data.toByteString(0, data.size))
                    }

                    override fun close() {
                        try {
                            webSocket.close(1000, "smux-close")
                        } catch (_: Exception) {
                        }
                    }
                }

                val smux = SmuxSession(
                    transport = transport,
                    isClient = true,
                    maxFrameSize = SmuxSession.DEFAULT_MAX_FRAME_SIZE,
                    maxStreamBuffer = SmuxSession.DEFAULT_MAX_STREAM_BUFFER,
                    updThreshold = SmuxSession.DEFAULT_UPD_THRESHOLD,
                    onIncomingStream = { stream -> proxyEngine.handleIncomingStream(stream) },
                    onSessionClosed = { cause ->
                        if (activeSession === session) {
                            handleDisconnect("smux closed: ${cause?.message ?: "eof"}")
                        }
                    }
                )
                session = smux
                activeSession = smux

                try {
                    // Open odd stream sid=3 and write 1-byte CONTROL_RPC header (0x03)
                    val ctrl = smux.openStream(ControlStreamReader())
                    ctrl.writeBlocking(byteArrayOf(NioProxyEngine.STREAM_TYPE_CONTROL_RPC), 0, 1, 5_000L)
                    controlStream = ctrl
                    setState(STATE_CONNECTED)
                    startKeepAliveLoop(smux)
                    RingLogBuffer.i("Tunnel", "Smux v2 tunnel connected (control sid=${ctrl.id})")
                } catch (e: Exception) {
                    RingLogBuffer.e("Tunnel", "Failed opening CONTROL_RPC stream: ${e.message}")
                    smux.close(e)
                }
            }

            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                if (activeWs !== webSocket) return
                val raw = bytes.toByteArray()
                session?.onIncomingBytes(raw, 0, raw.size)
            }

            override fun onMessage(webSocket: WebSocket, text: String) {
                if (activeWs !== webSocket) return
                val raw = text.toByteArray(Charsets.UTF_8)
                session?.onIncomingBytes(raw, 0, raw.size)
            }

            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                webSocket.close(1000, null)
            }

            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                if (activeWs === webSocket) {
                    handleDisconnect("ws closed ($code: $reason)")
                }
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                if (activeWs !== webSocket) return
                val httpCode = response?.code ?: 0
                if (httpCode == 401 || httpCode == 403) {
                    RingLogBuffer.e("Tunnel", "Tunnel auth rejected (HTTP $httpCode)")
                    teardownActive("auth-rejected-$httpCode")
                    setState(STATE_DISCONNECTED, "HTTP $httpCode")
                    listener.onAuthRejected(httpCode)
                    listener.onConnectAttemptFailed("HTTP $httpCode")
                    if (running.get()) {
                        scheduleReconnect()
                    }
                    return
                }
                val errDetail = "ws failure: ${t.message ?: t.javaClass.simpleName} (http=$httpCode)"
                RingLogBuffer.w("Tunnel", "Disconnected: $errDetail")
                teardownActive(errDetail)
                setState(STATE_DISCONNECTED, errDetail)
                listener.onConnectAttemptFailed(errDetail)
                if (running.get()) {
                    scheduleReconnect()
                }
            }
        }

        activeWs = httpClient.newWebSocket(request, wsListener)
    }

    private fun startKeepAliveLoop(smux: SmuxSession) {
        keepAliveJob?.cancel()
        keepAliveJob = scope.launch(Dispatchers.IO) {
            while (isActive && running.get() && activeSession === smux && !smux.isClosed()) {
                delay(SmuxSession.KEEP_ALIVE_INTERVAL_MS)
                if (activeSession !== smux || smux.isClosed()) break
                if (smux.isIdleTimedOut(SmuxSession.KEEP_ALIVE_TIMEOUT_MS)) {
                    RingLogBuffer.w("Tunnel", "Smux keepalive idle timeout; reconnecting")
                    smux.close(java.io.IOException("keepalive timeout"))
                    break
                }
                smux.sendKeepAlive()
            }
        }
    }

    private fun handleDisconnect(reason: String) {
        RingLogBuffer.w("Tunnel", "Disconnected: $reason")
        teardownActive(reason)
        setState(STATE_DISCONNECTED, reason)
        scheduleReconnect()
    }

    private fun teardownActive(reason: String) {
        keepAliveJob?.cancel()
        keepAliveJob = null
        controlStream = null
        val sess = activeSession
        activeSession = null
        try {
            sess?.close()
        } catch (_: Exception) {
        }
        val ws = activeWs
        activeWs = null
        try {
            ws?.cancel()
        } catch (_: Exception) {
        }
        proxyEngine.closeAllConnections()
    }

    private fun scheduleReconnect() {
        if (!running.get()) return
        reconnectJob?.cancel()
        val attempt = backoffAttempt.incrementAndGet()
        val exp = (1L shl (attempt - 1).coerceAtMost(5)) * MIN_BACKOFF_MS
        val baseDelay = exp.coerceAtMost(MAX_BACKOFF_MS)
        val jitter = Random.nextLong(0L, (baseDelay / 4).coerceAtLeast(250L))
        val delayMs = baseDelay + jitter
        RingLogBuffer.i("Tunnel", "Scheduling reconnect #$attempt in ${delayMs}ms")
        reconnectJob = scope.launch(Dispatchers.IO) {
            delay(delayMs)
            if (running.get()) {
                connectInternal()
            }
        }
    }

    private fun setState(newState: String, reason: String = "") {
        val prev = stateRef.getAndSet(newState)
        if (prev != newState) {
            listener.onTunnelStateChanged(newState, reason)
        }
    }

    /**
     * Streaming `[uint32 BE len][UTF-8 JSON]` reassembler for the `0x03 CONTROL_RPC` stream.
     */
    private inner class ControlStreamReader : SmuxSession.StreamListener {
        private val lenBuf = ByteArray(4)
        private var lenFilled = 0
        private var expectedLen = -1
        private val msgBuf = ByteArrayOutputStream(1024)

        override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
            var pos = offset
            val end = offset + length

            while (pos < end) {
                if (expectedLen < 0) {
                    val need = 4 - lenFilled
                    val take = minOf(need, end - pos)
                    System.arraycopy(data, pos, lenBuf, lenFilled, take)
                    lenFilled += take
                    pos += take
                    if (lenFilled == 4) {
                        val size = ((lenBuf[0].toInt() and 0xFF) shl 24) or
                            ((lenBuf[1].toInt() and 0xFF) shl 16) or
                            ((lenBuf[2].toInt() and 0xFF) shl 8) or
                            (lenBuf[3].toInt() and 0xFF)
                        if (size <= 0 || size > MAX_CONTROL_FRAME) {
                            RingLogBuffer.e("Tunnel", "Invalid CONTROL_RPC frame length: $size")
                            stream.close()
                            return
                        }
                        expectedLen = size
                        msgBuf.reset()
                    }
                } else {
                    val need = expectedLen - msgBuf.size()
                    val take = minOf(need, end - pos)
                    msgBuf.write(data, pos, take)
                    pos += take
                    if (msgBuf.size() == expectedLen) {
                        val rawJson = String(msgBuf.toByteArray(), Charsets.UTF_8)
                        lenFilled = 0
                        expectedLen = -1
                        msgBuf.reset()
                        dispatchJson(rawJson)
                    }
                }
            }
            // Credit Smux v2 receive window on control stream
            stream.consume(length)
        }

        override fun onRemoteFin(stream: SmuxStream) {
            handleDisconnect("control stream remote FIN")
        }

        override fun onReset(stream: SmuxStream) {
            // Session close already handles teardown
        }

        private fun dispatchJson(raw: String) {
            try {
                val root = JSONObject(raw)
                val type = root.optString("type", "")
                val id = root.optString("id", "")
                val payload = root.optJSONObject("payload") ?: JSONObject()
                if (type.isNotEmpty()) {
                    scope.launch(Dispatchers.Default) {
                        listener.onControlMessage(type, id, payload)
                    }
                }
            } catch (e: Exception) {
                RingLogBuffer.w("Tunnel", "Malformed CONTROL_RPC JSON: ${e.message}")
            }
        }
    }
}

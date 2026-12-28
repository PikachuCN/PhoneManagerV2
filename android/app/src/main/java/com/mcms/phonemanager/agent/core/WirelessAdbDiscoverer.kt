package com.mcms.phonemanager.agent.core

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.Handler
import android.os.Looper
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.Socket
import java.util.ArrayDeque
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

/**
 * On-demand Android native [NsdManager] wireless ADB (`_adb-tls-pairing._tcp.` &
 * `_adb-tls-connect._tcp.`) port discoverer.
 *
 * Design guarantees:
 * - Zero third-party dependencies, zero native `.so` libraries.
 * - Zero background listeners when idle: NSD discovery runs ONLY during an active
 *   bounded pairing watch window (default 90s) or a throttled short connect-port probe.
 * - Anti-crosstalk protection for multi-phone office Wi-Fi: resolves services ONLY when
 *   the advertised host matches one of THIS device's local [NetworkInterface] IPs OR
 *   `127.0.0.1:<port>` accepts a local TCP connect probe.
 * - Full API 26..35 compatibility: uses `registerServiceInfoCallback` on API 34+ and a
 *   serialized `resolveService` queue on API 26..33 (avoiding `FAILURE_ALREADY_ACTIVE`).
 */
object WirelessAdbDiscoverer {

    const val SERVICE_TYPE_PAIRING = "_adb-tls-pairing._tcp."
    const val SERVICE_TYPE_CONNECT = "_adb-tls-connect._tcp."

    const val TYPE_PAIRING = "pairing"
    const val TYPE_CONNECT = "connect"

    private const val DEFAULT_WATCH_DURATION_MS = 90_000L
    private const val CONNECT_PROBE_THROTTLE_MS = 20_000L
    private const val LOCAL_TCP_PROBE_TIMEOUT_MS = 300
    private const val LEGACY_RESOLVE_TIMEOUT_MS = 3_000L

    data class DiscoveredEndpoint(
        val sessionId: String,
        val serviceType: String, // "pairing" | "connect"
        val serviceName: String,
        val host: String,
        val port: Int,
        val pairingPort: Int,
        val connectPort: Int
    )

    private val lock = Any()
    private val mainHandler = Handler(Looper.getMainLooper())
    private val nsdExecutor = Executors.newSingleThreadExecutor { r ->
        Thread(r, "pm-nsd-callback").apply { isDaemon = true }
    }

    @Volatile private var cachedConnectPort: Int = 0
    @Volatile private var cachedConnectHost: String = ""
    @Volatile private var lastConnectProbeMs: Long = 0L

    private var activeWatch: PairingWatchSession? = null

    /** Returns the last discovered wireless ADB connect port without performing network I/O. */
    fun getCachedConnectPort(): Int = cachedConnectPort

    /** Returns the last discovered local host IP for the cached wireless ADB connect port. */
    fun getCachedConnectHost(): String = cachedConnectHost

    /**
     * Returns an actively listening local wireless ADB connect port (`_adb-tls-connect._tcp.`).
     * Verifies the cached port via fast local TCP probe first; if stale/absent and [context]
     * is provided (and not on the main thread), triggers a throttled short NSD probe.
     */
    fun getAliveConnectPort(context: Context? = null): Int {
        val cached = cachedConnectPort
        if (cached in 1..65535) {
            if (isLocalPortAlive(cached, cachedConnectHost)) {
                return cached
            }
            cachedConnectPort = 0
            cachedConnectHost = ""
        }
        if (context != null && Looper.myLooper() != Looper.getMainLooper()) {
            return probeWirelessConnectPort(context, timeoutMs = 1_200L)
        }
        return 0
    }

    /**
     * Performs a lightweight, throttled on-demand `_adb-tls-connect._tcp.` discovery bounded by [timeoutMs].
     * Safe to invoke from heartbeat background threads; never blocks the UI main thread.
     */
    fun probeWirelessConnectPort(
        context: Context,
        timeoutMs: Long = 1_200L,
        force: Boolean = false
    ): Int {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            return cachedConnectPort
        }
        // If a pairing watch is already discovering _adb-tls-connect._tcp., reuse its cache.
        synchronized(lock) {
            if (activeWatch != null) {
                val c = cachedConnectPort
                return if (c in 1..65535 && isLocalPortAlive(c, cachedConnectHost)) c else 0
            }
        }
        val now = System.currentTimeMillis()
        if (!force && lastConnectProbeMs > 0L && now - lastConnectProbeMs < CONNECT_PROBE_THROTTLE_MS) {
            val c = cachedConnectPort
            return if (c in 1..65535 && isLocalPortAlive(c, cachedConnectHost)) c else 0
        }
        lastConnectProbeMs = now

        val appCtx = context.applicationContext
        val nsd = appCtx.getSystemService(Context.NSD_SERVICE) as? NsdManager ?: return 0
        val foundLatch = CountDownLatch(1)
        val probeActive = AtomicBoolean(true)
        var discoveredPort = 0
        var discoveredHost = ""

        val resolver = NsdResolverHelper(
            nsdManager = nsd,
            isActive = { probeActive.get() }
        ) { serviceType, serviceName, hosts, port ->
            if (!probeActive.get() || serviceType != TYPE_CONNECT) return@NsdResolverHelper
            val localIps = collectLocalIpAddresses()
            if (!isLocalEndpoint(hosts, port, localIps)) return@NsdResolverHelper
            val chosenHost = selectPreferredLocalHost(hosts, localIps)
            if (isLocalPortAlive(port, chosenHost)) {
                discoveredPort = port
                discoveredHost = chosenHost
                cachedConnectPort = port
                cachedConnectHost = chosenHost
                RingLogBuffer.d("WirelessADB", "Probed local TLS connect port=$port host=$chosenHost ($serviceName)")
                foundLatch.countDown()
            }
        }

        val listener = object : NsdManager.DiscoveryListener {
            override fun onStartDiscoveryFailed(serviceType: String?, errorCode: Int) {
                foundLatch.countDown()
            }

            override fun onStopDiscoveryFailed(serviceType: String?, errorCode: Int) {}
            override fun onDiscoveryStarted(serviceType: String?) {}
            override fun onDiscoveryStopped(serviceType: String?) {}

            override fun onServiceFound(serviceInfo: NsdServiceInfo) {
                if (!probeActive.get()) return
                resolver.enqueue(TYPE_CONNECT, serviceInfo, highPriority = false)
            }

            override fun onServiceLost(serviceInfo: NsdServiceInfo) {}
        }

        var discoveryStarted = false
        try {
            nsd.discoverServices(SERVICE_TYPE_CONNECT, NsdManager.PROTOCOL_DNS_SD, listener)
            discoveryStarted = true
            foundLatch.await(timeoutMs.coerceIn(300L, 5_000L), TimeUnit.MILLISECONDS)
        } catch (e: Exception) {
            RingLogBuffer.d("WirelessADB", "probeWirelessConnectPort error: ${e.message}")
        } finally {
            probeActive.set(false)
            resolver.stopAll()
            if (discoveryStarted) {
                safeStopDiscovery(nsd, listener)
            }
        }
        return discoveredPort
    }

    /**
     * Starts an on-demand bounded NSD watch for both `_adb-tls-pairing._tcp.` and
     * `_adb-tls-connect._tcp.`. Automatically stops after [durationMs] or when [stopPairingWatch]
     * / [stopAll] is called.
     */
    fun startPairingWatch(
        context: Context,
        sessionId: String,
        expectedServiceName: String = "",
        durationMs: Long = DEFAULT_WATCH_DURATION_MS,
        onDiscovered: (DiscoveredEndpoint) -> Unit
    ): Boolean {
        val appCtx = context.applicationContext
        val nsd = appCtx.getSystemService(Context.NSD_SERVICE) as? NsdManager ?: run {
            RingLogBuffer.w("WirelessADB", "NsdManager unavailable on this device")
            return false
        }
        val cleanSessionId = sessionId.trim()
        val cleanExpected = expectedServiceName.trim()
        val clampedDuration = durationMs.coerceIn(15_000L, 180_000L)

        synchronized(lock) {
            activeWatch?.stop("replaced_by_new_session")
            activeWatch = null

            val session = PairingWatchSession(
                nsdManager = nsd,
                sessionId = cleanSessionId,
                expectedServiceName = cleanExpected,
                onDiscovered = onDiscovered
            )
            activeWatch = session
            session.start(clampedDuration)
        }
        RingLogBuffer.i(
            "WirelessADB",
            "Started pairing watch session=$cleanSessionId expected='${cleanExpected.ifBlank { "*" }}' duration=${clampedDuration / 1000}s"
        )
        return true
    }

    /** Stops the active pairing watch if [sessionId] is null/blank or matches the running session. */
    fun stopPairingWatch(sessionId: String? = null) {
        synchronized(lock) {
            val current = activeWatch ?: return
            val target = sessionId?.trim().orEmpty()
            if (target.isEmpty() || current.sessionId == target) {
                current.stop("explicit_stop")
                activeWatch = null
            }
        }
    }

    /** Releases every active NSD discovery listener and callback immediately (call on Service destroy). */
    fun stopAll() {
        synchronized(lock) {
            activeWatch?.stop("stop_all")
            activeWatch = null
        }
    }

    // --- Pure Anti-Crosstalk & Matching Helpers (Unit-Testable on JVM) ---

    internal fun collectLocalIpAddresses(): Set<String> {
        val ips = LinkedHashSet<String>()
        try {
            val interfaces = NetworkInterface.getNetworkInterfaces() ?: return ips
            while (interfaces.hasMoreElements()) {
                val iface = interfaces.nextElement()
                val isUp = try { iface.isUp } catch (_: Exception) { false }
                if (!isUp) continue
                val addrs = iface.inetAddresses
                while (addrs.hasMoreElements()) {
                    val norm = normalizeHostAddress(addrs.nextElement().hostAddress)
                    if (norm.isNotEmpty()) {
                        ips.add(norm)
                    }
                }
            }
        } catch (_: Exception) {
        }
        return ips
    }

    internal fun normalizeHostAddress(raw: String?): String {
        if (raw.isNullOrBlank()) return ""
        val trimmed = raw.trim()
        val noScope = trimmed.substringBefore('%')
        return noScope.lowercase()
    }

    internal fun isExpectedPairingMatch(serviceName: String, expectedServiceName: String): Boolean {
        val expected = expectedServiceName.trim()
        if (expected.isEmpty()) return false
        return serviceName.trim().contains(expected, ignoreCase = true)
    }

    /**
     * Anti-crosstalk verification: accepts a resolved mDNS endpoint ONLY if at least one resolved
     * host matches THIS device's [localIps] OR `127.0.0.1:<port>` accepts a local TCP connect probe.
     */
    internal fun isLocalEndpoint(
        resolvedHosts: Collection<String>,
        port: Int,
        localIps: Set<String>,
        localLoopbackProbe: (Int) -> Boolean = { p -> probeTcp("127.0.0.1", p, LOCAL_TCP_PROBE_TIMEOUT_MS) }
    ): Boolean {
        if (port !in 1..65535) return false
        val normalizedLocal = if (localIps.isEmpty()) emptySet() else localIps.mapTo(HashSet()) { normalizeHostAddress(it) }
        for (h in resolvedHosts) {
            val norm = normalizeHostAddress(h)
            if (norm.isEmpty()) continue
            if (normalizedLocal.contains(norm)) {
                return true
            }
        }
        return localLoopbackProbe(port)
    }

    internal fun selectPreferredLocalHost(resolvedHosts: Collection<String>, localIps: Set<String>): String {
        val normalizedLocal = localIps.mapTo(HashSet()) { normalizeHostAddress(it) }
        val matched = resolvedHosts.map { normalizeHostAddress(it) }.filter { it.isNotEmpty() && normalizedLocal.contains(it) }
        val ipv4 = matched.firstOrNull { isNumericIpv4(it) && it != "127.0.0.1" }
        if (ipv4 != null) return ipv4
        val anyMatched = matched.firstOrNull()
        if (anyMatched != null) return anyMatched
        return "127.0.0.1"
    }

    internal fun shouldEmitPairingEndpoint(
        serviceName: String,
        expectedServiceName: String,
        alreadyMatchedExpected: Boolean
    ): Boolean {
        if (expectedServiceName.isBlank()) return true
        if (isExpectedPairingMatch(serviceName, expectedServiceName)) return true
        return !alreadyMatchedExpected
    }

    internal fun isNumericIpv4(host: String): Boolean {
        val parts = host.split('.')
        if (parts.size != 4) return false
        for (p in parts) {
            if (p.isEmpty() || p.length > 3) return false
            val num = p.toIntOrNull() ?: return false
            if (num !in 0..255) return false
        }
        return true
    }

    private fun isLocalPortAlive(port: Int, localHostHint: String = ""): Boolean {
        if (port !in 1..65535) return false
        if (probeTcp("127.0.0.1", port, LOCAL_TCP_PROBE_TIMEOUT_MS)) return true
        val hint = normalizeHostAddress(localHostHint)
        if (hint.isNotEmpty() && hint != "127.0.0.1" && isNumericIpv4(hint)) {
            return probeTcp(hint, port, LOCAL_TCP_PROBE_TIMEOUT_MS)
        }
        val lanIp = DeviceInfoCollector.getLocalIpv4()
        if (lanIp.isNotEmpty() && lanIp != "127.0.0.1" && lanIp != hint && isNumericIpv4(lanIp)) {
            return probeTcp(lanIp, port, LOCAL_TCP_PROBE_TIMEOUT_MS)
        }
        return false
    }

    private fun probeTcp(host: String, port: Int, timeoutMs: Int): Boolean {
        return try {
            Socket().use { sock ->
                sock.connect(InetSocketAddress(host, port), timeoutMs)
                sock.isConnected
            }
        } catch (_: Exception) {
            false
        }
    }

    private fun safeStopDiscovery(nsd: NsdManager, listener: NsdManager.DiscoveryListener) {
        try {
            nsd.stopServiceDiscovery(listener)
        } catch (_: Exception) {
        }
    }

    private fun extractHosts(info: NsdServiceInfo): List<String> {
        val out = LinkedHashSet<String>()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            try {
                for (addr: InetAddress in info.hostAddresses) {
                    val h = normalizeHostAddress(addr.hostAddress)
                    if (h.isNotEmpty()) out.add(h)
                }
            } catch (_: Throwable) {
            }
        }
        if (out.isEmpty()) {
            @Suppress("DEPRECATION")
            val legacyHost = info.host
            val h = normalizeHostAddress(legacyHost?.hostAddress)
            if (h.isNotEmpty()) out.add(h)
        }
        // Prefer IPv4 entries first for deterministic host selection
        return out.sortedBy { if (isNumericIpv4(it)) 0 else 1 }
    }

    /**
     * Bridges API 34+ `registerServiceInfoCallback` and API 26..33 serialized `resolveService`
     * queue with guaranteed cleanup on stop.
     */
    private class NsdResolverHelper(
        private val nsdManager: NsdManager,
        private val isActive: () -> Boolean,
        private val onResolved: (serviceType: String, serviceName: String, hosts: List<String>, port: Int) -> Unit
    ) {
        private data class PendingResolve(
            val serviceType: String,
            val serviceInfo: NsdServiceInfo
        )

        private val queueLock = Any()
        private val legacyQueue = ArrayDeque<PendingResolve>()
        private var legacyInFlight = false
        private var legacyTimeoutRunnable: Runnable? = null

        private val api34Callbacks = mutableListOf<Any>()

        fun enqueue(serviceType: String, serviceInfo: NsdServiceInfo, highPriority: Boolean) {
            if (!isActive()) return
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                resolveApi34(serviceType, serviceInfo)
            } else {
                synchronized(queueLock) {
                    if (!isActive()) return
                    val item = PendingResolve(serviceType, serviceInfo)
                    if (highPriority) legacyQueue.addFirst(item) else legacyQueue.addLast(item)
                    if (!legacyInFlight) {
                        drainNextLegacyLocked()
                    }
                }
            }
        }

        fun stopAll() {
            synchronized(queueLock) {
                legacyQueue.clear()
                legacyInFlight = false
                legacyTimeoutRunnable?.let { mainHandler.removeCallbacks(it) }
                legacyTimeoutRunnable = null
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                    val snapshot = api34Callbacks.toList()
                    api34Callbacks.clear()
                    for (cb in snapshot) {
                        try {
                            nsdManager.unregisterServiceInfoCallback(cb as NsdManager.ServiceInfoCallback)
                        } catch (_: Exception) {
                        }
                    }
                }
            }
        }

        private fun resolveApi34(serviceType: String, serviceInfo: NsdServiceInfo) {
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return
            val completed = AtomicBoolean(false)
            val callback = object : NsdManager.ServiceInfoCallback {
                override fun onServiceInfoCallbackRegistrationFailed(errorCode: Int) {
                    unregisterApi34(this)
                }

                override fun onServiceUpdated(resolved: NsdServiceInfo) {
                    if (!isActive()) {
                        unregisterApi34(this)
                        return
                    }
                    val port = resolved.port
                    val hosts = extractHosts(resolved)
                    if (port in 1..65535 && completed.compareAndSet(false, true)) {
                        unregisterApi34(this)
                        nsdExecutor.execute {
                            if (isActive()) {
                                onResolved(serviceType, resolved.serviceName ?: "", hosts, port)
                            }
                        }
                    }
                }

                override fun onServiceLost() {
                    unregisterApi34(this)
                }

                override fun onServiceInfoCallbackUnregistered() {
                    synchronized(queueLock) {
                        api34Callbacks.remove(this)
                    }
                }
            }

            synchronized(queueLock) {
                if (!isActive()) return
                api34Callbacks.add(callback)
            }
            try {
                nsdManager.registerServiceInfoCallback(serviceInfo, nsdExecutor, callback)
                // Auto-unregister if no update arrives within 4 seconds
                mainHandler.postDelayed({
                    if (completed.compareAndSet(false, true)) {
                        unregisterApi34(callback)
                    }
                }, 4_000L)
            } catch (e: Exception) {
                unregisterApi34(callback)
                RingLogBuffer.d("WirelessADB", "registerServiceInfoCallback failed: ${e.message}")
            }
        }

        private fun unregisterApi34(cb: Any) {
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return
            synchronized(queueLock) {
                api34Callbacks.remove(cb)
            }
            try {
                nsdManager.unregisterServiceInfoCallback(cb as NsdManager.ServiceInfoCallback)
            } catch (_: Exception) {
            }
        }

        private fun drainNextLegacyLocked() {
            if (!isActive()) {
                legacyQueue.clear()
                legacyInFlight = false
                return
            }
            val next = legacyQueue.pollFirst() ?: run {
                legacyInFlight = false
                return
            }
            legacyInFlight = true
            val settled = AtomicBoolean(false)
            val timeout = Runnable {
                if (settled.compareAndSet(false, true)) {
                    synchronized(queueLock) {
                        legacyTimeoutRunnable = null
                        drainNextLegacyLocked()
                    }
                }
            }
            legacyTimeoutRunnable = timeout
            mainHandler.postDelayed(timeout, LEGACY_RESOLVE_TIMEOUT_MS)

            val resolveListener = object : NsdManager.ResolveListener {
                override fun onResolveFailed(serviceInfo: NsdServiceInfo?, errorCode: Int) {
                    if (settled.compareAndSet(false, true)) {
                        mainHandler.removeCallbacks(timeout)
                        synchronized(queueLock) {
                            legacyTimeoutRunnable = null
                            drainNextLegacyLocked()
                        }
                    }
                }

                override fun onServiceResolved(resolved: NsdServiceInfo) {
                    if (settled.compareAndSet(false, true)) {
                        mainHandler.removeCallbacks(timeout)
                        val hosts = extractHosts(resolved)
                        val port = resolved.port
                        val name = resolved.serviceName ?: ""
                        nsdExecutor.execute {
                            if (isActive() && port in 1..65535) {
                                onResolved(next.serviceType, name, hosts, port)
                            }
                        }
                        synchronized(queueLock) {
                            legacyTimeoutRunnable = null
                            drainNextLegacyLocked()
                        }
                    }
                }
            }

            try {
                @Suppress("DEPRECATION")
                nsdManager.resolveService(next.serviceInfo, resolveListener)
            } catch (_: Exception) {
                if (settled.compareAndSet(false, true)) {
                    mainHandler.removeCallbacks(timeout)
                    legacyTimeoutRunnable = null
                    drainNextLegacyLocked()
                }
            }
        }
    }

    private class PairingWatchSession(
        private val nsdManager: NsdManager,
        val sessionId: String,
        private val expectedServiceName: String,
        private val onDiscovered: (DiscoveredEndpoint) -> Unit
    ) {
        private val active = AtomicBoolean(false)
        private val stateLock = Any()

        private var pairingListener: NsdManager.DiscoveryListener? = null
        private var connectListener: NsdManager.DiscoveryListener? = null
        private var timeoutRunnable: Runnable? = null

        private var latestPairingPort: Int = 0
        private var latestConnectPort: Int = cachedConnectPort
        private var matchedExpectedPairing: Boolean = false
        private val emittedKeys = HashSet<String>()

        private val resolver = NsdResolverHelper(
            nsdManager = nsdManager,
            isActive = { active.get() },
            onResolved = { svcType, svcName, hosts, port ->
                handleResolved(svcType, svcName, hosts, port)
            }
        )

        fun start(durationMs: Long) {
            if (!active.compareAndSet(false, true)) return

            // Refresh cached connect port validity so initial reports carry accurate connectPort
            val cached = cachedConnectPort
            if (cached in 1..65535 && !isLocalPortAlive(cached, cachedConnectHost)) {
                cachedConnectPort = 0
                cachedConnectHost = ""
                latestConnectPort = 0
            }

            val pListener = createDiscoveryListener(TYPE_PAIRING)
            val cListener = createDiscoveryListener(TYPE_CONNECT)
            pairingListener = pListener
            connectListener = cListener

            try {
                nsdManager.discoverServices(SERVICE_TYPE_PAIRING, NsdManager.PROTOCOL_DNS_SD, pListener)
            } catch (e: Exception) {
                RingLogBuffer.w("WirelessADB", "Start pairing NSD discovery failed: ${e.message}")
                pairingListener = null
            }

            try {
                nsdManager.discoverServices(SERVICE_TYPE_CONNECT, NsdManager.PROTOCOL_DNS_SD, cListener)
            } catch (e: Exception) {
                RingLogBuffer.w("WirelessADB", "Start connect NSD discovery failed: ${e.message}")
                connectListener = null
            }

            val autoStop = Runnable {
                synchronized(lock) {
                    if (activeWatch === this) {
                        activeWatch = null
                    }
                }
                stop("timeout")
            }
            timeoutRunnable = autoStop
            mainHandler.postDelayed(autoStop, durationMs)
        }

        fun stop(reason: String) {
            if (!active.compareAndSet(true, false)) return
            timeoutRunnable?.let { mainHandler.removeCallbacks(it) }
            timeoutRunnable = null
            resolver.stopAll()
            pairingListener?.let { safeStopDiscovery(nsdManager, it) }
            pairingListener = null
            connectListener?.let { safeStopDiscovery(nsdManager, it) }
            connectListener = null
            RingLogBuffer.i("WirelessADB", "Stopped pairing watch session=$sessionId reason=$reason")
        }

        private fun createDiscoveryListener(logicalType: String): NsdManager.DiscoveryListener {
            return object : NsdManager.DiscoveryListener {
                override fun onStartDiscoveryFailed(serviceType: String?, errorCode: Int) {
                    RingLogBuffer.w("WirelessADB", "NSD start failed ($logicalType) code=$errorCode")
                }

                override fun onStopDiscoveryFailed(serviceType: String?, errorCode: Int) {}
                override fun onDiscoveryStarted(serviceType: String?) {}
                override fun onDiscoveryStopped(serviceType: String?) {}

                override fun onServiceFound(serviceInfo: NsdServiceInfo) {
                    if (!active.get()) return
                    val name = serviceInfo.serviceName ?: ""
                    val highPriority = logicalType == TYPE_PAIRING &&
                        isExpectedPairingMatch(name, expectedServiceName)
                    resolver.enqueue(logicalType, serviceInfo, highPriority = highPriority)
                }

                override fun onServiceLost(serviceInfo: NsdServiceInfo) {}
            }
        }

        private fun handleResolved(serviceType: String, serviceName: String, hosts: List<String>, port: Int) {
            if (!active.get()) return
            val localIps = collectLocalIpAddresses()
            if (!isLocalEndpoint(hosts, port, localIps)) {
                RingLogBuffer.d(
                    "WirelessADB",
                    "Ignored non-local mDNS $serviceType '$serviceName' hosts=$hosts port=$port"
                )
                return
            }

            val chosenHost = selectPreferredLocalHost(hosts, localIps)
            val endpointToEmit: DiscoveredEndpoint? = synchronized(stateLock) {
                if (!active.get()) return@synchronized null

                if (serviceType == TYPE_PAIRING) {
                    if (!shouldEmitPairingEndpoint(serviceName, expectedServiceName, matchedExpectedPairing)) {
                        return@synchronized null
                    }
                    if (isExpectedPairingMatch(serviceName, expectedServiceName)) {
                        matchedExpectedPairing = true
                    }
                    latestPairingPort = port
                } else {
                    latestConnectPort = port
                    cachedConnectPort = port
                    cachedConnectHost = chosenHost
                }

                val dedupKey = "$serviceType|$serviceName|$chosenHost|$port|$latestPairingPort|$latestConnectPort"
                if (!emittedKeys.add(dedupKey)) {
                    return@synchronized null
                }

                DiscoveredEndpoint(
                    sessionId = sessionId,
                    serviceType = serviceType,
                    serviceName = serviceName,
                    host = chosenHost,
                    port = port,
                    pairingPort = latestPairingPort,
                    connectPort = latestConnectPort
                )
            }

            if (endpointToEmit != null) {
                RingLogBuffer.i(
                    "WirelessADB",
                    "Discovered local $serviceType '$serviceName' at $chosenHost:$port (pairing=${endpointToEmit.pairingPort}, connect=${endpointToEmit.connectPort})"
                )
                try {
                    onDiscovered(endpointToEmit)
                } catch (e: Exception) {
                    RingLogBuffer.w("WirelessADB", "onDiscovered callback failed: ${e.message}")
                }
            }
        }
    }
}

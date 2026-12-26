package com.mcms.phonemanager.agent.tunnel

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import com.mcms.phonemanager.agent.core.RingLogBuffer
import java.io.IOException
import java.net.InetAddress
import java.net.Socket
import java.util.LinkedHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

/**
 * Maintains a persistent cellular [Network] request (`TRANSPORT_CELLULAR` +
 * `NET_CAPABILITY_INTERNET`) so the OS keeps the 4G/5G radio data path active
 * even while the phone is connected to office WiFi for control/OTA traffic.
 *
 * Enforces:
 * - [POLICY_CELLULAR_STRICT] (0): MUST bind socket & resolve DNS via cellular network; fails
 *   immediately if cellular is unavailable (zero office WiFi IP/DNS leak).
 * - [POLICY_CELLULAR_PREFERRED] (1): Prefers cellular; falls back to system default if absent.
 * - [POLICY_SYSTEM_DEFAULT] (2): Uses system default routing.
 */
/**
 * Lightweight network binding & DNS abstraction implemented by [CellularNetworkBinder]
 * so [NioProxyEngine] can be end-to-end tested in pure JVM unit tests.
 */
interface ProxyNetworkBinder {
    fun isCellularReady(): Boolean

    @Throws(IOException::class)
    fun bindSocket(socket: Socket, policy: Int): Network?

    @Throws(IOException::class)
    fun resolveHost(host: String, policy: Int): Array<InetAddress>
}

class CellularNetworkBinder(context: Context) : ProxyNetworkBinder {

    companion object {
        const val POLICY_CELLULAR_STRICT = 0
        const val POLICY_CELLULAR_PREFERRED = 1
        const val POLICY_SYSTEM_DEFAULT = 2

        private const val DNS_CACHE_MAX_ENTRIES = 256
        private const val DNS_CACHE_TTL_MS = 60_000L
    }

    private data class DnsCacheEntry(
        val addresses: Array<InetAddress>,
        val expiresAtMs: Long,
        val networkHandle: Long
    )

    private val appContext = context.applicationContext
    private val connectivityManager =
        appContext.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager

    private val cellularNetworkRef = AtomicReference<Network?>(null)
    private val started = AtomicBoolean(false)
    private val stateListeners = CopyOnWriteArrayList<(Boolean) -> Unit>()

    private val dnsLock = Any()
    private val dnsCache = object : LinkedHashMap<String, DnsCacheEntry>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, DnsCacheEntry>?): Boolean {
            return size > DNS_CACHE_MAX_ENTRIES
        }
    }

    private val networkCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            val prev = cellularNetworkRef.getAndSet(network)
            clearDnsCache()
            if (prev == null) {
                RingLogBuffer.i("Cellular", "4G/5G cellular network acquired (handle=${network.networkHandle})")
                notifyListeners(true)
            }
        }

        override fun onLost(network: Network) {
            if (cellularNetworkRef.compareAndSet(network, null)) {
                clearDnsCache()
                RingLogBuffer.w("Cellular", "4G/5G cellular network lost")
                notifyListeners(false)
            }
        }

        override fun onUnavailable() {
            val prev = cellularNetworkRef.getAndSet(null)
            if (prev != null) {
                clearDnsCache()
                notifyListeners(false)
            }
        }
    }

    fun start() {
        if (!started.compareAndSet(false, true)) return
        try {
            val request = NetworkRequest.Builder()
                .addTransportType(NetworkCapabilities.TRANSPORT_CELLULAR)
                .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .build()
            connectivityManager.requestNetwork(request, networkCallback)
            RingLogBuffer.i("Cellular", "Requested persistent TRANSPORT_CELLULAR network")
        } catch (e: SecurityException) {
            started.set(false)
            RingLogBuffer.e("Cellular", "Missing permission for requestNetwork: ${e.message}")
        } catch (e: Exception) {
            started.set(false)
            RingLogBuffer.e("Cellular", "Failed to request cellular network: ${e.message}")
        }
    }

    fun stop() {
        if (!started.compareAndSet(true, false)) return
        try {
            connectivityManager.unregisterNetworkCallback(networkCallback)
        } catch (_: Exception) {
        }
        cellularNetworkRef.set(null)
        clearDnsCache()
        notifyListeners(false)
    }

    fun addStateListener(listener: (Boolean) -> Unit) {
        stateListeners.add(listener)
    }

    fun removeStateListener(listener: (Boolean) -> Unit) {
        stateListeners.remove(listener)
    }

    private fun notifyListeners(ready: Boolean) {
        for (listener in stateListeners) {
            try {
                listener(ready)
            } catch (_: Exception) {
            }
        }
    }

    /** Returns true when a usable cellular [Network] handle is currently held. */
    override fun isCellularReady(): Boolean = getActiveCellularNetwork() != null

    /** Returns the bound cellular [Network], falling back to scanning active networks if callback pending. */
    fun getActiveCellularNetwork(): Network? {
        val current = cellularNetworkRef.get()
        if (current != null) {
            val caps = try {
                connectivityManager.getNetworkCapabilities(current)
            } catch (_: Exception) {
                null
            }
            if (caps != null &&
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) &&
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            ) {
                return current
            }
        }
        return try {
            @Suppress("DEPRECATION")
            val found = connectivityManager.allNetworks.firstOrNull { net ->
                val caps = connectivityManager.getNetworkCapabilities(net)
                caps != null &&
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) &&
                    caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            }
            if (found != null) {
                cellularNetworkRef.set(found)
            }
            found
        } catch (_: Exception) {
            null
        }
    }

    /**
     * Binds [socket] to the cellular network according to [policy].
     *
     * @throws CellularUnavailableException when [policy] is [POLICY_CELLULAR_STRICT] and cellular is unavailable.
     */
    @Throws(IOException::class)
    override fun bindSocket(socket: Socket, policy: Int): Network? {
        if (policy == POLICY_SYSTEM_DEFAULT) return null

        val cellular = getActiveCellularNetwork()
        if (cellular == null) {
            if (policy == POLICY_CELLULAR_STRICT) {
                throw CellularUnavailableException("Cellular network unavailable (strict policy)")
            }
            return null
        }

        try {
            cellular.bindSocket(socket)
            return cellular
        } catch (e: IOException) {
            if (policy == POLICY_CELLULAR_STRICT) {
                throw CellularUnavailableException("Failed to bind cellular socket: ${e.message}", e)
            }
            RingLogBuffer.w("Cellular", "bindSocket fallback to default: ${e.message}")
            return null
        }
    }

    /**
     * Resolves [host] using the cellular network's DNS resolver when [policy] is strict or preferred,
     * preventing office WiFi DNS leaks. Includes a 60-second LRU cache.
     */
    @Throws(IOException::class)
    override fun resolveHost(host: String, policy: Int): Array<InetAddress> {
        // Fast path for IPv4 / IPv6 literals — zero DNS traffic
        if (isIpLiteral(host)) {
            return arrayOf(InetAddress.getByName(host))
        }

        val targetNet = when (policy) {
            POLICY_CELLULAR_STRICT -> getActiveCellularNetwork()
                ?: throw CellularUnavailableException("Cellular unavailable for DNS (strict policy)")
            POLICY_CELLULAR_PREFERRED -> getActiveCellularNetwork()
            else -> null
        }

        val netHandle = targetNet?.networkHandle ?: 0L
        val cacheKey = "$netHandle:$host"
        val now = System.currentTimeMillis()

        synchronized(dnsLock) {
            val cached = dnsCache[cacheKey]
            if (cached != null && cached.expiresAtMs > now && cached.networkHandle == netHandle) {
                return cached.addresses
            }
        }

        val resolved = if (targetNet != null) {
            targetNet.getAllByName(host)
        } else {
            InetAddress.getAllByName(host)
        }

        if (resolved.isEmpty()) {
            throw IOException("Empty DNS response for $host")
        }

        // Prefer IPv4 first for maximum compatibility across carrier NATs
        val ordered = resolved.sortedBy { it.address.size }.toTypedArray()

        synchronized(dnsLock) {
            dnsCache[cacheKey] = DnsCacheEntry(ordered, now + DNS_CACHE_TTL_MS, netHandle)
        }
        return ordered
    }

    private fun clearDnsCache() {
        synchronized(dnsLock) {
            dnsCache.clear()
        }
    }

    private fun isIpLiteral(host: String): Boolean {
        if (host.contains(':')) return true // IPv6 literal
        var dots = 0
        for (ch in host) {
            if (ch == '.') dots++
            else if (ch !in '0'..'9') return false
        }
        return dots == 3
    }

    class CellularUnavailableException(message: String, cause: Throwable? = null) :
        IOException(message, cause)
}

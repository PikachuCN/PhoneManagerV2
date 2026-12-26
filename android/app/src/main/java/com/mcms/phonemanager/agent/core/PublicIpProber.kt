package com.mcms.phonemanager.agent.core

import android.net.Network
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Dns
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import java.io.IOException
import java.net.InetAddress
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

/**
 * Port of `OwnCore.Ping` parallel plain-text public IP discovery strategy:
 * - Races multiple plain-text public IP endpoints concurrently (4s timeout, max 512B body).
 * - Immediately returns the first valid globally routable IPv4 and cancels slower requests
 *   (falling back to globally routable IPv6 only when no IPv4 succeeds).
 * - Strictly rejects captive-portal HTML (`text/html`), whitespace/markup garbage, RFC1918 private,
 *   loopback, link-local, reserved/documentation ranges, and `100.64.0.0/10` carrier CGNAT.
 * - Explicitly binds BOTH `socketFactory` and `Dns` to the 4G/5G [cellularNetwork] when available
 *   so dual WiFi+4G phones always report their true SIM cellular public IP instead of office WiFi!
 */
object PublicIpProber {

    const val DEFAULT_ENDPOINTS_CSV =
        "https://4.ipw.cn,https://myip.ipip.net/ip,https://api.ipify.org,https://ipv4.icanhazip.com,https://ifconfig.me/ip"

    val DEFAULT_ENDPOINTS: List<String> = DEFAULT_ENDPOINTS_CSV.split(",").map { it.trim() }

    private const val REQUEST_TIMEOUT_MS = 4_000L
    private const val MAX_BODY_BYTES = 512

    data class ProbeResult(
        val ip: String,
        val isIpv4: Boolean,
        val sourceUrl: String
    )

    data class ParsedIp(
        val normalizedIp: String,
        val isIpv4: Boolean,
        val isPublic: Boolean,
        val isPrivateOrReserved: Boolean
    )

    fun parseEndpointsCsv(csv: String?): List<String> {
        if (csv.isNullOrBlank()) return DEFAULT_ENDPOINTS
        val parsed = csv.split(",")
            .map { it.trim() }
            .filter { it.startsWith("http://", ignoreCase = true) || it.startsWith("https://", ignoreCase = true) }
            .distinct()
        return parsed.ifEmpty { DEFAULT_ENDPOINTS }
    }

    /** Reports whether [ipStr] is a valid globally routable public IPv4 or IPv6 literal. */
    fun isPublicIp(ipStr: String?): Boolean {
        val parsed = parseIpLiteral(ipStr) ?: return false
        return parsed.isPublic
    }

    /** Reports whether [ipStr] is a valid IPv4/IPv6 literal inside private/CGNAT/loopback/reserved space. */
    fun isPrivateOrReservedIp(ipStr: String?): Boolean {
        val parsed = parseIpLiteral(ipStr) ?: return false
        return parsed.isPrivateOrReserved
    }

    /**
     * Validates an HTTP response body + `Content-Type` from a plain-text public IP endpoint.
     * Returns normalized `(ip, isIpv4)` if and only if it is a clean, globally routable public IP.
     */
    fun validateEndpointResponse(rawBody: String?, contentType: String? = null): Pair<String, Boolean>? {
        val ct = contentType?.lowercase()?.trim().orEmpty()
        if (ct.contains("text/html") || ct.contains("application/xhtml")) {
            return null
        }
        val trimmed = rawBody?.trim().orEmpty()
        if (trimmed.isEmpty() || trimmed.length > 128) return null
        for (ch in trimmed) {
            if (ch == '<' || ch == '>' || ch == '\r' || ch == '\n' || ch == '\t' || ch == ' ') {
                return null
            }
        }
        val parsed = parseIpLiteral(trimmed) ?: return null
        return if (parsed.isPublic) Pair(parsed.normalizedIp, parsed.isIpv4) else null
    }

    /**
     * Pure literal IPv4/IPv6 parser & classifier (zero DNS resolution even on malformed hostnames).
     */
    fun parseIpLiteral(rawInput: String?): ParsedIp? {
        if (rawInput.isNullOrBlank()) return null
        var s = rawInput.trim()
        if (s.startsWith("[") && s.endsWith("]") && s.length > 2) {
            s = s.substring(1, s.length - 1)
        }
        // Zoned addresses (e.g. fe80::1%eth0) are link-local / non-public
        if (s.contains('%')) {
            val withoutZone = s.substringBefore('%')
            val base = parseIpv6Bytes(withoutZone) ?: return null
            val norm = formatIpv6Normalized(base)
            return ParsedIp(norm, isIpv4 = false, isPublic = false, isPrivateOrReserved = true)
        }

        val v4 = parseIpv4Bytes(s)
        if (v4 != null) {
            val priv = isPrivateOrReservedIpv4(v4)
            val norm = "${v4[0].toInt() and 0xFF}.${v4[1].toInt() and 0xFF}.${v4[2].toInt() and 0xFF}.${v4[3].toInt() and 0xFF}"
            return ParsedIp(norm, isIpv4 = true, isPublic = !priv, isPrivateOrReserved = priv)
        }

        val v6 = parseIpv6Bytes(s) ?: return null
        // Unmap IPv4-mapped IPv6 (::ffff:a.b.c.d) just like Go netip.Addr.Unmap()
        if (isIpv4MappedIpv6(v6)) {
            val mappedV4 = byteArrayOf(v6[12], v6[13], v6[14], v6[15])
            val priv = isPrivateOrReservedIpv4(mappedV4)
            val norm = "${mappedV4[0].toInt() and 0xFF}.${mappedV4[1].toInt() and 0xFF}.${mappedV4[2].toInt() and 0xFF}.${mappedV4[3].toInt() and 0xFF}"
            return ParsedIp(norm, isIpv4 = true, isPublic = !priv, isPrivateOrReserved = priv)
        }

        val priv6 = isPrivateOrReservedIpv6(v6)
        return ParsedIp(formatIpv6Normalized(v6), isIpv4 = false, isPublic = !priv6, isPrivateOrReserved = priv6)
    }

    /**
     * Races [endpoints] concurrently via [baseClient] (bound to [cellularNetwork] when non-null).
     * First valid public IPv4 wins immediately and cancels all remaining in-flight HTTP calls.
     */
    suspend fun racePublicIp(
        baseClient: OkHttpClient,
        cellularNetwork: Network? = null,
        endpoints: List<String> = DEFAULT_ENDPOINTS,
        timeoutMs: Long = REQUEST_TIMEOUT_MS
    ): ProbeResult? = withContext(Dispatchers.IO) {
        val cleanEndpoints = endpoints.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
        if (cleanEndpoints.isEmpty()) return@withContext null

        val clientBuilder = baseClient.newBuilder()
            .connectTimeout(timeoutMs, TimeUnit.MILLISECONDS)
            .readTimeout(timeoutMs, TimeUnit.MILLISECONDS)
            .writeTimeout(timeoutMs, TimeUnit.MILLISECONDS)
            .callTimeout(timeoutMs, TimeUnit.MILLISECONDS)
            .followRedirects(true)

        if (cellularNetwork != null) {
            clientBuilder.socketFactory(cellularNetwork.socketFactory)
            clientBuilder.dns(object : Dns {
                override fun lookup(hostname: String): List<InetAddress> {
                    return cellularNetwork.getAllByName(hostname).toList()
                }
            })
        }
        val probeClient = clientBuilder.build()

        val doneLatch = CountDownLatch(1)
        val remaining = AtomicInteger(cleanEndpoints.size)
        val bestIpv4 = AtomicReference<ProbeResult?>(null)
        val firstIpv6 = AtomicReference<ProbeResult?>(null)
        val calls = ArrayList<Call>(cleanEndpoints.size)

        for (ep in cleanEndpoints) {
            val req = try {
                Request.Builder()
                    .url(ep)
                    .header("User-Agent", "PhoneManager-Agent/2.0")
                    .header("Accept", "text/plain")
                    .get()
                    .build()
            } catch (_: Exception) {
                if (remaining.decrementAndGet() == 0) doneLatch.countDown()
                continue
            }
            calls.add(probeClient.newCall(req))
        }

        if (calls.isEmpty()) return@withContext null

        for (call in calls) {
            val epUrl = call.request().url.toString()
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    if (remaining.decrementAndGet() == 0) {
                        doneLatch.countDown()
                    }
                }

                override fun onResponse(call: Call, response: Response) {
                    try {
                        response.use { resp ->
                            if (!resp.isSuccessful) return
                            val ct = resp.header("Content-Type")
                            val raw = readBoundedUtf8(resp, MAX_BODY_BYTES)
                            val validated = validateEndpointResponse(raw, ct) ?: return
                            val (ip, isV4) = validated
                            val candidate = ProbeResult(ip = ip, isIpv4 = isV4, sourceUrl = epUrl)
                            if (isV4) {
                                if (bestIpv4.compareAndSet(null, candidate)) {
                                    doneLatch.countDown()
                                }
                            } else {
                                firstIpv6.compareAndSet(null, candidate)
                            }
                        }
                    } catch (_: Exception) {
                    } finally {
                        if (remaining.decrementAndGet() == 0) {
                            doneLatch.countDown()
                        }
                    }
                }
            })
        }

        try {
            doneLatch.await(timeoutMs + 500L, TimeUnit.MILLISECONDS)
        } catch (_: InterruptedException) {
            Thread.currentThread().interrupt()
        } finally {
            for (c in calls) {
                c.cancel()
            }
        }

        bestIpv4.get() ?: firstIpv6.get()
    }

    private fun readBoundedUtf8(resp: Response, maxBytes: Int): String {
        val body = resp.body ?: return ""
        val buf = ByteArray(maxBytes)
        var total = 0
        body.byteStream().use { inp ->
            while (total < maxBytes) {
                val n = inp.read(buf, total, maxBytes - total)
                if (n <= 0) break
                total += n
            }
        }
        return String(buf, 0, total, Charsets.UTF_8)
    }

    private fun parseIpv4Bytes(s: String): ByteArray? {
        if (s.length !in 7..15 || !s.contains('.')) return null
        val parts = s.split('.')
        if (parts.size != 4) return null
        val out = ByteArray(4)
        for (i in 0..3) {
            val part = parts[i]
            if (part.isEmpty() || part.length > 3) return null
            if (part.length > 1 && part[0] == '0') return null
            var num = 0
            for (c in part) {
                if (c !in '0'..'9') return null
                num = num * 10 + (c - '0')
            }
            if (num > 255) return null
            out[i] = num.toByte()
        }
        return out
    }

    private fun isPrivateOrReservedIpv4(b: ByteArray): Boolean {
        val b0 = b[0].toInt() and 0xFF
        val b1 = b[1].toInt() and 0xFF
        val b2 = b[2].toInt() and 0xFF
        return when {
            b0 == 0 -> true                                     // 0.0.0.0/8 (unspecified / "this" net)
            b0 == 10 -> true                                    // 10.0.0.0/8 (RFC1918)
            b0 == 100 && (b1 and 0xC0) == 64 -> true            // 100.64.0.0/10 (Carrier CGNAT RFC6598)
            b0 == 127 -> true                                   // 127.0.0.0/8 (loopback)
            b0 == 169 && b1 == 254 -> true                      // 169.254.0.0/16 (link-local)
            b0 == 172 && (b1 and 0xF0) == 16 -> true            // 172.16.0.0/12 (RFC1918)
            b0 == 192 && b1 == 0 && b2 == 0 -> true             // 192.0.0.0/24 (IETF protocol assignments)
            b0 == 192 && b1 == 0 && b2 == 2 -> true             // 192.0.2.0/24 (TEST-NET-1)
            b0 == 192 && b1 == 168 -> true                      // 192.168.0.0/16 (RFC1918)
            b0 == 198 && (b1 and 0xFE) == 18 -> true            // 198.18.0.0/15 (benchmarking)
            b0 == 198 && b1 == 51 && b2 == 100 -> true          // 198.51.100.0/24 (TEST-NET-2)
            b0 == 203 && b1 == 0 && b2 == 113 -> true           // 203.0.113.0/24 (TEST-NET-3)
            (b0 and 0xF0) == 224 -> true                        // 224.0.0.0/4 (multicast)
            (b0 and 0xF0) == 240 -> true                        // 240.0.0.0/4 (reserved / broadcast)
            else -> false
        }
    }

    private fun parseIpv6Bytes(s: String): ByteArray? {
        if (!s.contains(':') || s.length < 2) return null
        val doubleColonIdx = s.indexOf("::")
        if (doubleColonIdx >= 0 && s.indexOf("::", doubleColonIdx + 2) >= 0) {
            return null // At most one "::" allowed
        }

        // Handle optional trailing dotted IPv4 (e.g. ::ffff:192.168.1.10)
        var working = s
        var trailingV4: ByteArray? = null
        val lastColon = s.lastIndexOf(':')
        if (lastColon >= 0 && s.indexOf('.', lastColon) > 0) {
            trailingV4 = parseIpv4Bytes(s.substring(lastColon + 1)) ?: return null
            working = s.substring(0, lastColon + 1) + "0:0"
        }

        val groups: List<String>
        val dc = working.indexOf("::")
        if (dc >= 0) {
            val leftPart = working.substring(0, dc)
            val rightPart = working.substring(dc + 2)
            val left = if (leftPart.isEmpty()) emptyList() else leftPart.split(':')
            val right = if (rightPart.isEmpty()) emptyList() else rightPart.split(':')
            val missing = 8 - (left.size + right.size)
            if (missing < 1) return null
            val merged = ArrayList<String>(8)
            merged.addAll(left)
            repeat(missing) { merged.add("0") }
            merged.addAll(right)
            groups = merged
        } else {
            groups = working.split(':')
            if (groups.size != 8) return null
        }

        val out = ByteArray(16)
        for (i in 0 until 8) {
            val g = groups[i]
            if (g.isEmpty() || g.length > 4) return null
            var v = 0
            for (c in g) {
                val digit = when (c) {
                    in '0'..'9' -> c - '0'
                    in 'a'..'f' -> c - 'a' + 10
                    in 'A'..'F' -> c - 'A' + 10
                    else -> return null
                }
                v = (v shl 4) or digit
            }
            out[i * 2] = ((v ushr 8) and 0xFF).toByte()
            out[i * 2 + 1] = (v and 0xFF).toByte()
        }

        if (trailingV4 != null) {
            System.arraycopy(trailingV4, 0, out, 12, 4)
        }
        return out
    }

    private fun isIpv4MappedIpv6(b: ByteArray): Boolean {
        for (i in 0 until 10) {
            if (b[i].toInt() != 0) return false
        }
        return (b[10].toInt() and 0xFF) == 0xFF && (b[11].toInt() and 0xFF) == 0xFF
    }

    private fun isPrivateOrReservedIpv6(b: ByteArray): Boolean {
        var allZero = true
        var prefix15Zero = true
        for (i in 0 until 15) {
            if (b[i].toInt() != 0) {
                allZero = false
                prefix15Zero = false
                break
            }
        }
        val b15 = b[15].toInt() and 0xFF
        if (b15 != 0) allZero = false
        if (allZero) return true                         // :: (unspecified)
        if (prefix15Zero && b15 == 1) return true        // ::1 (loopback)

        val b0 = b[0].toInt() and 0xFF
        val b1 = b[1].toInt() and 0xFF
        val b2 = b[2].toInt() and 0xFF
        val b3 = b[3].toInt() and 0xFF

        if ((b0 and 0xFE) == 0xFC) return true           // fc00::/7 (Unique Local Address)
        if (b0 == 0xFE && (b1 and 0xC0) == 0x80) return true // fe80::/10 (Link-Local)
        if (b0 == 0xFF) return true                      // ff00::/8 (Multicast)
        if (b0 == 0x20 && b1 == 0x01 && b2 == 0x0D && b3 == 0xB8) return true // 2001:db8::/32 (Documentation)
        if (b0 == 0x01 && b1 == 0x00 && b2 == 0x00 && b3 == 0x00 &&
            b[4].toInt() == 0 && b[5].toInt() == 0 && b[6].toInt() == 0 && b[7].toInt() == 0
        ) return true                                    // 100::/64 (Discard-Only RFC6666)
        return false
    }

    private fun formatIpv6Normalized(bytes: ByteArray): String {
        return try {
            val addr = InetAddress.getByAddress(bytes)
            addr.hostAddress?.lowercase() ?: ""
        } catch (_: Exception) {
            ""
        }
    }
}

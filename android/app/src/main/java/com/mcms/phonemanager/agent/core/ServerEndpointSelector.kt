package com.mcms.phonemanager.agent.core

import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONObject
import java.net.URI
import java.util.Locale
import java.util.concurrent.TimeUnit

/**
 * Pure-Kotlin LAN-first multi-server endpoint classifier, sorter, and `/api/v1/system/ping` prober.
 *
 * Guarantees:
 * - Zero DNS calls inside [isLanOrPrivateUrl] (pure string/CIDR parsing).
 * - Short LAN timeout (1.8s) so off-site 4G devices fall through to WAN quickly without stalling.
 * - Injectable `probeFn` on [selectBestEndpoint] and [findHigherPriorityHealthyEndpoint] for
 *   deterministic pure-JVM unit tests.
 */
object ServerEndpointSelector {

    const val LAN_PROBE_TIMEOUT_MS = 1_800L
    const val PUBLIC_PROBE_TIMEOUT_MS = 4_500L
    private const val MAX_PING_BODY_BYTES = 16_384L

    private val SPLIT_REGEX = Regex("[\\r\\n,;，；]+")

    data class SelectionResult(
        val url: String,
        val isLan: Boolean,
        val probed: Boolean,
        val reachable: Boolean
    )

    /**
     * Parses a raw newline/comma/semicolon-separated server URL string into a normalized,
     * order-preserving, deduplicated list of server base URLs.
     */
    fun parseServerUrls(raw: String): List<String> {
        if (raw.isBlank()) return emptyList()
        val parts = raw.split(SPLIT_REGEX)
        return parseServerUrls(parts)
    }

    /** Normalizes and deduplicates a collection of raw server URL entries while preserving order. */
    fun parseServerUrls(items: Collection<String>): List<String> {
        if (items.isEmpty()) return emptyList()
        val seen = HashSet<String>()
        val result = ArrayList<String>(items.size)
        for (rawItem in items) {
            val trimmed = rawItem.trim()
            if (trimmed.isEmpty()) continue
            val normalized = AgentConfig.normalizeUrl(trimmed)
            if (normalized.isEmpty() || normalized.any { it.isWhitespace() }) continue
            val parsed = NetworkDiagnostics.parseTargetUrl(normalized) ?: continue
            val canonical = parsed.normalizedBaseUrl
            val dedupKey = canonical.lowercase(Locale.US)
            if (seen.add(dedupKey)) {
                result.add(canonical)
            }
        }
        return result
    }

    /**
     * Classifies whether [url] points to a LAN / private / intranet endpoint:
     * - IPv4 RFC1918: `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`
     * - IPv4 CGNAT: `100.64.0.0/10`
     * - IPv4 Link-Local: `169.254.0.0/16`
     * - IPv6 ULA (`fc00::/7`), Link-Local (`fe80::/10`), and IPv4-mapped private IPv6 (`::ffff:...`)
     * - Hostnames ending in `.local`, `.lan`, `.internal`, `.intranet`, or single-label hostnames without dot
     */
    fun isLanOrPrivateUrl(url: String): Boolean {
        val host = extractHost(url) ?: return false
        return isLanOrPrivateHost(host)
    }

    internal fun extractHost(url: String): String? {
        val normalized = AgentConfig.normalizeUrl(url)
        if (normalized.isBlank()) return null
        val parsed = NetworkDiagnostics.parseTargetUrl(normalized)
        if (parsed != null) return parsed.host
        return try {
            URI(normalized).host?.removePrefix("[")?.removeSuffix("]")?.trim()?.takeIf { it.isNotEmpty() }
        } catch (_: Exception) {
            null
        }
    }

    internal fun isLanOrPrivateHost(rawHost: String): Boolean {
        val clean = rawHost.trim()
            .removePrefix("[")
            .removeSuffix("]")
            .substringBefore('%')
            .trimEnd('.')
            .lowercase(Locale.US)
        if (clean.isEmpty()) return false

        // IPv4 literal check
        val ipv4 = NetworkDiagnostics.parseIpv4Octets(clean)
        if (ipv4 != null) {
            return isPrivateIpv4Octets(ipv4)
        }

        // IPv6 literal check (no DNS lookup)
        if (clean.contains(':')) {
            if (clean.startsWith("::ffff:")) {
                val mappedV4 = NetworkDiagnostics.parseIpv4Octets(clean.substring(7))
                if (mappedV4 != null) return isPrivateIpv4Octets(mappedV4)
            }
            return isPrivateIpv6Literal(clean)
        }

        // Suffixes or single-label intranet hostname
        if (clean.endsWith(".local") ||
            clean.endsWith(".lan") ||
            clean.endsWith(".internal") ||
            clean.endsWith(".intranet")
        ) {
            return true
        }
        return !clean.contains('.')
    }

    private fun isPrivateIpv4Octets(octets: IntArray): Boolean {
        val a = octets[0]
        val b = octets[1]
        return when {
            a == 10 -> true // 10.0.0.0/8 (RFC1918)
            a == 172 && b in 16..31 -> true // 172.16.0.0/12 (RFC1918)
            a == 192 && b == 168 -> true // 192.168.0.0/16 (RFC1918)
            a == 100 && b in 64..127 -> true // 100.64.0.0/10 (CGNAT)
            a == 169 && b == 254 -> true // 169.254.0.0/16 (Link-Local)
            else -> false
        }
    }

    private fun isPrivateIpv6Literal(lowerHost: String): Boolean {
        // Basic character validation so malformed strings do not falsely match
        for (ch in lowerHost) {
            val ok = ch in '0'..'9' || ch in 'a'..'f' || ch == ':' || ch == '.'
            if (!ok) return false
        }
        if (lowerHost.startsWith("::")) return false
        val firstPart = lowerHost.substringBefore(':')
        if (firstPart.isEmpty() || firstPart.length > 4) return false
        val firstWord = firstPart.toIntOrNull(16) ?: return false
        // fc00::/7 (ULA: fc00..fdff)
        if ((firstWord and 0xFE00) == 0xFC00) return true
        // fe80::/10 (Link-Local: fe80..febf)
        if ((firstWord and 0xFFC0) == 0xFE80) return true
        return false
    }

    /**
     * Orders candidate server URLs.
     * When [preferLan] is `true`, LAN/private URLs are placed before public WAN URLs while
     * preserving relative order inside each group.
     */
    fun orderCandidates(urls: List<String>, preferLan: Boolean): List<String> {
        val cleaned = parseServerUrls(urls)
        if (cleaned.size <= 1 || !preferLan) return cleaned
        val lan = ArrayList<String>(cleaned.size)
        val wan = ArrayList<String>(cleaned.size)
        for (u in cleaned) {
            if (isLanOrPrivateUrl(u)) lan.add(u) else wan.add(u)
        }
        lan.addAll(wan)
        return lan
    }

    fun probeTimeoutForUrl(url: String): Long =
        if (isLanOrPrivateUrl(url)) LAN_PROBE_TIMEOUT_MS else PUBLIC_PROBE_TIMEOUT_MS

    /**
     * Executes a lightweight `GET {baseUrl}/api/v1/system/ping` health probe with bounded timeout,
     * returning `true` only on HTTP 200 with valid JSON containing `"pong": true`.
     */
    fun probeEndpoint(
        client: OkHttpClient,
        baseUrl: String,
        timeoutMs: Long = probeTimeoutForUrl(baseUrl)
    ): Boolean {
        val cleanBase = AgentConfig.normalizeUrl(baseUrl)
        if (cleanBase.isBlank()) return false
        val effectiveTimeout = timeoutMs.coerceAtLeast(300L)
        val probeClient = client.newBuilder()
            .connectTimeout(effectiveTimeout, TimeUnit.MILLISECONDS)
            .readTimeout(effectiveTimeout, TimeUnit.MILLISECONDS)
            .writeTimeout(effectiveTimeout, TimeUnit.MILLISECONDS)
            .callTimeout(effectiveTimeout, TimeUnit.MILLISECONDS)
            .followRedirects(false)
            .followSslRedirects(false)
            .retryOnConnectionFailure(false)
            .build()

        val req = Request.Builder()
            .url("$cleanBase/api/v1/system/ping")
            .get()
            .header("Accept", "application/json")
            .build()

        return try {
            probeClient.newCall(req).execute().use { resp ->
                if (resp.code != 200) return false
                val body = try {
                    resp.peekBody(MAX_PING_BODY_BYTES).string()
                } catch (_: Exception) {
                    ""
                }
                isHealthyPingResponse(resp.code, body)
            }
        } catch (_: Exception) {
            false
        }
    }

    internal fun isHealthyPingResponse(httpCode: Int, body: String): Boolean {
        if (httpCode != 200) return false
        val trimmed = body.trim()
        if (trimmed.isEmpty() || !trimmed.startsWith("{")) return false
        return try {
            val root = JSONObject(trimmed)
            if (root.has("data")) {
                root.optInt("code", -1) == 0 && root.optJSONObject("data")?.optBoolean("pong", false) == true
            } else {
                root.optBoolean("pong", false)
            }
        } catch (_: Exception) {
            false
        }
    }

    /**
     * Probes candidates in priority order via [probeFn] and returns the first healthy endpoint.
     * If all candidates fail health probes, returns the highest-priority candidate with `reachable=false`.
     */
    fun selectBestEndpoint(
        candidates: List<String>,
        preferLan: Boolean = true,
        probeFn: (url: String, timeoutMs: Long) -> Boolean
    ): SelectionResult? {
        val ordered = orderCandidates(candidates, preferLan)
        if (ordered.isEmpty()) return null
        if (ordered.size == 1) {
            val only = ordered[0]
            return SelectionResult(
                url = only,
                isLan = isLanOrPrivateUrl(only),
                probed = false,
                reachable = true
            )
        }
        for (candidate in ordered) {
            val timeoutMs = probeTimeoutForUrl(candidate)
            val ok = try {
                probeFn(candidate, timeoutMs)
            } catch (_: Exception) {
                false
            }
            if (ok) {
                return SelectionResult(
                    url = candidate,
                    isLan = isLanOrPrivateUrl(candidate),
                    probed = true,
                    reachable = true
                )
            }
        }
        val first = ordered[0]
        return SelectionResult(
            url = first,
            isLan = isLanOrPrivateUrl(first),
            probed = true,
            reachable = false
        )
    }

    /** Convenience overload backed by [probeEndpoint] using [client]. */
    fun selectBestEndpoint(
        client: OkHttpClient,
        candidates: List<String>,
        preferLan: Boolean = true
    ): SelectionResult? = selectBestEndpoint(candidates, preferLan) { url, timeoutMs ->
        probeEndpoint(client, url, timeoutMs)
    }

    /**
     * Checks whether any candidate strictly ahead of [currentUrl] in [orderedCandidates] is now
     * healthy (e.g., returning to office Wi-Fi while currently connected via WAN fallback).
     */
    fun findHigherPriorityHealthyEndpoint(
        currentUrl: String,
        orderedCandidates: List<String>,
        probeFn: (url: String, timeoutMs: Long) -> Boolean
    ): String? {
        val cleanCurrent = AgentConfig.normalizeUrl(currentUrl)
        if (cleanCurrent.isBlank() || orderedCandidates.size < 2) return null

        val currentIdx = orderedCandidates.indexOfFirst {
            AgentConfig.normalizeUrl(it).equals(cleanCurrent, ignoreCase = true)
        }
        val searchLimit = if (currentIdx >= 0) currentIdx else orderedCandidates.size
        if (searchLimit <= 0) return null

        for (i in 0 until searchLimit) {
            val candidate = AgentConfig.normalizeUrl(orderedCandidates[i])
            if (candidate.isBlank() || candidate.equals(cleanCurrent, ignoreCase = true)) continue
            val timeoutMs = probeTimeoutForUrl(candidate)
            val ok = try {
                probeFn(candidate, timeoutMs)
            } catch (_: Exception) {
                false
            }
            if (ok) return candidate
        }
        return null
    }

    /** Returns the next candidate URL in round-robin order after [currentUrl], or `null` if <= 1 candidate. */
    fun nextCandidateAfter(currentUrl: String, orderedCandidates: List<String>): String? {
        if (orderedCandidates.size < 2) return null
        val cleanCurrent = AgentConfig.normalizeUrl(currentUrl)
        val idx = orderedCandidates.indexOfFirst {
            AgentConfig.normalizeUrl(it).equals(cleanCurrent, ignoreCase = true)
        }
        return if (idx < 0) {
            orderedCandidates[0]
        } else {
            orderedCandidates[(idx + 1) % orderedCandidates.size]
        }
    }
}

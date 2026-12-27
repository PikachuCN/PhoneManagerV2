package com.mcms.phonemanager.agent.core

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import com.mcms.phonemanager.agent.AgentApp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONObject
import java.io.IOException
import java.net.ConnectException
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.NoRouteToHostException
import java.net.Socket
import java.net.SocketTimeoutException
import java.net.URI
import java.net.UnknownHostException
import java.security.cert.CertPathValidatorException
import java.security.cert.CertificateException
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import javax.net.ssl.SSLException
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/**
 * Lightweight, zero-bloat 7-step on-device network diagnostics engine for PhoneManager v2 Agent.
 *
 * Strictly uses Android Framework (`ConnectivityManager`, `LinkProperties`), JDK sockets/URI,
 * `org.json`, existing `kotlinx-coroutines`, and the shared singleton `AgentApp.httpClient()`.
 * NEVER holds an Activity reference. Every network probe is bounded to <= 4 seconds and reacts
 * immediately to coroutine cancellation.
 */
object NetworkDiagnostics {

    const val STEP_TIMEOUT_MS: Long = 4_000L
    private const val MAX_BODY_PEEK_BYTES: Long = 16_384L

    enum class StepStatus(val icon: String, val label: String) {
        PENDING("⏳", "等待"),
        RUNNING("⏳", "检测中"),
        PASS("✅", "通过"),
        WARN("⚠️", "警告"),
        FAIL("❌", "失败"),
        SKIP("⏭️", "跳过")
    }

    data class StepResult(
        val id: String,
        val stepIndex: Int,
        val title: String,
        val status: StepStatus,
        val summary: String,
        val detail: String = "",
        val suggestion: String = "",
        val latencyMs: Long? = null
    )

    data class ParsedTarget(
        val rawUrl: String,
        val scheme: String,
        val host: String,
        val port: Int,
        val basePath: String,
        val normalizedBaseUrl: String,
        val httpPingUrl: String,
        val wsProbeUrl: String
    )

    data class DeviceNetworkSnapshot(
        val hasAnyNetwork: Boolean,
        val hasWifi: Boolean,
        val hasEthernet: Boolean,
        val hasCellular: Boolean,
        val vpnActive: Boolean,
        val vpnInterface: String? = null,
        val localLanIpv4: String? = null,
        val localLanPrefixLen: Int = 0,
        val localLanInterface: String? = null,
        val httpProxyHost: String? = null,
        val httpProxyPort: Int = 0
    )

    private val SCHEME_PREFIX_REGEX = Regex("^[a-zA-Z][a-zA-Z0-9+.-]*://.*")
    private val NON_HTTP_SCHEME_REGEX = Regex("^[a-zA-Z][a-zA-Z0-9+.-]*:[^0-9/].*")

    /**
     * Parses a user-entered server URL into a normalized [ParsedTarget].
     *
     * Supports `http://`, `https://`, or bare `host[:port]` (defaults to `http`).
     * Rejects empty strings, unsupported schemes (`ftp://`, `javascript:`, etc.), invalid ports,
     * and malformed authorities.
     */
    fun parseTargetUrl(rawUrl: String): ParsedTarget? {
        val trimmed = rawUrl.trim()
        if (trimmed.isEmpty() || trimmed.any { it.isWhitespace() }) return null

        val candidate = when {
            SCHEME_PREFIX_REGEX.matches(trimmed) -> trimmed
            NON_HTTP_SCHEME_REGEX.matches(trimmed) -> return null
            else -> "http://$trimmed"
        }

        val uri = try {
            URI(candidate)
        } catch (_: Exception) {
            return null
        }

        val scheme = uri.scheme?.lowercase(Locale.US) ?: return null
        if (scheme != "http" && scheme != "https") return null

        val rawHost = uri.host ?: return null
        val host = rawHost.removePrefix("[").removeSuffix("]").trim()
        if (host.isEmpty()) return null

        val explicitPort = uri.port
        if (explicitPort < -1 || explicitPort == 0 || explicitPort > 65535) return null
        // Reject malformed explicit port like "http://192.168.1.1:99999" where URI.port == -1 but authority has bad port
        val rawAuthority = uri.rawAuthority ?: return null
        if (!hasValidAuthorityPort(rawAuthority, explicitPort)) return null

        val defaultPort = if (scheme == "https") 443 else 80
        val port = if (explicitPort > 0) explicitPort else defaultPort

        val cleanPath = (uri.rawPath ?: "").trimEnd('/')
        val authorityHost = if (host.contains(':') && !host.startsWith("[")) "[$host]" else host
        val basePortSuffix = if (port == defaultPort) "" else ":$port"
        val normalizedBaseUrl = "$scheme://$authorityHost$basePortSuffix$cleanPath"
        val wsScheme = if (scheme == "https") "wss" else "ws"
        val httpPingUrl = "$normalizedBaseUrl/api/v1/system/ping"
        val wsProbeUrl = "$wsScheme://$authorityHost:$port$cleanPath/api/v1/system/ws-probe"

        return ParsedTarget(
            rawUrl = trimmed,
            scheme = scheme,
            host = host,
            port = port,
            basePath = cleanPath,
            normalizedBaseUrl = normalizedBaseUrl,
            httpPingUrl = httpPingUrl,
            wsProbeUrl = wsProbeUrl
        )
    }

    private fun hasValidAuthorityPort(rawAuthority: String, parsedPort: Int): Boolean {
        val hostPort = rawAuthority.substringAfter('@', rawAuthority)
        val afterHost = if (hostPort.startsWith("[")) {
            val closeIdx = hostPort.indexOf(']')
            if (closeIdx < 0) return false
            hostPort.substring(closeIdx + 1)
        } else {
            val colonIdx = hostPort.indexOf(':')
            if (colonIdx < 0) "" else hostPort.substring(colonIdx)
        }
        if (afterHost.isEmpty()) return true
        if (!afterHost.startsWith(":")) return false
        val portStr = afterHost.substring(1)
        val num = portStr.toIntOrNull() ?: return false
        return num in 1..65535 && num == parsedPort
    }

    /** Returns true for loopback hosts (`localhost`, `*.localhost`, `127.0.0.0/8`, `::1`, `::ffff:127.x.y.z`). */
    fun isLoopbackHost(host: String): Boolean {
        val clean = host.trim()
            .removePrefix("[")
            .removeSuffix("]")
            .substringBefore('%')
            .trimEnd('.')
            .lowercase(Locale.US)
        if (clean.isEmpty()) return false
        if (clean == "localhost" || clean.endsWith(".localhost")) return true
        if (clean == "::1" || clean == "0:0:0:0:0:0:0:1") return true
        val mapped = if (clean.startsWith("::ffff:")) clean.substring(7) else clean
        val octets = parseIpv4Octets(mapped) ?: return false
        return octets[0] == 127
    }

    /** Returns true for unspecified wildcard bind addresses (`0.0.0.0`, `::`). */
    fun isUnspecifiedHost(host: String): Boolean {
        val clean = host.trim().removePrefix("[").removeSuffix("]").lowercase(Locale.US)
        return clean == "0.0.0.0" || clean == "::" || clean == "0:0:0:0:0:0:0:0"
    }

    /**
     * Returns true if [ip] is a private/CGNAT IPv4 address in:
     * `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, or `100.64.0.0/10`.
     */
    fun isPrivateIpv4(ip: String): Boolean {
        val octets = parseIpv4Octets(ip) ?: return false
        val a = octets[0]
        val b = octets[1]
        return when {
            a == 10 -> true
            a == 172 && b in 16..31 -> true
            a == 192 && b == 168 -> true
            a == 100 && b in 64..127 -> true
            else -> false
        }
    }

    /** Returns true if [ipA] and [ipB] are valid IPv4 addresses belonging to the same `/[prefixLen]` subnet. */
    fun isSameIpv4Subnet(ipA: String, prefixLen: Int, ipB: String): Boolean {
        if (prefixLen !in 0..32) return false
        val a = ipv4ToLong(ipA) ?: return false
        val b = ipv4ToLong(ipB) ?: return false
        if (prefixLen == 0) return true
        val mask = (0xFFFFFFFFL shl (32 - prefixLen)) and 0xFFFFFFFFL
        return (a and mask) == (b and mask)
    }

    internal fun parseIpv4Octets(ip: String): IntArray? {
        val trimmed = ip.trim()
        if (trimmed.isEmpty()) return null
        val parts = trimmed.split('.')
        if (parts.size != 4) return null
        val out = IntArray(4)
        for (i in 0 until 4) {
            val p = parts[i]
            if (p.isEmpty() || p.length > 3 || !p.all { it in '0'..'9' }) return null
            if (p.length > 1 && p[0] == '0') return null
            val v = p.toIntOrNull() ?: return null
            if (v !in 0..255) return null
            out[i] = v
        }
        return out
    }

    private fun ipv4ToLong(ip: String): Long? {
        val o = parseIpv4Octets(ip) ?: return null
        return ((o[0].toLong() and 0xFFL) shl 24) or
            ((o[1].toLong() and 0xFFL) shl 16) or
            ((o[2].toLong() and 0xFFL) shl 8) or
            (o[3].toLong() and 0xFFL)
    }

    /**
     * Classifies a socket/network exception into a concise Chinese `(summary, suggestion)` pair.
     */
    fun classifyConnectException(t: Throwable, host: String, port: Int): Pair<String, String> {
        val chain = collectCauseChain(t)
        val combinedMsg = chain.mapNotNull { it.message }.joinToString(" | ").lowercase(Locale.US)

        if (chain.any { it is UnknownHostException }) {
            return Pair(
                "DNS 无法解析主机名 ($host)",
                "请检查：① 服务器域名拼写是否正确；② 当前网络 DNS 是否正常或内网域名未生效；③ 若开启了手机 VPN 或私人 DNS，请关闭后重试。"
            )
        }

        if (chain.any { it is SocketTimeoutException } ||
            combinedMsg.contains("timed out") ||
            combinedMsg.contains("timeout")
        ) {
            return Pair(
                "TCP 连接超时 ($host:$port，4 秒内无响应)",
                "最常见原因：① 电脑防火墙（Windows Defender / ufw / firewalld）拦截了 $port 端口或隐藏阻止了服务端程序，请在电脑后台「服务端运行态」查看防火墙并放行；② 路由器开启了 Wi-Fi AP 隔离/访客网络；③ 手机与电脑跨网段/VLAN 不可达，或手机 VPN 拦截了局域网流量。"
            )
        }

        if (chain.any { it is NoRouteToHostException } ||
            combinedMsg.contains("no route to host") ||
            combinedMsg.contains("ehostunreach") ||
            combinedMsg.contains("enetunreach") ||
            combinedMsg.contains("network is unreachable")
        ) {
            return Pair(
                "无到达目标主机的网络路由 ($host:$port)",
                "手机当前网络不在目标网段或无可用路由。请确认手机与电脑连接在同一个局域网 Wi-Fi，关闭手机代理/VPN 后重试。"
            )
        }

        if (chain.any { it is ConnectException } ||
            combinedMsg.contains("connection refused") ||
            combinedMsg.contains("econnrefused")
        ) {
            return Pair(
                "TCP 连接被拒绝 ($host:$port，Connection Refused)",
                "网络已到达目标电脑，但 $port 端口未监听。请检查：① PhoneManager 服务端是否已启动；② 端口号是否填写正确（默认 5000）；③ 服务端是否误配置为仅监听 127.0.0.1。"
            )
        }

        if (isSslException(chain)) {
            return Pair(
                "HTTPS/TLS 握手失败 ($host:$port)",
                "服务端 HTTPS 证书校验未通过（可能为自签证书、域名与证书不匹配、证书已过期或手机系统时间不准确），或反向代理未正确启用 HTTPS。"
            )
        }

        val root = chain.lastOrNull() ?: t
        return Pair(
            "连接失败 ($host:$port): ${root.javaClass.simpleName}",
            "底层异常：${root.message?.ifBlank { "未知网络错误" } ?: "未知网络错误"}。请检查手机网络权限、服务器地址格式及本地网络环境后重试。"
        )
    }

    internal fun isSslException(chain: List<Throwable>): Boolean =
        chain.any {
            it is SSLException ||
                it is CertificateException ||
                it is CertPathValidatorException ||
                it.javaClass.simpleName.contains("SSL", ignoreCase = true)
        }

    private fun collectCauseChain(t: Throwable): List<Throwable> {
        val list = ArrayList<Throwable>(4)
        var cur: Throwable? = t
        var depth = 0
        while (cur != null && depth < 8) {
            list.add(cur)
            cur = cur.cause
            depth++
        }
        return list
    }

    /** Formats all diagnostic steps into a clean, copyable plain-text Chinese report. */
    fun formatPlainReport(
        targetUrl: String,
        steps: List<StepResult>,
        timestampMs: Long = System.currentTimeMillis()
    ): String {
        val fmt = SimpleDateFormat("yyyy-MM-dd HH:mm:ss", Locale.US)
        val passCount = steps.count { it.status == StepStatus.PASS }
        val warnCount = steps.count { it.status == StepStatus.WARN }
        val failCount = steps.count { it.status == StepStatus.FAIL }

        val sb = StringBuilder(512)
        sb.append("PhoneManager v2 手机端网络诊断报告\n")
        sb.append("检测时间: ").append(fmt.format(Date(timestampMs))).append('\n')
        sb.append("目标地址: ").append(targetUrl.ifBlank { "(未填写)" }).append('\n')
        sb.append("汇总结果: 通过 ").append(passCount)
            .append(" 项 / 警告 ").append(warnCount)
            .append(" 项 / 失败 ").append(failCount).append(" 项\n")
        sb.append("----------------------------------------\n")
        for (step in steps) {
            sb.append('[').append(step.stepIndex).append('/').append(steps.size.coerceAtLeast(7)).append("] ")
                .append(step.status.icon).append(' ').append(step.title)
            if (step.latencyMs != null) {
                sb.append(" (").append(step.latencyMs).append("ms)")
            }
            sb.append('\n')
            sb.append("  结论: ").append(step.summary).append('\n')
            if (step.detail.isNotBlank()) {
                sb.append("  详情: ").append(step.detail.replace("\n", " | ")).append('\n')
            }
            if (step.suggestion.isNotBlank()) {
                sb.append("  建议: ").append(step.suggestion.replace("\n", " ")).append('\n')
            }
        }
        return sb.toString().trimEnd()
    }

    /**
     * Executes the complete 7-step diagnostic flow on [Dispatchers.IO], reporting progressive step
     * updates via [onStepUpdate].
     */
    suspend fun runDiagnostics(
        context: Context,
        serverUrl: String,
        cellularReady: Boolean,
        onStepUpdate: (List<StepResult>) -> Unit
    ): List<StepResult> = runDiagnosticsInternal(
        appContext = context.applicationContext,
        serverUrl = serverUrl,
        cellularReady = cellularReady,
        httpClient = AgentApp.httpClient(),
        onStepUpdate = onStepUpdate
    )

    internal suspend fun runDiagnosticsInternal(
        appContext: Context?,
        serverUrl: String,
        cellularReady: Boolean,
        httpClient: OkHttpClient,
        networkSnapshotOverride: DeviceNetworkSnapshot? = null,
        onStepUpdate: (List<StepResult>) -> Unit
    ): List<StepResult> = withContext(Dispatchers.IO) {
        val steps = initialSteps().toMutableList()
        fun emit(index: Int, result: StepResult) {
            steps[index] = result
            onStepUpdate(steps.toList())
        }
        fun markRunning(index: Int, hint: String = "正在检测...") {
            val cur = steps[index]
            emit(index, cur.copy(status = StepStatus.RUNNING, summary = hint, detail = "", suggestion = "", latencyMs = null))
        }
        fun skipRemainingNetworkSteps(fromIndex: Int, reason: String) {
            for (i in fromIndex..5) {
                val cur = steps[i]
                steps[i] = cur.copy(status = StepStatus.SKIP, summary = reason, detail = "", suggestion = "", latencyMs = null)
            }
            onStepUpdate(steps.toList())
        }

        onStepUpdate(steps.toList())

        // Step 1: Device network & VPN interference check
        currentCoroutineContext().ensureActive()
        markRunning(0, "正在检查本机 Wi-Fi、蜂窝网络与 VPN 状态...")
        val t1 = System.nanoTime()
        val netSnap = networkSnapshotOverride ?: inspectDeviceNetwork(appContext)
        val step1 = evaluateDeviceNetworkStep(netSnap, elapsedMs(t1))
        emit(0, step1)

        // Step 2: Target URL & subnet matching check
        currentCoroutineContext().ensureActive()
        markRunning(1, "正在校验服务器地址格式与网段匹配...")
        val t2 = System.nanoTime()
        val parsed = parseTargetUrl(serverUrl)
        val step2 = evaluateTargetAndSubnetStep(serverUrl, parsed, netSnap, elapsedMs(t2))
        emit(1, step2)

        val canProceedToNetworkProbes = parsed != null &&
            !isLoopbackHost(parsed.host) &&
            !isUnspecifiedHost(parsed.host) &&
            netSnap.hasAnyNetwork

        if (!canProceedToNetworkProbes) {
            val skipReason = when {
                parsed == null -> "服务器地址格式无效，跳过网络探测"
                isLoopbackHost(parsed.host) || isUnspecifiedHost(parsed.host) -> "目标为本机回环/通配地址，跳过网络探测"
                else -> "手机无可用网络连接，跳过网络探测"
            }
            skipRemainingNetworkSteps(2, skipReason)
        } else {
            // Step 3: DNS resolution
            currentCoroutineContext().ensureActive()
            markRunning(2, "正在解析 ${parsed.host} ...")
            val t3 = System.nanoTime()
            val dnsResult = runDnsStep(parsed, httpClient, t3)
            emit(2, dnsResult.step)

            val resolvedAddr = dnsResult.preferredAddress
            if (dnsResult.step.status == StepStatus.FAIL || resolvedAddr == null) {
                skipRemainingNetworkSteps(3, "DNS 解析失败，跳过 TCP/HTTP/WebSocket 探测")
            } else {
                // Step 4: Raw TCP connect test
                currentCoroutineContext().ensureActive()
                val ipStr = resolvedAddr.hostAddress ?: parsed.host
                markRunning(3, "正在直连 TCP $ipStr:${parsed.port} ...")
                val step4 = runTcpConnectStep(resolvedAddr, parsed.host, parsed.port, httpClient)
                emit(3, step4)

                if (step4.status == StepStatus.FAIL) {
                    skipRemainingNetworkSteps(4, "TCP 端口不可达，跳过 HTTP 与 WebSocket 探测")
                } else {
                    // Step 5: HTTP /api/v1/system/ping probe
                    currentCoroutineContext().ensureActive()
                    markRunning(4, "正在请求 ${parsed.httpPingUrl} ...")
                    val step5 = runHttpPingStep(parsed, httpClient)
                    emit(4, step5)

                    if (step5.status == StepStatus.FAIL) {
                        val cur6 = steps[5]
                        emit(5, cur6.copy(status = StepStatus.SKIP, summary = "HTTP 探测未通过，跳过 WebSocket 握手探测"))
                    } else {
                        // Step 6: WebSocket /api/v1/system/ws-probe handshake
                        currentCoroutineContext().ensureActive()
                        markRunning(5, "正在测试 WebSocket 隧道握手...")
                        val step6 = runWsProbeStep(parsed, httpClient)
                        emit(5, step6)
                    }
                }
            }
        }

        // Step 7: 4G/5G cellular proxy NIC status (always evaluated)
        currentCoroutineContext().ensureActive()
        markRunning(6, "正在检查 4G/5G 代理蜂窝网卡状态...")
        val step7 = evaluateCellularProxyStep(cellularReady, netSnap)
        emit(6, step7)

        steps.toList()
    }

    internal fun initialSteps(): List<StepResult> = listOf(
        StepResult("device_network", 1, "手机网络与 VPN 干扰检测", StepStatus.PENDING, "等待检测"),
        StepResult("target_subnet", 2, "目标地址与网段匹配检测", StepStatus.PENDING, "等待检测"),
        StepResult("dns_resolve", 3, "DNS 域名解析", StepStatus.PENDING, "等待检测"),
        StepResult("tcp_connect", 4, "TCP 端口直连测试", StepStatus.PENDING, "等待检测"),
        StepResult("http_ping", 5, "HTTP 服务端探测", StepStatus.PENDING, "等待检测"),
        StepResult("ws_probe", 6, "WebSocket 隧道握手探测", StepStatus.PENDING, "等待检测"),
        StepResult("cellular_proxy", 7, "4G/5G 代理蜂窝网卡状态", StepStatus.PENDING, "等待检测")
    )

    @Suppress("DEPRECATION")
    private fun inspectDeviceNetwork(appContext: Context?): DeviceNetworkSnapshot {
        if (appContext == null) {
            return DeviceNetworkSnapshot(
                hasAnyNetwork = true,
                hasWifi = false,
                hasEthernet = false,
                hasCellular = false,
                vpnActive = false
            )
        }
        val cm = try {
            appContext.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
        } catch (_: Exception) {
            null
        } ?: return DeviceNetworkSnapshot(
            hasAnyNetwork = false,
            hasWifi = false,
            hasEthernet = false,
            hasCellular = false,
            vpnActive = false
        )

        var hasWifi = false
        var hasEthernet = false
        var hasCellular = false
        var vpnActive = false
        var vpnIface: String? = null
        var lanIpv4: String? = null
        var lanPrefix = 0
        var lanIface: String? = null

        val activeNet = try {
            cm.activeNetwork
        } catch (_: Exception) {
            null
        }

        val allNets = try {
            cm.allNetworks.toList()
        } catch (_: Exception) {
            emptyList()
        }

        val inspected = LinkedHashSet<android.net.Network>().apply {
            if (activeNet != null) add(activeNet)
            addAll(allNets)
        }

        for (net in inspected) {
            val caps = try {
                cm.getNetworkCapabilities(net)
            } catch (_: Exception) {
                null
            } ?: continue
            val lp = try {
                cm.getLinkProperties(net)
            } catch (_: Exception) {
                null
            }

            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
                vpnActive = true
                if (vpnIface == null) vpnIface = lp?.interfaceName
            }
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) {
                hasWifi = true
                if (lanIpv4 == null && lp != null) {
                    val v4 = lp.linkAddresses.firstOrNull { addr ->
                        val ia = addr.address
                        ia is Inet4Address && !ia.isLoopbackAddress && !ia.isLinkLocalAddress
                    }
                    if (v4 != null) {
                        lanIpv4 = v4.address.hostAddress
                        lanPrefix = v4.prefixLength
                        lanIface = lp.interfaceName
                    }
                }
            }
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) {
                hasEthernet = true
                if (lanIpv4 == null && lp != null) {
                    val v4 = lp.linkAddresses.firstOrNull { addr ->
                        val ia = addr.address
                        ia is Inet4Address && !ia.isLoopbackAddress && !ia.isLinkLocalAddress
                    }
                    if (v4 != null) {
                        lanIpv4 = v4.address.hostAddress
                        lanPrefix = v4.prefixLength
                        lanIface = lp.interfaceName
                    }
                }
            }
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR)) {
                hasCellular = true
            }
        }

        val proxyInfo = try {
            cm.defaultProxy
        } catch (_: Exception) {
            null
        }
        val proxyHost = proxyInfo?.host?.takeIf { it.isNotBlank() }
        val proxyPort = if (proxyHost != null) proxyInfo.port else 0

        return DeviceNetworkSnapshot(
            hasAnyNetwork = activeNet != null || hasWifi || hasEthernet || hasCellular,
            hasWifi = hasWifi,
            hasEthernet = hasEthernet,
            hasCellular = hasCellular,
            vpnActive = vpnActive,
            vpnInterface = vpnIface,
            localLanIpv4 = lanIpv4,
            localLanPrefixLen = lanPrefix,
            localLanInterface = lanIface,
            httpProxyHost = proxyHost,
            httpProxyPort = proxyPort
        )
    }

    internal fun evaluateDeviceNetworkStep(snap: DeviceNetworkSnapshot, latencyMs: Long = 0L): StepResult {
        if (!snap.hasAnyNetwork) {
            return StepResult(
                id = "device_network",
                stepIndex = 1,
                title = "手机网络与 VPN 干扰检测",
                status = StepStatus.FAIL,
                summary = "手机当前未连接任何可用网络",
                detail = "Wi-Fi: 未连接 · 蜂窝数据: 未连接",
                suggestion = "请先打开手机 Wi-Fi 或 4G/5G 移动数据后重试。",
                latencyMs = latencyMs
            )
        }

        val detailParts = ArrayList<String>(4)
        if (snap.hasWifi) {
            val wifiDesc = if (snap.localLanIpv4 != null) {
                "Wi-Fi: ${snap.localLanIpv4}/${snap.localLanPrefixLen}" +
                    (snap.localLanInterface?.let { " ($it)" } ?: "")
            } else {
                "Wi-Fi: 已连接"
            }
            detailParts.add(wifiDesc)
        } else {
            detailParts.add("Wi-Fi: 未连接")
        }
        if (snap.hasEthernet) {
            detailParts.add("以太网: 已连接")
        }
        detailParts.add("蜂窝网络: ${if (snap.hasCellular) "已连接" else "未连接"}")
        if (snap.vpnActive) {
            detailParts.add("VPN: 已开启${snap.vpnInterface?.let { " ($it)" } ?: ""}")
        }
        if (!snap.httpProxyHost.isNullOrBlank()) {
            detailParts.add("系统代理: ${snap.httpProxyHost}:${snap.httpProxyPort}")
        }
        val detail = detailParts.joinToString(" · ")

        if (snap.vpnActive) {
            val ifaceSuffix = snap.vpnInterface?.let { " ($it)" } ?: ""
            return StepResult(
                id = "device_network",
                stepIndex = 1,
                title = "手机网络与 VPN 干扰检测",
                status = StepStatus.WARN,
                summary = "检测到手机已开启 VPN/代理通道$ifaceSuffix",
                detail = detail,
                suggestion = "手机端 VPN 或代理工具（如 Clash/v2ray/企业 VPN）可能拦截局域网私网流量或破坏 WebSocket 隧道。建议先关闭 VPN，或将服务端 IP/网段加入直连白名单后再测。",
                latencyMs = latencyMs
            )
        }

        if (!snap.httpProxyHost.isNullOrBlank()) {
            return StepResult(
                id = "device_network",
                stepIndex = 1,
                title = "手机网络与 VPN 干扰检测",
                status = StepStatus.WARN,
                summary = "检测到当前 Wi-Fi 配置了 HTTP 代理 (${snap.httpProxyHost}:${snap.httpProxyPort})",
                detail = detail,
                suggestion = "手动 Wi-Fi 代理可能导致内网直连超时或拦截长连接，建议在 Wi-Fi 设置中将代理改为「无」或添加局域网绕过规则。",
                latencyMs = latencyMs
            )
        }

        val summaryNet = when {
            snap.hasWifi && snap.localLanIpv4 != null -> "网络正常 (Wi-Fi ${snap.localLanIpv4}/${snap.localLanPrefixLen}，无 VPN 干扰)"
            snap.hasWifi -> "网络正常 (Wi-Fi 已连接，无 VPN 干扰)"
            snap.hasEthernet -> "网络正常 (以太网已连接，无 VPN 干扰)"
            else -> "网络正常 (仅蜂窝移动数据，无 VPN 干扰)"
        }
        return StepResult(
            id = "device_network",
            stepIndex = 1,
            title = "手机网络与 VPN 干扰检测",
            status = StepStatus.PASS,
            summary = summaryNet,
            detail = detail,
            latencyMs = latencyMs
        )
    }

    internal fun evaluateTargetAndSubnetStep(
        rawUrl: String,
        parsed: ParsedTarget?,
        snap: DeviceNetworkSnapshot,
        latencyMs: Long = 0L
    ): StepResult {
        if (parsed == null) {
            return StepResult(
                id = "target_subnet",
                stepIndex = 2,
                title = "目标地址与网段匹配检测",
                status = StepStatus.FAIL,
                summary = "服务器地址格式无效",
                detail = "原始输入: ${rawUrl.ifBlank { "(空)" }}",
                suggestion = "请填写正确的 http:// 或 https:// 服务器地址，例如 http://192.168.1.100:5000 或 https://pm.example.com。",
                latencyMs = latencyMs
            )
        }

        if (isLoopbackHost(parsed.host)) {
            return StepResult(
                id = "target_subnet",
                stepIndex = 2,
                title = "目标地址与网段匹配检测",
                status = StepStatus.FAIL,
                summary = "目标地址误填为本机回环地址 (${parsed.host})",
                detail = "规范地址: ${parsed.normalizedBaseUrl}",
                suggestion = "手机上的 localhost / 127.0.0.1 指向手机自身而非电脑服务端！请在电脑服务端启动日志或「服务端运行态」查看真实局域网 IP（如 192.168.x.x:5000）并重新填写。",
                latencyMs = latencyMs
            )
        }

        if (isUnspecifiedHost(parsed.host)) {
            return StepResult(
                id = "target_subnet",
                stepIndex = 2,
                title = "目标地址与网段匹配检测",
                status = StepStatus.FAIL,
                summary = "目标地址不能填写通配监听地址 (${parsed.host})",
                detail = "规范地址: ${parsed.normalizedBaseUrl}",
                suggestion = "0.0.0.0 仅用于服务端监听全部网卡，手机端请填写电脑实际的局域网 IPv4 地址或公网域名。",
                latencyMs = latencyMs
            )
        }

        if (isPrivateIpv4(parsed.host)) {
            val hasLan = snap.hasWifi || snap.hasEthernet
            if (!hasLan) {
                return StepResult(
                    id = "target_subnet",
                    stepIndex = 2,
                    title = "目标地址与网段匹配检测",
                    status = StepStatus.FAIL,
                    summary = "目标为内网私网 IP (${parsed.host})，但手机未连接 Wi-Fi（仅 4G/5G）",
                    detail = "目标: ${parsed.normalizedBaseUrl} · 当前手机仅使用蜂窝网络",
                    suggestion = "4G/5G 蜂窝网络无法直接访问电脑局域网 IP！请将手机连接到与电脑相同的局域网 Wi-Fi，或在电脑端配置公网域名/内网穿透地址。",
                    latencyMs = latencyMs
                )
            }
            val localIp = snap.localLanIpv4
            if (localIp != null && snap.localLanPrefixLen in 1..32) {
                val sameSubnet = isSameIpv4Subnet(localIp, snap.localLanPrefixLen, parsed.host)
                return if (sameSubnet) {
                    StepResult(
                        id = "target_subnet",
                        stepIndex = 2,
                        title = "目标地址与网段匹配检测",
                        status = StepStatus.PASS,
                        summary = "目标与手机 Wi-Fi 位于同一局域网子网 (${parsed.host})",
                        detail = "手机 IP: $localIp/${snap.localLanPrefixLen} · 目标: ${parsed.normalizedBaseUrl}",
                        latencyMs = latencyMs
                    )
                } else {
                    StepResult(
                        id = "target_subnet",
                        stepIndex = 2,
                        title = "目标地址与网段匹配检测",
                        status = StepStatus.WARN,
                        summary = "目标 (${parsed.host}) 与手机 Wi-Fi ($localIp/${snap.localLanPrefixLen}) 不在同一子网",
                        detail = "手机 IP: $localIp/${snap.localLanPrefixLen} · 目标: ${parsed.normalizedBaseUrl}",
                        suggestion = "可能原因：① 手机与电脑连了不同路由器/访客 Wi-Fi/VLAN；② 电脑端误填了 Docker/WSL/VMware/Hyper-V 虚拟网卡 IP；③ 路由器开启了网段隔离。建议在电脑后台确认物理局域网推荐地址。",
                        latencyMs = latencyMs
                    )
                }
            }
            return StepResult(
                id = "target_subnet",
                stepIndex = 2,
                title = "目标地址与网段匹配检测",
                status = StepStatus.PASS,
                summary = "目标为私网地址 (${parsed.host}:${parsed.port})，局域网 Wi-Fi 已连接",
                detail = "规范地址: ${parsed.normalizedBaseUrl}",
                latencyMs = latencyMs
            )
        }

        return StepResult(
            id = "target_subnet",
            stepIndex = 2,
            title = "目标地址与网段匹配检测",
            status = StepStatus.PASS,
            summary = "目标地址有效 (${parsed.scheme}://${parsed.host}:${parsed.port})",
            detail = "HTTP 探测: ${parsed.httpPingUrl}",
            latencyMs = latencyMs
        )
    }

    private data class DnsOutcome(
        val step: StepResult,
        val preferredAddress: InetAddress?
    )

    private suspend fun runDnsStep(
        parsed: ParsedTarget,
        httpClient: OkHttpClient,
        startNs: Long
    ): DnsOutcome {
        return try {
            val addresses = withTimeout(STEP_TIMEOUT_MS) {
                resolveHostAddresses(parsed.host, httpClient)
            }
            val ms = elapsedMs(startNs)
            if (addresses.isEmpty()) {
                return DnsOutcome(
                    step = StepResult(
                        id = "dns_resolve",
                        stepIndex = 3,
                        title = "DNS 域名解析",
                        status = StepStatus.FAIL,
                        summary = "DNS 未返回任何 IP 记录 (${parsed.host})",
                        suggestion = "请检查域名 DNS A/AAAA 解析记录是否正确配置。",
                        latencyMs = ms
                    ),
                    preferredAddress = null
                )
            }

            val preferred = addresses.firstOrNull { it is Inet4Address } ?: addresses.first()
            val ipList = addresses.mapNotNull { it.hostAddress }.distinct()
            val firstIp = preferred.hostAddress.orEmpty()

            if (isLoopbackHost(firstIp)) {
                return DnsOutcome(
                    step = StepResult(
                        id = "dns_resolve",
                        stepIndex = 3,
                        title = "DNS 域名解析",
                        status = StepStatus.FAIL,
                        summary = "域名 ${parsed.host} 解析到了回环地址 ($firstIp)",
                        detail = "解析结果: ${ipList.joinToString(", ")}",
                        suggestion = "手机访问 127.0.0.1 会指向手机自身，请修改域名 DNS 解析指向服务端真实 IP。",
                        latencyMs = ms
                    ),
                    preferredAddress = null
                )
            }

            val isIpLiteral = parseIpv4Octets(parsed.host) != null || parsed.host.contains(':')
            val summary = if (isIpLiteral) {
                "直接使用 IP 地址 ($firstIp)"
            } else {
                "解析成功: $firstIp" + if (ipList.size > 1) " 等 ${ipList.size} 条" else ""
            }
            DnsOutcome(
                step = StepResult(
                    id = "dns_resolve",
                    stepIndex = 3,
                    title = "DNS 域名解析",
                    status = StepStatus.PASS,
                    summary = summary,
                    detail = "解析 IP: ${ipList.joinToString(", ")}",
                    latencyMs = ms
                ),
                preferredAddress = preferred
            )
        } catch (ce: CancellationException) {
            throw ce
        } catch (e: Exception) {
            val ms = elapsedMs(startNs)
            val err = if (e is kotlinx.coroutines.TimeoutCancellationException) {
                SocketTimeoutException("DNS resolve timed out after ${STEP_TIMEOUT_MS}ms")
            } else {
                e
            }
            val (summary, suggestion) = if (err is SocketTimeoutException) {
                Pair(
                    "DNS 解析超时 (${parsed.host}，4 秒无响应)",
                    "当前网络 DNS 响应超时，请检查路由器 DNS、手机私人 DNS 或关闭 VPN 后重试。"
                )
            } else {
                classifyConnectException(err, parsed.host, parsed.port)
            }
            DnsOutcome(
                step = StepResult(
                    id = "dns_resolve",
                    stepIndex = 3,
                    title = "DNS 域名解析",
                    status = StepStatus.FAIL,
                    summary = summary,
                    detail = "${err.javaClass.simpleName}: ${err.message.orEmpty()}",
                    suggestion = suggestion,
                    latencyMs = ms
                ),
                preferredAddress = null
            )
        }
    }

    private suspend fun resolveHostAddresses(host: String, httpClient: OkHttpClient): List<InetAddress> =
        suspendCancellableCoroutine { cont ->
            val future = httpClient.dispatcher.executorService.submit {
                try {
                    val result = InetAddress.getAllByName(host).toList()
                    if (cont.isActive) cont.resume(result)
                } catch (t: Throwable) {
                    if (cont.isActive) cont.resumeWithException(t)
                }
            }
            cont.invokeOnCancellation {
                future.cancel(true)
            }
        }

    internal suspend fun runTcpConnectStep(
        targetAddress: InetAddress,
        displayHost: String,
        port: Int,
        httpClient: OkHttpClient
    ): StepResult {
        val t0 = System.nanoTime()
        val ipStr = targetAddress.hostAddress ?: displayHost
        return try {
            withTimeout(STEP_TIMEOUT_MS + 300L) {
                connectTcpSocket(targetAddress, port, STEP_TIMEOUT_MS.toInt(), httpClient)
            }
            val ms = elapsedMs(t0)
            StepResult(
                id = "tcp_connect",
                stepIndex = 4,
                title = "TCP 端口直连测试",
                status = StepStatus.PASS,
                summary = "TCP 端口直连成功 ($ipStr:$port)",
                detail = "底层 TCP 三次握手已建立，目标端口网络层可达。",
                latencyMs = ms
            )
        } catch (ce: CancellationException) {
            throw ce
        } catch (e: Exception) {
            val ms = elapsedMs(t0)
            val err = if (e is kotlinx.coroutines.TimeoutCancellationException) {
                SocketTimeoutException("TCP connect timed out after ${STEP_TIMEOUT_MS}ms")
            } else {
                e
            }
            val (summary, suggestion) = classifyConnectException(err, ipStr, port)
            StepResult(
                id = "tcp_connect",
                stepIndex = 4,
                title = "TCP 端口直连测试",
                status = StepStatus.FAIL,
                summary = summary,
                detail = "${err.javaClass.simpleName}: ${err.message.orEmpty()}",
                suggestion = suggestion,
                latencyMs = ms
            )
        }
    }

    private suspend fun connectTcpSocket(
        address: InetAddress,
        port: Int,
        timeoutMs: Int,
        httpClient: OkHttpClient
    ) = suspendCancellableCoroutine<Unit> { cont ->
        val socket = Socket()
        val future = httpClient.dispatcher.executorService.submit {
            try {
                socket.connect(InetSocketAddress(address, port), timeoutMs)
                if (cont.isActive) cont.resume(Unit)
            } catch (t: Throwable) {
                if (cont.isActive) cont.resumeWithException(t)
            } finally {
                try {
                    socket.close()
                } catch (_: Exception) {
                }
            }
        }
        cont.invokeOnCancellation {
            future.cancel(true)
            try {
                httpClient.dispatcher.executorService.execute {
                    try {
                        socket.close()
                    } catch (_: Exception) {
                    }
                }
            } catch (_: Exception) {
            }
        }
    }

    internal suspend fun runHttpPingStep(
        parsed: ParsedTarget,
        baseClient: OkHttpClient
    ): StepResult {
        val t0 = System.nanoTime()
        val client = baseClient.newBuilder()
            .connectTimeout(STEP_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            .readTimeout(STEP_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            .writeTimeout(STEP_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            .callTimeout(STEP_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            .followRedirects(false)
            .followSslRedirects(false)
            .retryOnConnectionFailure(false)
            .build()

        val request = Request.Builder()
            .url(parsed.httpPingUrl)
            .get()
            .header("Accept", "application/json")
            .build()

        return try {
            val httpResp = executeHttpRequest(client, request)
            evaluatePingResponse(
                httpCode = httpResp.code,
                httpMessage = httpResp.message,
                contentType = httpResp.contentType,
                locationHeader = httpResp.location,
                body = httpResp.body,
                latencyMs = elapsedMs(t0)
            )
        } catch (ce: CancellationException) {
            throw ce
        } catch (e: Exception) {
            val ms = elapsedMs(t0)
            val chain = collectCauseChain(e)
            if (isSslException(chain)) {
                val root = chain.lastOrNull() ?: e
                StepResult(
                    id = "http_ping",
                    stepIndex = 5,
                    title = "HTTP 服务端探测",
                    status = StepStatus.FAIL,
                    summary = "HTTPS/TLS 证书校验失败",
                    detail = "${root.javaClass.simpleName}: ${root.message.orEmpty()}",
                    suggestion = "请检查服务端 HTTPS 证书是否有效（是否自签证书、域名不匹配或已过期），并确认手机系统时间准确；局域网调试可改用 http:// 地址。",
                    latencyMs = ms
                )
            } else {
                val (summary, suggestion) = classifyConnectException(e, parsed.host, parsed.port)
                StepResult(
                    id = "http_ping",
                    stepIndex = 5,
                    title = "HTTP 服务端探测",
                    status = StepStatus.FAIL,
                    summary = "HTTP 请求异常：$summary",
                    detail = "${e.javaClass.simpleName}: ${e.message.orEmpty()}",
                    suggestion = suggestion,
                    latencyMs = ms
                )
            }
        }
    }

    private data class RawHttpResponse(
        val code: Int,
        val message: String,
        val contentType: String,
        val location: String?,
        val body: String
    )

    private suspend fun executeHttpRequest(client: OkHttpClient, request: Request): RawHttpResponse =
        suspendCancellableCoroutine { cont ->
            val call = client.newCall(request)
            cont.invokeOnCancellation { call.cancel() }
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    if (cont.isActive) cont.resumeWithException(e)
                }

                override fun onResponse(call: Call, response: Response) {
                    response.use { resp ->
                        val bodyStr = try {
                            resp.peekBody(MAX_BODY_PEEK_BYTES).string()
                        } catch (_: Exception) {
                            ""
                        }
                        val raw = RawHttpResponse(
                            code = resp.code,
                            message = resp.message,
                            contentType = resp.header("Content-Type").orEmpty(),
                            location = resp.header("Location"),
                            body = bodyStr
                        )
                        if (cont.isActive) cont.resume(raw)
                    }
                }
            })
        }

    internal fun evaluatePingResponse(
        httpCode: Int,
        httpMessage: String,
        contentType: String,
        locationHeader: String?,
        body: String,
        latencyMs: Long
    ): StepResult {
        val trimmedBody = body.trim()
        val preview = trimmedBody.replace("\r", " ").replace("\n", " ").take(120)

        if (httpCode in setOf(301, 302, 303, 307, 308)) {
            val loc = locationHeader.orEmpty()
            val suggestion = if (loc.startsWith("https://", ignoreCase = true)) {
                "服务端强制跳转到 HTTPS ($loc)，请将服务器地址改为 https:// 开头后重新检测。"
            } else {
                "请求被重定向，可能是 Wi-Fi 认证门户页劫持或反向代理路径配置异常。"
            }
            return StepResult(
                id = "http_ping",
                stepIndex = 5,
                title = "HTTP 服务端探测",
                status = StepStatus.FAIL,
                summary = "HTTP 返回重定向 ($httpCode -> ${loc.ifBlank { "未知目标" }})",
                detail = "Location: ${loc.ifBlank { "(空)" }}",
                suggestion = suggestion,
                latencyMs = latencyMs
            )
        }

        if (httpCode in setOf(502, 503, 504)) {
            return StepResult(
                id = "http_ping",
                stepIndex = 5,
                title = "HTTP 服务端探测",
                status = StepStatus.FAIL,
                summary = "反向代理或网关不可用 (HTTP $httpCode)",
                detail = "响应状态: $httpCode $httpMessage",
                suggestion = "请求已到达反代/网关（如 Nginx/CDN），但后端 PhoneManager 服务无响应。请检查服务端进程是否启动以及反代 upstream 地址端口是否正确。",
                latencyMs = latencyMs
            )
        }

        if (httpCode == 404) {
            return StepResult(
                id = "http_ping",
                stepIndex = 5,
                title = "HTTP 服务端探测",
                status = StepStatus.FAIL,
                summary = "探测接口不存在 (HTTP 404)",
                detail = "路径 /api/v1/system/ping 返回 404",
                suggestion = "该端口正在响应 HTTP，但未提供 PhoneManager v2 探测接口。请确认端口是否被其他程序占用、服务端是否已更新，或检查反代 /api/ 路由转发。",
                latencyMs = latencyMs
            )
        }

        if (httpCode !in 200..299) {
            return StepResult(
                id = "http_ping",
                stepIndex = 5,
                title = "HTTP 服务端探测",
                status = StepStatus.FAIL,
                summary = "HTTP 状态码异常 (HTTP $httpCode ${httpMessage.trim()})".trim(),
                detail = if (preview.isNotEmpty()) "响应内容: $preview" else "无响应体",
                suggestion = "请检查服务端运行日志、WAF 防火墙或反向代理访问控制规则。",
                latencyMs = latencyMs
            )
        }

        val isHtml = contentType.contains("text/html", ignoreCase = true) ||
            trimmedBody.startsWith("<!doctype", ignoreCase = true) ||
            trimmedBody.startsWith("<html", ignoreCase = true) ||
            trimmedBody.startsWith("<")
        if (isHtml) {
            return StepResult(
                id = "http_ping",
                stepIndex = 5,
                title = "HTTP 服务端探测",
                status = StepStatus.FAIL,
                summary = "返回了 HTML 页面而非 JSON（疑似认证页或反代劫持）",
                detail = "Content-Type: ${contentType.ifBlank { "未知" }} · 片段: $preview",
                suggestion = "当前 Wi-Fi 可能存在网页认证门户劫持，或反向代理将 /api/v1/system/ping 错误转发到了前端页面/错误页。",
                latencyMs = latencyMs
            )
        }

        return try {
            val root = JSONObject(trimmedBody)
            val code = root.optInt("code", Int.MIN_VALUE)
            val data = root.optJSONObject("data")
            val pong = data?.optBoolean("pong", false) == true
            if (code == 0 && pong) {
                val service = data?.optString("service", "PhoneManager v2").orEmpty().ifBlank { "PhoneManager v2" }
                val version = data?.optString("version", "").orEmpty()
                val clientIp = data?.optString("clientIp", "").orEmpty()
                val viaProxy = data?.optBoolean("viaReverseProxy", false) == true
                val verSuffix = if (version.isNotBlank()) " $version" else ""
                StepResult(
                    id = "http_ping",
                    stepIndex = 5,
                    title = "HTTP 服务端探测",
                    status = StepStatus.PASS,
                    summary = "服务端 HTTP 探测通过 ($service$verSuffix)",
                    detail = "HTTP 200 · 服务端识别本机 IP: ${clientIp.ifBlank { "--" }} · 经反代: ${if (viaProxy) "是" else "否"}",
                    latencyMs = latencyMs
                )
            } else {
                StepResult(
                    id = "http_ping",
                    stepIndex = 5,
                    title = "HTTP 服务端探测",
                    status = StepStatus.FAIL,
                    summary = "JSON 校验未通过 (code=$code, pong=$pong)",
                    detail = "响应内容: $preview",
                    suggestion = "目标地址返回了非预期 JSON 结构，请确认填写的是 PhoneManager v2 服务端地址。",
                    latencyMs = latencyMs
                )
            }
        } catch (e: Exception) {
            StepResult(
                id = "http_ping",
                stepIndex = 5,
                title = "HTTP 服务端探测",
                status = StepStatus.FAIL,
                summary = "响应不是合法 JSON",
                detail = "Content-Type: ${contentType.ifBlank { "未知" }} · 片段: $preview",
                suggestion = "目标端口返回的不是 PhoneManager v2 接口数据，请检查端口号或代理配置。",
                latencyMs = latencyMs
            )
        }
    }

    internal suspend fun runWsProbeStep(
        parsed: ParsedTarget,
        baseClient: OkHttpClient
    ): StepResult {
        val t0 = System.nanoTime()
        val wsClient = baseClient.newBuilder()
            .connectTimeout(STEP_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            .writeTimeout(STEP_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            .readTimeout(0, TimeUnit.MILLISECONDS)
            .retryOnConnectionFailure(false)
            .build()

        val request = Request.Builder()
            .url(parsed.wsProbeUrl)
            .build()

        val opened = AtomicBoolean(false)
        val wsRef = java.util.concurrent.atomic.AtomicReference<WebSocket?>(null)

        val result = withTimeoutOrNull(STEP_TIMEOUT_MS) {
            suspendCancellableCoroutine<StepResult> { cont ->
                val done = AtomicBoolean(false)
                fun finish(step: StepResult) {
                    if (done.compareAndSet(false, true) && cont.isActive) {
                        cont.resume(step)
                    }
                }

                val ws = wsClient.newWebSocket(request, object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        opened.set(true)
                    }

                    override fun onMessage(webSocket: WebSocket, text: String) {
                        val ms = elapsedMs(t0)
                        val evaluated = evaluateWsProbeMessage(text, ms)
                        try {
                            webSocket.close(1000, "probe done")
                        } catch (_: Exception) {
                        }
                        finish(evaluated)
                    }

                    override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                        if (!done.get()) {
                            finish(
                                StepResult(
                                    id = "ws_probe",
                                    stepIndex = 6,
                                    title = "WebSocket 隧道握手探测",
                                    status = StepStatus.FAIL,
                                    summary = "WebSocket 连接在收到探针确认前被服务端关闭 ($code)",
                                    detail = reason.ifBlank { "未收到 ok=true 探针帧" },
                                    suggestion = "请检查反向代理是否限制了 WebSocket 帧传输或服务端版本是否支持 /api/v1/system/ws-probe。",
                                    latencyMs = elapsedMs(t0)
                                )
                            )
                        }
                    }

                    override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                        onClosing(webSocket, code, reason)
                    }

                    override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                        val ms = elapsedMs(t0)
                        finish(classifyWsFailure(t, response?.code, response?.message, ms))
                    }
                })
                wsRef.set(ws)

                cont.invokeOnCancellation {
                    ws.cancel()
                }
            }
        }

        if (result != null) return result

        // Timed out
        wsRef.get()?.cancel()
        val ms = elapsedMs(t0)
        return if (opened.get()) {
            StepResult(
                id = "ws_probe",
                stepIndex = 6,
                title = "WebSocket 隧道握手探测",
                status = StepStatus.FAIL,
                summary = "WebSocket 已升级，但 4 秒内未收到服务端 ok 探针帧",
                detail = "探测地址: ${parsed.wsProbeUrl}",
                suggestion = "反代/CDN 可能缓冲了 WebSocket 消息或连接被中间设备挂起，请关闭反代缓冲并检查服务端日志。",
                latencyMs = ms
            )
        } else {
            StepResult(
                id = "ws_probe",
                stepIndex = 6,
                title = "WebSocket 隧道握手探测",
                status = StepStatus.FAIL,
                summary = "WebSocket 握手超时 (4 秒)",
                detail = "探测地址: ${parsed.wsProbeUrl}",
                suggestion = "HTTP 已通但 WebSocket 握手超时，通常是 Nginx/CDN 未配置 WebSocket Upgrade 转发，或手机 VPN/透明代理拦截了长连接。",
                latencyMs = ms
            )
        }
    }

    internal fun evaluateWsProbeMessage(text: String, latencyMs: Long): StepResult {
        val trimmed = text.trim()
        return try {
            val json = JSONObject(trimmed)
            if (json.optBoolean("ok", false)) {
                val version = json.optString("version", "")
                val clientIp = json.optString("clientIp", "")
                val verSuffix = if (version.isNotBlank()) " · $version" else ""
                StepResult(
                    id = "ws_probe",
                    stepIndex = 6,
                    title = "WebSocket 隧道握手探测",
                    status = StepStatus.PASS,
                    summary = "WebSocket 隧道握手成功",
                    detail = "已收到服务端 ok=true 探针帧$verSuffix" +
                        if (clientIp.isNotBlank()) " · 来源 IP: $clientIp" else "",
                    latencyMs = latencyMs
                )
            } else {
                StepResult(
                    id = "ws_probe",
                    stepIndex = 6,
                    title = "WebSocket 隧道握手探测",
                    status = StepStatus.FAIL,
                    summary = "WebSocket 探针响应异常 (ok=false)",
                    detail = trimmed.take(120),
                    suggestion = "服务端返回了非预期的 WebSocket 探针帧，请检查服务端日志与版本。",
                    latencyMs = latencyMs
                )
            }
        } catch (_: Exception) {
            StepResult(
                id = "ws_probe",
                stepIndex = 6,
                title = "WebSocket 隧道握手探测",
                status = StepStatus.FAIL,
                summary = "WebSocket 收到非 JSON 探针数据",
                detail = trimmed.take(120),
                suggestion = "可能连接到了非 PhoneManager v2 的 WebSocket 服务或中间代理改写了帧内容。",
                latencyMs = latencyMs
            )
        }
    }

    internal fun classifyWsFailure(
        t: Throwable,
        httpCode: Int?,
        httpMessage: String?,
        latencyMs: Long
    ): StepResult {
        val chain = collectCauseChain(t)
        if (httpCode != null) {
            val msgPart = httpMessage?.takeIf { it.isNotBlank() }?.let { " $it" } ?: ""
            return StepResult(
                id = "ws_probe",
                stepIndex = 6,
                title = "WebSocket 隧道握手探测",
                status = StepStatus.FAIL,
                summary = "WebSocket Upgrade 握手被拒绝 (HTTP $httpCode$msgPart)",
                detail = "未能完成 101 Switching Protocols 协议升级：${t.message.orEmpty()}",
                suggestion = "最常见原因：Nginx / 宝塔 / CDN 反向代理漏配了 WebSocket 升级头！请在反代 location 中添加：proxy_http_version 1.1; proxy_set_header Upgrade \$http_upgrade; proxy_set_header Connection \"upgrade\";",
                latencyMs = latencyMs
            )
        }
        if (isSslException(chain)) {
            return StepResult(
                id = "ws_probe",
                stepIndex = 6,
                title = "WebSocket 隧道握手探测",
                status = StepStatus.FAIL,
                summary = "WSS 加密隧道 TLS 握手失败",
                detail = "${t.javaClass.simpleName}: ${t.message.orEmpty()}",
                suggestion = "请检查服务端 HTTPS/WSS 证书链是否完整有效。",
                latencyMs = latencyMs
            )
        }
        return StepResult(
            id = "ws_probe",
            stepIndex = 6,
            title = "WebSocket 隧道握手探测",
            status = StepStatus.FAIL,
            summary = "WebSocket 握手失败 (${t.javaClass.simpleName})",
            detail = t.message.orEmpty(),
            suggestion = "HTTP 接口已通但 WebSocket 隧道握手失败，通常由 Nginx/CDN 未放行 WebSocket Upgrade、企业防火墙或手机 VPN 拦截导致。",
            latencyMs = latencyMs
        )
    }

    internal fun evaluateCellularProxyStep(
        cellularReady: Boolean,
        snap: DeviceNetworkSnapshot
    ): StepResult {
        return when {
            cellularReady -> StepResult(
                id = "cellular_proxy",
                stepIndex = 7,
                title = "4G/5G 代理蜂窝网卡状态",
                status = StepStatus.PASS,
                summary = "4G/5G 蜂窝代理网卡已就绪",
                detail = "代理出口已独立绑定 SIM 卡蜂窝网络，出网不会泄露办公 Wi-Fi IP。"
            )
            snap.hasCellular -> StepResult(
                id = "cellular_proxy",
                stepIndex = 7,
                title = "4G/5G 代理蜂窝网卡状态",
                status = StepStatus.WARN,
                summary = "已检测到移动数据，代理蜂窝网卡待绑定",
                detail = "系统蜂窝网络已连接，但 Agent 蜂窝绑定器当前尚未就绪（未启动服务或正在绑定中）。",
                suggestion = "绑定服务器并启动核心服务后将自动绑定 4G/5G 代理出口；请勿限制应用后台移动数据权限。"
            )
            else -> StepResult(
                id = "cellular_proxy",
                stepIndex = 7,
                title = "4G/5G 代理蜂窝网卡状态",
                status = StepStatus.WARN,
                summary = "4G/5G 代理蜂窝网卡未就绪",
                detail = "未检测到可用的蜂窝移动数据连接（严格蜂窝模式下代理流量将被拒绝以防泄露 Wi-Fi IP）。",
                suggestion = "如需对外提供本机 4G/5G 代理出口，请插入有效 SIM 卡并开启「移动数据」（可同时保持 Wi-Fi 用于内网通信）。"
            )
        }
    }

    private fun elapsedMs(startNs: Long): Long =
        ((System.nanoTime() - startNs) / 1_000_000L).coerceAtLeast(0L)
}

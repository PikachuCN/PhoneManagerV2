package com.mcms.phonemanager.agent.core

import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.BufferedReader
import java.io.IOException
import java.io.InputStreamReader
import java.net.ConnectException
import java.net.InetAddress
import java.net.NoRouteToHostException
import java.net.ServerSocket
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.atomic.AtomicBoolean
import javax.net.ssl.SSLHandshakeException

class NetworkDiagnosticsTest {

    @Test
    fun `parseTargetUrl handles http, https, default ports, bare hosts, subpaths and IPv6`() {
        val lan = NetworkDiagnostics.parseTargetUrl("http://192.168.1.100:5000/")
        assertNotNull(lan)
        assertEquals("http", lan!!.scheme)
        assertEquals("192.168.1.100", lan.host)
        assertEquals(5000, lan.port)
        assertEquals("http://192.168.1.100:5000", lan.normalizedBaseUrl)
        assertEquals("http://192.168.1.100:5000/api/v1/system/ping", lan.httpPingUrl)
        assertEquals("ws://192.168.1.100:5000/api/v1/system/ws-probe", lan.wsProbeUrl)

        val httpsDefault = NetworkDiagnostics.parseTargetUrl("https://pm.example.com")
        assertNotNull(httpsDefault)
        assertEquals("https", httpsDefault!!.scheme)
        assertEquals("pm.example.com", httpsDefault.host)
        assertEquals(443, httpsDefault.port)
        assertEquals("https://pm.example.com", httpsDefault.normalizedBaseUrl)
        assertEquals("https://pm.example.com/api/v1/system/ping", httpsDefault.httpPingUrl)
        assertEquals("wss://pm.example.com:443/api/v1/system/ws-probe", httpsDefault.wsProbeUrl)

        val httpDefault = NetworkDiagnostics.parseTargetUrl("pm.internal.local")
        assertNotNull(httpDefault)
        assertEquals("http", httpDefault!!.scheme)
        assertEquals("pm.internal.local", httpDefault.host)
        assertEquals(80, httpDefault.port)
        assertEquals("http://pm.internal.local", httpDefault.normalizedBaseUrl)
        assertEquals("ws://pm.internal.local:80/api/v1/system/ws-probe", httpDefault.wsProbeUrl)

        val bareWithPort = NetworkDiagnostics.parseTargetUrl("  10.0.0.8:5050  ")
        assertNotNull(bareWithPort)
        assertEquals("http", bareWithPort!!.scheme)
        assertEquals("10.0.0.8", bareWithPort.host)
        assertEquals(5050, bareWithPort.port)

        val subPath = NetworkDiagnostics.parseTargetUrl("https://corp.example.com:8443/pm/")
        assertNotNull(subPath)
        assertEquals("/pm", subPath!!.basePath)
        assertEquals("https://corp.example.com:8443/pm/api/v1/system/ping", subPath.httpPingUrl)
        assertEquals("wss://corp.example.com:8443/pm/api/v1/system/ws-probe", subPath.wsProbeUrl)

        val ipv6 = NetworkDiagnostics.parseTargetUrl("http://[2001:db8::1]:5000")
        assertNotNull(ipv6)
        assertEquals("2001:db8::1", ipv6!!.host)
        assertEquals(5000, ipv6.port)
        assertEquals("http://[2001:db8::1]:5000/api/v1/system/ping", ipv6.httpPingUrl)
        assertEquals("ws://[2001:db8::1]:5000/api/v1/system/ws-probe", ipv6.wsProbeUrl)

        // Invalid inputs
        val badInputs = listOf(
            "",
            "   ",
            "ftp://192.168.1.1:21",
            "javascript:alert(1)",
            "mailto:test@example.com",
            "http://",
            "http://192.168.1.1:0",
            "http://192.168.1.1:70000",
            "http://bad host:5000",
            "http://192.168.1.1:abc"
        )
        for (bad in badInputs) {
            assertNull("Expected null for invalid URL: '$bad'", NetworkDiagnostics.parseTargetUrl(bad))
        }
    }

    @Test
    fun `isLoopbackHost detects localhost, 127 slash 8, and IPv6 loopback accurately`() {
        val loopbackCases = listOf(
            "localhost",
            "LOCALHOST",
            "localhost.",
            "api.localhost",
            "127.0.0.1",
            "127.0.1.1",
            "127.255.255.254",
            "::1",
            "[::1]",
            "0:0:0:0:0:0:0:1",
            "::ffff:127.0.0.1"
        )
        for (h in loopbackCases) {
            assertTrue("Expected loopback: $h", NetworkDiagnostics.isLoopbackHost(h))
        }

        val nonLoopback = listOf(
            "",
            "192.168.1.1",
            "10.0.0.1",
            "128.0.0.1",
            "pm.example.com",
            "localhost.example.com",
            "2001:db8::1"
        )
        for (h in nonLoopback) {
            assertFalse("Expected non-loopback: $h", NetworkDiagnostics.isLoopbackHost(h))
        }
    }

    @Test
    fun `isPrivateIpv4 matches RFC1918 and CGNAT boundaries strictly`() {
        val privateIps = listOf(
            "10.0.0.1",
            "10.255.255.254",
            "172.16.0.1",
            "172.24.12.34",
            "172.31.255.254",
            "192.168.0.1",
            "192.168.255.254",
            "100.64.0.1",
            "100.100.50.1",
            "100.127.255.254"
        )
        for (ip in privateIps) {
            assertTrue("Expected private IPv4: $ip", NetworkDiagnostics.isPrivateIpv4(ip))
        }

        val nonPrivateIps = listOf(
            "",
            "localhost",
            "127.0.0.1",
            "172.15.255.255",
            "172.32.0.1",
            "192.167.1.1",
            "192.169.1.1",
            "100.63.255.255",
            "100.128.0.1",
            "8.8.8.8",
            "223.5.5.5",
            "999.168.1.1",
            "192.168.1",
            "192.168.01.1"
        )
        for (ip in nonPrivateIps) {
            assertFalse("Expected non-private IPv4: $ip", NetworkDiagnostics.isPrivateIpv4(ip))
        }
    }

    @Test
    fun `isSameIpv4Subnet computes CIDR bitmasks across prefix lengths correctly`() {
        assertTrue(NetworkDiagnostics.isSameIpv4Subnet("192.168.1.10", 24, "192.168.1.250"))
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("192.168.1.10", 24, "192.168.2.10"))

        // /23 covers 192.168.0.0 - 192.168.1.255
        assertTrue(NetworkDiagnostics.isSameIpv4Subnet("192.168.0.5", 23, "192.168.1.200"))
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("192.168.0.5", 23, "192.168.2.5"))

        // /16
        assertTrue(NetworkDiagnostics.isSameIpv4Subnet("172.16.1.1", 16, "172.16.254.9"))
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("172.16.1.1", 16, "172.17.1.1"))

        // /32 exact match only
        assertTrue(NetworkDiagnostics.isSameIpv4Subnet("10.0.0.5", 32, "10.0.0.5"))
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("10.0.0.5", 32, "10.0.0.6"))

        // /0 matches all valid IPv4
        assertTrue(NetworkDiagnostics.isSameIpv4Subnet("10.0.0.1", 0, "192.168.1.1"))

        // Invalid inputs
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("192.168.1.1", -1, "192.168.1.2"))
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("192.168.1.1", 33, "192.168.1.2"))
        assertFalse(NetworkDiagnostics.isSameIpv4Subnet("bad-ip", 24, "192.168.1.2"))
    }

    @Test
    fun `classifyConnectException distinguishes refused, timeout, no route, unknown host and SSL`() {
        val (refusedSummary, refusedSug) = NetworkDiagnostics.classifyConnectException(
            ConnectException("failed to connect to /192.168.1.10 (port 5000): ECONNREFUSED (Connection refused)"),
            "192.168.1.10",
            5000
        )
        assertTrue(refusedSummary.contains("拒绝"))
        assertTrue(refusedSug.contains("服务端是否已启动") || refusedSug.contains("端口"))

        val (timeoutSummary, timeoutSug) = NetworkDiagnostics.classifyConnectException(
            SocketTimeoutException("connect timed out"),
            "192.168.1.10",
            5000
        )
        assertTrue(timeoutSummary.contains("超时"))
        assertTrue(timeoutSug.contains("防火墙") && timeoutSug.contains("AP 隔离"))

        val (noRouteSummary, noRouteSug) = NetworkDiagnostics.classifyConnectException(
            NoRouteToHostException("No route to host"),
            "192.168.50.10",
            5000
        )
        assertTrue(noRouteSummary.contains("路由"))
        assertTrue(noRouteSug.contains("同一个局域网"))

        // Wrapped cause chain should also classify properly
        val (dnsSummary, dnsSug) = NetworkDiagnostics.classifyConnectException(
            IOException("wrapper", UnknownHostException("Unable to resolve host pm.missing.local")),
            "pm.missing.local",
            443
        )
        assertTrue(dnsSummary.contains("DNS"))
        assertTrue(dnsSug.contains("域名"))

        val (sslSummary, sslSug) = NetworkDiagnostics.classifyConnectException(
            SSLHandshakeException("Trust anchor for certification path not found"),
            "pm.example.com",
            443
        )
        assertTrue(sslSummary.contains("TLS"))
        assertTrue(sslSug.contains("证书"))
    }

    @Test
    fun `step 1 and step 2 evaluations catch VPN, loopback, 4G-only private IP and cross-subnet`() {
        // VPN active -> WARN
        val vpnSnap = NetworkDiagnostics.DeviceNetworkSnapshot(
            hasAnyNetwork = true,
            hasWifi = true,
            hasEthernet = false,
            hasCellular = true,
            vpnActive = true,
            vpnInterface = "tun0",
            localLanIpv4 = "192.168.1.25",
            localLanPrefixLen = 24,
            localLanInterface = "wlan0"
        )
        val step1Vpn = NetworkDiagnostics.evaluateDeviceNetworkStep(vpnSnap)
        assertEquals(NetworkDiagnostics.StepStatus.WARN, step1Vpn.status)
        assertTrue(step1Vpn.summary.contains("VPN"))

        // Loopback URL -> FAIL
        val parsedLocalhost = NetworkDiagnostics.parseTargetUrl("http://127.0.0.1:5000")
        val step2Loopback = NetworkDiagnostics.evaluateTargetAndSubnetStep("http://127.0.0.1:5000", parsedLocalhost, vpnSnap)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, step2Loopback.status)
        assertTrue(step2Loopback.summary.contains("回环"))

        // Private IP on 4G-only -> FAIL
        val cellularOnlySnap = NetworkDiagnostics.DeviceNetworkSnapshot(
            hasAnyNetwork = true,
            hasWifi = false,
            hasEthernet = false,
            hasCellular = true,
            vpnActive = false
        )
        val parsedLan = NetworkDiagnostics.parseTargetUrl("http://192.168.1.100:5000")
        val step2NoWifi = NetworkDiagnostics.evaluateTargetAndSubnetStep("http://192.168.1.100:5000", parsedLan, cellularOnlySnap)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, step2NoWifi.status)
        assertTrue(step2NoWifi.suggestion.contains("4G/5G"))

        // Cross-subnet Wi-Fi -> WARN
        val parsedOtherSubnet = NetworkDiagnostics.parseTargetUrl("http://192.168.50.100:5000")
        val step2Cross = NetworkDiagnostics.evaluateTargetAndSubnetStep("http://192.168.50.100:5000", parsedOtherSubnet, vpnSnap)
        assertEquals(NetworkDiagnostics.StepStatus.WARN, step2Cross.status)
        assertTrue(step2Cross.summary.contains("不在同一子网"))

        // Same subnet Wi-Fi -> PASS
        val step2Same = NetworkDiagnostics.evaluateTargetAndSubnetStep("http://192.168.1.100:5000", parsedLan, vpnSnap)
        assertEquals(NetworkDiagnostics.StepStatus.PASS, step2Same.status)
    }

    @Test
    fun `evaluatePingResponse and evaluateWsProbeMessage handle valid and failure cases`() {
        val validJson = """{"code":0,"message":"ok","data":{"pong":true,"service":"PhoneManager v2","version":"v2.1.0","clientIp":"192.168.1.25","viaReverseProxy":false}}"""
        val passPing = NetworkDiagnostics.evaluatePingResponse(200, "OK", "application/json; charset=utf-8", null, validJson, 15L)
        assertEquals(NetworkDiagnostics.StepStatus.PASS, passPing.status)
        assertTrue(passPing.summary.contains("PhoneManager v2"))

        val htmlHijack = NetworkDiagnostics.evaluatePingResponse(200, "OK", "text/html; charset=utf-8", null, "<html><body>WiFi Login</body></html>", 20L)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, htmlHijack.status)
        assertTrue(htmlHijack.summary.contains("HTML"))

        val badGateway = NetworkDiagnostics.evaluatePingResponse(502, "Bad Gateway", "text/html", null, "502", 10L)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, badGateway.status)
        assertTrue(badGateway.summary.contains("502"))

        val notFound = NetworkDiagnostics.evaluatePingResponse(404, "Not Found", "application/json", null, "{}", 10L)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, notFound.status)
        assertTrue(notFound.summary.contains("404"))

        val redirect = NetworkDiagnostics.evaluatePingResponse(301, "Moved", "text/plain", "https://pm.example.com/api/v1/system/ping", "", 8L)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, redirect.status)
        assertTrue(redirect.suggestion.contains("https://"))

        val wsOk = NetworkDiagnostics.evaluateWsProbeMessage("""{"ok":true,"service":"PhoneManager v2","version":"v2.1.0","clientIp":"192.168.1.25"}""", 18L)
        assertEquals(NetworkDiagnostics.StepStatus.PASS, wsOk.status)

        val wsNotOk = NetworkDiagnostics.evaluateWsProbeMessage("""{"ok":false}""", 18L)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, wsNotOk.status)

        val wsUpgradeRejected = NetworkDiagnostics.classifyWsFailure(IOException("Expected HTTP 101"), 200, "OK", 22L)
        assertEquals(NetworkDiagnostics.StepStatus.FAIL, wsUpgradeRejected.status)
        assertTrue(wsUpgradeRejected.suggestion.contains("Upgrade"))
    }

    @Test
    fun `formatPlainReport includes icons, latencies, summary counts and suggestions`() {
        val steps = listOf(
            NetworkDiagnostics.StepResult("device_network", 1, "手机网络与 VPN 干扰检测", NetworkDiagnostics.StepStatus.WARN, "已开启 VPN", "Wi-Fi: 192.168.1.20/24", "关闭 VPN", 3L),
            NetworkDiagnostics.StepResult("tcp_connect", 4, "TCP 端口直连测试", NetworkDiagnostics.StepStatus.FAIL, "连接超时", "SocketTimeoutException", "放行电脑防火墙", 4000L),
            NetworkDiagnostics.StepResult("cellular_proxy", 7, "4G/5G 代理蜂窝网卡状态", NetworkDiagnostics.StepStatus.PASS, "4G 蜂窝已就绪")
        )
        val report = NetworkDiagnostics.formatPlainReport("http://192.168.1.100:5000", steps, 1_735_267_200_000L)
        assertTrue(report.contains("PhoneManager v2 手机端网络诊断报告"))
        assertTrue(report.contains("目标地址: http://192.168.1.100:5000"))
        assertTrue(report.contains("通过 1 项 / 警告 1 项 / 失败 1 项"))
        assertTrue(report.contains("⚠️"))
        assertTrue(report.contains("❌"))
        assertTrue(report.contains("✅"))
        assertTrue(report.contains("(4000ms)"))
        assertTrue(report.contains("放行电脑防火墙"))
    }

    @Test
    fun `live local TCP, HTTP ping, and WebSocket ws-probe succeed end-to-end`() = runBlocking {
        val running = AtomicBoolean(true)
        val server = ServerSocket(0, 20, InetAddress.getLoopbackAddress())
        val thread = Thread {
            while (running.get()) {
                val sock = try { server.accept() } catch (_: Exception) { break }
                Thread {
                    sock.use { s ->
                        val reader = BufferedReader(InputStreamReader(s.getInputStream(), Charsets.UTF_8))
                        val reqLine = reader.readLine() ?: return@use
                        val path = reqLine.split(" ").getOrNull(1) ?: "/"
                        var wsKey: String? = null
                        while (true) {
                            val line = reader.readLine() ?: break
                            if (line.isEmpty()) break
                            if (line.startsWith("Sec-WebSocket-Key:", ignoreCase = true)) {
                                wsKey = line.substringAfter(':').trim()
                            }
                        }
                        val out = s.getOutputStream()
                        when {
                            path.startsWith("/api/v1/system/ping") -> {
                                val body = """{"code":0,"message":"ok","data":{"pong":true,"service":"PhoneManager v2","version":"v2.1.0","clientIp":"127.0.0.1","viaReverseProxy":false}}"""
                                val bytes = body.toByteArray(Charsets.UTF_8)
                                out.write(
                                    ("HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n").toByteArray(Charsets.US_ASCII)
                                )
                                out.write(bytes)
                                out.flush()
                            }
                            path.startsWith("/api/v1/system/ws-probe") && wsKey != null -> {
                                val accept = computeWsAccept(wsKey)
                                out.write(
                                    ("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: $accept\r\n\r\n").toByteArray(Charsets.US_ASCII)
                                )
                                val framePayload = """{"ok":true,"service":"PhoneManager v2","version":"v2.1.0","clientIp":"127.0.0.1"}""".toByteArray(Charsets.UTF_8)
                                out.write(buildUnmaskedTextFrame(framePayload))
                                out.flush()
                                // Keep socket briefly open until client closes
                                try { Thread.sleep(250L) } catch (_: InterruptedException) {}
                            }
                            path.startsWith("/proxy-blocks-ws/api/v1/system/ws-probe") -> {
                                val body = "<html>Nginx 200 OK - no upgrade</html>"
                                out.write(
                                    ("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: ${body.length}\r\nConnection: close\r\n\r\n$body").toByteArray(Charsets.UTF_8)
                                )
                                out.flush()
                            }
                        }
                    }
                }.start()
            }
        }.apply { isDaemon = true; start() }

        val client = OkHttpClient()
        try {
            val port = server.localPort
            val parsed = NetworkDiagnostics.parseTargetUrl("http://127.0.0.1:$port")!!

            // Step 4 TCP PASS
            val tcpPass = NetworkDiagnostics.runTcpConnectStep(InetAddress.getLoopbackAddress(), "127.0.0.1", port, client)
            assertEquals(NetworkDiagnostics.StepStatus.PASS, tcpPass.status)

            // Step 5 HTTP ping PASS
            val pingPass = NetworkDiagnostics.runHttpPingStep(parsed, client)
            assertEquals(NetworkDiagnostics.StepStatus.PASS, pingPass.status)
            assertTrue(pingPass.summary.contains("PhoneManager v2"))

            // Step 6 WebSocket probe PASS
            val wsPass = NetworkDiagnostics.runWsProbeStep(parsed, client)
            assertEquals(NetworkDiagnostics.StepStatus.PASS, wsPass.status)

            // Step 6 Reverse proxy blocking WebSocket Upgrade -> FAIL with Nginx Upgrade hint
            val blockedWsTarget = NetworkDiagnostics.parseTargetUrl("http://127.0.0.1:$port/proxy-blocks-ws")!!
            val wsBlocked = NetworkDiagnostics.runWsProbeStep(blockedWsTarget, client)
            assertEquals(NetworkDiagnostics.StepStatus.FAIL, wsBlocked.status)
            assertTrue(wsBlocked.summary.contains("HTTP 200"))
            assertTrue(wsBlocked.suggestion.contains("Upgrade"))

            // End-to-end 7-step flow with loopback input short-circuits Steps 3-6 and still runs Step 7
            val emissions = mutableListOf<List<NetworkDiagnostics.StepResult>>()
            val finalSteps = NetworkDiagnostics.runDiagnosticsInternal(
                appContext = null,
                serverUrl = "http://localhost:$port",
                cellularReady = true,
                httpClient = client,
                networkSnapshotOverride = NetworkDiagnostics.DeviceNetworkSnapshot(
                    hasAnyNetwork = true,
                    hasWifi = true,
                    hasEthernet = false,
                    hasCellular = true,
                    vpnActive = false,
                    localLanIpv4 = "192.168.1.50",
                    localLanPrefixLen = 24
                )
            ) { emissions.add(it) }

            assertEquals(7, finalSteps.size)
            assertTrue("Expected progressive updates", emissions.size >= 4)
            assertEquals(NetworkDiagnostics.StepStatus.PASS, finalSteps[0].status)
            assertEquals(NetworkDiagnostics.StepStatus.FAIL, finalSteps[1].status)
            assertEquals(NetworkDiagnostics.StepStatus.SKIP, finalSteps[2].status)
            assertEquals(NetworkDiagnostics.StepStatus.SKIP, finalSteps[3].status)
            assertEquals(NetworkDiagnostics.StepStatus.SKIP, finalSteps[4].status)
            assertEquals(NetworkDiagnostics.StepStatus.SKIP, finalSteps[5].status)
            assertEquals(NetworkDiagnostics.StepStatus.PASS, finalSteps[6].status)
        } finally {
            running.set(false)
            try { server.close() } catch (_: Exception) {}
            thread.interrupt()
            client.dispatcher.executorService.shutdown()
            client.connectionPool.evictAll()
        }
    }

    private fun computeWsAccept(key: String): String {
        val sha1 = MessageDigest.getInstance("SHA-1")
            .digest((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").toByteArray(Charsets.US_ASCII))
        return Base64.getEncoder().encodeToString(sha1)
    }

    private fun buildUnmaskedTextFrame(payload: ByteArray): ByteArray {
        require(payload.size < 126)
        val out = ByteArray(2 + payload.size)
        out[0] = 0x81.toByte() // FIN + text frame
        out[1] = payload.size.toByte()
        System.arraycopy(payload, 0, out, 2, payload.size)
        return out
    }
}

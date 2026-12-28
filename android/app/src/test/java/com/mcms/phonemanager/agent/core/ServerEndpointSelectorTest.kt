package com.mcms.phonemanager.agent.core

import okhttp3.OkHttpClient
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.BufferedReader
import java.io.InputStreamReader
import java.net.InetAddress
import java.net.ServerSocket
import kotlin.concurrent.thread

class ServerEndpointSelectorTest {

    @Test
    fun `parseServerUrls splits newline comma semicolon normalizes and deduplicates preserving order`() {
        val raw = """
            192.168.1.100:5000/
            https://pm.example.com/ , http://192.168.1.100:5000 ;
            http://10.0.0.8:5000；HTTPS://PM.EXAMPLE.COM/，not a valid url
        """.trimIndent()

        val parsed = ServerEndpointSelector.parseServerUrls(raw)
        assertEquals(
            listOf(
                "http://192.168.1.100:5000",
                "https://pm.example.com",
                "http://10.0.0.8:5000"
            ),
            parsed
        )
    }

    @Test
    fun `isLanOrPrivateUrl accurately classifies RFC1918 CGNAT link-local IPv6 suffixes and public hosts`() {
        // RFC1918 IPv4
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://10.0.0.1:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://10.255.255.254:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://172.16.0.1:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://172.31.255.254:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://192.168.0.1:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://192.168.100.50:5000"))

        // CGNAT & Link-Local IPv4
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://100.64.0.1:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://100.127.255.1:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://169.254.12.34:5000"))

        // IPv6 ULA (fc00::/7), Link-Local (fe80::/10), IPv4-mapped RFC1918
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://[fc00::1]:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://[fd12:3456::1]:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://[fe80::1]:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://[febf::abcd]:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://[::ffff:192.168.1.20]:5000"))

        // Private suffixes & single-label hostnames
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://pm.local:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://pm.lan:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://pm.internal:5000"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://pm.intranet"))
        assertTrue(ServerEndpointSelector.isLanOrPrivateUrl("http://office-pm-server:5000"))

        // Public IPv4 / IPv6 / WAN domains
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("http://172.15.0.1:5000"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("http://172.32.0.1:5000"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("http://100.63.255.254:5000"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("http://100.128.0.1:5000"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("http://223.104.63.18:5000"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("https://1.1.1.1"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("http://[2001:db8::1]:5000"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("https://pm.example.com"))
        assertFalse(ServerEndpointSelector.isLanOrPrivateUrl("https://api.company.cn:8443"))
    }

    @Test
    fun `orderCandidates puts LAN first when preferLan is true and preserves intra-group order`() {
        val input = listOf(
            "https://wan1.example.com",
            "http://192.168.1.10:5000",
            "https://wan2.example.com",
            "http://10.0.0.5:5000",
            "http://192.168.1.10:5000/"
        )

        assertEquals(
            listOf(
                "http://192.168.1.10:5000",
                "http://10.0.0.5:5000",
                "https://wan1.example.com",
                "https://wan2.example.com"
            ),
            ServerEndpointSelector.orderCandidates(input, preferLan = true)
        )

        assertEquals(
            listOf(
                "https://wan1.example.com",
                "http://192.168.1.10:5000",
                "https://wan2.example.com",
                "http://10.0.0.5:5000"
            ),
            ServerEndpointSelector.orderCandidates(input, preferLan = false)
        )
    }

    @Test
    fun `selectBestEndpoint probes LAN with 1800ms timeout first and short-circuits on hit`() {
        val probed = mutableListOf<Pair<String, Long>>()
        val result = ServerEndpointSelector.selectBestEndpoint(
            candidates = listOf("https://pm.example.com", "http://192.168.1.10:5000"),
            preferLan = true
        ) { url, timeoutMs ->
            probed.add(url to timeoutMs)
            url == "http://192.168.1.10:5000"
        }

        assertNotNull(result)
        assertEquals("http://192.168.1.10:5000", result!!.url)
        assertTrue(result.isLan)
        assertTrue(result.probed)
        assertTrue(result.reachable)
        assertEquals(listOf("http://192.168.1.10:5000" to ServerEndpointSelector.LAN_PROBE_TIMEOUT_MS), probed)
    }

    @Test
    fun `selectBestEndpoint falls over to WAN with 4500ms timeout when LAN is unreachable`() {
        val probed = mutableListOf<Pair<String, Long>>()
        val result = ServerEndpointSelector.selectBestEndpoint(
            candidates = listOf("http://192.168.1.10:5000", "https://pm.example.com"),
            preferLan = true
        ) { url, timeoutMs ->
            probed.add(url to timeoutMs)
            url == "https://pm.example.com"
        }

        assertNotNull(result)
        assertEquals("https://pm.example.com", result!!.url)
        assertFalse(result.isLan)
        assertTrue(result.probed)
        assertTrue(result.reachable)
        assertEquals(
            listOf(
                "http://192.168.1.10:5000" to ServerEndpointSelector.LAN_PROBE_TIMEOUT_MS,
                "https://pm.example.com" to ServerEndpointSelector.PUBLIC_PROBE_TIMEOUT_MS
            ),
            probed
        )
    }

    @Test
    fun `selectBestEndpoint returns top priority candidate with reachable false when all fail`() {
        val result = ServerEndpointSelector.selectBestEndpoint(
            candidates = listOf("https://pm.example.com", "http://10.0.0.2:5000"),
            preferLan = true
        ) { _, _ -> false }

        assertNotNull(result)
        assertEquals("http://10.0.0.2:5000", result!!.url)
        assertTrue(result.isLan)
        assertTrue(result.probed)
        assertFalse(result.reachable)
    }

    @Test
    fun `findHigherPriorityHealthyEndpoint detects LAN recovery from WAN and skips probing when already top priority`() {
        val ordered = listOf("http://192.168.1.10:5000", "https://pm.example.com")

        // Already on index 0 -> must not probe at all
        var probeCount = 0
        assertNull(
            ServerEndpointSelector.findHigherPriorityHealthyEndpoint(
                currentUrl = "http://192.168.1.10:5000",
                orderedCandidates = ordered
            ) { _, _ ->
                probeCount++
                true
            }
        )
        assertEquals(0, probeCount)

        // Currently on WAN, LAN still unreachable -> returns null
        assertNull(
            ServerEndpointSelector.findHigherPriorityHealthyEndpoint(
                currentUrl = "https://pm.example.com",
                orderedCandidates = ordered
            ) { _, _ -> false }
        )

        // Currently on WAN, LAN back online -> returns LAN URL!
        val probed = mutableListOf<Pair<String, Long>>()
        val better = ServerEndpointSelector.findHigherPriorityHealthyEndpoint(
            currentUrl = "https://pm.example.com",
            orderedCandidates = ordered
        ) { url, timeoutMs ->
            probed.add(url to timeoutMs)
            url == "http://192.168.1.10:5000"
        }
        assertEquals("http://192.168.1.10:5000", better)
        assertEquals(listOf("http://192.168.1.10:5000" to ServerEndpointSelector.LAN_PROBE_TIMEOUT_MS), probed)
    }

    @Test
    fun `nextCandidateAfter rotates round-robin cleanly`() {
        val ordered = listOf("http://192.168.1.10:5000", "http://10.0.0.5:5000", "https://pm.example.com")
        assertEquals("http://10.0.0.5:5000", ServerEndpointSelector.nextCandidateAfter("http://192.168.1.10:5000", ordered))
        assertEquals("https://pm.example.com", ServerEndpointSelector.nextCandidateAfter("http://10.0.0.5:5000", ordered))
        assertEquals("http://192.168.1.10:5000", ServerEndpointSelector.nextCandidateAfter("https://pm.example.com", ordered))
        assertNull(ServerEndpointSelector.nextCandidateAfter("https://pm.example.com", listOf("https://pm.example.com")))
    }

    @Test
    fun `isHealthyPingResponse validates HTTP 200 and JSON pong true strictly`() {
        assertTrue(
            ServerEndpointSelector.isHealthyPingResponse(
                200,
                """{"code":0,"message":"ok","data":{"pong":true,"service":"PhoneManager v2"}}"""
            )
        )
        assertTrue(ServerEndpointSelector.isHealthyPingResponse(200, """{"pong":true}"""))
        assertFalse(ServerEndpointSelector.isHealthyPingResponse(502, """{"code":0,"data":{"pong":true}}"""))
        assertFalse(ServerEndpointSelector.isHealthyPingResponse(200, """{"code":500,"data":{"pong":true}}"""))
        assertFalse(ServerEndpointSelector.isHealthyPingResponse(200, """{"code":0,"data":{"pong":false}}"""))
        assertFalse(ServerEndpointSelector.isHealthyPingResponse(200, """<html><body>Captive Portal</body></html>"""))
    }

    @Test
    fun `probeEndpoint verifies live HTTP 200 pong JSON and rejects non-pong responses`() {
        val server = ServerSocket(0, 4, InetAddress.getByName("127.0.0.1"))
        val port = server.localPort
        val okClient = OkHttpClient()
        try {
            // 1. Healthy JSON pong response
            val t1 = thread(start = true) {
                server.accept().use { sock ->
                    val reader = BufferedReader(InputStreamReader(sock.getInputStream()))
                    while (true) {
                        val line = reader.readLine() ?: break
                        if (line.isEmpty()) break
                    }
                    val body = """{"code":0,"message":"ok","data":{"pong":true,"version":"v2.0.0"}}"""
                    val resp = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${body.toByteArray().size}\r\nConnection: close\r\n\r\n$body"
                    sock.getOutputStream().write(resp.toByteArray(Charsets.UTF_8))
                    sock.getOutputStream().flush()
                }
            }
            assertTrue(ServerEndpointSelector.probeEndpoint(okClient, "http://127.0.0.1:$port", 2_000L))
            t1.join(2_000L)

            // 2. HTML captive portal response must return false
            val t2 = thread(start = true) {
                server.accept().use { sock ->
                    val reader = BufferedReader(InputStreamReader(sock.getInputStream()))
                    while (true) {
                        val line = reader.readLine() ?: break
                        if (line.isEmpty()) break
                    }
                    val body = "<html><body>Login Required</body></html>"
                    val resp = "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: ${body.toByteArray().size}\r\nConnection: close\r\n\r\n$body"
                    sock.getOutputStream().write(resp.toByteArray(Charsets.UTF_8))
                    sock.getOutputStream().flush()
                }
            }
            assertFalse(ServerEndpointSelector.probeEndpoint(okClient, "http://127.0.0.1:$port", 2_000L))
            t2.join(2_000L)
        } finally {
            server.close()
        }
    }
}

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
import java.io.InputStreamReader
import java.net.InetAddress
import java.net.ServerSocket
import java.util.concurrent.atomic.AtomicBoolean

class PublicIpProberTest {

    @Test
    fun `IP classifier matches OwnCore Ping public vs private and CGNAT rules`() {
        val publicCases = listOf(
            "1.1.1.1",
            "114.114.114.114",
            "223.5.5.5",
            "2606:4700:4700::1111",
            "[2400:3200::1]",
            "::ffff:114.114.114.114"
        )
        for (ip in publicCases) {
            assertTrue("Expected public IP: $ip", PublicIpProber.isPublicIp(ip))
            assertFalse("Expected non-private IP: $ip", PublicIpProber.isPrivateOrReservedIp(ip))
        }

        val privateOrCgnatCases = listOf(
            "127.0.0.1",
            "10.0.0.1",
            "172.16.0.1",
            "172.31.255.254",
            "192.168.1.1",
            "100.64.0.1",        // Carrier CGNAT start
            "100.127.255.254",   // Carrier CGNAT end
            "169.254.1.1",
            "0.0.0.0",
            "192.0.2.1",
            "198.18.0.1",
            "198.51.100.1",
            "203.0.113.1",
            "224.0.0.1",
            "240.0.0.1",
            "::1",
            "::",
            "fc00::1",
            "fd12:3456::1",
            "fe80::1",
            "fe80::1%wlan0",
            "ff02::1",
            "2001:db8::1",
            "::ffff:192.168.1.10",
            "::ffff:100.64.99.1"
        )
        for (ip in privateOrCgnatCases) {
            assertFalse("Must NOT treat as public IP: $ip", PublicIpProber.isPublicIp(ip))
            assertTrue("Expected private/reserved IP: $ip", PublicIpProber.isPrivateOrReservedIp(ip))
        }

        // Non-IP / HTML / garbage
        for (bad in listOf("", "localhost", "example.com", "999.999.999.999", "<html>1.1.1.1</html>")) {
            assertFalse(PublicIpProber.isPublicIp(bad))
            assertFalse(PublicIpProber.isPrivateOrReservedIp(bad))
        }
    }

    @Test
    fun `validateEndpointResponse rejects text html portals and multiline noise`() {
        assertNull(PublicIpProber.validateEndpointResponse("114.114.114.114", "text/html; charset=utf-8"))
        assertNull(PublicIpProber.validateEndpointResponse("<html><body>Login Required</body></html>", "text/plain"))
        assertNull(PublicIpProber.validateEndpointResponse("当前 IP：114.114.114.114 来自中国", "text/plain"))
        assertNull(PublicIpProber.validateEndpointResponse("100.64.8.8\n", "text/plain"))

        val v4 = PublicIpProber.validateEndpointResponse("  223.5.5.5 \r\n", "text/plain; charset=utf-8")
        assertNotNull(v4)
        assertEquals("223.5.5.5", v4!!.first)
        assertTrue(v4.second)

        val mapped = PublicIpProber.validateEndpointResponse("::ffff:114.114.114.114\n", "text/plain")
        assertNotNull(mapped)
        assertEquals("114.114.114.114", mapped!!.first)
        assertTrue(mapped.second)
    }

    @Test
    fun `racePublicIp prefers valid public IPv4 immediately and cancels slow or captive endpoints`() = runBlocking {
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
                        while (true) {
                            val h = reader.readLine() ?: break
                            if (h.isEmpty()) break
                        }
                        val out = s.getOutputStream()
                        when (path) {
                            "/portal" -> {
                                val body = "<html>Wifi Login</html>"
                                out.write("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: ${body.length}\r\n\r\n$body".toByteArray())
                            }
                            "/cgnat" -> {
                                val body = "100.64.10.20\n"
                                out.write("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: ${body.length}\r\n\r\n$body".toByteArray())
                            }
                            "/v6" -> {
                                val body = "2400:3200::1\n"
                                out.write("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: ${body.length}\r\n\r\n$body".toByteArray())
                            }
                            "/v4" -> {
                                Thread.sleep(40L)
                                val body = "223.104.63.55\r\n"
                                out.write("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: ${body.length}\r\n\r\n$body".toByteArray())
                            }
                            "/slow" -> {
                                try { Thread.sleep(3500L) } catch (_: InterruptedException) {}
                            }
                        }
                        out.flush()
                    }
                }.start()
            }
        }.apply { isDaemon = true; start() }

        try {
            val base = "http://127.0.0.1:${server.localPort}"
            val client = OkHttpClient()
            val t0 = System.currentTimeMillis()
            val res = PublicIpProber.racePublicIp(
                baseClient = client,
                cellularNetwork = null,
                endpoints = listOf("$base/portal", "$base/cgnat", "$base/v6", "$base/v4", "$base/slow"),
                timeoutMs = 3_000L
            )
            val elapsed = System.currentTimeMillis() - t0
            assertNotNull(res)
            assertEquals("223.104.63.55", res!!.ip)
            assertTrue(res.isIpv4)
            assertTrue("Should return fast without waiting for /slow (elapsed=${elapsed}ms)", elapsed < 1_500L)

            // Fallback to IPv6 when only portal + cgnat + v6 exist
            val v6Fallback = PublicIpProber.racePublicIp(
                baseClient = client,
                cellularNetwork = null,
                endpoints = listOf("$base/portal", "$base/cgnat", "$base/v6"),
                timeoutMs = 2_000L
            )
            assertNotNull(v6Fallback)
            assertFalse(v6Fallback!!.isIpv4)
        } finally {
            running.set(false)
            try { server.close() } catch (_: Exception) {}
            thread.interrupt()
        }
    }
}

package com.mcms.phonemanager.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.InetAddress
import java.net.ServerSocket

class WirelessAdbDiscovererTest {

    @Test
    fun `anti-crosstalk accepts device local IPs and rejects other phones on shared Wi-Fi`() {
        val thisDeviceIps = setOf("192.168.10.50", "fe80::1a2b:3c4d", "127.0.0.1")

        // Same device's Wi-Fi IP -> accepted even when loopback probe refuses (e.g. Wi-Fi-only bind ROM)
        assertTrue(
            WirelessAdbDiscoverer.isLocalEndpoint(
                resolvedHosts = listOf("192.168.10.50"),
                port = 39812,
                localIps = thisDeviceIps,
                localLoopbackProbe = { false }
            )
        )

        // Same device's IPv6 with scope suffix (%wlan0) -> normalized and accepted
        assertTrue(
            WirelessAdbDiscoverer.isLocalEndpoint(
                resolvedHosts = listOf("FE80::1A2B:3C4D%wlan0"),
                port = 39812,
                localIps = thisDeviceIps,
                localLoopbackProbe = { false }
            )
        )

        // Another phone on the same office Wi-Fi (192.168.10.99) -> strictly REJECTED when loopback refuses
        assertFalse(
            WirelessAdbDiscoverer.isLocalEndpoint(
                resolvedHosts = listOf("192.168.10.99"),
                port = 39812,
                localIps = thisDeviceIps,
                localLoopbackProbe = { false }
            )
        )

        // Invalid ports always rejected
        assertFalse(
            WirelessAdbDiscoverer.isLocalEndpoint(
                resolvedHosts = listOf("192.168.10.50"),
                port = 0,
                localIps = thisDeviceIps,
                localLoopbackProbe = { true }
            )
        )
        assertFalse(
            WirelessAdbDiscoverer.isLocalEndpoint(
                resolvedHosts = listOf("192.168.10.50"),
                port = 70000,
                localIps = thisDeviceIps,
                localLoopbackProbe = { true }
            )
        )
    }

    @Test
    fun `anti-crosstalk accepts live loopback TCP listener when mDNS host is empty or unmatched`() {
        ServerSocket(0, 5, InetAddress.getLoopbackAddress()).use { liveLocalServer ->
            val livePort = liveLocalServer.localPort
            assertTrue(
                WirelessAdbDiscoverer.isLocalEndpoint(
                    resolvedHosts = emptyList(),
                    port = livePort,
                    localIps = setOf("192.168.10.50")
                )
            )
        }
    }

    @Test
    fun `selectPreferredLocalHost picks non-loopback local IPv4 over IPv6 or loopback`() {
        val localIps = setOf("192.168.10.50", "fe80::1a2b", "127.0.0.1")
        assertEquals(
            "192.168.10.50",
            WirelessAdbDiscoverer.selectPreferredLocalHost(
                resolvedHosts = listOf("fe80::1a2b%wlan0", "192.168.10.50", "127.0.0.1"),
                localIps = localIps
            )
        )
        assertEquals(
            "127.0.0.1",
            WirelessAdbDiscoverer.selectPreferredLocalHost(
                resolvedHosts = listOf("10.0.0.99"),
                localIps = localIps
            )
        )
    }

    @Test
    fun `expectedServiceName matching prioritizes matching pairing services and suppresses stale ones after match`() {
        assertTrue(WirelessAdbDiscoverer.isExpectedPairingMatch("pm-pair-a1b2c3", "pm-pair-a1b2c3"))
        assertTrue(WirelessAdbDiscoverer.isExpectedPairingMatch("PM-PAIR-A1B2C3 (2)", "pm-pair-a1b2c3"))
        assertFalse(WirelessAdbDiscoverer.isExpectedPairingMatch("adb-other-phone", "pm-pair-a1b2c3"))
        assertFalse(WirelessAdbDiscoverer.isExpectedPairingMatch("adb-any", ""))

        // Before expected match: matching service accepted; non-matching allowed as fallback only while unmatched
        assertTrue(
            WirelessAdbDiscoverer.shouldEmitPairingEndpoint(
                serviceName = "pm-pair-a1b2c3",
                expectedServiceName = "pm-pair-a1b2c3",
                alreadyMatchedExpected = false
            )
        )
        // Once expected serviceName has matched: unrelated pairing service MUST be ignored
        assertFalse(
            WirelessAdbDiscoverer.shouldEmitPairingEndpoint(
                serviceName = "adb-stale-session",
                expectedServiceName = "pm-pair-a1b2c3",
                alreadyMatchedExpected = true
            )
        )
        // Matching service with updated port continues to be emitted
        assertTrue(
            WirelessAdbDiscoverer.shouldEmitPairingEndpoint(
                serviceName = "pm-pair-a1b2c3",
                expectedServiceName = "pm-pair-a1b2c3",
                alreadyMatchedExpected = true
            )
        )
    }

    @Test
    fun `isNumericIpv4 validates strict IPv4 literals and rejects hostnames`() {
        assertTrue(WirelessAdbDiscoverer.isNumericIpv4("192.168.1.25"))
        assertTrue(WirelessAdbDiscoverer.isNumericIpv4("127.0.0.1"))
        assertFalse(WirelessAdbDiscoverer.isNumericIpv4("256.1.1.1"))
        assertFalse(WirelessAdbDiscoverer.isNumericIpv4("example.com"))
        assertFalse(WirelessAdbDiscoverer.isNumericIpv4("fe80::1"))
        assertFalse(WirelessAdbDiscoverer.isNumericIpv4(""))
    }
}

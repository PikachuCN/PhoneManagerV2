package com.mcms.phonemanager.agent.projection

import com.mcms.phonemanager.agent.tunnel.NioProxyEngine
import com.mcms.phonemanager.agent.tunnel.SmuxSession
import com.mcms.phonemanager.agent.tunnel.SmuxStream
import org.json.JSONObject
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.ByteArrayOutputStream
import java.io.File
import java.nio.file.Files

class ProjectionProtocolTest {

    @Test
    fun `computeAlignedVideoSize preserves aspect ratio and 16-pixel alignment across orientations`() {
        // Standard 1080x2400 portrait at 720p -> exact 720x1600
        val p720 = ProjectionProtocol.computeAlignedVideoSize(1080, 2400, 720)
        assertEquals(720, p720.width)
        assertEquals(1600, p720.height)
        assertEquals(0, p720.width % 16)
        assertEquals(0, p720.height % 16)

        // Landscape 2400x1080 at 720p -> exact 1600x720
        val l720 = ProjectionProtocol.computeAlignedVideoSize(2400, 1080, 720)
        assertEquals(1600, l720.width)
        assertEquals(720, l720.height)
        assertEquals(0, l720.width % 16)
        assertEquals(0, l720.height % 16)

        // Standard 1920x1080 landscape at 720p -> exact 1280x720
        val hd = ProjectionProtocol.computeAlignedVideoSize(1920, 1080, 720)
        assertEquals(1280, hd.width)
        assertEquals(720, hd.height)

        // 540p cap on 1080x2400 -> 528x1168 (aligned down to 16, <= 540)
        val p540 = ProjectionProtocol.computeAlignedVideoSize(1080, 2400, 540)
        assertTrue(p540.width <= 540)
        assertEquals(0, p540.width % 16)
        assertEquals(0, p540.height % 16)
        assertEquals(528, p540.width)
        assertEquals(1168, p540.height)

        // 1080p cap on 1080x2400 -> 1072x2384 (16-aligned macroblocks)
        val p1080 = ProjectionProtocol.computeAlignedVideoSize(1080, 2400, 1080)
        assertEquals(1072, p1080.width)
        assertEquals(2384, p1080.height)
        assertEquals(0, p1080.width % 16)
        assertEquals(0, p1080.height % 16)

        // Small screen 720x1280 with 1080p request -> MUST NOT upscale
        val small = ProjectionProtocol.computeAlignedVideoSize(720, 1280, 1080)
        assertEquals(720, small.width)
        assertEquals(1280, small.height)

        // Odd physical screen 1081x2341 -> always even & 16-aligned
        val odd = ProjectionProtocol.computeAlignedVideoSize(1081, 2341, 720)
        assertEquals(0, odd.width % 16)
        assertEquals(0, odd.height % 16)
        assertEquals(0, odd.width % 2)
        assertEquals(0, odd.height % 2)
    }

    @Test
    fun `encodeFramePacket and decodeFramePacket enforce exact big-endian 13-byte wire layout`() {
        val ptsUs = 0x0102_0304_0506_0708L
        val payload = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xE0.toByte(), 0x1E)

        val packet = ProjectionProtocol.encodeFramePacket(
            flags = ProjectionProtocol.FLAG_CONFIG,
            ptsUs = ptsUs,
            payload = payload
        )

        assertEquals(13 + payload.size, packet.size)
        // flags
        assertEquals(0x01.toByte(), packet[0])
        // ptsUs BE (bytes 1..8)
        assertEquals(0x01.toByte(), packet[1])
        assertEquals(0x02.toByte(), packet[2])
        assertEquals(0x03.toByte(), packet[3])
        assertEquals(0x04.toByte(), packet[4])
        assertEquals(0x05.toByte(), packet[5])
        assertEquals(0x06.toByte(), packet[6])
        assertEquals(0x07.toByte(), packet[7])
        assertEquals(0x08.toByte(), packet[8])
        // payloadLen uint32 BE = 8 (bytes 9..12)
        assertEquals(0x00.toByte(), packet[9])
        assertEquals(0x00.toByte(), packet[10])
        assertEquals(0x00.toByte(), packet[11])
        assertEquals(0x08.toByte(), packet[12])

        val decoded = ProjectionProtocol.decodeFramePacket(packet)
        assertEquals(ProjectionProtocol.FLAG_CONFIG, decoded.flags)
        assertEquals(ptsUs, decoded.ptsUs)
        assertArrayEquals(payload, decoded.payload)

        // Verify metadata JSON frame (0x03)
        val metaBytes = ProjectionProtocol.buildMetaPayload(720, 1600, 1080, 2400, 30, 2_000_000)
        val metaPacket = ProjectionProtocol.encodeFramePacket(ProjectionProtocol.FLAG_META, 0L, metaBytes)
        val metaDecoded = ProjectionProtocol.decodeFramePacket(metaPacket)
        assertEquals(ProjectionProtocol.FLAG_META, metaDecoded.flags)
        assertEquals(0L, metaDecoded.ptsUs)
        val metaJson = JSONObject(String(metaDecoded.payload, Charsets.UTF_8))
        assertEquals(720, metaJson.getInt("width"))
        assertEquals(1600, metaJson.getInt("height"))
        assertEquals(1080, metaJson.getInt("screenWidth"))
        assertEquals(2400, metaJson.getInt("screenHeight"))
        assertEquals(30, metaJson.getInt("fps"))
        assertEquals(2_000_000, metaJson.getInt("bitrate"))
    }

    @Test
    fun `smux 0x04 media projection stream delivers header and framed packets end-to-end`() {
        val serverReceived = ByteArrayOutputStream()
        lateinit var server: SmuxSession
        lateinit var client: SmuxSession

        val clientTx = object : SmuxSession.SmuxTransport {
            override fun sendFrame(data: ByteArray): Boolean {
                server.onIncomingBytes(data, 0, data.size)
                return true
            }
            override fun close() {}
        }
        val serverTx = object : SmuxSession.SmuxTransport {
            override fun sendFrame(data: ByteArray): Boolean {
                client.onIncomingBytes(data, 0, data.size)
                return true
            }
            override fun close() {}
        }

        server = SmuxSession(
            transport = serverTx,
            isClient = false,
            onIncomingStream = { st ->
                st.setListener(object : SmuxSession.StreamListener {
                    override fun onData(stream: SmuxStream, data: ByteArray, offset: Int, length: Int) {
                        serverReceived.write(data, offset, length)
                        stream.consume(length)
                    }
                    override fun onRemoteFin(stream: SmuxStream) {}
                })
            }
        )
        client = SmuxSession(transport = clientTx, isClient = true)

        val stream = client.openStream()
        assertEquals(1, stream.id % 2) // Client-initiated odd stream
        stream.writeBlocking(byteArrayOf(NioProxyEngine.STREAM_TYPE_MEDIA_PROJECTION))
        val idrPayload = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x65, 0x11, 0x22)
        val idrPacket = ProjectionProtocol.encodeFramePacket(ProjectionProtocol.FLAG_KEYFRAME, 123_456L, idrPayload)
        assertEquals(idrPacket.size, stream.tryWrite(idrPacket))

        val wire = serverReceived.toByteArray()
        assertEquals(NioProxyEngine.STREAM_TYPE_MEDIA_PROJECTION, wire[0])
        val parsed = ProjectionProtocol.decodeFramePacket(wire.copyOfRange(1, wire.size))
        assertEquals(ProjectionProtocol.FLAG_KEYFRAME, parsed.flags)
        assertEquals(123_456L, parsed.ptsUs)
        assertArrayEquals(idrPayload, parsed.payload)
    }

    @Test
    fun `backpressure gate drops delta frames under congestion and requests IDR upon window recovery`() {
        val gate = ProjectionProtocol.BackpressureGate(minRecoveryWindowBytes = 65_536, idrRequestCooldownMs = 500L)
        val maxBuf = 262_144

        // Initially waiting for keyframe -> delta frame dropped, IDR requested if window healthy
        val d0 = gate.evaluate(ProjectionProtocol.FLAG_DELTA, 4096, availableWindow = 200_000, maxStreamBuffer = maxBuf, nowMs = 1000L)
        assertFalse(d0.send)
        assertTrue(d0.requestIdr)
        assertTrue(gate.waitingForKeyframe)

        // IDR arrives with enough window -> accepted and clears waitingForKeyframe
        val d1 = gate.evaluate(ProjectionProtocol.FLAG_KEYFRAME, 40_000, availableWindow = 200_000, maxStreamBuffer = maxBuf, nowMs = 1050L)
        assertTrue(d1.send)
        assertFalse(gate.waitingForKeyframe)

        // Normal delta frame with enough window -> sent
        val d2 = gate.evaluate(ProjectionProtocol.FLAG_DELTA, 8_000, availableWindow = 100_000, maxStreamBuffer = maxBuf, nowMs = 1083L)
        assertTrue(d2.send)

        // Network congested: window too small for full delta frame -> dropped, enters waitingForKeyframe
        val d3 = gate.evaluate(ProjectionProtocol.FLAG_DELTA, 12_000, availableWindow = 4_000, maxStreamBuffer = maxBuf, nowMs = 1116L)
        assertFalse(d3.send)
        assertTrue(gate.waitingForKeyframe)
        assertEquals(2L, gate.droppedDeltaFrames)

        // Still congested -> next delta dropped without requesting IDR
        val d4 = gate.evaluate(ProjectionProtocol.FLAG_DELTA, 8_000, availableWindow = 8_000, maxStreamBuffer = maxBuf, nowMs = 1700L)
        assertFalse(d4.send)
        assertFalse(d4.requestIdr)

        // Window recovers -> delta still dropped (waiting for IDR), triggers IDR request!
        val d5 = gate.evaluate(ProjectionProtocol.FLAG_DELTA, 8_000, availableWindow = 131_072, maxStreamBuffer = maxBuf, nowMs = 1800L)
        assertFalse(d5.send)
        assertTrue(d5.requestIdr)

        // Cooldown prevents IDR spam on immediate next delta
        val d6 = gate.evaluate(ProjectionProtocol.FLAG_DELTA, 8_000, availableWindow = 131_072, maxStreamBuffer = maxBuf, nowMs = 1900L)
        assertFalse(d6.send)
        assertFalse(d6.requestIdr)

        // New IDR arrives -> resumes streaming cleanly
        val d7 = gate.evaluate(ProjectionProtocol.FLAG_KEYFRAME, 32_000, availableWindow = 131_072, maxStreamBuffer = maxBuf, nowMs = 1950L)
        assertTrue(d7.send)
        assertFalse(gate.waitingForKeyframe)
    }

    @Test
    fun `autoConfirm requires both remoteConfig and request flag to be true`() {
        assertTrue(ProjectionProtocol.shouldEnableAutoConfirm(remoteConfigAutoConfirm = true, requestAutoConfirm = true))
        assertFalse(ProjectionProtocol.shouldEnableAutoConfirm(remoteConfigAutoConfirm = false, requestAutoConfirm = true))
        assertFalse(ProjectionProtocol.shouldEnableAutoConfirm(remoteConfigAutoConfirm = true, requestAutoConfirm = false))
        assertFalse(ProjectionProtocol.shouldEnableAutoConfirm(remoteConfigAutoConfirm = false, requestAutoConfirm = false))
    }

    @Test
    fun `spec parsers clamp ranges and accept both bitrate bps and bitrateKbps`() {
        val rec1 = ProjectionProtocol.parseRecordSpec(
            JSONObject()
                .put("recordingUid", "rec_001")
                .put("durationSec", 999)
                .put("maxWidth", 2000)
                .put("maxFps", 60)
                .put("bitrateKbps", 3000)
                .put("autoConfirm", false)
        )
        assertNotNull(rec1)
        assertEquals("rec_001", rec1!!.recordingUid)
        assertEquals(ProjectionProtocol.MAX_RECORDING_DURATION_SEC, rec1.durationSec)
        assertEquals(1080, rec1.maxWidth)
        assertEquals(30, rec1.maxFps)
        assertEquals(3_000_000, rec1.bitrateBps)
        assertFalse(rec1.autoConfirm)

        // Missing recordingUid rejected
        assertNull(ProjectionProtocol.parseRecordSpec(JSONObject().put("durationSec", 30)))

        val stream = ProjectionProtocol.parseStreamSpec(
            JSONObject().put("maxWidth", 720).put("maxFps", 30).put("bitrate", 2_000_000)
        )
        assertEquals(720, stream.maxWidth)
        assertEquals(30, stream.maxFps)
        assertEquals(2_000_000, stream.bitrateBps)
        assertTrue(stream.autoConfirm)
    }

    @Test
    fun `autoConfirmMatcher strictly validates trusted packages and handles Android 14-15 3-state dialog`() {
        // Trusted vs untrusted packages
        assertTrue(ProjectionAutoConfirmMatcher.isTrustedProjectionPackage("com.android.systemui"))
        assertTrue(ProjectionAutoConfirmMatcher.isTrustedProjectionPackage("com.google.android.permissioncontroller"))
        assertTrue(ProjectionAutoConfirmMatcher.isTrustedProjectionPackage("com.miui.securitycenter"))
        assertFalse(ProjectionAutoConfirmMatcher.isTrustedProjectionPackage("com.tencent.mm"))
        assertFalse(ProjectionAutoConfirmMatcher.isTrustedProjectionPackage("com.evil.overlay"))
        assertFalse(ProjectionAutoConfirmMatcher.isTrustedProjectionPackage(null))

        // Negative guard
        assertFalse(ProjectionAutoConfirmMatcher.isPositiveConfirmCandidate("android:id/button2", "取消"))
        assertFalse(ProjectionAutoConfirmMatcher.isPositiveConfirmCandidate("android:id/button1", "Cancel"))
        assertFalse(ProjectionAutoConfirmMatcher.isPositiveConfirmCandidate("android:id/button1", "拒绝"))
        assertFalse(ProjectionAutoConfirmMatcher.isPositiveConfirmCandidate("android:id/button1", "下一步"))

        // State 1 (Android 14/15): Spinner collapsed showing "单个应用" -> MUST open spinner, NEVER click confirm
        val state1 = ProjectionAutoConfirmMatcher.decideDialogAction(
            listOf(
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(0, null, "共享或录制应用？", null, false, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(1, "com.android.systemui:id/screen_share_mode_spinner", "单个应用", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button2", "取消", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(3, "android:id/button1", "开始", null, true, true)
            )
        )
        assertEquals(ProjectionAutoConfirmMatcher.ActionKind.OPEN_SPINNER, state1.kind)
        assertEquals(1, state1.targetIndex)

        // State 2 (Android 14/15): Dropdown open showing both "A single app" and "Entire screen" -> select Entire screen
        val state2 = ProjectionAutoConfirmMatcher.decideDialogAction(
            listOf(
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(0, null, "A single app", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(1, null, "Entire screen", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "Start", null, true, true)
            )
        )
        assertEquals(ProjectionAutoConfirmMatcher.ActionKind.SELECT_ENTIRE_SCREEN, state2.kind)
        assertEquals(1, state2.targetIndex)

        // State 3 (Android 14/15 after switching to Entire screen): click positive confirm button
        val state3 = ProjectionAutoConfirmMatcher.decideDialogAction(
            listOf(
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(0, "com.android.systemui:id/screen_share_mode_spinner", "整个屏幕", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button2", "取消", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "立即开始", null, true, true)
            )
        )
        assertEquals(ProjectionAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, state3.kind)
        assertEquals(2, state3.targetIndex)

        // Classic Android 8-13 dialog (no spinner)
        val classic = ProjectionAutoConfirmMatcher.decideDialogAction(
            listOf(
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(0, null, "Start recording or casting?", null, false, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button2", "Cancel", null, true, true),
                ProjectionAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "Start now", null, true, true)
            )
        )
        assertEquals(ProjectionAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, classic.kind)
        assertEquals(2, classic.targetIndex)
    }

    @Test
    fun `cleanupOrphanRecordingsInDir removes stale and empty files while preserving recent active files`() {
        val tempDir = Files.createTempDirectory("pm_rec_cleanup_test").toFile()
        try {
            val nowMs = 1_700_000_000_000L
            val staleFile = File(tempDir, "stale.mp4").apply {
                writeBytes(byteArrayOf(1, 2, 3, 4))
                setLastModified(nowMs - 31 * 60_000L)
            }
            val emptyFile = File(tempDir, "empty.mp4").apply {
                writeBytes(ByteArray(0))
                setLastModified(nowMs - 5_000L)
            }
            val recentFile = File(tempDir, "recent.mp4").apply {
                writeBytes(byteArrayOf(1, 2, 3, 4))
                setLastModified(nowMs - 5 * 60_000L)
            }

            val removed = RecordingUploader.cleanupOrphanRecordingsInDir(
                dir = tempDir,
                nowMs = nowMs,
                maxAgeMs = ProjectionProtocol.ORPHAN_RECORDING_MAX_AGE_MS
            )
            assertEquals(2, removed)
            assertFalse(staleFile.exists())
            assertFalse(emptyFile.exists())
            assertTrue(recentFile.exists())
        } finally {
            tempDir.deleteRecursively()
        }
    }
}

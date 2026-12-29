package com.mcms.phonemanager.agent.core

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.atomic.AtomicLong

class LockedScreenPolicyTest {

    @Test
    fun `blank null and malformed JSON safely fall back to backward-compatible defaults`() {
        val expected = LockedScreenPolicy(
            preset = LockedScreenPolicy.PRESET_STANDARD_PROFILE,
            headerTitleTemplate = "",
            headerSubtitleTemplate = "",
            showAssetCode = true,
            showOnlineStatus = true,
            showModeBadge = false,
            showServerInfo = false,
            noticeEnabled = false,
            noticeTitle = "",
            noticeBodyTemplate = "",
            noticeTone = LockedScreenPolicy.TONE_INFO,
            showProfileCard = true,
            showProfileOwner = true,
            showProfileWechat = true,
            showProfileGroup = true,
            showProfileProxyPort = true,
            showProfilePhoneNumber = false,
            showProfileRemark = true,
            showProfileCustomFields = true,
            showOtaBanner = true,
            showTrafficCard = false,
            showTelemetryCard = false,
            showHealthCard = false,
            showFooterVersion = true,
            showFooterUnlockButton = true
        )

        assertEquals(expected, LockedScreenPolicy.parse(null))
        assertEquals(expected, LockedScreenPolicy.parse(""))
        assertEquals(expected, LockedScreenPolicy.parse("   \n\t "))
        assertEquals(expected, LockedScreenPolicy.parse("{broken json"))
        assertEquals(expected, LockedScreenPolicy.parse("[1, 2, 3]"))
        assertEquals(expected, LockedScreenPolicy.parse("{}"))
    }

    @Test
    fun `parses complete schema with every field and normalizes notice tones`() {
        val raw = """
            {
              "preset": "minimal_stealth",
              "header": {
                "titleTemplate": "企业终端托管服务",
                "subtitleTemplate": "{groupName} · {assetCode}",
                "showAssetCode": false,
                "showOnlineStatus": false,
                "showModeBadge": true,
                "showServerInfo": true
              },
              "notice": {
                "enabled": true,
                "title": "设备使用说明",
                "bodyTemplate": "归属：{ownerName}\n请勿私自卸载受管服务。",
                "tone": "WARN"
              },
              "profile": {
                "enabled": false,
                "showOwner": false,
                "showWechat": false,
                "showGroup": false,
                "showProxyPort": false,
                "showPhoneNumber": true,
                "showRemark": false,
                "showCustomFields": false
              },
              "sections": {
                "showOtaBanner": false,
                "showTrafficCard": true,
                "showTelemetryCard": true,
                "showHealthCard": true
              },
              "footer": {
                "showVersion": false,
                "showUnlockButton": false
              }
            }
        """.trimIndent()

        val parsed = LockedScreenPolicy.parse(raw)
        assertEquals("minimal_stealth", parsed.preset)
        assertEquals("企业终端托管服务", parsed.headerTitleTemplate)
        assertEquals("{groupName} · {assetCode}", parsed.headerSubtitleTemplate)
        assertFalse(parsed.showAssetCode)
        assertFalse(parsed.showOnlineStatus)
        assertTrue(parsed.showModeBadge)
        assertTrue(parsed.showServerInfo)

        assertTrue(parsed.noticeEnabled)
        assertEquals("设备使用说明", parsed.noticeTitle)
        assertEquals("归属：{ownerName}\n请勿私自卸载受管服务。", parsed.noticeBodyTemplate)
        assertEquals(LockedScreenPolicy.TONE_WARN, parsed.noticeTone)

        assertFalse(parsed.showProfileCard)
        assertFalse(parsed.showProfileOwner)
        assertFalse(parsed.showProfileWechat)
        assertFalse(parsed.showProfileGroup)
        assertFalse(parsed.showProfileProxyPort)
        assertTrue(parsed.showProfilePhoneNumber)
        assertFalse(parsed.showProfileRemark)
        assertFalse(parsed.showProfileCustomFields)

        assertFalse(parsed.showOtaBanner)
        assertTrue(parsed.showTrafficCard)
        assertTrue(parsed.showTelemetryCard)
        assertTrue(parsed.showHealthCard)

        assertFalse(parsed.showFooterVersion)
        assertFalse(parsed.showFooterUnlockButton)

        // Tone normalization checks
        assertEquals("info", LockedScreenPolicy.normalizeTone(null))
        assertEquals("info", LockedScreenPolicy.normalizeTone("unknown"))
        assertEquals("warn", LockedScreenPolicy.normalizeTone(" Warn "))
        assertEquals("danger", LockedScreenPolicy.normalizeTone("DANGER"))
        assertEquals("neutral", LockedScreenPolicy.normalizeTone("neutral"))
    }

    @Test
    fun `partial JSON and explicit nulls preserve defaults for omitted fields`() {
        val partial = JSONObject().apply {
            put("preset", "staff_self_check")
            put("header", JSONObject().put("titleTemplate", JSONObject.NULL))
            put("notice", JSONObject().put("enabled", true).put("tone", "invalid_tone"))
            put("sections", JSONObject().put("showTrafficCard", true).put("showHealthCard", true))
        }.toString()

        val parsed = LockedScreenPolicy.parse(partial)
        assertEquals("staff_self_check", parsed.preset)
        assertEquals("", parsed.headerTitleTemplate)
        assertTrue(parsed.showAssetCode)
        assertTrue(parsed.showOnlineStatus)
        assertFalse(parsed.showModeBadge)
        assertTrue(parsed.noticeEnabled)
        assertEquals("info", parsed.noticeTone)
        assertTrue(parsed.showProfileCard)
        assertTrue(parsed.showOtaBanner)
        assertTrue(parsed.showTrafficCard)
        assertFalse(parsed.showTelemetryCard)
        assertTrue(parsed.showHealthCard)
        assertTrue(parsed.showFooterVersion)
        assertTrue(parsed.showFooterUnlockButton)
    }

    @Test
    fun `HiddenUnlockTapCounter triggers on 5 rapid taps within window and resets cleanly`() {
        val clock = AtomicLong(10_000L)
        val counter = HiddenUnlockTapCounter(requiredTaps = 5, windowMs = 2_500L) { clock.get() }

        assertFalse(counter.onTap())
        assertEquals(1, counter.currentCount())

        clock.addAndGet(500L)
        assertFalse(counter.onTap())
        clock.addAndGet(500L)
        assertFalse(counter.onTap())
        clock.addAndGet(500L)
        assertFalse(counter.onTap())
        assertEquals(4, counter.currentCount())

        // 5th tap at exactly 2500ms from first tap triggers unlock and resets count
        clock.addAndGet(1_000L)
        assertTrue(counter.onTap())
        assertEquals(0, counter.currentCount())

        // Subsequent tap starts cleanly at count = 1
        clock.addAndGet(100L)
        assertFalse(counter.onTap())
        assertEquals(1, counter.currentCount())
    }

    @Test
    fun `HiddenUnlockTapCounter expires old taps after timeout window and handles reset or clock rewind`() {
        val clock = AtomicLong(50_000L)
        val counter = HiddenUnlockTapCounter(requiredTaps = 5, windowMs = 2_500L) { clock.get() }

        // 4 taps at t=50000, 50200, 50400, 50600
        repeat(4) {
            assertFalse(counter.onTap())
            clock.addAndGet(200L)
        }
        assertEquals(4, counter.currentCount())

        // Pause beyond 2500ms after last tap -> all previous taps expire
        clock.addAndGet(3_000L)
        assertFalse(counter.onTap())
        assertEquals(1, counter.currentCount())

        // 4 more rapid taps trigger unlock
        repeat(3) {
            clock.addAndGet(150L)
            assertFalse(counter.onTap())
        }
        clock.addAndGet(150L)
        assertTrue(counter.onTap())
        assertEquals(0, counter.currentCount())

        // Taps spread > 2500ms (t=0, +700, +1400, +2100, +2800) must NOT trigger on 5th tap
        clock.set(100_000L)
        assertFalse(counter.onTap())
        clock.addAndGet(700L); assertFalse(counter.onTap())
        clock.addAndGet(700L); assertFalse(counter.onTap())
        clock.addAndGet(700L); assertFalse(counter.onTap())
        clock.addAndGet(700L); assertFalse(counter.onTap()) // 100000 expired (delta 2800 > 2500)
        assertEquals(4, counter.currentCount())

        // Manual reset clears counter
        counter.reset()
        assertEquals(0, counter.currentCount())

        // Clock rewind resets safely
        clock.set(200_000L)
        assertFalse(counter.onTap())
        clock.set(199_000L)
        assertFalse(counter.onTap())
        assertEquals(1, counter.currentCount())
    }

    @Test
    fun `renderMultiline renders enterprise notice lines dropping empty placeholder lines while preserving paragraph breaks`() {
        val data = NotificationTemplateRenderer.ContextData(
            ownerName = "王小明",
            assetCode = "PM-088",
            groupName = "华东外呼组",
            phoneNumber = "",
            remark = ""
        )

        val tpl = """
            本机为公司业务专机，归属：{ownerName}（{assetCode}）
            {phoneNumber}
            {remark}

            请勿私自卸载受管服务或拔出 SIM 卡，故障请联系 IT 支持。
        """.trimIndent()

        val rendered = NotificationTemplateRenderer.renderMultiline(tpl, data)
        assertEquals(
            "本机为公司业务专机，归属：王小明（PM-088）\n\n请勿私自卸载受管服务或拔出 SIM 卡，故障请联系 IT 支持。",
            rendered
        )

        // When assetCode is also empty, brackets collapse cleanly inside the line
        val noAsset = NotificationTemplateRenderer.renderMultiline(
            "本机为公司业务专机，归属：{ownerName}（{assetCode}）\r\n联系分组：{groupName}",
            data.copy(assetCode = "")
        )
        assertEquals(
            "本机为公司业务专机，归属：王小明\n联系分组：华东外呼组",
            noAsset
        )

        // All lines empty falls back cleanly
        assertEquals(
            "默认公告",
            NotificationTemplateRenderer.renderMultiline("{phoneNumber}\n{remark}", data, fallback = "默认公告")
        )
    }
}

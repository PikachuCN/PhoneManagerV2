package com.mcms.phonemanager.agent.core

import android.content.pm.PackageInstaller
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NotificationTemplateRendererTest {

    @Test
    fun `renders default templates and all supported placeholders accurately`() {
        val ctx = NotificationTemplateRenderer.ContextData(
            deviceName = "Pixel-9a",
            assetCode = "PM-001",
            groupName = "华东直播组",
            mode = "企业专机",
            status = "在线",
            network = "4G/5G就绪",
            publicIp = "223.104.63.18",
            version = "v2.1.0"
        )

        val defaultRendered = NotificationTemplateRenderer.renderNotification(
            titleTemplate = null,
            bodyTemplate = null,
            channelName = null,
            data = ctx,
            enrolled = true
        )
        assertEquals("PhoneManager 企业托管服务", defaultRendered.channelName)
        assertEquals("PhoneManager · 企业专机", defaultRendered.title)
        assertEquals("在线 · 4G/5G就绪", defaultRendered.body)

        val customRendered = NotificationTemplateRenderer.renderNotification(
            titleTemplate = "星河传媒 · {groupName} · {deviceName} ({assetCode})",
            bodyTemplate = "{status} - {network} | {publicIp} · {version}",
            channelName = "星河终端托管",
            data = ctx,
            enrolled = true
        )
        assertEquals("星河终端托管", customRendered.channelName)
        assertEquals("星河传媒 · 华东直播组 · Pixel-9a (PM-001)", customRendered.title)
        assertEquals("在线 - 4G/5G就绪 | 223.104.63.18 · v2.1.0", customRendered.body)
    }

    @Test
    fun `collapses redundant separators and brackets when optional fields are empty without harming value punctuation`() {
        val noAssetCtx = NotificationTemplateRenderer.ContextData(
            deviceName = "Pixel-9a",
            assetCode = "",
            groupName = "华东组",
            mode = "标准模式",
            status = "在线",
            network = "4G/5G就绪",
            publicIp = "",
            version = "v2.1.0"
        )

        // Trailing separator removal
        assertEquals(
            "华东组 · Pixel-9a",
            NotificationTemplateRenderer.render("{groupName} · {deviceName} · {assetCode}", noAssetCtx)
        )
        // Middle separator collapsing
        assertEquals(
            "华东组 · Pixel-9a",
            NotificationTemplateRenderer.render("{groupName} · {assetCode} · {deviceName}", noAssetCtx)
        )
        // Mixed separators collapsing (dash + pipe) while preserving hyphen in Pixel-9a and slash in 4G/5G
        assertEquals(
            "在线 - 4G/5G就绪",
            NotificationTemplateRenderer.render("{status} - {publicIp} | {network}", noAssetCtx)
        )
        // Empty brackets removed cleanly
        assertEquals(
            "Pixel-9a",
            NotificationTemplateRenderer.render("{deviceName} ({assetCode})", noAssetCtx)
        )

        // Leading empty fields removed cleanly
        val noGroupCtx = noAssetCtx.copy(groupName = "", assetCode = "PM-088")
        assertEquals(
            "Pixel-9a · PM-088",
            NotificationTemplateRenderer.render("{groupName} · {deviceName} · {assetCode}", noGroupCtx)
        )
        assertEquals(
            "Pixel-9a",
            NotificationTemplateRenderer.render("[{groupName}] {deviceName}", noGroupCtx)
        )

        // Multiple consecutive empty placeholders collapsed
        val sparseCtx = NotificationTemplateRenderer.ContextData(
            status = "在线",
            network = "4G/5G就绪"
        )
        assertEquals(
            "在线 · 4G/5G就绪",
            NotificationTemplateRenderer.render("{groupName} - {assetCode} | {publicIp} · {status} · {network}", sparseCtx)
        )

        // All placeholders empty safely falls back to non-blank default
        val emptyOnly = NotificationTemplateRenderer.renderNotification(
            titleTemplate = "{groupName} · {assetCode}",
            bodyTemplate = "{publicIp}",
            channelName = "   ",
            data = sparseCtx.copy(mode = "标准模式"),
            enrolled = true
        )
        assertEquals("PhoneManager 企业托管服务", emptyOnly.channelName)
        assertEquals("PhoneManager · 标准模式", emptyOnly.title)
        assertEquals("在线 · 4G/5G就绪", emptyOnly.body)
    }

    @Test
    fun `renders unbound state cleanly for default and custom templates`() {
        val unboundCtx = NotificationTemplateRenderer.ContextData(
            deviceName = "Google Pixel 9a",
            assetCode = "",
            groupName = "",
            mode = "标准模式",
            status = "重连中",
            network = "无移动网络"
        )

        val defaultUnbound = NotificationTemplateRenderer.renderNotification(
            titleTemplate = NotificationTemplateRenderer.DEFAULT_TITLE_TEMPLATE,
            bodyTemplate = NotificationTemplateRenderer.DEFAULT_BODY_TEMPLATE,
            channelName = NotificationTemplateRenderer.DEFAULT_CHANNEL_NAME,
            data = unboundCtx,
            enrolled = false
        )
        assertEquals("PhoneManager · 标准模式", defaultUnbound.title)
        assertEquals("未绑定 · 请打开客户端完成配置", defaultUnbound.body)

        val customUnbound = NotificationTemplateRenderer.renderNotification(
            titleTemplate = "{groupName} · {deviceName}",
            bodyTemplate = "{groupName} · {status} · {network}",
            channelName = "企业专机",
            data = unboundCtx,
            enrolled = false
        )
        assertEquals("企业专机", customUnbound.channelName)
        assertEquals("Google Pixel 9a", customUnbound.title)
        assertEquals("未绑定 · 请打开客户端完成配置", customUnbound.body)
    }

    @Test
    fun `isSameOrigin enforces strict scheme host port matching to isolate device credentials`() {
        val server = "https://pm.company.com"
        assertTrue(OtaUpgradeManager.isSameOrigin("https://pm.company.com/api/v1/agent/apk-download/12", server))
        assertTrue(OtaUpgradeManager.isSameOrigin("https://PM.COMPANY.COM:443/api/v1/agent/apk-download/12", server))

        // Different scheme, port, or third-party cloud storage must NOT receive device credentials
        assertFalse(OtaUpgradeManager.isSameOrigin("http://pm.company.com/api/v1/agent/apk-download/12", server))
        assertFalse(OtaUpgradeManager.isSameOrigin("https://pm.company.com:8443/api/v1/agent/apk-download/12", server))
        assertFalse(OtaUpgradeManager.isSameOrigin("https://pub-abc123.r2.dev/phonemanager/apks/v2.apk", server))
        assertFalse(OtaUpgradeManager.isSameOrigin("https://bucket.oss-cn-hangzhou.aliyuncs.com/apks/v2.apk", server))
        assertFalse(OtaUpgradeManager.isSameOrigin("https://pm.company.com.evil.net/a.apk", server))
        assertFalse(OtaUpgradeManager.isSameOrigin("", server))

        // Custom HTTP port normalization
        val lanServer = "http://192.168.10.50:5000/"
        assertTrue(OtaUpgradeManager.isSameOrigin("http://192.168.10.50:5000/api/v1/agent/apk-download/5", lanServer))
        assertFalse(OtaUpgradeManager.isSameOrigin("http://192.168.10.50/api/v1/agent/apk-download/5", lanServer))
        assertTrue(OtaUpgradeManager.isSameOrigin("http://192.168.10.50:80/a.apk", "http://192.168.10.50"))
    }

    @Test
    fun `resolveDownloadCandidates prioritizes cloud URL and guarantees local server fallback`() {
        // 1. Cloud URL without explicit fallback -> automatically appends connected local server URL
        val c1 = OtaUpgradeManager.resolveDownloadCandidates(
            primaryUrl = "https://cdn.r2.dev/phonemanager/apks/agent-v2.1.0.apk",
            fallbackUrl = "",
            releaseId = 42L,
            serverUrl = "http://192.168.1.50:5000"
        )
        assertEquals(
            listOf(
                "https://cdn.r2.dev/phonemanager/apks/agent-v2.1.0.apk",
                "http://192.168.1.50:5000/api/v1/agent/apk-download/42"
            ),
            c1
        )

        // 2. Cloud URL with same fallback as primary -> deduplicated + local server fallback appended
        val c2 = OtaUpgradeManager.resolveDownloadCandidates(
            primaryUrl = "https://cdn.r2.dev/agent.apk",
            fallbackUrl = "https://cdn.r2.dev/agent.apk",
            releaseId = 42L,
            serverUrl = "https://pm.company.com/"
        )
        assertEquals(
            listOf(
                "https://cdn.r2.dev/agent.apk",
                "https://pm.company.com/api/v1/agent/apk-download/42"
            ),
            c2
        )

        // 3. Cloud primary + external fallback + LAN connected server -> 3 ordered unique candidates
        val c3 = OtaUpgradeManager.resolveDownloadCandidates(
            primaryUrl = "https://oss.example.com/agent.apk",
            fallbackUrl = "https://wan.company.com/api/v1/agent/apk-download/7",
            releaseId = 7L,
            serverUrl = "http://10.0.0.8:5000"
        )
        assertEquals(
            listOf(
                "https://oss.example.com/agent.apk",
                "https://wan.company.com/api/v1/agent/apk-download/7",
                "http://10.0.0.8:5000/api/v1/agent/apk-download/7"
            ),
            c3
        )

        // 4. Already pointing to local server download endpoint -> single deduplicated candidate
        val c4 = OtaUpgradeManager.resolveDownloadCandidates(
            primaryUrl = "/api/v1/agent/apk-download/9",
            fallbackUrl = "http://192.168.1.50:5000/api/v1/agent/apk-download/9",
            releaseId = 9L,
            serverUrl = "http://192.168.1.50:5000"
        )
        assertEquals(
            listOf("http://192.168.1.50:5000/api/v1/agent/apk-download/9"),
            c4
        )
    }

    @Test
    fun `buildLatestApkUrl omits blank channel so server resolves device assigned channel`() {
        assertEquals(
            "https://pm.company.com/api/v1/agent/latest-apk?abi=arm64-v8a&currentVersionCode=20000",
            OtaUpgradeManager.buildLatestApkUrl("https://pm.company.com/", "", "arm64-v8a", 20000)
        )
        assertEquals(
            "https://pm.company.com/api/v1/agent/latest-apk?channel=beta&abi=arm64-v8a&currentVersionCode=20000",
            OtaUpgradeManager.buildLatestApkUrl("https://pm.company.com", "beta", "arm64-v8a", 20000)
        )
    }

    @Test
    fun `signing certificate compatibility and PackageInstaller error translation`() {
        assertTrue(OtaUpgradeManager.areSigningCertsCompatible(setOf("aaa"), setOf("aaa")))
        assertFalse(OtaUpgradeManager.areSigningCertsCompatible(setOf("aaa"), setOf("bbb")))
        // v3 key rotation compatibility (old cert present in archive signing history)
        assertTrue(
            OtaUpgradeManager.areSigningCertsCompatible(
                installedCurrent = setOf("old_cert"),
                archiveCurrent = setOf("new_cert"),
                archiveHistory = setOf("old_cert", "new_cert")
            )
        )

        assertEquals(
            OtaUpgradeManager.SIGNATURE_CONFLICT_MESSAGE,
            OtaUpgradeManager.translateInstallFailure(
                PackageInstaller.STATUS_FAILURE_CONFLICT,
                "INSTALL_FAILED_UPDATE_INCOMPATIBLE: Existing package signatures do not match"
            )
        )
        assertTrue(
            OtaUpgradeManager.translateInstallFailure(PackageInstaller.STATUS_FAILURE_STORAGE, "No space")
                .contains("存储空间不足")
        )
        assertTrue(
            OtaUpgradeManager.translateInstallFailure(PackageInstaller.STATUS_FAILURE_ABORTED, "User cancelled")
                .contains("安装已取消")
        )
        assertTrue(
            OtaUpgradeManager.translateInstallFailure(PackageInstaller.STATUS_FAILURE_INCOMPATIBLE, "ABI mismatch")
                .contains("设备不兼容")
        )
        assertTrue(
            OtaUpgradeManager.translateInstallFailure(PackageInstaller.STATUS_FAILURE_INVALID, "Bad APK")
                .contains("安装包无效或损坏")
        )
    }

    @Test
    fun `renders ownerName wechatAccount and todayTraffic placeholders with smart separator collapsing`() {
        val fullCtx = NotificationTemplateRenderer.ContextData(
            deviceName = "小米14",
            assetCode = "SJ-001",
            groupName = "华南业务组",
            mode = "企业专机",
            status = "在线",
            network = "4G/5G就绪",
            ownerName = "张三",
            wechatAccount = "wx_sales_01",
            todayTraffic = "42.5 MB"
        )
        assertEquals(
            "SJ-001 · 张三 · wx_sales_01",
            NotificationTemplateRenderer.render("{assetCode} · {ownerName} · {wechatAccount}", fullCtx)
        )
        assertEquals(
            "在线 · 今日 42.5 MB · 4G/5G就绪",
            NotificationTemplateRenderer.render("{status} · 今日 {todayTraffic} · {network}", fullCtx)
        )

        // Missing ownerName / wechatAccount collapses cleanly without stray separators
        val partialCtx = fullCtx.copy(ownerName = "", wechatAccount = "")
        assertEquals(
            "SJ-001 · 42.5 MB",
            NotificationTemplateRenderer.render("{assetCode} · {ownerName} · {wechatAccount} · {todayTraffic}", partialCtx)
        )
    }

    @Test
    fun `renders subTextTemplate phoneNumber remark and renderMultiline accurately`() {
        val ctx = NotificationTemplateRenderer.ContextData(
            deviceName = "业务机-08",
            assetCode = "PM-008",
            groupName = "华北直播组",
            mode = "企业专机",
            status = "在线",
            network = "4G/5G就绪",
            ownerName = "赵六",
            phoneNumber = "13900139000",
            remark = "双卡主力机"
        )

        val rendered = NotificationTemplateRenderer.renderNotification(
            titleTemplate = "{deviceName} · {phoneNumber}",
            bodyTemplate = "{status} · {remark}",
            channelName = "企业托管通道",
            data = ctx,
            enrolled = true,
            subTextTemplate = "{groupName} · {assetCode}"
        )
        assertEquals("企业托管通道", rendered.channelName)
        assertEquals("业务机-08 · 13900139000", rendered.title)
        assertEquals("在线 · 双卡主力机", rendered.body)
        assertEquals("华北直播组 · PM-008", rendered.subText)

        // Null or all-empty subTextTemplate yields empty string without fallback noise
        val emptySub = NotificationTemplateRenderer.renderNotification(
            titleTemplate = "{deviceName}",
            bodyTemplate = "{status}",
            channelName = null,
            data = ctx.copy(phoneNumber = "", remark = ""),
            subTextTemplate = "{phoneNumber} · {remark}"
        )
        assertEquals("", emptySub.subText)

        // Missing phoneNumber / remark collapses separators cleanly
        assertEquals(
            "业务机-08",
            NotificationTemplateRenderer.render("{deviceName} · {phoneNumber} · {remark}", ctx.copy(phoneNumber = "", remark = ""))
        )

        // Multiline preserves blank separators and collapses consecutive blank lines
        val multi = NotificationTemplateRenderer.renderMultiline(
            "负责人：{ownerName}\n\n{phoneNumber}\n\n备注：{remark}",
            ctx.copy(phoneNumber = "")
        )
        assertEquals("负责人：赵六\n\n备注：双卡主力机", multi)
    }
}

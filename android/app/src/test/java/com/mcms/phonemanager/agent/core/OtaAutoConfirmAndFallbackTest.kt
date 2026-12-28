package com.mcms.phonemanager.agent.core

import android.content.pm.PackageInstaller
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OtaAutoConfirmAndFallbackTest {

    private val agentPkg = "com.mcms.phonemanager.agent"

    @Test
    fun `dual-layer package classification separates dedicated installers security gatekeepers and untrusted apps`() {
        val dedicatedSamples = listOf(
            "com.android.packageinstaller",
            "com.google.android.packageinstaller",
            "com.miui.packageinstaller",
            "com.oplus.appdetail",
            "com.coloros.appdetail",
            "com.vivo.appfilter",
            "com.bbk.appstore",
            "com.huawei.appmarket",
            "com.hihonor.appmarket",
            "com.samsung.android.packageinstaller"
        )
        for (pkg in dedicatedSamples) {
            assertTrue("Expected dedicated installer: $pkg", OtaAutoConfirmMatcher.isDedicatedInstallerPackage(pkg))
            assertFalse("Should not be gatekeeper: $pkg", OtaAutoConfirmMatcher.isSecurityGatekeeperPackage(pkg))
            assertTrue("Expected supported: $pkg", OtaAutoConfirmMatcher.isSupportedPackage(pkg))
        }

        val gatekeeperSamples = listOf(
            "com.miui.securitycenter",
            "com.lbe.security.miui",
            "com.android.permissioncontroller",
            "com.google.android.permissioncontroller",
            "com.oplus.safecenter",
            "com.coloros.safecenter",
            "com.oplus.securitypermission",
            "com.coloros.securitypermission",
            "com.vivo.permissionmanager",
            "com.vivo.secime.service",
            "com.huawei.systemmanager",
            "com.hihonor.systemmanager"
        )
        for (pkg in gatekeeperSamples) {
            assertTrue("Expected gatekeeper: $pkg", OtaAutoConfirmMatcher.isSecurityGatekeeperPackage(pkg))
            assertFalse("Should not be dedicated: $pkg", OtaAutoConfirmMatcher.isDedicatedInstallerPackage(pkg))
            assertTrue("Expected supported: $pkg", OtaAutoConfirmMatcher.isSupportedPackage(pkg))
        }

        val untrustedSamples = listOf(null, "", "com.tencent.mm", "com.android.settings", "com.evil.installer")
        for (pkg in untrustedSamples) {
            assertFalse("Expected untrusted: $pkg", OtaAutoConfirmMatcher.isSupportedPackage(pkg))
        }
    }

    @Test
    fun `stripCountdownSuffix cleanly removes MIUI HyperOS ColorOS and English countdown suffixes`() {
        assertEquals("允许", OtaAutoConfirmMatcher.stripCountdownSuffix("允许 (9s)"))
        assertEquals("允许", OtaAutoConfirmMatcher.stripCountdownSuffix("允许(10s)"))
        assertEquals("继续安装", OtaAutoConfirmMatcher.stripCountdownSuffix("继续安装(5秒)"))
        assertEquals("继续安装", OtaAutoConfirmMatcher.stripCountdownSuffix("继续安装（10秒）"))
        assertEquals("继续安装", OtaAutoConfirmMatcher.stripCountdownSuffix("继续安装 (3)"))
        assertEquals("立即更新", OtaAutoConfirmMatcher.stripCountdownSuffix("立即更新 5秒"))
        assertEquals("Allow", OtaAutoConfirmMatcher.stripCountdownSuffix("Allow (8s)"))
        assertEquals("Install", OtaAutoConfirmMatcher.stripCountdownSuffix("Install (5 sec)"))
        assertEquals("允许", OtaAutoConfirmMatcher.stripCountdownSuffix("(9s) 允许"))
        assertEquals("", OtaAutoConfirmMatcher.stripCountdownSuffix("10秒"))
    }

    @Test
    fun `MIUI and HyperOS 10-second countdown gatekeeper dialog clicks allow once enabled`() {
        // Button still enabled with 9s countdown -> strips "(9s)" and clicks "允许"
        val enabledDialog = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, "com.lbe.security.miui:id/title", "PhoneManager 正在申请安装未知应用", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button2", "拒绝", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "允许 (9s)", null, className = "android.widget.Button", clickable = true, enabled = true)
        )
        val d1 = OtaAutoConfirmMatcher.decideAction("com.lbe.security.miui", agentPkg, enabledDialog)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, d1.kind)
        assertEquals(2, d1.targetIndex)

        // Button disabled during countdown -> MUST return NONE until enabled
        val disabledDialog = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "风险提示：继续安装未知来源应用可能存在风险", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button2", "取消", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "确定 (7s)", null, className = "android.widget.Button", clickable = true, enabled = false)
        )
        val d2 = OtaAutoConfirmMatcher.decideAction("com.miui.securitycenter", agentPkg, disabledDialog)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.NONE, d2.kind)
    }

    @Test
    fun `two-stage risk checkbox takes priority over confirm button and unlocks install`() {
        // Stage 1: risk checkbox unchecked -> MUST check risk agreement first (even if confirm button exists)
        val stage1Nodes = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "安全风险提示：该应用未通过应用市场检测", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.huawei.appmarket:id/cb_risk", "已了解此应用存在风险，仍要安装", null, className = "android.widget.CheckBox", clickable = true, checkable = true, checked = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "com.huawei.appmarket:id/btn_store", "前往应用市场安全安装", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(3, "com.huawei.appmarket:id/btn_continue", "继续安装(5秒)", null, className = "android.widget.Button", clickable = true, enabled = false)
        )
        val stage1 = OtaAutoConfirmMatcher.decideAction("com.huawei.appmarket", agentPkg, stage1Nodes)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CHECK_RISK_AGREEMENT, stage1.kind)
        assertEquals(1, stage1.targetIndex)

        // Stage 2: checkbox now checked, confirm button enabled -> clicks "继续安装(5秒)", NEVER store button
        val stage2Nodes = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "安全风险提示：该应用未通过应用市场检测", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.huawei.appmarket:id/cb_risk", "已了解此应用存在风险，仍要安装", null, className = "android.widget.CheckBox", clickable = true, checkable = true, checked = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "com.huawei.appmarket:id/btn_store", "前往应用市场安全安装", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(3, "com.huawei.appmarket:id/btn_continue", "继续安装(5秒)", null, className = "android.widget.Button", clickable = true, enabled = true)
        )
        val stage2 = OtaAutoConfirmMatcher.decideAction("com.huawei.appmarket", agentPkg, stage2Nodes)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, stage2.kind)
        assertEquals(3, stage2.targetIndex)

        // Unlabeled checkbox paired with sibling risk TextView -> still recognized in Stage 1
        val unlabeledCheckboxNodes = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "我已充分了解风险，愿意继续安装", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.miui.securitycenter:id/checkbox", "", null, className = "android.widget.CheckBox", clickable = true, checkable = true, checked = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "确定", null, className = "android.widget.Button", clickable = true, enabled = false)
        )
        val unlabeledStage1 = OtaAutoConfirmMatcher.decideAction("com.miui.securitycenter", agentPkg, unlabeledCheckboxNodes)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CHECK_RISK_AGREEMENT, unlabeledStage1.kind)
        assertEquals(1, unlabeledStage1.targetIndex)

        // Unrelated promotional checkbox MUST NOT be checked
        val promoCheckboxNodes = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "是否安装 PhoneManager 更新？", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, null, "同时安装应用商店推荐应用", null, className = "android.widget.CheckBox", clickable = true, checkable = true, checked = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "com.miui.packageinstaller:id/btn_install", "继续安装", null, className = "android.widget.Button", clickable = true, enabled = true)
        )
        val promoDecision = OtaAutoConfirmMatcher.decideAction("com.miui.packageinstaller", agentPkg, promoCheckboxNodes)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, promoDecision.kind)
        assertEquals(2, promoDecision.targetIndex)
    }

    @Test
    fun `strictly blocks OEM store-hijack buttons and negative actions even when assigned positive viewId`() {
        // OEM puts "应用商店安装" on android:id/button1 and "无视风险安装" on secondary button
        val hijackedPrimary = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "建议使用官方渠道安装此应用", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button1", "应用商店安装", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "com.oplus.appdetail:id/btn_official", "官方商店下载", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(3, "com.oplus.appdetail:id/btn_safe", "安全安装", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(4, "com.oplus.appdetail:id/btn_ignore_risk", "无视风险安装", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(5, "android:id/button2", "取消", null, className = "android.widget.Button", clickable = true, enabled = true)
        )
        val d1 = OtaAutoConfirmMatcher.decideAction("com.oplus.appdetail", agentPkg, hijackedPrimary)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, d1.kind)
        assertEquals(4, d1.targetIndex)

        // When ONLY store-hijack and cancel buttons exist -> MUST return NONE
        val storeOnly = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, "android:id/button1", "应用商店安装", null, clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.miui.packageinstaller:id/install_button", "安全安装", null, clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button2", "拒绝", null, clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(3, null, "禁止", null, clickable = true, enabled = true)
        )
        val d2 = OtaAutoConfirmMatcher.decideAction("com.miui.packageinstaller", agentPkg, storeOnly)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.NONE, d2.kind)
    }

    @Test
    fun `non-install security gatekeeper dialogs are strictly ignored even while OTA is armed`() {
        // Unrelated app asking for location permission
        val otherAppLocation = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "允许微信获取您的位置信息？", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.lbe.security.miui:id/permission_allow_button", "允许", null, clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "com.lbe.security.miui:id/permission_deny_button", "拒绝", null, clickable = true, enabled = true)
        )
        assertEquals(
            OtaAutoConfirmMatcher.ActionKind.NONE,
            OtaAutoConfirmMatcher.decideAction("com.lbe.security.miui", agentPkg, otherAppLocation).kind
        )

        // Even PhoneManager asking for location/camera (non-install runtime permission) MUST be ignored!
        val selfLocationPermission = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "是否允许 PhoneManager 获取此设备的位置信息？", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.android.permissioncontroller:id/permission_allow_button", "允许", null, clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "com.android.permissioncontroller:id/permission_deny_button", "禁止", null, clickable = true, enabled = true)
        )
        assertEquals(
            OtaAutoConfirmMatcher.ActionKind.NONE,
            OtaAutoConfirmMatcher.decideAction("com.android.permissioncontroller", agentPkg, selfLocationPermission).kind
        )

        // Security center generic cleanup / battery optimization dialog
        val cleanupDialog = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "检测到后台高耗电应用，是否立即清理内存？", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button1", "确定", null, clickable = true, enabled = true)
        )
        assertEquals(
            OtaAutoConfirmMatcher.ActionKind.NONE,
            OtaAutoConfirmMatcher.decideAction("com.miui.securitycenter", agentPkg, cleanupDialog).kind
        )

        // Minimal gatekeeper dialog explicitly naming armed package (no non-install permission cues) -> allowed
        val targetPkgGatekeeper = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, null, "是否允许 $agentPkg 继续操作？", null, clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button1", "允许 (9s)", null, clickable = true, enabled = true)
        )
        val allowed = OtaAutoConfirmMatcher.decideAction("com.miui.securitycenter", agentPkg, targetPkgGatekeeper)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, allowed.kind)
        assertEquals(1, allowed.targetIndex)
    }

    @Test
    fun `handles non-clickable TextView inside clickable OEM container and skips dialog title nodes`() {
        // Title TextView says "更新" while actual clickable button also says "更新" -> picks clickable button
        val titleAndButton = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, "android:id/alertTitle", "更新", null, className = "android.widget.TextView", clickable = false, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "android:id/button2", "取消", null, className = "android.widget.Button", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(2, "android:id/button1", "更新", null, className = "android.widget.Button", clickable = true, enabled = true)
        )
        val d1 = OtaAutoConfirmMatcher.decideAction("com.android.packageinstaller", agentPkg, titleAndButton)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, d1.kind)
        assertEquals(2, d1.targetIndex)

        // OEM puts "继续安装" on a non-clickable TextView inside a clickable LinearLayout container
        val nestedTextOnly = listOf(
            OtaAutoConfirmMatcher.UiNodeSnapshot(0, "com.coloros.appdetail:id/ll_install_btn", null, null, className = "android.widget.LinearLayout", clickable = true, enabled = true),
            OtaAutoConfirmMatcher.UiNodeSnapshot(1, "com.coloros.appdetail:id/tv_install_label", "继续安装", null, className = "android.widget.TextView", clickable = false, enabled = true)
        )
        val d2 = OtaAutoConfirmMatcher.decideAction("com.coloros.appdetail", agentPkg, nestedTextOnly)
        assertEquals(OtaAutoConfirmMatcher.ActionKind.CLICK_CONFIRM, d2.kind)
        assertEquals(1, d2.targetIndex)
    }

    @Test
    fun `translateInstallFailure produces actionable Chinese ROM permission guidance for rejected installs`() {
        val rejectedMsg = OtaUpgradeManager.translateInstallFailure(
            PackageInstaller.STATUS_FAILURE_ABORTED,
            "INSTALL_FAILED_ABORTED: User rejected permissions"
        )
        assertTrue("Expected unknown-sources guidance: $rejectedMsg", rejectedMsg.contains("安装未知应用"))
        assertTrue("Expected always-allow guidance: $rejectedMsg", rejectedMsg.contains("始终允许"))
        assertTrue("Expected accessibility guidance: $rejectedMsg", rejectedMsg.contains("无障碍"))
        assertTrue("Expected no-redownload hint: $rejectedMsg", rejectedMsg.contains("免重下"))
        assertTrue("Expected raw error preserved: $rejectedMsg", rejectedMsg.contains("User rejected permissions"))

        val restrictedMsg = OtaUpgradeManager.translateInstallFailure(
            PackageInstaller.STATUS_FAILURE_BLOCKED,
            "INSTALL_FAILED_USER_RESTRICTED"
        )
        assertTrue("Expected unknown-sources guidance: $restrictedMsg", restrictedMsg.contains("安装未知应用"))
        assertTrue("Expected always-allow guidance: $restrictedMsg", restrictedMsg.contains("始终允许"))

        val sigConflictMsg = OtaUpgradeManager.translateInstallFailure(
            PackageInstaller.STATUS_FAILURE_CONFLICT,
            "INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match"
        )
        assertEquals(OtaUpgradeManager.SIGNATURE_CONFLICT_MESSAGE, sigConflictMsg)
    }

    @Test
    fun `screen readiness and automatic ACTION_VIEW fallback policies match non-DO resilience rules`() {
        // Device Owner always installs immediately regardless of screen/lock state
        assertEquals(
            OtaUpgradeManager.ScreenInstallAction.INSTALL_NOW,
            OtaUpgradeManager.decideScreenInstallAction(
                isDeviceOwner = true,
                manualTriggered = false,
                isInteractive = false,
                isKeyguardLocked = true
            )
        )

        // Manual foreground trigger always installs immediately
        assertEquals(
            OtaUpgradeManager.ScreenInstallAction.INSTALL_NOW,
            OtaUpgradeManager.decideScreenInstallAction(
                isDeviceOwner = false,
                manualTriggered = true,
                isInteractive = false,
                isKeyguardLocked = true
            )
        )

        // Non-DO background OTA while locked -> DEFER_UNTIL_UNLOCKED (avoid 3-failure circuit break)
        assertEquals(
            OtaUpgradeManager.ScreenInstallAction.DEFER_UNTIL_UNLOCKED,
            OtaUpgradeManager.decideScreenInstallAction(
                isDeviceOwner = false,
                manualTriggered = false,
                isInteractive = false,
                isKeyguardLocked = true
            )
        )
        assertEquals(
            OtaUpgradeManager.ScreenInstallAction.DEFER_UNTIL_UNLOCKED,
            OtaUpgradeManager.decideScreenInstallAction(
                isDeviceOwner = false,
                manualTriggered = false,
                isInteractive = true,
                isKeyguardLocked = true
            )
        )

        // Non-DO background OTA while screen off but UNLOCKED -> WAKE_AND_INSTALL
        assertEquals(
            OtaUpgradeManager.ScreenInstallAction.WAKE_AND_INSTALL,
            OtaUpgradeManager.decideScreenInstallAction(
                isDeviceOwner = false,
                manualTriggered = false,
                isInteractive = false,
                isKeyguardLocked = false
            )
        )

        // Non-DO background OTA while screen on and unlocked -> INSTALL_NOW
        assertEquals(
            OtaUpgradeManager.ScreenInstallAction.INSTALL_NOW,
            OtaUpgradeManager.decideScreenInstallAction(
                isDeviceOwner = false,
                manualTriggered = false,
                isInteractive = true,
                isKeyguardLocked = false
            )
        )

        // Session ABORTED/BLOCKED auto-fallback rules
        assertTrue(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_ABORTED,
                isDeviceOwner = false,
                fallbackAttempted = false,
                hasCachedApk = true
            )
        )
        assertTrue(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_BLOCKED,
                isDeviceOwner = false,
                fallbackAttempted = false,
                hasCachedApk = true
            )
        )
        // Must NOT loop when fallback was already attempted
        assertFalse(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_ABORTED,
                isDeviceOwner = false,
                fallbackAttempted = true,
                hasCachedApk = true
            )
        )
        // Must NOT fallback for Device Owner, missing APK, or non-permission errors like storage/conflict
        assertFalse(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_ABORTED,
                isDeviceOwner = true,
                fallbackAttempted = false,
                hasCachedApk = true
            )
        )
        assertFalse(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_ABORTED,
                isDeviceOwner = false,
                fallbackAttempted = false,
                hasCachedApk = false
            )
        )
        assertFalse(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_CONFLICT,
                isDeviceOwner = false,
                fallbackAttempted = false,
                hasCachedApk = true
            )
        )
        assertFalse(
            OtaUpgradeManager.shouldAutoFallbackToViewInstaller(
                status = PackageInstaller.STATUS_FAILURE_STORAGE,
                isDeviceOwner = false,
                fallbackAttempted = false,
                hasCachedApk = true
            )
        )
    }

    @Test
    fun `dual-track install router bypasses PackageInstaller Session for non-DO and preserves DOWNLOADED without permission`() {
        // Device Owner always takes silent PackageInstaller.Session regardless of unknown-sources flag
        assertEquals(
            OtaUpgradeManager.InstallTrack.DEVICE_OWNER_SILENT_SESSION,
            OtaUpgradeManager.decideInstallTrack(isDeviceOwner = true, canRequestPackageInstalls = false)
        )
        assertEquals(
            OtaUpgradeManager.InstallTrack.DEVICE_OWNER_SILENT_SESSION,
            OtaUpgradeManager.decideInstallTrack(isDeviceOwner = true, canRequestPackageInstalls = true)
        )

        // Standard non-DO WITHOUT unknown-sources permission MUST require permission (never fail)
        assertEquals(
            OtaUpgradeManager.InstallTrack.REQUIRE_INSTALL_PERMISSION,
            OtaUpgradeManager.decideInstallTrack(isDeviceOwner = false, canRequestPackageInstalls = false)
        )

        // Standard non-DO WITH unknown-sources permission MUST directly launch ACTION_VIEW installer
        assertEquals(
            OtaUpgradeManager.InstallTrack.DIRECT_VIEW_INSTALLER,
            OtaUpgradeManager.decideInstallTrack(isDeviceOwner = false, canRequestPackageInstalls = true)
        )

        // Missing unknown-sources transition keeps STATE_DOWNLOADED & cached localFilePath (no FAILED circuit break)
        val baseTask = OtaUpgradeManager.OtaTaskState(
            taskId = 42L,
            releaseId = 7L,
            packageName = agentPkg,
            versionCode = 20500,
            versionName = "2.5.0",
            downloadUrl = "https://pm.example.com/api/v1/agent/apk-download/7",
            expectedSha256 = "abc123",
            mode = "silent",
            allowMetered = false,
            approved = true,
            state = OtaUpgradeManager.STATE_DOWNLOADED,
            progress = 80,
            awaitingScreenReady = true
        )
        val waitingPerm = OtaUpgradeManager.applyMissingInstallPermissionState(
            task = baseTask,
            apkPath = "/data/user/0/$agentPkg/files/ota/ota_7_20500.apk",
            seq = 99L
        )
        assertEquals(OtaUpgradeManager.STATE_DOWNLOADED, waitingPerm.state)
        assertTrue(waitingPerm.needsInstallPermission)
        assertFalse(waitingPerm.awaitingScreenReady)
        assertEquals("/data/user/0/$agentPkg/files/ota/ota_7_20500.apk", waitingPerm.localFilePath)
        assertEquals(OtaUpgradeManager.MISSING_INSTALL_PERMISSION_MESSAGE, waitingPerm.message)
        assertEquals(99L, waitingPerm.updateSeq)

        // allowMetered transition only applies to WAITING_WIFI tasks
        val waitingWifi = baseTask.copy(state = OtaUpgradeManager.STATE_WAITING_WIFI, allowMetered = false, manualTriggered = false)
        val resumedMetered = OtaUpgradeManager.applyAllowMeteredTransition(waitingWifi, seq = 100L)
        assertTrue(resumedMetered != null)
        assertTrue(resumedMetered!!.allowMetered)
        assertTrue(resumedMetered.manualTriggered)
        assertEquals(100L, resumedMetered.updateSeq)
        assertTrue(OtaUpgradeManager.applyAllowMeteredTransition(waitingPerm) == null)
    }
}

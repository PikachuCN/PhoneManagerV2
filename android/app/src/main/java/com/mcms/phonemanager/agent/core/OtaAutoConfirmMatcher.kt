package com.mcms.phonemanager.agent.core

/**
 * Pure-Kotlin, zero-Android-dependency decision engine for strictly gated OTA installer &
 * OEM security gatekeeper auto-confirmation (on par with `ProjectionAutoConfirmMatcher`).
 *
 * Security boundaries:
 * 1. Dual-layer trusted packages:
 *    - [DEDICATED_INSTALLER_PACKAGES]: AOSP / Google / OEM package installers.
 *    - [SECURITY_GATEKEEPER_PACKAGES]: OEM security centers & permission controllers that
 *      intercept `PackageInstaller.Session` or unknown-source installs (e.g., MIUI 10s countdown).
 * 2. Mandatory install-context verification for [SECURITY_GATEKEEPER_PACKAGES] so non-install
 *    runtime permission dialogs (location/camera/contacts/battery/etc.) always return [ActionKind.NONE].
 * 3. Two-stage decision:
 *    - Stage 1 ([ActionKind.CHECK_RISK_AGREEMENT]): check unchecked risk-acknowledgement checkboxes
 *      (HarmonyOS / HyperOS / ColorOS / OriginOS) to unlock disabled confirm buttons.
 *    - Stage 2 ([ActionKind.CLICK_CONFIRM]): strip countdown suffixes (e.g., `允许 (9s)`,
 *      `继续安装(5秒)`) and click genuine local install/allow buttons while strictly rejecting
 *      negative actions (`取消`/`拒绝`/`禁止`) and OEM app-store hijack buttons (`应用商店安装`,
 *      `官方商店下载`, `安全安装`).
 */
object OtaAutoConfirmMatcher {

    val DEDICATED_INSTALLER_PACKAGES = setOf(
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

    val SECURITY_GATEKEEPER_PACKAGES = setOf(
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

    private val INSTALL_CONTEXT_KEYWORDS = listOf(
        "安装", "更新", "未知应用", "未知来源", "风险", "apk",
        "install", "update", "unknown"
    )

    /**
     * Explicit non-install runtime permission cues. When a [SECURITY_GATEKEEPER_PACKAGES]
     * window contains ONLY target app name / package name (without any [INSTALL_CONTEXT_KEYWORDS]),
     * presence of these cues proves it is an unrelated runtime permission dialog and blocks action.
     */
    private val NON_INSTALL_PERMISSION_CUES = listOf(
        "位置信息", "定位", "相机", "摄像头", "拍摄照片", "录制视频", "麦克风", "录音",
        "通讯录", "联系人", "短信", "通话记录", "拨打电话", "日历", "相册", "照片和视频",
        "音乐和音频", "蓝牙", "附近设备", "身体传感器", "健身运动", "通知权限", "发送通知",
        "悬浮窗", "省电优化", "清理内存", "垃圾清理",
        "location", "camera", "microphone", "record audio", "contacts", "sms",
        "call log", "calendar", "photos and videos", "nearby devices", "notifications"
    )

    private val NEGATIVE_KEYWORDS = listOf(
        "取消", "拒绝", "禁止", "不允许", "暂不", "以后再说", "稍后再说", "退出", "关闭",
        "放弃", "停止", "不安装", "残忍拒绝", "忽略", "删除", "卸载", "移入管控", "不更新",
        "cancel", "deny", "decline", "reject", "don't", "do not", "not now", "dismiss",
        "close", "abort", "later", "uninstall"
    )

    private val STORE_HIJACK_KEYWORDS = listOf(
        "应用商店", "官方商店", "软件商店", "商店安装", "商店下载", "去商店", "前往商店",
        "打开商店", "使用商店", "应用市场", "前往市场", "打开市场", "商店", "市场",
        "安全安装", "安全下载", "官方下载", "官方渠道", "推荐安装", "精选安装",
        "app store", "app market", "play store", "official store", "safe install",
        "official download", "store install", "get from store"
    )

    private val NON_ACTION_INFO_KEYWORDS = listOf(
        "了解更多", "查看详情", "应用详情", "风险详情", "权限详情", "隐私政策", "用户协议",
        "learn more", "more info", "details", "view details", "privacy"
    )

    private val RISK_CHECKBOX_POSITIVE_KEYWORDS = listOf(
        "风险", "知晓", "了解", "已阅读", "同意", "信任", "承担", "自愿",
        "继续安装", "未知来源", "未知应用", "允许此来源", "始终允许", "不再提醒",
        "risk", "understand", "aware", "agree", "trust", "unknown", "allow from this source"
    )

    private val RISK_CHECKBOX_EXCLUDED_KEYWORDS = listOf(
        "推荐", "商店", "市场", "纯净模式", "广告", "拒绝", "禁止", "取消",
        "卸载", "上报", "反馈", "备份", "桌面图标",
        "recommend", "store", "market", "report", "feedback", "deny", "cancel"
    )

    private val WINDOW_RISK_AGREEMENT_CUES = listOf(
        "已了解", "已知晓", "了解风险", "知晓风险", "存在风险", "承担风险",
        "信任此应用", "未经过安全检测", "未经检测", "高风险",
        "understand the risk", "aware of the risk", "install at your own risk"
    )

    /** Highest-priority explicit install / update / allow button labels (after countdown stripping). */
    private val PRIMARY_CONFIRM_LABELS = setOf(
        "安装", "继续安装", "继续更新", "立即安装", "立即更新", "更新",
        "允许", "始终允许", "本次允许", "仅本次允许", "允许本次安装",
        "单次授权", "单次授权安装", "授权安装", "授权本次安装",
        "仍要安装", "仍要更新", "无视风险安装", "无视风险继续安装",
        "了解风险并继续安装", "已知风险，继续安装", "已知风险,继续安装",
        "完成安装", "确认安装", "同意并安装", "信任并安装", "重新安装", "覆盖安装",
        "install", "update", "continue installing", "install anyway", "update anyway",
        "allow", "allow once", "always allow", "allow this time", "allow from this source",
        "reinstall"
    )

    /** Secondary generic confirm labels accepted once package & context checks pass. */
    private val SECONDARY_CONFIRM_LABELS = setOf(
        "继续", "确定", "确认", "同意", "好的",
        "continue", "ok", "confirm", "accept"
    )

    /** Specific install/allow resource IDs (must still pass negative/store-hijack filters). */
    private val SPECIFIC_POSITIVE_VIEW_ID_SUFFIXES = listOf(
        ":id/install_button",
        ":id/btn_install",
        ":id/continue_install",
        ":id/btn_continue_install",
        ":id/install_confirm_btn",
        ":id/permission_allow_button",
        ":id/permission_allow_one_time_button",
        ":id/intercept_warn_allow",
        ":id/btn_allow",
        ":id/allow_button"
    )

    /** Generic positive dialog button IDs (lowest priority fallback when not hijacked/negative). */
    private val GENERIC_POSITIVE_VIEW_ID_SUFFIXES = listOf(
        "android:id/button1",
        ":id/button1",
        ":id/ok_button",
        ":id/btn_ok",
        ":id/confirm",
        ":id/btn_confirm",
        ":id/positive_button"
    )

    private val NON_BUTTON_TITLE_VIEW_ID_SUFFIXES = listOf(
        ":id/alerttitle",
        ":id/title",
        ":id/dialog_title",
        ":id/tv_title",
        ":id/message",
        ":id/dialog_message",
        ":id/app_name"
    )

    private val TRAILING_PAREN_COUNTDOWN_REGEX = Regex(
        """[\s]*[(（]\s*\d+\s*(?:s|sec|secs|second|seconds|秒)?\s*[)）]\s*$""",
        RegexOption.IGNORE_CASE
    )

    private val LEADING_PAREN_COUNTDOWN_REGEX = Regex(
        """^\s*[(（]\s*\d+\s*(?:s|sec|secs|second|seconds|秒)?\s*[)）]\s*""",
        RegexOption.IGNORE_CASE
    )

    private val TRAILING_BARE_COUNTDOWN_REGEX = Regex(
        """[\s]*\d+\s*(?:s|sec|secs|second|seconds|秒)\s*$""",
        RegexOption.IGNORE_CASE
    )

    data class UiNodeSnapshot(
        val index: Int,
        val viewId: String?,
        val text: String?,
        val contentDesc: String?,
        val className: String? = null,
        val clickable: Boolean = false,
        val checkable: Boolean = false,
        val checked: Boolean = false,
        val enabled: Boolean = true
    )

    enum class ActionKind {
        NONE,
        CHECK_RISK_AGREEMENT,
        CLICK_CONFIRM
    }

    data class Decision(
        val kind: ActionKind,
        val targetIndex: Int = -1,
        val reason: String = ""
    )

    fun isDedicatedInstallerPackage(packageName: String?): Boolean {
        val pkg = packageName?.trim()?.lowercase() ?: return false
        return pkg in DEDICATED_INSTALLER_PACKAGES
    }

    fun isSecurityGatekeeperPackage(packageName: String?): Boolean {
        val pkg = packageName?.trim()?.lowercase() ?: return false
        return pkg in SECURITY_GATEKEEPER_PACKAGES
    }

    fun isSupportedPackage(packageName: String?): Boolean {
        return isDedicatedInstallerPackage(packageName) || isSecurityGatekeeperPackage(packageName)
    }

    /**
     * Strips countdown suffixes/prefixes commonly appended by Chinese OEM ROMs
     * (e.g., `"允许 (9s)"` -> `"允许"`, `"继续安装(5秒)"` -> `"继续安装"`, `"Allow (8s)"` -> `"Allow"`).
     */
    fun stripCountdownSuffix(raw: String?): String {
        var s = raw?.trim() ?: return ""
        if (s.isEmpty()) return ""
        var prev: String
        do {
            prev = s
            s = TRAILING_PAREN_COUNTDOWN_REGEX.replace(s, "").trim()
            s = LEADING_PAREN_COUNTDOWN_REGEX.replace(s, "").trim()
            s = TRAILING_BARE_COUNTDOWN_REGEX.replace(s, "").trim()
        } while (s != prev && s.isNotEmpty())
        return s
    }

    fun isNegativeOrStoreHijack(raw: String?): Boolean {
        val text = raw?.trim()?.lowercase() ?: return false
        if (text.isEmpty()) return false
        if (NEGATIVE_KEYWORDS.any { text.contains(it) }) return true
        if (STORE_HIJACK_KEYWORDS.any { text.contains(it) }) return true
        return false
    }

    private fun isNonActionInfoLabel(raw: String?): Boolean {
        val text = raw?.trim()?.lowercase() ?: return false
        if (text.isEmpty()) return false
        return NON_ACTION_INFO_KEYWORDS.any { text.contains(it) }
    }

    /**
     * Validates that a [SECURITY_GATEKEEPER_PACKAGES] window is genuinely related to APK installation
     * rather than an unrelated runtime permission (location, camera, contacts, etc.) or system prompt.
     */
    fun hasInstallContext(armedPkg: String?, nodes: List<UiNodeSnapshot>): Boolean {
        val normalizedArmedPkg = armedPkg?.trim()?.lowercase().orEmpty()
        var hasInstallKeyword = false
        var hasTargetIdentity = false
        var hasNonInstallPermissionCue = false

        for (node in nodes) {
            val parts = listOfNotNull(node.text, node.contentDesc)
            for (raw in parts) {
                val lower = raw.trim().lowercase()
                if (lower.isEmpty()) continue
                if (!hasInstallKeyword && INSTALL_CONTEXT_KEYWORDS.any { lower.contains(it) }) {
                    hasInstallKeyword = true
                }
                if (!hasTargetIdentity) {
                    if ((normalizedArmedPkg.isNotEmpty() && lower.contains(normalizedArmedPkg)) ||
                        lower.contains("phonemanager")
                    ) {
                        hasTargetIdentity = true
                    }
                }
                if (!hasNonInstallPermissionCue && NON_INSTALL_PERMISSION_CUES.any { lower.contains(it) }) {
                    hasNonInstallPermissionCue = true
                }
            }
        }

        if (hasInstallKeyword) return true
        return hasTargetIdentity && !hasNonInstallPermissionCue
    }

    fun isRiskAgreementCheckbox(
        node: UiNodeSnapshot,
        windowHasRiskCue: Boolean = false,
        uncheckedCheckboxCount: Int = 1
    ): Boolean {
        if (!node.enabled || !node.checkable || node.checked) return false
        val text = node.text?.trim()?.lowercase().orEmpty()
        val desc = node.contentDesc?.trim()?.lowercase().orEmpty()
        val combined = "$text $desc".trim()

        if (combined.isNotEmpty()) {
            if (RISK_CHECKBOX_EXCLUDED_KEYWORDS.any { combined.contains(it) }) {
                return false
            }
            if (RISK_CHECKBOX_POSITIVE_KEYWORDS.any { combined.contains(it) }) {
                return true
            }
            return false
        }

        // Unlabeled CheckBox next to a risk-agreement TextView (common in MIUI / HyperOS / ColorOS)
        if (!windowHasRiskCue) return false
        val id = node.viewId?.trim()?.lowercase().orEmpty()
        val idLooksLikeRiskCheck = id.contains("risk") || id.contains("agree") ||
            id.contains("confirm") || id.contains("check")
        return uncheckedCheckboxCount == 1 || idLooksLikeRiskCheck
    }

    /**
     * Two-stage OTA installer & security gatekeeper decision engine:
     * 1. Rejects unsupported packages and gatekeeper windows lacking install context.
     * 2. Stage 1 ([ActionKind.CHECK_RISK_AGREEMENT]): checks unchecked risk-acknowledgement checkboxes first.
     * 3. Stage 2 ([ActionKind.CLICK_CONFIRM]): picks the highest-priority enabled positive install/allow
     *    button while strictly filtering negative and OEM app-store hijack buttons.
     */
    fun decideAction(
        packageName: String?,
        armedPkg: String?,
        nodes: List<UiNodeSnapshot>
    ): Decision {
        if (nodes.isEmpty()) return Decision(ActionKind.NONE, reason = "empty_nodes")

        val isDedicated = isDedicatedInstallerPackage(packageName)
        val isGatekeeper = isSecurityGatekeeperPackage(packageName)
        if (!isDedicated && !isGatekeeper) {
            return Decision(ActionKind.NONE, reason = "untrusted_package")
        }

        if (!isDedicated && !hasInstallContext(armedPkg, nodes)) {
            return Decision(ActionKind.NONE, reason = "missing_install_context")
        }

        // Pre-scan for window risk cues and unchecked checkboxes
        var windowHasRiskCue = false
        var uncheckedCheckboxes = 0
        for (node in nodes) {
            if (node.enabled && node.checkable && !node.checked) {
                uncheckedCheckboxes++
            }
            if (!windowHasRiskCue) {
                val t = node.text?.trim()?.lowercase().orEmpty()
                val d = node.contentDesc?.trim()?.lowercase().orEmpty()
                if (WINDOW_RISK_AGREEMENT_CUES.any { t.contains(it) || d.contains(it) }) {
                    windowHasRiskCue = true
                }
            }
        }

        // Stage 1: Check unchecked risk-agreement checkbox first
        for (node in nodes) {
            if (isRiskAgreementCheckbox(node, windowHasRiskCue, uncheckedCheckboxes)) {
                return Decision(
                    kind = ActionKind.CHECK_RISK_AGREEMENT,
                    targetIndex = node.index,
                    reason = "risk_checkbox:${node.text ?: node.contentDesc ?: node.viewId ?: "unlabeled"}"
                )
            }
        }

        // Stage 2: Pick best positive confirm candidate
        var bestScore = 0
        var bestIndex = -1
        var bestReason = ""

        for (node in nodes) {
            val (score, reason) = scoreConfirmCandidate(node)
            if (score > bestScore) {
                bestScore = score
                bestIndex = node.index
                bestReason = reason
            }
        }

        return if (bestIndex >= 0 && bestScore > 0) {
            Decision(ActionKind.CLICK_CONFIRM, bestIndex, bestReason)
        } else {
            Decision(ActionKind.NONE, reason = "no_confirm_candidate")
        }
    }

    private fun scoreConfirmCandidate(node: UiNodeSnapshot): Pair<Int, String> {
        if (!node.enabled) return 0 to ""
        if (node.checkable) return 0 to ""

        val clsLower = node.className?.trim()?.lowercase().orEmpty()
        if (clsLower.endsWith("edittext") || clsLower.endsWith("scrollview") || clsLower.endsWith("checkbox")) {
            return 0 to ""
        }

        val rawText = node.text
        val rawDesc = node.contentDesc
        if (isNegativeOrStoreHijack(rawText) || isNegativeOrStoreHijack(rawDesc)) {
            return 0 to ""
        }
        if (isNonActionInfoLabel(rawText) || isNonActionInfoLabel(rawDesc)) {
            return 0 to ""
        }

        val viewIdLower = node.viewId?.trim()?.lowercase().orEmpty()
        if (!node.clickable && viewIdLower.isNotEmpty() &&
            NON_BUTTON_TITLE_VIEW_ID_SUFFIXES.any { viewIdLower == it || viewIdLower.endsWith(it) }
        ) {
            return 0 to ""
        }

        val strippedText = stripCountdownSuffix(rawText).lowercase()
        val strippedDesc = stripCountdownSuffix(rawDesc).lowercase()

        val clickableBonus = if (node.clickable) 100 else 0
        val buttonClassBonus = if (clsLower.endsWith("button")) 10 else 0

        if (strippedText in PRIMARY_CONFIRM_LABELS || strippedDesc in PRIMARY_CONFIRM_LABELS) {
            val label = if (strippedText in PRIMARY_CONFIRM_LABELS) strippedText else strippedDesc
            return (300 + clickableBonus + buttonClassBonus) to "primary_label:$label"
        }

        if (strippedText in SECONDARY_CONFIRM_LABELS || strippedDesc in SECONDARY_CONFIRM_LABELS) {
            val label = if (strippedText in SECONDARY_CONFIRM_LABELS) strippedText else strippedDesc
            return (200 + clickableBonus + buttonClassBonus) to "secondary_label:$label"
        }

        if (viewIdLower.isNotEmpty()) {
            if (SPECIFIC_POSITIVE_VIEW_ID_SUFFIXES.any { viewIdLower == it || viewIdLower.endsWith(it) }) {
                return (180 + clickableBonus + buttonClassBonus) to "specific_id:$viewIdLower"
            }
            if (GENERIC_POSITIVE_VIEW_ID_SUFFIXES.any { viewIdLower == it || viewIdLower.endsWith(it) }) {
                // Only accept generic button1/ok_button if it has no unrecognized long text
                val hasLongUnmatchedText = strippedText.length > 8
                if (!hasLongUnmatchedText) {
                    return (120 + clickableBonus + buttonClassBonus) to "generic_id:$viewIdLower"
                }
            }
        }

        return 0 to ""
    }
}

package com.mcms.phonemanager.agent.core

/**
 * Pure Kotlin template renderer for the persistent foreground notification
 * (`notification.titleTemplate`, `notification.bodyTemplate`, `notification.subTextTemplate`),
 * channel name (`notification.channelName`), and locked-screen header/notice templates.
 *
 * Supported placeholders:
 * `{deviceName}`, `{assetCode}`, `{groupName}`, `{mode}`,
 * `{status}`, `{network}`, `{publicIp}`, `{version}`,
 * `{ownerName}`, `{wechatAccount}`, `{todayTraffic}`,
 * `{phoneNumber}`, `{remark}`.
 *
 * When any optional placeholder resolves to an empty string, adjacent template separators
 * (such as `" · "`, `" - "`, `" | "`, `" / "`, `","` or empty brackets) are intelligently
 * collapsed without touching punctuation inside actual values (e.g. `"PM-001"` or `"4G/5G就绪"`).
 */
object NotificationTemplateRenderer {

    const val KEY_TITLE_TEMPLATE = "notification.titleTemplate"
    const val KEY_BODY_TEMPLATE = "notification.bodyTemplate"
    const val KEY_SUB_TEXT_TEMPLATE = "notification.subTextTemplate"
    const val KEY_CHANNEL_NAME = "notification.channelName"

    const val DEFAULT_TITLE_TEMPLATE = "PhoneManager · {mode}"
    const val DEFAULT_BODY_TEMPLATE = "{status} · {network}"
    const val DEFAULT_CHANNEL_NAME = "PhoneManager 企业托管服务"

    private const val EMPTY_SENTINEL = "\uE000"
    private const val SEP_CHAR_CLASS = "[·|—–/\\-,，]"

    private val EMPTY_BRACKETS_REGEX = Regex("[(\\[（【]\\s*$EMPTY_SENTINEL\\s*[)\\]）】]")
    private val BOTH_SIDES_SEP_REGEX = Regex("(\\s*$SEP_CHAR_CLASS\\s*)$EMPTY_SENTINEL(?:\\s*$SEP_CHAR_CLASS\\s*)+")
    private val LEADING_OR_AFTER_COLON_SEP_REGEX = Regex("(^|[:：\\s])$EMPTY_SENTINEL(?:\\s*$SEP_CHAR_CLASS\\s*)+")
    private val TRAILING_OR_BEFORE_SPACE_SEP_REGEX = Regex("(?:\\s*$SEP_CHAR_CLASS\\s*)+$EMPTY_SENTINEL($|\\s)")
    private val MULTI_SPACE_REGEX = Regex("[ \\t]{2,}")
    private val LINE_BREAK_REGEX = Regex("\\r?\\n")

    data class ContextData(
        val deviceName: String = "",
        val assetCode: String = "",
        val groupName: String = "",
        val mode: String = "",
        val status: String = "",
        val network: String = "",
        val publicIp: String = "",
        val version: String = "",
        val ownerName: String = "",
        val wechatAccount: String = "",
        val todayTraffic: String = "",
        val phoneNumber: String = "",
        val remark: String = ""
    )

    data class RenderedNotification(
        val channelName: String,
        val title: String,
        val body: String,
        val subText: String = ""
    )

    /**
     * Renders a single template line with placeholder substitution and smart separator collapsing.
     * If [template] is blank, [defaultTemplate] is used. If the final rendered output is blank
     * (e.g. every referenced placeholder was empty), [fallback] is returned.
     */
    fun render(
        template: String?,
        data: ContextData,
        defaultTemplate: String = "",
        fallback: String = ""
    ): String {
        val rawTemplate = template?.trim().orEmpty().ifBlank { defaultTemplate.trim() }
        if (rawTemplate.isEmpty()) return fallback

        val values = mapOf(
            "{deviceName}" to data.deviceName.trim(),
            "{assetCode}" to data.assetCode.trim(),
            "{groupName}" to data.groupName.trim(),
            "{mode}" to data.mode.trim(),
            "{status}" to data.status.trim(),
            "{network}" to data.network.trim(),
            "{publicIp}" to data.publicIp.trim(),
            "{version}" to data.version.trim(),
            "{ownerName}" to data.ownerName.trim(),
            "{wechatAccount}" to data.wechatAccount.trim(),
            "{todayTraffic}" to data.todayTraffic.trim(),
            "{phoneNumber}" to data.phoneNumber.trim(),
            "{remark}" to data.remark.trim()
        )

        var rendered = rawTemplate
        for ((token, value) in values) {
            if (rendered.contains(token)) {
                rendered = rendered.replace(token, value.ifEmpty { EMPTY_SENTINEL })
            }
        }

        if (rendered.contains(EMPTY_SENTINEL)) {
            rendered = collapseEmptySentinels(rendered)
        }

        val cleaned = rendered
            .replace(MULTI_SPACE_REGEX, " ")
            .trim()

        return cleaned.ifEmpty { fallback }
    }

    /**
     * Renders a multi-line template line by line using [render], preserving intentional blank
     * separator lines while dropping lines that became empty solely because all placeholders
     * resolved to blank strings.
     */
    fun renderMultiline(
        template: String?,
        data: ContextData,
        fallback: String = ""
    ): String {
        val raw = template ?: return fallback
        if (raw.isBlank()) return fallback

        val rawLines = raw.split(LINE_BREAK_REGEX)
        val out = ArrayList<String>(rawLines.size)
        for (line in rawLines) {
            if (line.isBlank()) {
                if (out.isNotEmpty() && out.last().isNotEmpty()) {
                    out.add("")
                }
            } else {
                val rendered = render(
                    template = line,
                    data = data,
                    defaultTemplate = "",
                    fallback = ""
                )
                if (rendered.isNotEmpty()) {
                    out.add(rendered)
                }
            }
        }
        while (out.isNotEmpty() && out.last().isEmpty()) {
            out.removeAt(out.lastIndex)
        }
        return out.joinToString("\n").trim().ifEmpty { fallback }
    }

    /**
     * Renders channel name, title, body, and optional subText together, applying unbound defaults when [enrolled] is false.
     */
    fun renderNotification(
        titleTemplate: String?,
        bodyTemplate: String?,
        channelName: String?,
        data: ContextData,
        enrolled: Boolean = true,
        overrideStatus: String? = null,
        subTextTemplate: String? = null
    ): RenderedNotification {
        val effectiveData = if (!enrolled) {
            data.copy(
                status = overrideStatus?.trim().orEmpty().ifBlank { "未绑定" },
                network = if (overrideStatus.isNullOrBlank()) "请打开客户端完成配置" else data.network
            )
        } else if (!overrideStatus.isNullOrBlank()) {
            data.copy(status = overrideStatus.trim())
        } else {
            data
        }

        val resolvedChannel = channelName?.trim().orEmpty().ifBlank { DEFAULT_CHANNEL_NAME }
        val defaultTitle = render(DEFAULT_TITLE_TEMPLATE, effectiveData, fallback = "PhoneManager")
        val defaultBody = render(DEFAULT_BODY_TEMPLATE, effectiveData, fallback = "托管服务运行中")

        val title = render(
            template = titleTemplate,
            data = effectiveData,
            defaultTemplate = DEFAULT_TITLE_TEMPLATE,
            fallback = defaultTitle
        )
        val body = render(
            template = bodyTemplate,
            data = effectiveData,
            defaultTemplate = DEFAULT_BODY_TEMPLATE,
            fallback = defaultBody
        )
        val subText = render(
            template = subTextTemplate,
            data = effectiveData,
            defaultTemplate = "",
            fallback = ""
        )
        return RenderedNotification(
            channelName = resolvedChannel,
            title = title,
            body = body,
            subText = subText
        )
    }

    private fun collapseEmptySentinels(input: String): String {
        var current = input
        repeat(8) {
            var next = EMPTY_BRACKETS_REGEX.replace(current, EMPTY_SENTINEL)
            next = BOTH_SIDES_SEP_REGEX.replace(next, "$1")
            next = LEADING_OR_AFTER_COLON_SEP_REGEX.replace(next, "$1")
            next = TRAILING_OR_BEFORE_SPACE_SEP_REGEX.replace(next, "$1")
            if (next == current) return@repeat
            current = next
        }
        return current.replace(EMPTY_SENTINEL, "")
    }
}

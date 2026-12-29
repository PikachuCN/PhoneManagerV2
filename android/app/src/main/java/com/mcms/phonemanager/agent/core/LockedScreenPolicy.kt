package com.mcms.phonemanager.agent.core

import org.json.JSONObject
import java.util.Locale

/**
 * Pure Kotlin policy model for the server-controlled locked (minimal) screen UI
 * (`ui.lockedScreenConfig` remote configuration key).
 *
 * Every missing field, blank input, or malformed JSON safely falls back to the
 * backward-compatible `standard_profile` defaults so existing deployments never regress.
 */
data class LockedScreenPolicy(
    val preset: String = PRESET_STANDARD_PROFILE,
    val headerTitleTemplate: String = "",
    val headerSubtitleTemplate: String = "",
    val showAssetCode: Boolean = true,
    val showOnlineStatus: Boolean = true,
    val showModeBadge: Boolean = false,
    val showServerInfo: Boolean = false,
    val noticeEnabled: Boolean = false,
    val noticeTitle: String = "",
    val noticeBodyTemplate: String = "",
    val noticeTone: String = TONE_INFO,
    val showProfileCard: Boolean = true,
    val showProfileOwner: Boolean = true,
    val showProfileWechat: Boolean = true,
    val showProfileGroup: Boolean = true,
    val showProfileProxyPort: Boolean = true,
    val showProfilePhoneNumber: Boolean = false,
    val showProfileRemark: Boolean = true,
    val showProfileCustomFields: Boolean = true,
    val showOtaBanner: Boolean = true,
    val showTrafficCard: Boolean = false,
    val showTelemetryCard: Boolean = false,
    val showHealthCard: Boolean = false,
    val showFooterVersion: Boolean = true,
    val showFooterUnlockButton: Boolean = true
) {
    companion object {
        const val KEY_LOCKED_SCREEN_CONFIG = "ui.lockedScreenConfig"

        const val PRESET_STANDARD_PROFILE = "standard_profile"
        const val PRESET_MINIMAL_STEALTH = "minimal_stealth"
        const val PRESET_STAFF_SELF_CHECK = "staff_self_check"
        const val PRESET_READONLY_DASHBOARD = "readonly_dashboard"

        const val TONE_INFO = "info"
        const val TONE_WARN = "warn"
        const val TONE_DANGER = "danger"
        const val TONE_NEUTRAL = "neutral"

        val DEFAULT = LockedScreenPolicy()

        fun normalizeTone(raw: String?): String = when (raw?.trim()?.lowercase(Locale.US)) {
            TONE_WARN -> TONE_WARN
            TONE_DANGER -> TONE_DANGER
            TONE_NEUTRAL -> TONE_NEUTRAL
            else -> TONE_INFO
        }

        fun parse(rawJson: String?): LockedScreenPolicy {
            val trimmed = rawJson?.trim().orEmpty()
            if (trimmed.isEmpty()) return DEFAULT
            return try {
                val root = JSONObject(trimmed)
                val header = root.optJSONObject("header")
                val notice = root.optJSONObject("notice")
                val profile = root.optJSONObject("profile")
                val sections = root.optJSONObject("sections")
                val footer = root.optJSONObject("footer")

                LockedScreenPolicy(
                    preset = root.optStringSafe("preset", PRESET_STANDARD_PROFILE)
                        .ifBlank { PRESET_STANDARD_PROFILE },
                    headerTitleTemplate = header.optStringSafe("titleTemplate", ""),
                    headerSubtitleTemplate = header.optStringSafe("subtitleTemplate", ""),
                    showAssetCode = header.optBoolSafe("showAssetCode", true),
                    showOnlineStatus = header.optBoolSafe("showOnlineStatus", true),
                    showModeBadge = header.optBoolSafe("showModeBadge", false),
                    showServerInfo = header.optBoolSafe("showServerInfo", false),
                    noticeEnabled = notice.optBoolSafe("enabled", false),
                    noticeTitle = notice.optStringSafe("title", ""),
                    noticeBodyTemplate = notice.optStringSafe("bodyTemplate", ""),
                    noticeTone = normalizeTone(notice.optStringSafe("tone", TONE_INFO)),
                    showProfileCard = profile.optBoolSafe("enabled", true),
                    showProfileOwner = profile.optBoolSafe("showOwner", true),
                    showProfileWechat = profile.optBoolSafe("showWechat", true),
                    showProfileGroup = profile.optBoolSafe("showGroup", true),
                    showProfileProxyPort = profile.optBoolSafe("showProxyPort", true),
                    showProfilePhoneNumber = profile.optBoolSafe("showPhoneNumber", false),
                    showProfileRemark = profile.optBoolSafe("showRemark", true),
                    showProfileCustomFields = profile.optBoolSafe("showCustomFields", true),
                    showOtaBanner = sections.optBoolSafe("showOtaBanner", true),
                    showTrafficCard = sections.optBoolSafe("showTrafficCard", false),
                    showTelemetryCard = sections.optBoolSafe("showTelemetryCard", false),
                    showHealthCard = sections.optBoolSafe("showHealthCard", false),
                    showFooterVersion = footer.optBoolSafe("showVersion", true),
                    showFooterUnlockButton = footer.optBoolSafe("showUnlockButton", true)
                )
            } catch (_: Exception) {
                DEFAULT
            }
        }

        private fun JSONObject?.optStringSafe(key: String, default: String): String {
            if (this == null || !has(key) || isNull(key)) return default
            val raw = opt(key) ?: return default
            return raw.toString().trim()
        }

        private fun JSONObject?.optBoolSafe(key: String, default: Boolean): Boolean {
            if (this == null || !has(key) || isNull(key)) return default
            return when (val v = opt(key)) {
                is Boolean -> v
                is String -> when (v.trim().lowercase(Locale.US)) {
                    "true", "1", "yes", "on" -> true
                    "false", "0", "no", "off" -> false
                    else -> default
                }
                is Number -> v.toInt() != 0
                else -> default
            }
        }
    }
}

/**
 * Pure Kotlin monotonic-clock tap counter for the hidden operator unlock gesture
 * (default: 5 rapid taps within 2.5 seconds on the header brand icon).
 */
class HiddenUnlockTapCounter(
    private val requiredTaps: Int = DEFAULT_REQUIRED_TAPS,
    private val windowMs: Long = DEFAULT_WINDOW_MS,
    private val clockMs: () -> Long = { AdminViewLockManager.defaultMonotonicClockMs() }
) {
    companion object {
        const val DEFAULT_REQUIRED_TAPS = 5
        const val DEFAULT_WINDOW_MS = 2_500L
    }

    private val tapTimestamps = ArrayDeque<Long>()

    @Synchronized
    fun onTap(): Boolean {
        val now = clockMs()
        val threshold = requiredTaps.coerceAtLeast(1)
        val effectiveWindow = windowMs.coerceAtLeast(1L)

        // Guard against clock rewind
        if (tapTimestamps.isNotEmpty() && now < tapTimestamps.last()) {
            tapTimestamps.clear()
        }

        // Drop expired taps outside the sliding window
        while (tapTimestamps.isNotEmpty() && (now - tapTimestamps.first()) > effectiveWindow) {
            tapTimestamps.removeFirst()
        }

        tapTimestamps.addLast(now)
        if (tapTimestamps.size >= threshold) {
            tapTimestamps.clear()
            return true
        }
        return false
    }

    @Synchronized
    fun currentCount(): Int = tapTimestamps.size

    @Synchronized
    fun reset() {
        tapTimestamps.clear()
    }
}

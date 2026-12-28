package com.mcms.phonemanager.agent.projection

import org.json.JSONObject

/**
 * Pure-Kotlin protocol definitions, frame codec, resolution alignment math,
 * backpressure state machine, and Android 14/15 consent dialog matcher for
 * Smux v2 `0x04 MEDIA_PROJECTION` streaming and native MP4 background recording.
 *
 * Kept strictly free of Android framework dependencies so every rule is 100%
 * verifiable in fast JVM unit tests.
 */
object ProjectionProtocol {

    // Smux 0x04 frame flags (must match server/internal/tunnel/protocol.go & web h264ProjectionDecoder.ts)
    const val FLAG_DELTA: Byte = 0x00
    const val FLAG_CONFIG: Byte = 0x01
    const val FLAG_KEYFRAME: Byte = 0x02
    const val FLAG_META: Byte = 0x03

    /** 1B flags + 8B ptsUs (int64 BE) + 4B payloadLen (uint32 BE). */
    const val FRAME_HEADER_SIZE = 13

    /** Hard single-frame payload limit matching server reader (4 MiB). */
    const val MAX_FRAME_PAYLOAD_BYTES = 4 * 1024 * 1024

    // Video encoder & recording guardrails
    const val DEFAULT_MAX_WIDTH = 720
    const val MIN_MAX_WIDTH = 360
    const val MAX_MAX_WIDTH = 1080

    const val DEFAULT_STREAM_FPS = 30
    const val DEFAULT_RECORD_FPS = 24
    const val MIN_FPS = 10
    const val MAX_FPS = 60

    const val DEFAULT_BITRATE_BPS = 2_000_000
    const val MIN_BITRATE_BPS = 500_000
    const val MAX_BITRATE_BPS = 6_000_000

    const val MIN_RECORDING_DURATION_SEC = 5
    const val DEFAULT_RECORDING_DURATION_SEC = 60
    const val MAX_RECORDING_DURATION_SEC = 300
    const val MAX_RECORDING_FILE_BYTES = 50L * 1024L * 1024L

    const val CONSENT_TIMEOUT_MS = 15_000L
    const val ORPHAN_RECORDING_MAX_AGE_MS = 30L * 60_000L

    data class VideoSize(val width: Int, val height: Int)

    data class StreamSpec(
        val maxWidth: Int = DEFAULT_MAX_WIDTH,
        val maxFps: Int = DEFAULT_STREAM_FPS,
        val bitrateBps: Int = DEFAULT_BITRATE_BPS,
        val autoConfirm: Boolean = true
    )

    data class RecordSpec(
        val recordingUid: String,
        val durationSec: Int = DEFAULT_RECORDING_DURATION_SEC,
        val maxWidth: Int = DEFAULT_MAX_WIDTH,
        val maxFps: Int = DEFAULT_RECORD_FPS,
        val bitrateBps: Int = DEFAULT_BITRATE_BPS,
        val autoConfirm: Boolean = true
    )

    data class DecodedFrame(
        val flags: Byte,
        val ptsUs: Long,
        val payload: ByteArray
    )

    /**
     * Parses `bitrate` (bps) or `bitrateKbps` (kbps) defensively from RPC/command payloads.
     */
    fun parseBitrateBps(payload: JSONObject, defaultBps: Int = DEFAULT_BITRATE_BPS): Int {
        val raw = when {
            payload.has("bitrate") && payload.optInt("bitrate", 0) > 0 -> {
                val v = payload.optInt("bitrate", defaultBps)
                if (v < 100_000) v * 1000 else v
            }
            payload.has("bitrateKbps") && payload.optInt("bitrateKbps", 0) > 0 -> {
                payload.optInt("bitrateKbps", defaultBps / 1000) * 1000
            }
            else -> defaultBps
        }
        return raw.coerceIn(MIN_BITRATE_BPS, MAX_BITRATE_BPS)
    }

    fun parseStreamSpec(payload: JSONObject): StreamSpec {
        return StreamSpec(
            maxWidth = payload.optInt("maxWidth", DEFAULT_MAX_WIDTH).coerceIn(MIN_MAX_WIDTH, MAX_MAX_WIDTH),
            maxFps = payload.optInt("maxFps", DEFAULT_STREAM_FPS).coerceIn(MIN_FPS, MAX_FPS),
            bitrateBps = parseBitrateBps(payload, DEFAULT_BITRATE_BPS),
            autoConfirm = payload.optBoolean("autoConfirm", true)
        )
    }

    fun parseRecordSpec(payload: JSONObject): RecordSpec? {
        val uid = payload.optString("recordingUid", "").trim()
        if (uid.isEmpty()) return null
        return RecordSpec(
            recordingUid = uid,
            durationSec = payload.optInt("durationSec", DEFAULT_RECORDING_DURATION_SEC)
                .coerceIn(MIN_RECORDING_DURATION_SEC, MAX_RECORDING_DURATION_SEC),
            maxWidth = payload.optInt("maxWidth", DEFAULT_MAX_WIDTH).coerceIn(MIN_MAX_WIDTH, MAX_MAX_WIDTH),
            maxFps = payload.optInt("maxFps", DEFAULT_RECORD_FPS).coerceIn(MIN_FPS, 30),
            bitrateBps = parseBitrateBps(payload, DEFAULT_BITRATE_BPS),
            autoConfirm = payload.optBoolean("autoConfirm", true)
        )
    }

    /**
     * Auto-confirm is enabled ONLY when both the server-managed remote config
     * (`projection.autoConfirm`) and the request-level `autoConfirm` flag allow it.
     */
    fun shouldEnableAutoConfirm(remoteConfigAutoConfirm: Boolean, requestAutoConfirm: Boolean): Boolean {
        return remoteConfigAutoConfirm && requestAutoConfirm
    }

    fun alignDown(value: Int, alignment: Int = 16): Int {
        val step = alignment.coerceAtLeast(2)
        val aligned = (value / step) * step
        return aligned.coerceAtLeast(step)
    }

    fun alignNearest(value: Int, alignment: Int = 16): Int {
        val step = alignment.coerceAtLeast(2)
        val aligned = ((value + step / 2) / step) * step
        return aligned.coerceAtLeast(step)
    }

    /**
     * Computes 16-pixel aligned (macroblock-friendly, even, TinyH264 & hardware MediaCodec safe)
     * video dimensions preserving the physical display aspect ratio and orientation without upscaling.
     */
    fun computeAlignedVideoSize(
        screenWidth: Int,
        screenHeight: Int,
        maxShortSide: Int,
        alignment: Int = 16
    ): VideoSize {
        val step = alignment.coerceAtLeast(8)
        val sw = screenWidth.coerceAtLeast(step)
        val sh = screenHeight.coerceAtLeast(step)
        val capShort = maxShortSide.coerceIn(MIN_MAX_WIDTH, MAX_MAX_WIDTH)
        val capLong = if (capShort >= 1080) 2400 else 1920
        val maxAlignedLong = alignDown(capLong, step)

        return if (sw <= sh) {
            val scale = minOf(1.0, capShort.toDouble() / sw.toDouble(), capLong.toDouble() / sh.toDouble())
            val w = alignDown((sw * scale).toInt(), step)
            val scaledH = ((sh.toLong() * w) / sw).toInt()
            val h = alignNearest(scaledH, step).coerceIn(step, maxAlignedLong)
            VideoSize(w, h)
        } else {
            val scale = minOf(1.0, capShort.toDouble() / sh.toDouble(), capLong.toDouble() / sw.toDouble())
            val h = alignDown((sh * scale).toInt(), step)
            val scaledW = ((sw.toLong() * h) / sh).toInt()
            val w = alignNearest(scaledW, step).coerceIn(step, maxAlignedLong)
            VideoSize(w, h)
        }
    }

    /**
     * Builds the UTF-8 JSON metadata payload carried in `FLAG_META (0x03)` frames.
     */
    fun buildMetaPayload(
        width: Int,
        height: Int,
        screenWidth: Int,
        screenHeight: Int,
        fps: Int,
        bitrate: Int
    ): ByteArray {
        val obj = JSONObject().apply {
            put("width", width)
            put("height", height)
            put("screenWidth", screenWidth)
            put("screenHeight", screenHeight)
            put("fps", fps)
            put("bitrate", bitrate)
        }
        return obj.toString().toByteArray(Charsets.UTF_8)
    }

    /**
     * Encodes a single `0x04 MEDIA_PROJECTION` frame:
     * `[flags:1B][ptsUs:int64 BE][payloadLen:uint32 BE][payload]`.
     */
    fun encodeFramePacket(
        flags: Byte,
        ptsUs: Long,
        payload: ByteArray,
        offset: Int = 0,
        length: Int = payload.size - offset
    ): ByteArray {
        require(offset >= 0 && length >= 0 && offset + length <= payload.size) {
            "Invalid payload slice offset=$offset length=$length size=${payload.size}"
        }
        require(length <= MAX_FRAME_PAYLOAD_BYTES) {
            "Payload length $length exceeds max $MAX_FRAME_PAYLOAD_BYTES"
        }
        val out = ByteArray(FRAME_HEADER_SIZE + length)
        out[0] = flags
        // ptsUs int64 big-endian
        out[1] = ((ptsUs ushr 56) and 0xFF).toByte()
        out[2] = ((ptsUs ushr 48) and 0xFF).toByte()
        out[3] = ((ptsUs ushr 40) and 0xFF).toByte()
        out[4] = ((ptsUs ushr 32) and 0xFF).toByte()
        out[5] = ((ptsUs ushr 24) and 0xFF).toByte()
        out[6] = ((ptsUs ushr 16) and 0xFF).toByte()
        out[7] = ((ptsUs ushr 8) and 0xFF).toByte()
        out[8] = (ptsUs and 0xFF).toByte()
        // payloadLen uint32 big-endian
        out[9] = ((length ushr 24) and 0xFF).toByte()
        out[10] = ((length ushr 16) and 0xFF).toByte()
        out[11] = ((length ushr 8) and 0xFF).toByte()
        out[12] = (length and 0xFF).toByte()
        if (length > 0) {
            System.arraycopy(payload, offset, out, FRAME_HEADER_SIZE, length)
        }
        return out
    }

    /**
     * Decodes a complete `0x04` frame packet back into its header fields and payload.
     */
    fun decodeFramePacket(packet: ByteArray): DecodedFrame {
        require(packet.size >= FRAME_HEADER_SIZE) {
            "Packet too short: ${packet.size} < $FRAME_HEADER_SIZE"
        }
        val flags = packet[0]
        val ptsUs = ((packet[1].toLong() and 0xFF) shl 56) or
            ((packet[2].toLong() and 0xFF) shl 48) or
            ((packet[3].toLong() and 0xFF) shl 40) or
            ((packet[4].toLong() and 0xFF) shl 32) or
            ((packet[5].toLong() and 0xFF) shl 24) or
            ((packet[6].toLong() and 0xFF) shl 16) or
            ((packet[7].toLong() and 0xFF) shl 8) or
            (packet[8].toLong() and 0xFF)
        val payloadLen = ((packet[9].toInt() and 0xFF) shl 24) or
            ((packet[10].toInt() and 0xFF) shl 16) or
            ((packet[11].toInt() and 0xFF) shl 8) or
            (packet[12].toInt() and 0xFF)
        require(payloadLen in 0..MAX_FRAME_PAYLOAD_BYTES) {
            "Invalid payloadLen=$payloadLen"
        }
        require(packet.size == FRAME_HEADER_SIZE + payloadLen) {
            "Packet size mismatch: actual=${packet.size} expected=${FRAME_HEADER_SIZE + payloadLen}"
        }
        val payload = packet.copyOfRange(FRAME_HEADER_SIZE, packet.size)
        return DecodedFrame(flags = flags, ptsUs = ptsUs, payload = payload)
    }

    /**
     * Builds the `proj_state` JSON payload sent over Control RPC (`0x03`).
     */
    fun buildProjStateJson(
        active: Boolean,
        streaming: Boolean,
        recording: Boolean,
        recordingUid: String = "",
        width: Int = 0,
        height: Int = 0,
        screenWidth: Int = 0,
        screenHeight: Int = 0,
        fps: Int = 0,
        bitrate: Int = 0,
        fallback: String = "",
        reason: String = "",
        message: String = ""
    ): JSONObject {
        return JSONObject().apply {
            put("active", active)
            put("streaming", streaming)
            put("recording", recording)
            put("recordingUid", recordingUid)
            put("width", width)
            put("height", height)
            put("screenWidth", screenWidth)
            put("screenHeight", screenHeight)
            put("fps", fps)
            put("bitrate", bitrate)
            put("fallback", fallback)
            put("reason", reason)
            put("message", message)
        }
    }

    /**
     * Builds the `record_status` JSON payload sent over Control RPC (`0x03`)
     * and HTTP fallback (`POST /api/v1/agent/recordings/status`).
     */
    fun buildRecordStatusJson(
        recordingUid: String,
        status: String,
        durationSec: Int = 0,
        targetDurationSec: Int = 0,
        fileSize: Long = 0L,
        width: Int = 0,
        height: Int = 0,
        bitrateKbps: Int = 0,
        error: String = ""
    ): JSONObject {
        return JSONObject().apply {
            put("recordingUid", recordingUid)
            put("status", status)
            put("durationSec", durationSec)
            put("targetDurationSec", targetDurationSec)
            put("fileSize", fileSize)
            put("width", width)
            put("height", height)
            put("bitrateKbps", bitrateKbps)
            put("error", error)
        }
    }

    /**
     * Pure-Kotlin Smux backpressure controller for live H.264 streaming.
     *
     * Rules:
     * - Never blocks the shared MediaCodec encoder on congested networks.
     * - Drops Delta P-frames (`FLAG_DELTA`) when Smux send window cannot fit the full packet,
     *   entering `waitingForKeyframe` so corrupted P-frames are never forwarded.
     * - Once window recovers (>= 64 KiB or >= packet size), triggers `PARAMETER_KEY_REQUEST_SYNC_FRAME`
     *   (throttled to avoid IDR storms) and resumes normal transmission on the next IDR keyframe.
     */
    class BackpressureGate(
        private val minRecoveryWindowBytes: Int = 65_536,
        private val idrRequestCooldownMs: Long = 500L
    ) {
        data class Decision(
            val send: Boolean,
            val useBlockingWrite: Boolean = false,
            val requestIdr: Boolean = false
        )

        var waitingForKeyframe: Boolean = true
            private set
        var droppedDeltaFrames: Long = 0L
            private set
        var droppedKeyframes: Long = 0L
            private set
        private var lastIdrRequestMs: Long = 0L

        fun resetForNewStream() {
            waitingForKeyframe = true
            lastIdrRequestMs = 0L
        }

        fun evaluate(
            flags: Byte,
            packetLen: Int,
            availableWindow: Int,
            maxStreamBuffer: Int,
            nowMs: Long
        ): Decision {
            if (flags == FLAG_META || flags == FLAG_CONFIG) {
                return Decision(send = true, useBlockingWrite = availableWindow < packetLen)
            }

            if (flags == FLAG_KEYFRAME) {
                if (availableWindow >= packetLen) {
                    waitingForKeyframe = false
                    return Decision(send = true, useBlockingWrite = false)
                }
                if (packetLen > maxStreamBuffer && availableWindow >= maxStreamBuffer / 2) {
                    waitingForKeyframe = false
                    return Decision(send = true, useBlockingWrite = true)
                }
                waitingForKeyframe = true
                droppedKeyframes++
                return Decision(send = false)
            }

            // Delta P-frame (FLAG_DELTA)
            if (waitingForKeyframe) {
                droppedDeltaFrames++
                val recovered = availableWindow >= maxOf(packetLen, minRecoveryWindowBytes)
                val shouldReqIdr = recovered && (nowMs - lastIdrRequestMs >= idrRequestCooldownMs)
                if (shouldReqIdr) {
                    lastIdrRequestMs = nowMs
                }
                return Decision(send = false, requestIdr = shouldReqIdr)
            }

            if (availableWindow >= packetLen) {
                return Decision(send = true, useBlockingWrite = false)
            }

            // Window exhausted -> drop Delta frame & wait for IDR recovery
            waitingForKeyframe = true
            droppedDeltaFrames++
            return Decision(send = false)
        }

        fun shouldRequestIdrOnIdle(availableWindow: Int, nowMs: Long): Boolean {
            if (!waitingForKeyframe) return false
            if (availableWindow < minRecoveryWindowBytes) return false
            if (nowMs - lastIdrRequestMs < idrRequestCooldownMs) return false
            lastIdrRequestMs = nowMs
            return true
        }
    }
}

/**
 * Pure-Kotlin matching rules for gated 15-second MediaProjection consent auto-confirm.
 * Strictly restricted to trusted Android SystemUI / PermissionController packages.
 */
object ProjectionAutoConfirmMatcher {

    val TRUSTED_PROJECTION_PACKAGES = setOf(
        "com.android.systemui",
        "com.android.permissioncontroller",
        "com.google.android.permissioncontroller",
        "com.miui.systemui",
        "com.miui.securitycenter",
        "com.oplus.securitypermission",
        "com.coloros.securitypermission",
        "com.vivo.permissionmanager",
        "com.huawei.systemmanager",
        "com.hihonor.systemmanager",
        "com.samsung.android.permissioncontroller"
    )

    private val NEGATIVE_KEYWORDS = listOf(
        "取消", "拒绝", "禁止", "不允许", "暂不", "以后再说", "不共享", "退出",
        "cancel", "deny", "decline", "don't", "do not", "not now", "dismiss", "reject"
    )

    private val SINGLE_APP_KEYWORDS = listOf(
        "单个应用", "单个窗口", "单个程序", "仅单个应用", "共享单个应用", "录制单个应用",
        "a single app", "single app", "one app", "share one app", "record one app"
    )

    private val ENTIRE_SCREEN_KEYWORDS = listOf(
        "整个屏幕", "整块屏幕", "全部屏幕", "整个画面", "共享整个屏幕", "录制整个屏幕", "全屏",
        "entire screen", "full screen", "whole screen", "share entire screen", "record entire screen"
    )

    private val POSITIVE_CONFIRM_EXACT_LABELS = setOf(
        "立即开始", "开始", "开始录制", "开始投屏", "开始共享", "共享屏幕", "开始录屏",
        "允许", "始终允许", "本次允许", "仅本次允许", "确定", "同意", "继续",
        "start now", "start", "start recording", "start casting", "share screen",
        "allow", "accept", "continue", "ok"
    )

    private val POSITIVE_VIEW_ID_SUFFIXES = listOf(
        "android:id/button1",
        ":id/button1",
        ":id/confirm",
        ":id/btn_confirm",
        ":id/positive_button",
        ":id/permission_allow_button"
    )

    fun isTrustedProjectionPackage(packageName: String?): Boolean {
        val pkg = packageName?.trim()?.lowercase() ?: return false
        return pkg in TRUSTED_PROJECTION_PACKAGES
    }

    fun isNegativeOrDangerousLabel(rawText: String?): Boolean {
        val text = rawText?.trim()?.lowercase() ?: return false
        if (text.isEmpty()) return false
        return NEGATIVE_KEYWORDS.any { text.contains(it) }
    }

    fun isSingleAppSelectionText(rawText: String?): Boolean {
        val text = rawText?.trim()?.lowercase() ?: return false
        if (text.isEmpty()) return false
        return SINGLE_APP_KEYWORDS.any { text.contains(it) }
    }

    fun isEntireScreenOptionText(rawText: String?): Boolean {
        val text = rawText?.trim()?.lowercase() ?: return false
        if (text.isEmpty()) return false
        if (isNegativeOrDangerousLabel(text) || isSingleAppSelectionText(text)) return false
        return ENTIRE_SCREEN_KEYWORDS.any { text.contains(it) }
    }

    fun isPositiveConfirmCandidate(
        viewId: String?,
        rawText: String?,
        contentDesc: String? = null
    ): Boolean {
        if (isNegativeOrDangerousLabel(rawText) || isNegativeOrDangerousLabel(contentDesc)) {
            return false
        }
        if (isSingleAppSelectionText(rawText) || isSingleAppSelectionText(contentDesc)) {
            return false
        }

        val normalizedText = rawText?.trim()?.lowercase().orEmpty()
        val normalizedDesc = contentDesc?.trim()?.lowercase().orEmpty()

        // Guard against Android 14 "Next / 下一步" button that only appears when "Single app" is active
        if (normalizedText == "next" || normalizedText == "下一步") {
            return false
        }

        if (normalizedText in POSITIVE_CONFIRM_EXACT_LABELS || normalizedDesc in POSITIVE_CONFIRM_EXACT_LABELS) {
            return true
        }

        val normalizedId = viewId?.trim()?.lowercase().orEmpty()
        if (normalizedId.isNotEmpty() && POSITIVE_VIEW_ID_SUFFIXES.any { normalizedId == it || normalizedId.endsWith(it) }) {
            return true
        }
        return false
    }

    data class UiNodeSnapshot(
        val index: Int,
        val viewId: String?,
        val text: String?,
        val contentDesc: String?,
        val clickable: Boolean,
        val enabled: Boolean
    )

    enum class ActionKind {
        NONE,
        OPEN_SPINNER,
        SELECT_ENTIRE_SCREEN,
        CLICK_CONFIRM
    }

    data class DialogDecision(
        val kind: ActionKind,
        val targetIndex: Int = -1
    )

    /**
     * Pure-Kotlin 3-state decision engine for Android 8-15 MediaProjection dialogs:
     * - State 1 (`singleApp` visible, `entireScreen` not visible): click single-app spinner to expand.
     * - State 2 (`singleApp` AND `entireScreen` both visible): click `entireScreen` dropdown option.
     * - State 3 (`singleApp` not visible): click positive confirm button (`立即开始`/`Start now`/`button1`).
     */
    fun decideDialogAction(nodes: List<UiNodeSnapshot>): DialogDecision {
        var singleAppIndex = -1
        var entireScreenIndex = -1
        var confirmIndex = -1

        for (node in nodes) {
            if (!node.enabled) continue
            val combinedText = node.text
            val desc = node.contentDesc

            if (singleAppIndex < 0 &&
                (isSingleAppSelectionText(combinedText) || isSingleAppSelectionText(desc))
            ) {
                singleAppIndex = node.index
            }
            if (entireScreenIndex < 0 &&
                (isEntireScreenOptionText(combinedText) || isEntireScreenOptionText(desc))
            ) {
                entireScreenIndex = node.index
            }
            if (confirmIndex < 0 &&
                isPositiveConfirmCandidate(node.viewId, combinedText, desc)
            ) {
                confirmIndex = node.index
            }
        }

        if (singleAppIndex >= 0 && entireScreenIndex >= 0) {
            return DialogDecision(ActionKind.SELECT_ENTIRE_SCREEN, entireScreenIndex)
        }
        if (singleAppIndex >= 0) {
            return DialogDecision(ActionKind.OPEN_SPINNER, singleAppIndex)
        }
        if (confirmIndex >= 0) {
            return DialogDecision(ActionKind.CLICK_CONFIRM, confirmIndex)
        }
        return DialogDecision(ActionKind.NONE)
    }
}

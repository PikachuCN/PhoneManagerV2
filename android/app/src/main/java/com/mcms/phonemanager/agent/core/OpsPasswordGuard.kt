package com.mcms.phonemanager.agent.core

import android.content.Context
import android.os.SystemClock
import java.security.MessageDigest

/**
 * Constant-time SHA-256 operations diagnostics password verifier with brute-force lockout.
 *
 * Stored hash format (synchronized from server remote config `security.opsPasswordHash`):
 * `sha256$<saltHex>$<digestHex>`, where `digestHex = lowercaseHex(SHA-256(saltHex + ":" + input))`.
 *
 * Security invariants:
 * - Unbound devices (`!AgentConfig.isEnrolled(context)`) ALWAYS return `false` from
 *   [isPasswordRequired] so first-time field provisioning / diagnostics is never blocked.
 * - Uses monotonic clock (`elapsedRealtime`, JVM fallback `nanoTime`) for the 30-second
 *   5-failure lockout so manipulating wall-clock time cannot bypass cooldown.
 * - Zero plaintext password is ever stored on the device.
 */
object OpsPasswordGuard {

    const val KEY_PASSWORD_REQUIRED = "security.opsPasswordRequired"
    const val KEY_PASSWORD_HASH = "security.opsPasswordHash"

    const val MAX_FAILED_ATTEMPTS = 5
    const val LOCKOUT_DURATION_MS = 30_000L

    data class VerifyResult(
        val ok: Boolean,
        val lockedRemainingSec: Long = 0L,
        val remainingAttempts: Int = 0,
        val message: String = ""
    )

    private val lock = Any()
    private var failedAttempts: Int = 0
    private var lockoutUntilMs: Long = 0L

    @Volatile
    internal var monotonicClockMs: () -> Long = { defaultMonotonicClockMs() }

    internal fun defaultMonotonicClockMs(): Long {
        val elapsed = try {
            SystemClock.elapsedRealtime()
        } catch (_: Throwable) {
            0L
        }
        return if (elapsed > 0L) elapsed else System.nanoTime() / 1_000_000L
    }

    internal fun resetForTest() {
        synchronized(lock) {
            failedAttempts = 0
            lockoutUntilMs = 0L
        }
        monotonicClockMs = { defaultMonotonicClockMs() }
    }

    /**
     * Resolves the active salted SHA-256 admin password hash, or `""` when password protection is off:
     * 1. If remote config explicitly sets `security.opsPasswordRequired == false` -> disabled (`""`).
     * 2. If remote config explicitly sets `security.opsPasswordRequired == true`:
     *    - When enrolled, uses valid remote `security.opsPasswordHash` (or valid bootstrap hash fallback).
     *    - When unenrolled, returns valid bootstrap hash if embedded in APK (else `""` so unbound generic
     *      devices are never locked out).
     * 3. If remote config has NOT set `security.opsPasswordRequired` and APK carries a valid bootstrap
     *    `opsPasswordHash` -> immediately enforced (even offline / before enrollment finishes).
     */
    fun resolveActivePasswordHash(context: Context?): String {
        val remoteReqRaw = AgentConfig.getRemoteString(context, KEY_PASSWORD_REQUIRED, "").trim().lowercase()
        val remoteHash = AgentConfig.getRemoteString(context, KEY_PASSWORD_HASH, "").trim()
        val bootstrapHash = AgentConfig.getBootstrapOpsPasswordHash(context).trim()

        if (remoteReqRaw == "false" || remoteReqRaw == "0" || remoteReqRaw == "no" || remoteReqRaw == "off") {
            return ""
        }
        if (remoteReqRaw == "true" || remoteReqRaw == "1" || remoteReqRaw == "yes" || remoteReqRaw == "on") {
            if (!AgentConfig.isEnrolled(context)) {
                return if (isValidHashFormat(bootstrapHash)) bootstrapHash else ""
            }
            return when {
                isValidHashFormat(remoteHash) -> remoteHash
                isValidHashFormat(bootstrapHash) -> bootstrapHash
                else -> ""
            }
        }
        return if (isValidHashFormat(bootstrapHash)) bootstrapHash else ""
    }

    /** Returns `true` when an effective salted SHA-256 admin password hash is active. */
    fun isPasswordRequired(context: Context?): Boolean =
        resolveActivePasswordHash(context).isNotEmpty()

    /** Returns remaining lockout seconds (0 if not locked or cooldown expired). */
    fun checkLockoutRemainingSec(context: Context?): Long {
        synchronized(lock) {
            return checkLockoutRemainingSecLocked()
        }
    }

    /** Verifies [password] in constant time and enforces 5-attempt / 30-second cooldown. */
    fun verify(context: Context?, password: String): VerifyResult {
        synchronized(lock) {
            val activeHash = resolveActivePasswordHash(context)
            if (activeHash.isEmpty()) {
                failedAttempts = 0
                lockoutUntilMs = 0L
                return VerifyResult(
                    ok = true,
                    lockedRemainingSec = 0L,
                    remainingAttempts = MAX_FAILED_ATTEMPTS,
                    message = "未启用管理员密码保护"
                )
            }

            val lockedSec = checkLockoutRemainingSecLocked()
            if (lockedSec > 0L) {
                return VerifyResult(
                    ok = false,
                    lockedRemainingSec = lockedSec,
                    remainingAttempts = 0,
                    message = "错误次数过多，请 ${lockedSec} 秒后再试"
                )
            }

            if (verifyAgainstHash(activeHash, password)) {
                failedAttempts = 0
                lockoutUntilMs = 0L
                return VerifyResult(
                    ok = true,
                    lockedRemainingSec = 0L,
                    remainingAttempts = MAX_FAILED_ATTEMPTS,
                    message = "验证通过"
                )
            }

            failedAttempts++
            if (failedAttempts >= MAX_FAILED_ATTEMPTS) {
                lockoutUntilMs = monotonicClockMs() + LOCKOUT_DURATION_MS
                val sec = (LOCKOUT_DURATION_MS + 999L) / 1000L
                return VerifyResult(
                    ok = false,
                    lockedRemainingSec = sec,
                    remainingAttempts = 0,
                    message = "连续输错 $MAX_FAILED_ATTEMPTS 次，已锁定 ${sec} 秒"
                )
            }

            val remain = (MAX_FAILED_ATTEMPTS - failedAttempts).coerceAtLeast(0)
            return VerifyResult(
                ok = false,
                lockedRemainingSec = 0L,
                remainingAttempts = remain,
                message = "管理员密码错误，还可尝试 $remain 次"
            )
        }
    }

    /** Validates the strict `sha256$<saltHex>$<64-char-hex>` structure. */
    fun isValidHashFormat(storedHash: String?): Boolean {
        val raw = storedHash?.trim().orEmpty()
        val parts = raw.split('$')
        if (parts.size != 3) return false
        if (!parts[0].equals("sha256", ignoreCase = true)) return false
        val salt = parts[1]
        val digestHex = parts[2]
        if (salt.isEmpty() || salt.length > 64 || !isHexString(salt)) return false
        if (digestHex.length != 64 || !isHexString(digestHex)) return false
        return true
    }

    /** Computes `sha256$<saltHex>$<digestHex>` for `SHA-256(saltHex + ":" + input)`. */
    fun computeSaltedHash(saltHex: String, input: String): String {
        val cleanSalt = saltHex.trim().lowercase()
        val digestBytes = sha256Bytes("$cleanSalt:$input")
        return "sha256$$cleanSalt$${toLowerHex(digestBytes)}"
    }

    /** Constant-time verification of [input] against a `sha256$<saltHex>$<digestHex>` string. */
    fun verifyAgainstHash(storedHash: String?, input: String): Boolean {
        val raw = storedHash?.trim().orEmpty()
        if (!isValidHashFormat(raw)) return false
        val parts = raw.split('$')
        val salt = parts[1]
        val expectedBytes = hexToBytes(parts[2]) ?: return false
        val actualBytes = sha256Bytes("$salt:$input")
        return constantTimeEquals(actualBytes, expectedBytes)
    }

    private fun checkLockoutRemainingSecLocked(): Long {
        if (lockoutUntilMs <= 0L) return 0L
        val now = monotonicClockMs()
        val remainMs = lockoutUntilMs - now
        if (remainMs <= 0L) {
            lockoutUntilMs = 0L
            failedAttempts = 0
            return 0L
        }
        return (remainMs + 999L) / 1000L
    }

    private fun sha256Bytes(text: String): ByteArray {
        val md = MessageDigest.getInstance("SHA-256")
        return md.digest(text.toByteArray(Charsets.UTF_8))
    }

    private fun constantTimeEquals(a: ByteArray, b: ByteArray): Boolean {
        if (a.size != b.size) return false
        var diff = 0
        for (i in a.indices) {
            diff = diff or ((a[i].toInt() and 0xFF) xor (b[i].toInt() and 0xFF))
        }
        return diff == 0
    }

    private fun isHexString(s: String): Boolean {
        if (s.isEmpty()) return false
        for (ch in s) {
            val ok = ch in '0'..'9' || ch in 'a'..'f' || ch in 'A'..'F'
            if (!ok) return false
        }
        return true
    }

    private fun hexToBytes(hex: String): ByteArray? {
        if (hex.length % 2 != 0) return null
        val out = ByteArray(hex.length / 2)
        for (i in out.indices) {
            val hi = hexNibble(hex[i * 2])
            val lo = hexNibble(hex[i * 2 + 1])
            if (hi < 0 || lo < 0) return null
            out[i] = ((hi shl 4) or lo).toByte()
        }
        return out
    }

    private fun hexNibble(ch: Char): Int = when (ch) {
        in '0'..'9' -> ch - '0'
        in 'a'..'f' -> ch - 'a' + 10
        in 'A'..'F' -> ch - 'A' + 10
        else -> -1
    }

    private fun toLowerHex(bytes: ByteArray): String {
        val chars = CharArray(bytes.size * 2)
        val digits = "0123456789abcdef"
        for (i in bytes.indices) {
            val v = bytes[i].toInt() and 0xFF
            chars[i * 2] = digits[v ushr 4]
            chars[i * 2 + 1] = digits[v and 0x0F]
        }
        return String(chars)
    }
}

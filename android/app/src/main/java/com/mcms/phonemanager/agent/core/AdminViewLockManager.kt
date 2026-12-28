package com.mcms.phonemanager.agent.core

import android.os.SystemClock

/**
 * Process-wide monotonic-clock state machine controlling whether [com.mcms.phonemanager.agent.ui.MainActivity]
 * displays the minimal locked view or the full unlocked Administrator view.
 *
 * Security invariants:
 * - Always starts locked (`isUnlocked() == false`) on cold start / process restart.
 * - Uses monotonic clock (`elapsedRealtime`, JVM fallback `nanoTime`) so changing wall-clock time
 *   cannot extend an unlocked session.
 * - Automatically relocks after >= [AUTO_RELOCK_TIMEOUT_MS] (3 minutes) in background or screen-off,
 *   while allowing quick trips to System Settings (e.g. granting Accessibility or Battery whitelist)
 *   without re-entering the admin password.
 */
object AdminViewLockManager {

    const val AUTO_RELOCK_TIMEOUT_MS = 180_000L // 3 minutes

    private val lock = Any()
    private var unlocked: Boolean = false
    private var activityStopped: Boolean = false
    private var lastStoppedAtMs: Long = 0L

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
            unlocked = false
            activityStopped = false
            lastStoppedAtMs = 0L
        }
        monotonicClockMs = { defaultMonotonicClockMs() }
    }

    /** Returns `true` only when unlocked and not yet expired by background timeout. */
    fun isUnlocked(): Boolean {
        synchronized(lock) {
            if (!unlocked) return false
            if (activityStopped) {
                val elapsed = (monotonicClockMs() - lastStoppedAtMs).coerceAtLeast(0L)
                if (elapsed >= AUTO_RELOCK_TIMEOUT_MS) {
                    return false
                }
            }
            return true
        }
    }

    /** Unlocks full administrator view until [lock] is called or 3-min background timeout expires. */
    fun unlock() {
        synchronized(lock) {
            unlocked = true
            activityStopped = false
            lastStoppedAtMs = 0L
        }
    }

    /** Immediately locks back to the minimal status view. */
    fun lock() {
        synchronized(lock) {
            unlocked = false
            activityStopped = false
            lastStoppedAtMs = 0L
        }
    }

    /** Records monotonic timestamp when MainActivity leaves foreground (background / screen off). */
    fun onActivityStopped() {
        synchronized(lock) {
            if (unlocked && !activityStopped) {
                activityStopped = true
                lastStoppedAtMs = monotonicClockMs()
            }
        }
    }

    /**
     * Called from MainActivity `onStart()`.
     * Returns `true` if the view was previously unlocked and has just auto-relocked because the app
     * stayed in background / screen-off for >= [AUTO_RELOCK_TIMEOUT_MS].
     */
    fun onActivityStarted(): Boolean {
        synchronized(lock) {
            if (!unlocked) {
                activityStopped = false
                lastStoppedAtMs = 0L
                return false
            }
            if (activityStopped) {
                val elapsed = (monotonicClockMs() - lastStoppedAtMs).coerceAtLeast(0L)
                activityStopped = false
                lastStoppedAtMs = 0L
                if (elapsed >= AUTO_RELOCK_TIMEOUT_MS) {
                    unlocked = false
                    return true
                }
            }
            return false
        }
    }
}

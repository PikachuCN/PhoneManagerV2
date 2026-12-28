package com.mcms.phonemanager.agent.ime

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.inputmethod.InputMethodManager
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.OtaUpgradeManager
import com.mcms.phonemanager.agent.core.RingLogBuffer
import java.util.concurrent.atomic.AtomicLong

/**
 * Manages state detection, ref-counted remote-control sessions, and `WRITE_SECURE_SETTINGS`
 * seamless switching/restoration for [AgentInputMethodService].
 *
 * Safety invariants:
 * - Never leaks an Activity context (always uses `applicationContext` for state/settings).
 * - Persists the user's previous `DEFAULT_INPUT_METHOD` in Device Protected Storage
 *   (`AgentConfig.K_SAVED_PREVIOUS_IME_ID`) before switching so even an unexpected process
 *   restart restores the user's regular keyboard cleanly on recovery.
 * - Uses session reason keys so duplicate `start` signals for the same session never leak refcount.
 */
object ImeController {

    const val IME_ID = "com.mcms.phonemanager.agent/.ime.AgentInputMethodService"
    private const val IME_FULL_ID =
        "com.mcms.phonemanager.agent/com.mcms.phonemanager.agent.ime.AgentInputMethodService"
    private const val IME_CLASS_NAME =
        "com.mcms.phonemanager.agent.ime.AgentInputMethodService"

    private val sessionLock = Any()
    private val activeSessions = LinkedHashSet<String>()
    private val transientSeq = AtomicLong(0L)
    private val mainHandler = Handler(Looper.getMainLooper())

    fun isOurImeId(raw: String?): Boolean {
        if (raw.isNullOrBlank()) return false
        val base = raw.substringBefore(';').trim()
        return base == IME_ID || base == IME_FULL_ID
    }

    fun isImeEnabled(context: Context): Boolean {
        val appCtx = context.applicationContext ?: context
        try {
            val imm = appCtx.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
            val enabledList = imm?.enabledInputMethodList
            if (enabledList != null) {
                for (info in enabledList) {
                    if (isOurImeId(info.id) ||
                        (info.packageName == appCtx.packageName && info.serviceName == IME_CLASS_NAME)
                    ) {
                        return true
                    }
                }
            }
        } catch (_: Exception) {
        }
        return try {
            val raw = Settings.Secure.getString(
                appCtx.contentResolver,
                Settings.Secure.ENABLED_INPUT_METHODS
            ).orEmpty()
            raw.split(':').any { isOurImeId(it) }
        } catch (_: Exception) {
            false
        }
    }

    fun isImeSelected(context: Context): Boolean {
        val appCtx = context.applicationContext ?: context
        try {
            val cur = Settings.Secure.getString(
                appCtx.contentResolver,
                Settings.Secure.DEFAULT_INPUT_METHOD
            )
            if (!cur.isNullOrBlank()) {
                return isOurImeId(cur)
            }
        } catch (_: Exception) {
        }
        return AgentInputMethodService.isRunning()
    }

    fun canAutoSwitchIme(context: Context): Boolean {
        val appCtx = context.applicationContext ?: context
        return try {
            appCtx.checkSelfPermission(Manifest.permission.WRITE_SECURE_SETTINGS) ==
                PackageManager.PERMISSION_GRANTED
        } catch (_: Exception) {
            false
        }
    }

    fun isRemoteControlActive(): Boolean = synchronized(sessionLock) {
        activeSessions.isNotEmpty()
    }

    fun activeSessionCount(): Int = synchronized(sessionLock) {
        activeSessions.size
    }

    /**
     * Acquires a named remote IME session (e.g. `"acc_session"` or `"proj_session"`).
     * Idempotent per [reason] so repeated start frames never leak refcounts.
     */
    fun acquireRemoteImeSession(context: Context, reason: String): Boolean {
        val appCtx = context.applicationContext ?: context
        val key = reason.trim().ifEmpty { "remote_session" }
        var switched = false
        synchronized(sessionLock) {
            val wasEmpty = activeSessions.isEmpty()
            activeSessions.add(key)
            if (canAutoSwitchIme(appCtx)) {
                switched = switchToAgentImeLocked(appCtx, key, log = wasEmpty || !isImeSelected(appCtx))
            }
        }
        AgentInputMethodService.getInstance()?.refreshUiMode()
        return switched || isImeSelected(appCtx)
    }

    /**
     * Acquires a unique transient session token (e.g. for single-shot clipboard read)
     * that MUST be released via [releaseRemoteImeSession] in a `finally` block.
     */
    fun acquireTransientImeSession(context: Context, prefix: String = "transient"): String {
        val token = "${prefix}_${transientSeq.incrementAndGet()}"
        acquireRemoteImeSession(context, token)
        return token
    }

    /**
     * Releases a previously acquired remote IME session. When active session count reaches 0,
     * restores the persisted previous `DEFAULT_INPUT_METHOD` cleanly.
     */
    fun releaseRemoteImeSession(context: Context, reason: String) {
        val appCtx = context.applicationContext ?: context
        val key = reason.trim().ifEmpty { "remote_session" }
        var becameIdle = false
        synchronized(sessionLock) {
            activeSessions.remove(key)
            if (activeSessions.isEmpty()) {
                becameIdle = true
                restorePreviousImeLocked(appCtx, "release:$key")
            }
        }
        if (becameIdle) {
            AgentInputMethodService.getInstance()?.refreshUiMode()
        }
    }

    /**
     * Force-clears all active remote IME sessions and restores the user's previous IME.
     * Invoked on tunnel disconnect, unbind, and `CoreManageService.onDestroy()`.
     */
    fun releaseAllRemoteImeSessions(context: Context, reason: String = "cleanup") {
        val appCtx = context.applicationContext ?: context
        synchronized(sessionLock) {
            activeSessions.clear()
            restorePreviousImeLocked(appCtx, reason)
        }
        AgentInputMethodService.getInstance()?.refreshUiMode()
    }

    /**
     * Called on `CoreManageService.onCreate()` to restore the user's original IME if a prior
     * process crash occurred mid-remote-session while Agent IME was auto-selected.
     */
    fun recoverSavedImeIfOrphaned(context: Context) {
        val appCtx = context.applicationContext ?: context
        synchronized(sessionLock) {
            if (activeSessions.isNotEmpty()) return
            val saved = AgentConfig.getSavedPreviousImeId(appCtx)
            if (saved.isBlank()) return
            if (isImeSelected(appCtx) && canAutoSwitchIme(appCtx)) {
                restorePreviousImeLocked(appCtx, "startup_recovery")
            } else if (!isImeSelected(appCtx)) {
                // User already switched back manually
                AgentConfig.clearSavedPreviousImeId(appCtx)
            }
        }
    }

    /**
     * Ensures Agent IME is currently selected if `WRITE_SECURE_SETTINGS` is granted (useful if
     * the user manually toggled keyboards during an active remote session).
     */
    fun ensureAgentImeSelected(context: Context, reason: String = "input_cmd"): Boolean {
        val appCtx = context.applicationContext ?: context
        if (isImeSelected(appCtx)) return true
        if (!canAutoSwitchIme(appCtx)) return false
        val ok = synchronized(sessionLock) {
            switchToAgentImeLocked(appCtx, reason, log = true)
        }
        AgentInputMethodService.getInstance()?.refreshUiMode()
        return ok
    }

    private fun switchToAgentImeLocked(context: Context, reason: String, log: Boolean): Boolean {
        return try {
            val cr = context.contentResolver
            val currentDefault = Settings.Secure.getString(cr, Settings.Secure.DEFAULT_INPUT_METHOD).orEmpty().trim()
            if (currentDefault.isNotEmpty() && !isOurImeId(currentDefault)) {
                val existingSaved = AgentConfig.getSavedPreviousImeId(context)
                if (existingSaved.isBlank() || isOurImeId(existingSaved)) {
                    AgentConfig.setSavedPreviousImeId(context, currentDefault)
                }
            }

            // Ensure Agent IME is present in ENABLED_INPUT_METHODS before setting DEFAULT_INPUT_METHOD
            val currentEnabled = Settings.Secure.getString(cr, Settings.Secure.ENABLED_INPUT_METHODS).orEmpty().trim()
            val entries = currentEnabled.split(':').filter { it.isNotBlank() }
            if (!entries.any { isOurImeId(it) }) {
                val updatedEnabled = if (entries.isEmpty()) {
                    IME_ID
                } else {
                    (entries + IME_ID).joinToString(":")
                }
                Settings.Secure.putString(cr, Settings.Secure.ENABLED_INPUT_METHODS, updatedEnabled)
            }

            if (!isOurImeId(currentDefault)) {
                Settings.Secure.putString(cr, Settings.Secure.DEFAULT_INPUT_METHOD, IME_ID)
                if (log) {
                    RingLogBuffer.i("IME", "Auto-switched to Agent IME (reason=$reason, prev=$currentDefault)")
                }
            }
            true
        } catch (e: Exception) {
            RingLogBuffer.w("IME", "Auto-switch to Agent IME failed ($reason): ${e.message}")
            false
        }
    }

    private fun restorePreviousImeLocked(context: Context, reason: String) {
        val savedPrev = AgentConfig.getSavedPreviousImeId(context)
        if (savedPrev.isBlank() || isOurImeId(savedPrev)) {
            if (savedPrev.isNotBlank()) AgentConfig.clearSavedPreviousImeId(context)
            return
        }
        if (!canAutoSwitchIme(context)) {
            AgentConfig.clearSavedPreviousImeId(context)
            return
        }
        try {
            val cr = context.contentResolver
            val cur = Settings.Secure.getString(cr, Settings.Secure.DEFAULT_INPUT_METHOD).orEmpty().trim()
            if (isOurImeId(cur)) {
                Settings.Secure.putString(cr, Settings.Secure.DEFAULT_INPUT_METHOD, savedPrev)
                RingLogBuffer.i("IME", "Restored previous IME=$savedPrev (reason=$reason)")
            }
            AgentConfig.clearSavedPreviousImeId(context)
        } catch (e: Exception) {
            RingLogBuffer.w("IME", "Failed restoring previous IME ($savedPrev): ${e.message}")
        }
    }

    fun openImeSettings(context: Context): Boolean {
        val appCtx = context.applicationContext ?: context
        val intent = Intent(Settings.ACTION_INPUT_METHOD_SETTINGS).apply {
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        return try {
            val fgActivity = OtaUpgradeManager.getLiveForegroundActivity()
            val accSvc = AgentAccessibilityService.getInstance()
            when {
                fgActivity != null -> fgActivity.startActivity(intent)
                accSvc != null -> accSvc.startActivity(intent)
                else -> appCtx.startActivity(intent)
            }
            true
        } catch (e: Exception) {
            RingLogBuffer.w("IME", "Failed opening IME settings: ${e.message}")
            false
        }
    }

    fun showImePicker(context: Context): Boolean {
        val appCtx = context.applicationContext ?: context
        mainHandler.post {
            try {
                val targetCtx: Context = OtaUpgradeManager.getLiveForegroundActivity()
                    ?: AgentInputMethodService.getInstance()
                    ?: appCtx
                val imm = targetCtx.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
                if (imm != null) {
                    imm.showInputMethodPicker()
                } else {
                    openImeSettings(appCtx)
                }
            } catch (e: Exception) {
                RingLogBuffer.w("IME", "showInputMethodPicker failed, opening settings: ${e.message}")
                openImeSettings(appCtx)
            }
        }
        return true
    }
}

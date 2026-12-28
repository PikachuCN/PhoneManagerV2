package com.mcms.phonemanager.agent.ime

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.PersistableBundle
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.core.RingLogBuffer
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext

/**
 * Main-thread safe, zero-idle-overhead Android clipboard bridge.
 *
 * Capabilities:
 * - Writes clipboard text safely on Main thread with Android 13+ `EXTRA_IS_SENSITIVE` masking
 *   and optional 3-tier auto-paste (`AgentIME` -> Accessibility `ACTION_PASTE` -> `ACTION_SET_TEXT`).
 * - Reads real system clipboard leveraging Android 10-15 Default-IME exemption:
 *   1) Direct read when Agent IME is active (`source="ime"`).
 *   2) Transient auto-switch when `WRITE_SECURE_SETTINGS` is granted (`source="ime_transient"`, <=350ms).
 *   3) Direct try -> Accessibility focused node text fallback (`source="focus_fallback"`, `needsIme=true`).
 * - On-demand `OnPrimaryClipChangedListener` registered ONLY during active remote sessions,
 *   filtering self-written echoes and immediately unregistered on disconnect (0 idle overhead).
 */
object ClipboardBridge {

    data class ClipboardReadResult(
        val ok: Boolean,
        val text: String,
        val source: String,
        val needsIme: Boolean = false,
        val message: String = ""
    )

    data class ClipboardWriteResult(
        val ok: Boolean,
        val autoPasted: Boolean = false,
        val channel: String = "clipboard",
        val message: String = ""
    )

    private const val SELF_ECHO_WINDOW_MS = 2_500L
    private const val DUPLICATE_EMIT_WINDOW_MS = 1_000L
    private const val TRANSIENT_IME_WAIT_MAX_MS = 350L
    private const val TRANSIENT_IME_POLL_STEP_MS = 35L

    private val watchLock = Any()
    private val mainHandler = Handler(Looper.getMainLooper())

    @Volatile private var lastSelfWrittenText: String? = null
    @Volatile private var lastSelfWrittenAtMs: Long = 0L
    @Volatile private var lastEmittedText: String? = null
    @Volatile private var lastEmittedAtMs: Long = 0L

    private var activeWatchManager: ClipboardManager? = null
    private var activeWatchListener: ClipboardManager.OnPrimaryClipChangedListener? = null
    @Volatile private var activeWatchCallback: ((text: String, source: String) -> Unit)? = null

    /**
     * Writes [text] to the Android system clipboard on the Main thread.
     * Supports Android 13+ `ClipDescription.EXTRA_IS_SENSITIVE` to suppress floating previews,
     * and optional [autoPaste] with 3-tier fallback.
     */
    suspend fun writeClipboard(
        context: Context,
        text: String,
        sensitive: Boolean = false,
        autoPaste: Boolean = false
    ): ClipboardWriteResult {
        val appCtx = context.applicationContext ?: context
        val written = withContext(Dispatchers.Main.immediate) {
            try {
                val cm = appCtx.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                    ?: return@withContext false
                lastSelfWrittenText = text
                lastSelfWrittenAtMs = System.currentTimeMillis()
                val clip = ClipData.newPlainText("pm_clip", text)
                if (sensitive && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    clip.description.extras = PersistableBundle().apply {
                        putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
                    }
                }
                cm.setPrimaryClip(clip)
                true
            } catch (e: Exception) {
                RingLogBuffer.w("Clipboard", "writeClipboard failed: ${e.message}")
                false
            }
        }

        if (!written) {
            return ClipboardWriteResult(
                ok = false,
                autoPasted = false,
                channel = "none",
                message = "写入系统剪贴板失败"
            )
        }

        if (!autoPaste) {
            return ClipboardWriteResult(
                ok = true,
                autoPasted = false,
                channel = "clipboard",
                message = if (sensitive) "已安全写入手机剪贴板（隐藏明文预览）" else "已写入手机剪贴板"
            )
        }

        // Auto-paste 3-tier chain: 1) Active Agent IME -> 2) Accessibility ACTION_PASTE -> 3) ACTION_SET_TEXT
        val ime = AgentInputMethodService.getInstance()
        if (ime != null && ime.hasActiveInputConnection()) {
            val imeRes = ime.commitTextInstant(text, replaceExisting = false, autoSend = false)
            if (imeRes.ok) {
                return ClipboardWriteResult(
                    ok = true,
                    autoPasted = true,
                    channel = "ime_instant",
                    message = "已写入剪贴板并通过输入法自动粘贴"
                )
            }
        }

        val acc = AgentAccessibilityService.getInstance()
        if (acc != null) {
            if (acc.performPasteOnFocusedNode(null)) {
                return ClipboardWriteResult(
                    ok = true,
                    autoPasted = true,
                    channel = "acc_paste",
                    message = "已写入剪贴板并自动粘贴"
                )
            }
            if (acc.performSetText(text, null)) {
                return ClipboardWriteResult(
                    ok = true,
                    autoPasted = true,
                    channel = "acc_set_text",
                    message = "已写入剪贴板并填入当前焦点框"
                )
            }
        }

        return ClipboardWriteResult(
            ok = true,
            autoPasted = false,
            channel = "clipboard",
            message = "已写入手机剪贴板（未检测到聚焦输入框，请在手机上长按粘贴）"
        )
    }

    /**
     * Reads phone clipboard text using the highest-privilege available channel:
     * 1. Direct read when Agent IME is active (`source="ime"`).
     * 2. Transient auto-switch if `WRITE_SECURE_SETTINGS` is granted (`source="ime_transient"`, <=350ms).
     * 3. Direct try -> Accessibility focused node text fallback (`source="focus_fallback"`, `needsIme=true`).
     */
    suspend fun readClipboard(context: Context): ClipboardReadResult {
        val appCtx = context.applicationContext ?: context

        // Path 1: Agent IME is currently selected / active
        if (ImeController.isImeSelected(appCtx) || AgentInputMethodService.isRunning()) {
            val readCtx: Context = AgentInputMethodService.getInstance() ?: appCtx
            val txt = readPrimaryClipOnMain(readCtx)
            if (txt != null) {
                return ClipboardReadResult(
                    ok = true,
                    text = txt,
                    source = "ime",
                    needsIme = false,
                    message = if (txt.isEmpty()) "手机剪贴板为空" else "已读取手机剪贴板"
                )
            }
        }

        // Path 2: Transient auto-switch via WRITE_SECURE_SETTINGS (<=350ms, guaranteed restore)
        if (ImeController.canAutoSwitchIme(appCtx)) {
            val token = ImeController.acquireTransientImeSession(appCtx, "clip_read")
            try {
                var waited = 0L
                // Wait briefly for system ClipboardService to observe DEFAULT_INPUT_METHOD change
                // and for AgentInputMethodService to bind if an editor is focused (cap <=350ms)
                while (waited < TRANSIENT_IME_WAIT_MAX_MS) {
                    if (AgentInputMethodService.isRunning() && waited >= 70L) break
                    if (ImeController.isImeSelected(appCtx) && waited >= 175L) break
                    delay(TRANSIENT_IME_POLL_STEP_MS)
                    waited += TRANSIENT_IME_POLL_STEP_MS
                }
                val readCtx: Context = AgentInputMethodService.getInstance() ?: appCtx
                val txt = readPrimaryClipOnMain(readCtx)
                if (txt != null) {
                    return ClipboardReadResult(
                        ok = true,
                        text = txt,
                        source = "ime_transient",
                        needsIme = false,
                        message = if (txt.isEmpty()) "手机剪贴板为空" else "已通过自动切换输入法读取剪贴板"
                    )
                }
            } finally {
                ImeController.releaseRemoteImeSession(appCtx, token)
            }
        }

        // Path 3: Direct read attempt (works on Android 8/9 or when our own Activity is focused)
        val directTxt = readPrimaryClipOnMain(appCtx)
        if (!directTxt.isNullOrEmpty()) {
            return ClipboardReadResult(
                ok = true,
                text = directTxt,
                source = "direct",
                needsIme = false,
                message = "已读取手机剪贴板"
            )
        }

        // Fallback: extract text from currently focused Accessibility node
        val focusText = AgentAccessibilityService.getInstance()?.getFocusedNodeText().orEmpty()
        if (focusText.isNotEmpty()) {
            return ClipboardReadResult(
                ok = true,
                text = focusText,
                source = "focus_fallback",
                needsIme = true,
                message = "系统限制后台读取剪贴板，已提取当前聚焦输入框文本（开启 PhoneManager 远控输入法可读取真实剪贴板）"
            )
        }

        return ClipboardReadResult(
            ok = false,
            text = "",
            source = "none",
            needsIme = true,
            message = "Android 10+ 限制后台读取系统剪贴板，请先开启 PhoneManager 远控输入法或连接一次 WebADB 自动授权"
        )
    }

    /**
     * Registers a live `OnPrimaryClipChangedListener` ONLY for the duration of an active remote
     * session. Filters out self-written echoes so browser -> phone writes do not loop back.
     */
    fun startRemoteClipboardWatch(
        context: Context,
        onChanged: (text: String, source: String) -> Unit
    ) {
        val appCtx = context.applicationContext ?: context
        activeWatchCallback = onChanged

        mainHandler.post {
            synchronized(watchLock) {
                if (activeWatchListener != null) {
                    // Already registered; callback reference was updated above
                    return@post
                }
                val cm = appCtx.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                    ?: return@post
                val listener = ClipboardManager.OnPrimaryClipChangedListener {
                    handleClipChangedOnMain(appCtx)
                }
                try {
                    cm.addPrimaryClipChangedListener(listener)
                    activeWatchManager = cm
                    activeWatchListener = listener
                    RingLogBuffer.i("Clipboard", "Started on-demand remote clipboard watcher")
                } catch (e: Exception) {
                    RingLogBuffer.w("Clipboard", "Failed adding clip watcher: ${e.message}")
                }
            }
        }
    }

    /**
     * Immediately unregisters the clipboard listener and releases callback references so idle
     * overhead is strictly zero.
     */
    fun stopRemoteClipboardWatch(context: Context? = null) {
        activeWatchCallback = null
        mainHandler.post {
            synchronized(watchLock) {
                val mgr = activeWatchManager
                val listener = activeWatchListener
                activeWatchManager = null
                activeWatchListener = null
                if (mgr != null && listener != null) {
                    try {
                        mgr.removePrimaryClipChangedListener(listener)
                        RingLogBuffer.i("Clipboard", "Stopped remote clipboard watcher (zero-idle restored)")
                    } catch (_: Exception) {
                    }
                }
            }
        }
    }

    fun isWatching(): Boolean = synchronized(watchLock) { activeWatchListener != null }

    private fun handleClipChangedOnMain(appCtx: Context) {
        if (!ImeController.isRemoteControlActive()) return
        val cb = activeWatchCallback ?: return
        val readCtx: Context = AgentInputMethodService.getInstance() ?: appCtx
        val txt = extractPrimaryClipText(readCtx)
        if (txt.isNullOrEmpty()) return

        val now = System.currentTimeMillis()
        // Ignore our own recent clipboard_set / clipboard_push write echo
        if (txt == lastSelfWrittenText && (now - lastSelfWrittenAtMs) <= SELF_ECHO_WINDOW_MS) {
            return
        }
        // Debounce duplicate OEM broadcast bursts for the exact same text
        if (txt == lastEmittedText && (now - lastEmittedAtMs) <= DUPLICATE_EMIT_WINDOW_MS) {
            return
        }
        lastEmittedText = txt
        lastEmittedAtMs = now

        val source = if (ImeController.isImeSelected(appCtx) || AgentInputMethodService.isRunning()) {
            "ime"
        } else {
            "direct"
        }
        try {
            cb(txt, source)
        } catch (_: Exception) {
        }
    }

    private suspend fun readPrimaryClipOnMain(context: Context): String? =
        withContext(Dispatchers.Main.immediate) {
            extractPrimaryClipText(context)
        }

    private fun extractPrimaryClipText(context: Context): String? {
        return try {
            val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                ?: return null
            if (!cm.hasPrimaryClip()) return ""
            val clip = cm.primaryClip ?: return null
            if (clip.itemCount <= 0) return ""
            val parts = ArrayList<String>(clip.itemCount)
            for (i in 0 until clip.itemCount) {
                val item = clip.getItemAt(i) ?: continue
                val coerced = item.coerceToText(context)?.toString()
                if (!coerced.isNullOrEmpty()) {
                    parts.add(coerced)
                }
            }
            parts.joinToString("\n")
        } catch (_: Exception) {
            null
        }
    }
}

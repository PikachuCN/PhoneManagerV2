package com.mcms.phonemanager.agent.ime

import android.content.Context
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.inputmethodservice.InputMethodService
import android.os.Build
import android.text.TextUtils
import android.view.Gravity
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import com.mcms.phonemanager.agent.core.RingLogBuffer
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withContext
import java.util.concurrent.atomic.AtomicReference
import kotlin.math.roundToInt

/**
 * Built-in zero-bloat anti-detection remote InputMethodService (100% Android Framework native).
 *
 * Dual-mode UI guarantee:
 * - During active remote control (`ImeController.isRemoteControlActive() == true`):
 *   input view is hidden (`0dp` / `View.GONE`, `onEvaluateInputViewShown() == false`) for ZERO
 *   screen obstruction on the remote canvas while keeping `currentInputConnection` active.
 * - During local human usage (`isRemoteControlActive() == false`):
 *   renders a sleek 38dp dark pill bar ("PhoneManager 远控输入法" + "切换常规键盘" button)
 *   so local operators can switch back to their regular keyboard in one tap.
 */
class AgentInputMethodService : InputMethodService() {

    data class InputExecResult(
        val ok: Boolean,
        val channel: String,
        val autoSent: Boolean = false,
        val message: String = ""
    )

    companion object {
        private val instanceRef = AtomicReference<AgentInputMethodService?>(null)

        fun getInstance(): AgentInputMethodService? = instanceRef.get()

        fun isRunning(): Boolean = instanceRef.get() != null
    }

    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    private var rootContainer: FrameLayout? = null
    private var pillBar: LinearLayout? = null

    @Volatile
    private var activeTypingJob: Job? = null

    override fun onCreate() {
        super.onCreate()
        instanceRef.set(this)
        RingLogBuffer.i("IME", "AgentInputMethodService created")
    }

    override fun onDestroy() {
        activeTypingJob?.cancel()
        activeTypingJob = null
        rootContainer = null
        pillBar = null
        instanceRef.compareAndSet(this, null)
        serviceScope.cancel()
        RingLogBuffer.i("IME", "AgentInputMethodService destroyed")
        super.onDestroy()
    }

    override fun onEvaluateFullscreenMode(): Boolean = false

    override fun onEvaluateInputViewShown(): Boolean {
        if (ImeController.isRemoteControlActive()) {
            return false
        }
        return super.onEvaluateInputViewShown()
    }

    override fun onCreateInputView(): View {
        val root = FrameLayout(this).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
            )
            setBackgroundColor(Color.TRANSPARENT)
        }

        val pill = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            background = GradientDrawable().apply {
                shape = GradientDrawable.RECTANGLE
                cornerRadius = dp(19).toFloat()
                setColor(Color.parseColor("#EE111827"))
                setStroke(dp(1), Color.parseColor("#33FFFFFF"))
            }
            setPadding(dp(14), 0, dp(8), 0)
        }

        val dot = View(this).apply {
            background = GradientDrawable().apply {
                shape = GradientDrawable.OVAL
                setColor(Color.parseColor("#22C55E"))
            }
        }
        pill.addView(
            dot,
            LinearLayout.LayoutParams(dp(7), dp(7)).apply {
                marginEnd = dp(8)
            }
        )

        val tvLabel = TextView(this).apply {
            text = "PhoneManager 远控输入法"
            textSize = 12.5f
            setTextColor(Color.parseColor("#F8FAFC"))
            setTypeface(null, Typeface.BOLD)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
        }
        pill.addView(
            tvLabel,
            LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = dp(8)
            }
        )

        val btnSwitch = TextView(this).apply {
            text = "切换常规键盘"
            textSize = 11.5f
            setTextColor(Color.WHITE)
            setTypeface(null, Typeface.BOLD)
            gravity = Gravity.CENTER
            isClickable = true
            isFocusable = true
            background = GradientDrawable().apply {
                shape = GradientDrawable.RECTANGLE
                cornerRadius = dp(13).toFloat()
                setColor(Color.parseColor("#2563EB"))
            }
            setPadding(dp(11), dp(5), dp(11), dp(5))
            setOnClickListener { switchToRegularKeyboard() }
        }
        pill.addView(
            btnSwitch,
            LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            )
        )

        val pillParams = FrameLayout.LayoutParams(
            FrameLayout.LayoutParams.MATCH_PARENT,
            dp(38)
        ).apply {
            leftMargin = dp(12)
            rightMargin = dp(12)
            topMargin = dp(4)
            bottomMargin = dp(6)
        }
        root.addView(pill, pillParams)

        rootContainer = root
        pillBar = pill
        applyUiVisibilityInternal()
        return root
    }

    override fun onStartInput(attribute: EditorInfo?, restarting: Boolean) {
        super.onStartInput(attribute, restarting)
        refreshUiMode()
    }

    override fun onStartInputView(info: EditorInfo?, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        refreshUiMode()
    }

    override fun onComputeInsets(outInsets: Insets) {
        super.onComputeInsets(outInsets)
        if (ImeController.isRemoteControlActive()) {
            val decorHeight = window?.window?.decorView?.height ?: 0
            outInsets.contentTopInsets = decorHeight
            outInsets.visibleTopInsets = decorHeight
            outInsets.touchableInsets = Insets.TOUCHABLE_INSETS_REGION
            outInsets.touchableRegion.setEmpty()
        }
    }

    fun refreshUiMode() {
        val root = rootContainer
        if (LooperUtils.isMainThread()) {
            applyUiVisibilityInternal()
        } else {
            root?.post { applyUiVisibilityInternal() }
                ?: serviceScope.async(Dispatchers.Main.immediate) { applyUiVisibilityInternal() }
        }
    }

    private fun applyUiVisibilityInternal() {
        val remoteActive = ImeController.isRemoteControlActive()
        val root = rootContainer
        val pill = pillBar
        if (remoteActive) {
            pill?.visibility = View.GONE
            root?.visibility = View.GONE
            root?.layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0)
            try {
                if (isInputViewShown) {
                    requestHideSelf(0)
                }
            } catch (_: Exception) {
            }
        } else {
            root?.layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
            )
            root?.visibility = View.VISIBLE
            pill?.visibility = View.VISIBLE
        }
        try {
            updateInputViewShown()
        } catch (_: Exception) {
        }
    }

    private fun switchToRegularKeyboard() {
        val switched = try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                switchToPreviousInputMethod()
            } else {
                val imm = getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
                val token = window?.window?.attributes?.token
                @Suppress("DEPRECATION")
                if (imm != null && token != null) imm.switchToLastInputMethod(token) else false
            }
        } catch (_: Exception) {
            false
        }
        if (!switched) {
            try {
                val imm = getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
                imm?.showInputMethodPicker()
            } catch (_: Exception) {
                ImeController.openImeSettings(this)
            }
        }
    }

    fun hasActiveInputConnection(): Boolean = currentInputConnection != null

    /**
     * Humanized anti-detection text commit:
     * Splits text via [ImeChunkSplitter] and types each natural chunk using
     * `setComposingText` -> randomized delay -> `commitText` -> randomized delay.
     * Cancels any in-flight typing job when a newer input request arrives.
     */
    suspend fun commitTextHumanized(
        text: String,
        replaceExisting: Boolean = false,
        autoSend: Boolean = false
    ): InputExecResult {
        val deferred: Deferred<InputExecResult> = withContext(Dispatchers.Main.immediate) {
            cancelPendingTypingOnMain()
            val job = serviceScope.async(Dispatchers.Main.immediate) {
                val initialIc = currentInputConnection
                    ?: return@async InputExecResult(
                        ok = false,
                        channel = "none",
                        autoSent = false,
                        message = "当前没有聚焦的输入框"
                    )

                try {
                    initialIc.finishComposingText()
                    if (replaceExisting) {
                        clearFocusedTextInternal(initialIc)
                        delay(35L)
                    }

                    val chunks = ImeChunkSplitter.split(text)
                    for (chunk in chunks) {
                        if (!isActive) break
                        val ic = currentInputConnection ?: return@async InputExecResult(
                            ok = false,
                            channel = "ime_humanized",
                            autoSent = false,
                            message = "输入过程中焦点已丢失"
                        )
                        if (chunk.useComposing) {
                            ic.setComposingText(chunk.text, 1)
                            delay(chunk.composingDelayMs)
                            if (!isActive) break
                            (currentInputConnection ?: ic).commitText(chunk.text, 1)
                        } else {
                            ic.finishComposingText()
                            ic.commitText(chunk.text, 1)
                        }
                        delay(chunk.interChunkDelayMs)
                    }

                    currentInputConnection?.finishComposingText()

                    var sent = false
                    if (autoSend && isActive) {
                        delay(60L)
                        sent = performSmartEditorActionInternal(null)
                    }
                    InputExecResult(
                        ok = true,
                        channel = "ime_humanized",
                        autoSent = sent,
                        message = if (sent) "已拟人输入并触发发送/回车" else "已通过防风控输入法拟人上屏"
                    )
                } catch (_: CancellationException) {
                    currentInputConnection?.finishComposingText()
                    InputExecResult(
                        ok = false,
                        channel = "ime_humanized",
                        autoSent = false,
                        message = "已被新输入指令取消"
                    )
                } catch (e: Exception) {
                    currentInputConnection?.finishComposingText()
                    InputExecResult(
                        ok = false,
                        channel = "ime_humanized",
                        autoSent = false,
                        message = "输入法写入异常: ${e.message ?: e.javaClass.simpleName}"
                    )
                }
            }
            activeTypingJob = job
            job
        }

        return try {
            deferred.await()
        } catch (_: CancellationException) {
            InputExecResult(ok = false, channel = "ime_humanized", autoSent = false, message = "已被新输入指令取代")
        }
    }

    /**
     * Instant batch commit via `InputConnection.commitText`.
     */
    suspend fun commitTextInstant(
        text: String,
        replaceExisting: Boolean = false,
        autoSend: Boolean = false
    ): InputExecResult = withContext(Dispatchers.Main.immediate) {
        cancelPendingTypingOnMain()
        val ic = currentInputConnection
            ?: return@withContext InputExecResult(
                ok = false,
                channel = "none",
                autoSent = false,
                message = "当前没有聚焦的输入框"
            )
        try {
            ic.beginBatchEdit()
            try {
                ic.finishComposingText()
                if (replaceExisting) {
                    clearFocusedTextInternal(ic)
                }
                ic.commitText(text, 1)
            } finally {
                ic.endBatchEdit()
            }
            var sent = false
            if (autoSend) {
                delay(45L)
                sent = performSmartEditorActionInternal(null)
            }
            InputExecResult(
                ok = true,
                channel = "ime_instant",
                autoSent = sent,
                message = if (sent) "已极速输入并触发发送/回车" else "已通过输入法极速上屏"
            )
        } catch (e: Exception) {
            InputExecResult(
                ok = false,
                channel = "ime_instant",
                autoSent = false,
                message = "输入法极速写入异常: ${e.message ?: e.javaClass.simpleName}"
            )
        }
    }

    suspend fun clearFocusedText(): Boolean = withContext(Dispatchers.Main.immediate) {
        cancelPendingTypingOnMain()
        val ic = currentInputConnection ?: return@withContext false
        try {
            clearFocusedTextInternal(ic)
            true
        } catch (_: Exception) {
            false
        }
    }

    suspend fun sendBackspace(count: Int = 1): Boolean = withContext(Dispatchers.Main.immediate) {
        cancelPendingTypingOnMain()
        val ic = currentInputConnection ?: return@withContext false
        val times = count.coerceIn(1, 20)
        try {
            ic.finishComposingText()
            val selected = try { ic.getSelectedText(0) } catch (_: Exception) { null }
            if (!selected.isNullOrEmpty()) {
                ic.commitText("", 1)
                if (times == 1) return@withContext true
            }
            val remaining = if (!selected.isNullOrEmpty()) times - 1 else times
            for (i in 0 until remaining) {
                sendDownUpKeyEvents(KeyEvent.KEYCODE_DEL)
            }
            true
        } catch (_: Exception) {
            false
        }
    }

    suspend fun performSmartEditorAction(imeAction: String? = null): Boolean =
        withContext(Dispatchers.Main.immediate) {
            performSmartEditorActionInternal(imeAction)
        }

    private fun cancelPendingTypingOnMain() {
        val prev = activeTypingJob
        if (prev != null && prev.isActive) {
            prev.cancel()
        }
        activeTypingJob = null
        try {
            currentInputConnection?.finishComposingText()
        } catch (_: Exception) {
        }
    }

    private fun clearFocusedTextInternal(ic: InputConnection) {
        ic.beginBatchEdit()
        try {
            ic.finishComposingText()
            val selectedAll = try {
                ic.performContextMenuAction(android.R.id.selectAll)
            } catch (_: Exception) {
                false
            }
            if (selectedAll) {
                ic.commitText("", 1)
            }
            // Also wipe any remaining text around cursor for custom editors ignoring selectAll
            val before = try { ic.getTextBeforeCursor(4096, 0)?.length ?: 0 } catch (_: Exception) { 0 }
            val after = try { ic.getTextAfterCursor(4096, 0)?.length ?: 0 } catch (_: Exception) { 0 }
            if (before > 0 || after > 0) {
                ic.deleteSurroundingText(before, after)
            }
        } finally {
            ic.endBatchEdit()
        }
    }

    private fun performSmartEditorActionInternal(imeAction: String?): Boolean {
        val ic = currentInputConnection ?: return false
        try {
            ic.finishComposingText()
            val explicit = imeAction?.trim()?.lowercase().orEmpty()
            if (explicit.isNotEmpty()) {
                val explicitCode = when (explicit) {
                    "send" -> EditorInfo.IME_ACTION_SEND
                    "search" -> EditorInfo.IME_ACTION_SEARCH
                    "go" -> EditorInfo.IME_ACTION_GO
                    "next" -> EditorInfo.IME_ACTION_NEXT
                    "done" -> EditorInfo.IME_ACTION_DONE
                    "previous" -> EditorInfo.IME_ACTION_PREVIOUS
                    "enter" -> {
                        sendDownUpKeyEvents(KeyEvent.KEYCODE_ENTER)
                        return true
                    }
                    else -> explicit.toIntOrNull()
                }
                if (explicitCode != null) {
                    if (ic.performEditorAction(explicitCode)) return true
                    sendDownUpKeyEvents(KeyEvent.KEYCODE_ENTER)
                    return true
                }
            }

            val opts = currentInputEditorInfo?.imeOptions ?: 0
            val masked = opts and EditorInfo.IME_MASK_ACTION
            val noEnterAction = (opts and EditorInfo.IME_FLAG_NO_ENTER_ACTION) != 0
            if (!noEnterAction && masked in intArrayOf(
                    EditorInfo.IME_ACTION_SEND,
                    EditorInfo.IME_ACTION_SEARCH,
                    EditorInfo.IME_ACTION_GO,
                    EditorInfo.IME_ACTION_NEXT,
                    EditorInfo.IME_ACTION_DONE
                )
            ) {
                if (ic.performEditorAction(masked)) {
                    return true
                }
            }

            sendDownUpKeyEvents(KeyEvent.KEYCODE_ENTER)
            return true
        } catch (_: Exception) {
            return false
        }
    }

    private fun dp(value: Int): Int = (value * resources.displayMetrics.density).roundToInt()

    private object LooperUtils {
        fun isMainThread(): Boolean = android.os.Looper.myLooper() == android.os.Looper.getMainLooper()
    }
}

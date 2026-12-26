package com.mcms.phonemanager.agent.core

import android.util.Log
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * O(1) fixed-size circular ring buffer for ultra-low-memory agent logging.
 *
 * Key optimizations vs v1:
 * - Fixed array backing store: ZERO `CopyOnWriteArrayList` copies and ZERO background `sendBroadcast` IPC.
 * - 60-second duplicate message suppression to prevent retry storms from filling memory/bandwidth.
 * - ERROR-level protection: pending upload queue preserves ERROR logs even when non-error slots overflow.
 * - In-process UI listener ONLY attached while `MainActivity` is foreground (`onStart`..`onStop`).
 */
object RingLogBuffer {

    const val LEVEL_DEBUG = "DEBUG"
    const val LEVEL_INFO = "INFO"
    const val LEVEL_WARN = "WARN"
    const val LEVEL_ERROR = "ERROR"

    const val DEFAULT_CAPACITY = 300
    const val DEFAULT_UPLOAD_CAPACITY = 200
    const val DEDUP_WINDOW_MS = 60_000L

    data class LogEntry(
        val timestampMs: Long,
        val level: String,
        val tag: String,
        val message: String,
        val repeatCount: Int = 1
    ) {
        fun formatLine(): String {
            val timeStr = formatTime(timestampMs)
            val suffix = if (repeatCount > 1) " (x$repeatCount)" else ""
            return "$timeStr [${level.first()}/$tag] $message$suffix"
        }
    }

    fun interface UiListener {
        fun onLogAdded(entry: LogEntry)
    }

    private val lock = Any()
    private var ring = arrayOfNulls<LogEntry>(DEFAULT_CAPACITY)
    private var ringHead = 0
    private var ringSize = 0

    // Bounded upload queue (preserves ERROR entries on overflow)
    private var uploadCapacity = DEFAULT_UPLOAD_CAPACITY
    private val uploadQueue = ArrayDeque<LogEntry>(DEFAULT_UPLOAD_CAPACITY)

    // 60s dedup map: key = "level|tag|msg" -> (lastTimestampMs, suppressedCount)
    private val dedupState = LinkedHashMap<String, DedupRecord>(64, 0.75f, true)
    private data class DedupRecord(var lastLoggedMs: Long, var suppressed: Int)

    @Volatile
    private var uiListener: UiListener? = null

    @Volatile
    var androidLogcatEnabled: Boolean = true

    @Volatile
    var clockProvider: () -> Long = { System.currentTimeMillis() }

    /** Reconfigure buffer capacities (primarily used by unit tests). */
    fun resetForTest(ringCap: Int = DEFAULT_CAPACITY, uploadCap: Int = DEFAULT_UPLOAD_CAPACITY) {
        synchronized(lock) {
            ring = arrayOfNulls(ringCap)
            ringHead = 0
            ringSize = 0
            uploadCapacity = uploadCap
            uploadQueue.clear()
            dedupState.clear()
        }
    }

    fun setUiListener(listener: UiListener?) {
        uiListener = listener
    }

    fun d(tag: String, msg: String, upload: Boolean = false) = log(LEVEL_DEBUG, tag, msg, upload)
    fun i(tag: String, msg: String, upload: Boolean = true) = log(LEVEL_INFO, tag, msg, upload)
    fun w(tag: String, msg: String, upload: Boolean = true) = log(LEVEL_WARN, tag, msg, upload)
    fun e(tag: String, msg: String, upload: Boolean = true) = log(LEVEL_ERROR, tag, msg, upload)

    /** Local-only diagnostic trace that never uploads to server. */
    fun traceLocal(tag: String, msg: String) = log(LEVEL_DEBUG, tag, msg, upload = false)

    fun log(level: String, tag: String, msg: String, upload: Boolean = true) {
        val now = clockProvider()
        val dedupKey = "$level|$tag|$msg"
        val emitted: LogEntry

        synchronized(lock) {
            // Trim stale dedup entries to keep memory bounded
            if (dedupState.size > 128) {
                val it = dedupState.entries.iterator()
                while (it.hasNext() && dedupState.size > 96) {
                    val e = it.next()
                    if (now - e.value.lastLoggedMs > DEDUP_WINDOW_MS) {
                        it.remove()
                    } else {
                        break
                    }
                }
            }

            val existing = dedupState[dedupKey]
            if (existing != null && (now - existing.lastLoggedMs) < DEDUP_WINDOW_MS) {
                existing.suppressed++
                return
            }

            val repeatCount = (existing?.suppressed ?: 0) + 1
            dedupState[dedupKey] = DedupRecord(now, 0)

            emitted = LogEntry(now, level, tag, msg, repeatCount)

            // O(1) ring write
            val writeIdx = (ringHead + ringSize) % ring.size
            if (ringSize < ring.size) {
                ring[writeIdx] = emitted
                ringSize++
            } else {
                ring[ringHead] = emitted
                ringHead = (ringHead + 1) % ring.size
            }

            if (upload) {
                enqueueForUploadLocked(emitted)
            }
        }

        if (androidLogcatEnabled) {
            emitLogcat(level, tag, emitted.message, emitted.repeatCount)
        }
        uiListener?.onLogAdded(emitted)
    }

    private fun enqueueForUploadLocked(entry: LogEntry) {
        if (uploadQueue.size >= uploadCapacity) {
            if (entry.level == LEVEL_ERROR) {
                // Evict oldest non-ERROR entry to protect ERROR visibility
                val nonErrIdx = uploadQueue.indexOfFirst { it.level != LEVEL_ERROR }
                if (nonErrIdx >= 0) {
                    uploadQueue.removeAt(nonErrIdx)
                } else {
                    uploadQueue.removeFirst()
                }
            } else {
                // If queue is full of ERROR entries, drop incoming non-ERROR instead of evicting ERROR
                val nonErrIdx = uploadQueue.indexOfFirst { it.level != LEVEL_ERROR }
                if (nonErrIdx >= 0) {
                    uploadQueue.removeAt(nonErrIdx)
                } else {
                    return
                }
            }
        }
        uploadQueue.addLast(entry)
    }

    /** Returns up to [limit] most recent entries in chronological order (oldest -> newest). */
    fun snapshot(limit: Int = ring.size): List<LogEntry> {
        synchronized(lock) {
            if (ringSize == 0 || limit <= 0) return emptyList()
            val count = minOf(limit, ringSize)
            val startOffset = ringSize - count
            val result = ArrayList<LogEntry>(count)
            for (i in 0 until count) {
                val idx = (ringHead + startOffset + i) % ring.size
                ring[idx]?.let { result.add(it) }
            }
            return result
        }
    }

    /** Drains up to [maxBatch] entries waiting to be uploaded to the server. */
    fun drainUploadBatch(maxBatch: Int = 50): List<LogEntry> {
        synchronized(lock) {
            if (uploadQueue.isEmpty() || maxBatch <= 0) return emptyList()
            val count = minOf(maxBatch, uploadQueue.size)
            val batch = ArrayList<LogEntry>(count)
            repeat(count) {
                batch.add(uploadQueue.removeFirst())
            }
            return batch
        }
    }

    /** Re-queues a failed batch at the front (respecting capacity and ERROR protection). */
    fun requeueFailedBatch(entries: List<LogEntry>) {
        if (entries.isEmpty()) return
        synchronized(lock) {
            for (i in entries.indices.reversed()) {
                val item = entries[i]
                if (uploadQueue.size < uploadCapacity) {
                    uploadQueue.addFirst(item)
                } else if (item.level == LEVEL_ERROR) {
                    val dropIdx = uploadQueue.indexOfLast { it.level != LEVEL_ERROR }
                    if (dropIdx >= 0) {
                        uploadQueue.removeAt(dropIdx)
                        uploadQueue.addFirst(item)
                    }
                }
            }
        }
    }

    fun pendingUploadCount(): Int = synchronized(lock) { uploadQueue.size }

    fun size(): Int = synchronized(lock) { ringSize }

    private fun emitLogcat(level: String, tag: String, msg: String, repeatCount: Int) {
        try {
            val fullTag = "PM2/$tag"
            val text = if (repeatCount > 1) "$msg (x$repeatCount)" else msg
            when (level) {
                LEVEL_DEBUG -> Log.d(fullTag, text)
                LEVEL_INFO -> Log.i(fullTag, text)
                LEVEL_WARN -> Log.w(fullTag, text)
                LEVEL_ERROR -> Log.e(fullTag, text)
                else -> Log.i(fullTag, text)
            }
        } catch (_: Throwable) {
            // Safe in pure JVM unit tests where android.util.Log is stubbed
        }
    }

    private fun formatTime(ts: Long): String {
        val fmt = SimpleDateFormat("HH:mm:ss", Locale.US)
        return fmt.format(Date(ts))
    }
}

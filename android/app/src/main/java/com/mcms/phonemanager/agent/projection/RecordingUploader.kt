package com.mcms.phonemanager.agent.projection

import android.content.Context
import com.mcms.phonemanager.agent.AgentApp
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.CoreManageService
import com.mcms.phonemanager.agent.core.OtaUpgradeManager
import com.mcms.phonemanager.agent.core.RingLogBuffer
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MultipartBody
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.asRequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.util.concurrent.TimeUnit

/**
 * Independent background uploader for locally muxed `.mp4` screen recordings.
 *
 * Design guarantees:
 * - Uses [AgentApp.httpClient] (system default network, WiFi preferred — NEVER `CellularNetworkBinder`).
 * - Runs on its own persistent `SupervisorJob + Dispatchers.IO` scope so [ScreenProjectionService]
 *   can release `MediaProjection` and `stopSelf()` immediately after `MediaMuxer.stop()`.
 * - Streams file directly from disk via OkHttp `File.asRequestBody` (zero multi-MB RAM buffering).
 * - Guarantees 100% deletion of the temporary `.mp4` file in `finally` regardless of success or error.
 */
object RecordingUploader {

    private val uploadScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val MP4_MEDIA = "video/mp4".toMediaType()
    private val JSON_MEDIA = "application/json; charset=utf-8".toMediaType()

    @Volatile
    private var sharedUploadClient: OkHttpClient? = null

    private fun uploadHttpClient(): OkHttpClient {
        sharedUploadClient?.let { return it }
        return synchronized(this) {
            sharedUploadClient ?: AgentApp.httpClient().newBuilder()
                .readTimeout(120, TimeUnit.SECONDS)
                .writeTimeout(120, TimeUnit.SECONDS)
                .build()
                .also { sharedUploadClient = it }
        }
    }

    fun recordingsDir(context: Context): File = File(context.applicationContext.cacheDir, "recordings")

    /**
     * Deletes any orphaned temporary `.mp4` files older than [maxAgeMs] (default 30 minutes).
     * Called on [CoreManageService.onCreate] to recover cleanly from unexpected crashes or power loss.
     */
    fun cleanupOrphanRecordings(
        context: Context,
        maxAgeMs: Long = ProjectionProtocol.ORPHAN_RECORDING_MAX_AGE_MS
    ): Int {
        val dir = recordingsDir(context)
        val removed = cleanupOrphanRecordingsInDir(dir, maxAgeMs = maxAgeMs)
        if (removed > 0) {
            RingLogBuffer.i("Recording", "Cleaned up $removed orphan temp recording file(s)")
        }
        return removed
    }

    /** Pure-JVM testable directory cleanup helper. */
    internal fun cleanupOrphanRecordingsInDir(
        dir: File,
        nowMs: Long = System.currentTimeMillis(),
        maxAgeMs: Long = ProjectionProtocol.ORPHAN_RECORDING_MAX_AGE_MS,
        activeFileNames: Set<String> = emptySet()
    ): Int {
        if (!dir.exists() || !dir.isDirectory) return 0
        val files = dir.listFiles() ?: return 0
        var removed = 0
        for (f in files) {
            if (!f.isFile) continue
            if (f.name in activeFileNames) continue
            val ageMs = nowMs - f.lastModified()
            if (ageMs >= maxAgeMs || f.length() == 0L) {
                if (f.delete()) {
                    removed++
                }
            }
        }
        return removed
    }

    data class UploadMeta(
        val recordingUid: String,
        val durationSec: Int,
        val targetDurationSec: Int,
        val width: Int,
        val height: Int,
        val bitrateKbps: Int
    )

    fun enqueueUploadAndDelete(context: Context, tempFile: File, meta: UploadMeta) {
        val appCtx = context.applicationContext
        uploadScope.launch {
            uploadAndDeleteBlocking(appCtx, tempFile, meta)
        }
    }

    private suspend fun uploadAndDeleteBlocking(context: Context, tempFile: File, meta: UploadMeta) {
        val fileSize = tempFile.length()
        reportStatus(
            context = context,
            payload = ProjectionProtocol.buildRecordStatusJson(
                recordingUid = meta.recordingUid,
                status = "uploading",
                durationSec = meta.durationSec,
                targetDurationSec = meta.targetDurationSec,
                fileSize = fileSize,
                width = meta.width,
                height = meta.height,
                bitrateKbps = meta.bitrateKbps
            )
        )

        var lastError = ""
        var uploaded = false
        try {
            if (!tempFile.exists() || fileSize <= 0L) {
                throw IOException("本地录屏文件为空或不存在")
            }
            val serverUrl = AgentConfig.getServerUrl(context)
            val uuid = AgentConfig.getDeviceUuid(context)
            val secret = AgentConfig.getDeviceSecret(context)
            if (serverUrl.isBlank() || secret.isBlank()) {
                throw IOException("设备未绑定服务器，无法上传录屏")
            }

            val sha256 = OtaUpgradeManager.computeFileSha256(tempFile)
            val uploadUrl = "$serverUrl/api/v1/agent/recordings/upload"

            // Retry once on transient network / 5xx errors before failing (never retry 4xx)
            var nonRetryable = false
            for (attempt in 1..2) {
                try {
                    val multipart = MultipartBody.Builder()
                        .setType(MultipartBody.FORM)
                        .addFormDataPart(
                            "file",
                            "${meta.recordingUid}.mp4",
                            tempFile.asRequestBody(MP4_MEDIA)
                        )
                        .addFormDataPart("recordingUid", meta.recordingUid)
                        .addFormDataPart("durationSec", meta.durationSec.toString())
                        .addFormDataPart("width", meta.width.toString())
                        .addFormDataPart("height", meta.height.toString())
                        .addFormDataPart("bitrateKbps", meta.bitrateKbps.toString())
                        .addFormDataPart("sha256", sha256)
                        .build()

                    val req = Request.Builder()
                        .url(uploadUrl)
                        .header("X-Device-UUID", uuid)
                        .header("X-Device-Secret", secret)
                        .post(multipart)
                        .build()

                    uploadHttpClient().newCall(req).execute().use { resp ->
                        val bodyStr = resp.body?.string().orEmpty()
                        if (resp.isSuccessful) {
                            val code = try {
                                JSONObject(bodyStr).optInt("code", 0)
                            } catch (_: Exception) {
                                0
                            }
                            if (code == 0) {
                                uploaded = true
                            } else {
                                lastError = try {
                                    JSONObject(bodyStr).optString("message", "服务端拒绝录屏 (code=$code)")
                                } catch (_: Exception) {
                                    "服务端拒绝录屏 (code=$code)"
                                }
                            }
                        } else {
                            lastError = try {
                                JSONObject(bodyStr).optString("message", "HTTP ${resp.code}")
                            } catch (_: Exception) {
                                "HTTP ${resp.code}"
                            }
                            if (resp.code in 400..499) {
                                nonRetryable = true
                            }
                        }
                    }
                    if (uploaded || nonRetryable) break
                } catch (e: Exception) {
                    lastError = e.message ?: e.javaClass.simpleName
                }
                if (!uploaded && !nonRetryable && attempt == 1) {
                    RingLogBuffer.w("Recording", "Upload attempt 1 failed (${meta.recordingUid}): $lastError; retrying in 2s")
                    delay(2_000L)
                }
            }
        } catch (e: Exception) {
            lastError = e.message ?: e.javaClass.simpleName
        } finally {
            // 100% delete temporary local .mp4 regardless of upload outcome
            try {
                if (tempFile.exists() && !tempFile.delete()) {
                    tempFile.deleteOnExit()
                }
            } catch (_: Exception) {
            }
        }

        if (uploaded) {
            RingLogBuffer.i(
                "Recording",
                "Uploaded recording ${meta.recordingUid} (${meta.durationSec}s, ${fileSize / 1024} KiB, ${meta.width}x${meta.height})"
            )
            reportStatus(
                context = context,
                payload = ProjectionProtocol.buildRecordStatusJson(
                    recordingUid = meta.recordingUid,
                    status = "ready",
                    durationSec = meta.durationSec,
                    targetDurationSec = meta.targetDurationSec,
                    fileSize = fileSize,
                    width = meta.width,
                    height = meta.height,
                    bitrateKbps = meta.bitrateKbps
                ),
                skipHttpFallbackIfTunnelSent = true
            )
        } else {
            val errMsg = lastError.ifBlank { "录屏上传失败" }
            RingLogBuffer.e("Recording", "Upload failed for ${meta.recordingUid}: $errMsg")
            reportStatus(
                context = context,
                payload = ProjectionProtocol.buildRecordStatusJson(
                    recordingUid = meta.recordingUid,
                    status = "failed",
                    durationSec = meta.durationSec,
                    targetDurationSec = meta.targetDurationSec,
                    fileSize = fileSize,
                    width = meta.width,
                    height = meta.height,
                    bitrateKbps = meta.bitrateKbps,
                    error = errMsg
                )
            )
        }
    }

    /**
     * Reports `record_status` over Control RPC tunnel with automatic HTTP fallback
     * (`POST /api/v1/agent/recordings/status`) when tunnel is disconnected.
     */
    fun reportStatus(
        context: Context,
        payload: JSONObject,
        skipHttpFallbackIfTunnelSent: Boolean = true
    ) {
        val svc = CoreManageService.getInstance()
        val sentOverTunnel = svc?.sendRecordStatusOverTunnel(payload) ?: false
        if (!sentOverTunnel || !skipHttpFallbackIfTunnelSent) {
            uploadScope.launch {
                postRecordStatusHttpFallback(context.applicationContext, payload)
            }
        }
    }

    fun postRecordStatusHttpFallback(context: Context, payload: JSONObject) {
        try {
            val serverUrl = AgentConfig.getServerUrl(context)
            val uuid = AgentConfig.getDeviceUuid(context)
            val secret = AgentConfig.getDeviceSecret(context)
            if (serverUrl.isBlank() || secret.isBlank()) return
            val req = Request.Builder()
                .url("$serverUrl/api/v1/agent/recordings/status")
                .header("X-Device-UUID", uuid)
                .header("X-Device-Secret", secret)
                .post(payload.toString().toRequestBody(JSON_MEDIA))
                .build()
            AgentApp.httpClient().newCall(req).execute().close()
        } catch (e: Exception) {
            RingLogBuffer.w("Recording", "HTTP status fallback failed: ${e.message}")
        }
    }
}

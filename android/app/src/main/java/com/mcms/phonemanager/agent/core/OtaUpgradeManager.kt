package com.mcms.phonemanager.agent.core

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageInstaller
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import android.os.Handler
import android.os.Looper
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONObject
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicReference

/**
 * Full OTA upgrade & APK dispatch engine with explicit state machine:
 * `IDLE -> WAITING_WIFI -> DOWNLOADING -> DOWNLOADED -> INSTALLING -> INSTALLED / FAILED`.
 *
 * Features:
 * - Streaming download via shared [OkHttpClient] + SHA-256 integrity verification.
 * - 3-tier installation strategy:
 *   1. Device Owner silent `PackageInstaller.Session` (`USER_ACTION_NOT_REQUIRED`)
 *   2. Accessibility gated auto-confirm assist (armed strictly for target `packageName`)
 *   3. Standard system installer prompt (`PackageInstaller.Session` -> `STATUS_PENDING_USER_ACTION`,
 *      with native [OtaApkContentProvider] fallback if OEM ROM freezes session commit).
 */
class OtaUpgradeManager(
    private val context: Context,
    private val httpClient: OkHttpClient,
    private val scope: CoroutineScope,
    private val onStateReport: (taskId: Long, state: String, message: String) -> Unit
) {
    companion object {
        const val STATE_WAITING_WIFI = "WAITING_WIFI"
        const val STATE_DOWNLOADING = "DOWNLOADING"
        const val STATE_DOWNLOADED = "DOWNLOADED"
        const val STATE_INSTALLING = "INSTALLING"
        const val STATE_INSTALLED = "INSTALLED"
        const val STATE_FAILED = "FAILED"

        private const val ACTION_INSTALL_RESULT = "com.mcms.phonemanager.agent.OTA_INSTALL_RESULT"
        private const val SESSION_TIMEOUT_MS = 60_000L

        fun computeFileSha256(file: File): String {
            val md = MessageDigest.getInstance("SHA-256")
            FileInputStream(file).use { fis ->
                val buf = ByteArray(16 * 1024)
                while (true) {
                    val n = fis.read(buf)
                    if (n <= 0) break
                    md.update(buf, 0, n)
                }
            }
            val digest = md.digest()
            val sb = StringBuilder(digest.size * 2)
            for (b in digest) sb.append(String.format("%02x", b))
            return sb.toString()
        }
    }

    data class OtaTaskState(
        val taskId: Long,
        val releaseId: Long,
        val packageName: String,
        val versionCode: Int,
        val versionName: String,
        val downloadUrl: String,
        val expectedSha256: String,
        val mode: String,         // "silent" | "confirm"
        val allowMetered: Boolean,
        val approved: Boolean,
        val state: String,
        val message: String = "",
        val localFilePath: String = ""
    )

    private val activeTask = AtomicReference<OtaTaskState?>(null)
    private val pendingSessions = ConcurrentHashMap<Int, Runnable>()
    private val mainHandler = Handler(Looper.getMainLooper())
    private var resultReceiver: BroadcastReceiver? = null

    fun register() {
        if (resultReceiver != null) return
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(ctx: Context, intent: Intent) {
                if (intent.action != ACTION_INSTALL_RESULT) return
                handleInstallResult(ctx, intent)
            }
        }
        val filter = IntentFilter(ACTION_INSTALL_RESULT)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            context.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag")
            context.registerReceiver(receiver, filter)
        }
        resultReceiver = receiver
    }

    fun unregister() {
        resultReceiver?.let {
            try {
                context.unregisterReceiver(it)
            } catch (_: Exception) {
            }
        }
        resultReceiver = null
        pendingSessions.values.forEach { mainHandler.removeCallbacks(it) }
        pendingSessions.clear()
    }

    fun currentPendingApkJson(): JSONObject? {
        val task = activeTask.get() ?: return null
        val progress = when (task.state) {
            STATE_WAITING_WIFI -> 5
            STATE_DOWNLOADING -> 40
            STATE_DOWNLOADED -> 80
            STATE_INSTALLING -> 95
            STATE_INSTALLED -> 100
            else -> 0
        }
        return JSONObject().apply {
            put("taskId", task.taskId)
            put("phase", task.state)
            put("progress", progress)
            put("error", if (task.state == STATE_FAILED) task.message else "")
        }
    }

    fun currentStatusJson(): JSONObject? {
        val task = activeTask.get() ?: return null
        return JSONObject().apply {
            put("taskId", task.taskId)
            put("releaseId", task.releaseId)
            put("packageName", task.packageName)
            put("versionCode", task.versionCode)
            put("versionName", task.versionName)
            put("state", task.state)
            put("message", task.message)
        }
    }

    /** Triggered by server command (`ota_upgrade` / `install_apk`) or manual check-update. */
    fun startTask(payload: JSONObject) {
        val taskId = payload.optLong("taskId", payload.optLong("id", 0L))
        val releaseId = payload.optLong("releaseId", 0L)
        val pkgName = payload.optString("packageName", context.packageName)
        val vCode = payload.optInt("versionCode", 0)
        val vName = payload.optString("versionName", "")
        val rawUrl = payload.optString("downloadUrl", "").ifBlank {
            if (releaseId > 0) "/api/v1/agent/apk-download/$releaseId" else ""
        }
        val sha256 = payload.optString("sha256", "").lowercase()
        val mode = payload.optString("installMode", payload.optString("mode", "silent")).lowercase()
        val allowMetered = payload.optBoolean("allowMetered", false)
        val approved = payload.optBoolean("approved", mode == "silent")

        if (rawUrl.isBlank()) {
            report(taskId, STATE_FAILED, "Missing APK download URL")
            return
        }

        // Fast-path: if this task is already downloaded locally and admin just approved it, install immediately!
        val existing = activeTask.get()
        if (approved && existing != null &&
            (taskId == 0L || existing.taskId == taskId) &&
            existing.releaseId == releaseId &&
            existing.state == STATE_DOWNLOADED &&
            existing.localFilePath.isNotBlank() &&
            File(existing.localFilePath).isFile
        ) {
            val verifiedFile = File(existing.localFilePath)
            if (sha256.isBlank() || computeFileSha256(verifiedFile).equals(sha256, ignoreCase = true)) {
                val approvedTask = existing.copy(approved = true, mode = mode)
                activeTask.set(approvedTask)
                scope.launch { installApk(approvedTask, verifiedFile, autoAssist = true) }
                return
            }
        }

        val task = OtaTaskState(
            taskId = taskId,
            releaseId = releaseId,
            packageName = pkgName,
            versionCode = vCode,
            versionName = vName,
            downloadUrl = rawUrl,
            expectedSha256 = sha256,
            mode = mode,
            allowMetered = allowMetered,
            approved = approved,
            state = STATE_WAITING_WIFI
        )
        activeTask.set(task)

        scope.launch {
            proceedTask(task)
        }
    }

    /** Called when network switches to WiFi to resume a `WAITING_WIFI` task. */
    fun onWifiAvailable() {
        val task = activeTask.get() ?: return
        if (task.state == STATE_WAITING_WIFI) {
            scope.launch { proceedTask(task) }
        }
    }

    /** Called when admin clicks "Approve Install" (`ota_approve`) for a `DOWNLOADED` task. */
    fun approveInstall(taskId: Long = 0L) {
        val task = activeTask.get() ?: return
        if (taskId > 0L && task.taskId != taskId) return
        if (task.state != STATE_DOWNLOADED && task.state != STATE_FAILED) return
        val file = File(task.localFilePath)
        if (!file.exists()) {
            updateAndReport(task, STATE_FAILED, "Downloaded APK file missing")
            return
        }
        scope.launch {
            installApk(task, file, autoAssist = true)
        }
    }

    /** Called by [PackageEventReceiver] when a package finishes installing/replacing. */
    fun onPackageInstalled(installedPkg: String) {
        val task = activeTask.get() ?: return
        if (task.packageName != installedPkg) return
        AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
        updateAndReport(task, STATE_INSTALLED, "Package $installedPkg installed")
        try {
            if (task.localFilePath.isNotBlank()) File(task.localFilePath).delete()
        } catch (_: Exception) {
        }
    }

    /** Checks `GET /api/v1/agent/latest-apk` manually (triggered by UI "检查更新"). */
    suspend fun checkLatestRelease(channel: String = "stable"): JSONObject? = withContext(Dispatchers.IO) {
        val baseUrl = AgentConfig.getServerUrl(context)
        if (baseUrl.isBlank()) return@withContext null
        val abi = DeviceInfoCollector.getPrimaryAbi()
        val curCode = DeviceInfoCollector.getAgentVersionCode(context)
        val url = "$baseUrl/api/v1/agent/latest-apk?channel=$channel&abi=$abi&currentVersionCode=$curCode"
        val req = Request.Builder()
            .url(url)
            .header("X-Device-UUID", AgentConfig.getDeviceUuid(context))
            .header("X-Device-Secret", AgentConfig.getDeviceSecret(context))
            .get()
            .build()
        httpClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) return@withContext null
            val text = resp.body?.string() ?: return@withContext null
            val root = JSONObject(text)
            if (root.optInt("code", -1) != 0) return@withContext null
            root.optJSONObject("data")
        }
    }

    private suspend fun proceedTask(initial: OtaTaskState) {
        if (!initial.allowMetered && !isUnmeteredWifi()) {
            updateAndReport(initial, STATE_WAITING_WIFI, "Waiting for WiFi before downloading APK")
            return
        }

        val downloading = updateAndReport(initial, STATE_DOWNLOADING, "Downloading APK...")
        val apkFile = try {
            downloadAndVerify(downloading)
        } catch (e: Exception) {
            updateAndReport(downloading, STATE_FAILED, "Download failed: ${e.message}")
            return
        }

        val downloaded = downloading.copy(
            state = STATE_DOWNLOADED,
            message = "Verified SHA256 (${apkFile.length() / 1024} KB)",
            localFilePath = apkFile.absolutePath
        )
        activeTask.set(downloaded)
        report(downloaded.taskId, STATE_DOWNLOADED, downloaded.message)

        if (downloaded.mode == "confirm" && !downloaded.approved) {
            // Wait for admin ApproveInstall (which re-sends install_apk with approved=true)
            RingLogBuffer.i("OTA", "Task #${downloaded.taskId} downloaded; awaiting admin install approval")
            return
        }

        installApk(downloaded, apkFile, autoAssist = true)
    }

    private suspend fun downloadAndVerify(task: OtaTaskState): File = withContext(Dispatchers.IO) {
        val baseUrl = AgentConfig.getServerUrl(context)
        val fullUrl = if (task.downloadUrl.startsWith("http://", true) || task.downloadUrl.startsWith("https://", true)) {
            task.downloadUrl
        } else {
            val path = if (task.downloadUrl.startsWith("/")) task.downloadUrl else "/${task.downloadUrl}"
            "$baseUrl$path"
        }

        val otaDir = File(context.filesDir, "ota").apply { mkdirs() }
        val safeName = "ota_${task.releaseId}_${task.versionCode}.apk"
        val finalFile = File(otaDir, safeName)
        val tmpFile = File(otaDir, "$safeName.tmp")

        // Reuse already verified cached file if SHA-256 matches
        if (finalFile.isFile && task.expectedSha256.isNotBlank()) {
            if (computeFileSha256(finalFile).equals(task.expectedSha256, ignoreCase = true)) {
                RingLogBuffer.i("OTA", "Reusing verified cached APK ${finalFile.name}")
                return@withContext finalFile
            }
        }

        val req = Request.Builder()
            .url(fullUrl)
            .header("X-Device-UUID", AgentConfig.getDeviceUuid(context))
            .header("X-Device-Secret", AgentConfig.getDeviceSecret(context))
            .get()
            .build()

        httpClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("HTTP ${resp.code} downloading $fullUrl")
            }
            val body = resp.body ?: throw IOException("Empty APK response")
            val md = MessageDigest.getInstance("SHA-256")
            var totalBytes = 0L
            body.byteStream().use { input ->
                FileOutputStream(tmpFile).use { out ->
                    val buf = ByteArray(16 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n <= 0) break
                        out.write(buf, 0, n)
                        md.update(buf, 0, n)
                        totalBytes += n
                    }
                    out.flush()
                }
            }
            TrafficStatsTracker.recordOtaBytes(totalBytes)

            val actualSha = md.digest().joinToString("") { "%02x".format(it) }
            val expected = task.expectedSha256.ifBlank { resp.header("X-Apk-Sha256") ?: "" }
            if (expected.isNotBlank() && !actualSha.equals(expected, ignoreCase = true)) {
                tmpFile.delete()
                throw IOException("SHA256 mismatch: expected=${expected.take(12)} actual=${actualSha.take(12)}")
            }
            if (finalFile.exists()) finalFile.delete()
            if (!tmpFile.renameTo(finalFile)) {
                tmpFile.copyTo(finalFile, overwrite = true)
                tmpFile.delete()
            }
            RingLogBuffer.i("OTA", "Downloaded & verified ${finalFile.name} (${totalBytes / 1024} KB)")
            finalFile
        }
    }

    private suspend fun installApk(task: OtaTaskState, apkFile: File, autoAssist: Boolean) = withContext(Dispatchers.IO) {
        val isDo = EnterprisePolicyManager.isDeviceOwner(context)
        val tierLabel = when {
            isDo -> "DeviceOwner-Silent"
            autoAssist && AgentAccessibilityService.isRunning() -> "Accessibility-Assisted"
            else -> "System-Confirm"
        }
        val installing = updateAndReport(task, STATE_INSTALLING, "Installing ($tierLabel)...")

        // Tier 2: arm strictly gated Accessibility auto-confirm only for non-DO devices
        if (!isDo && autoAssist) {
            AgentAccessibilityService.getInstance()?.armOtaAutoConfirm(task.packageName, 45_000L)
        }

        try {
            commitPackageInstallerSession(apkFile, task.taskId, silent = isDo)
        } catch (e: Exception) {
            RingLogBuffer.w("OTA", "PackageInstaller session failed, falling back to content URI: ${e.message}")
            try {
                launchFallbackInstaller(apkFile)
            } catch (e2: Exception) {
                AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                updateAndReport(installing, STATE_FAILED, "Install launch failed: ${e2.message}")
            }
        }
    }

    private fun commitPackageInstallerSession(apkFile: File, taskId: Long, silent: Boolean) {
        val installer = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
        if (silent && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        }
        val sessionId = installer.createSession(params)
        val session = installer.openSession(sessionId)
        try {
            FileInputStream(apkFile).use { input ->
                session.openWrite("base.apk", 0L, apkFile.length()).use { out ->
                    input.copyTo(out, 16 * 1024)
                    session.fsync(out)
                }
            }
            val resultIntent = Intent(ACTION_INSTALL_RESULT).apply {
                setPackage(context.packageName)
                putExtra("session_id", sessionId)
                putExtra("task_id", taskId)
                putExtra("apk_path", apkFile.absolutePath)
            }
            val piFlags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE
            } else {
                PendingIntent.FLAG_UPDATE_CURRENT
            }
            val pi = PendingIntent.getBroadcast(context, sessionId, resultIntent, piFlags)

            val timeoutTask = Runnable {
                pendingSessions.remove(sessionId) ?: return@Runnable
                RingLogBuffer.w("OTA", "Session $sessionId timed out; launching fallback installer")
                try { installer.abandonSession(sessionId) } catch (_: Exception) {}
                try { launchFallbackInstaller(apkFile) } catch (_: Exception) {}
            }
            pendingSessions[sessionId] = timeoutTask
            mainHandler.postDelayed(timeoutTask, SESSION_TIMEOUT_MS)

            session.commit(pi.intentSender)
        } finally {
            session.close()
        }
    }

    private fun launchFallbackInstaller(apkFile: File) {
        val uri = OtaApkContentProvider.uriForApk(apkFile.name)
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, OtaApkContentProvider.MIME_APK)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        context.startActivity(intent)
    }

    private fun handleInstallResult(ctx: Context, intent: Intent) {
        val sessionId = intent.getIntExtra("session_id", -1)
        val taskId = intent.getLongExtra("task_id", 0L)
        pendingSessions.remove(sessionId)?.let { mainHandler.removeCallbacks(it) }

        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, -1)
        val msg = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE) ?: ""
        val task = activeTask.get()

        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION")
                val confirmIntent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
                } else {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT)
                }
                if (confirmIntent != null) {
                    confirmIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    try {
                        ctx.startActivity(confirmIntent)
                        RingLogBuffer.i("OTA", "Launched system installer confirmation UI")
                    } catch (e: Exception) {
                        AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                        if (task != null) updateAndReport(task, STATE_FAILED, "Confirm UI launch failed: ${e.message}")
                        else report(taskId, STATE_FAILED, "Confirm UI launch failed: ${e.message}")
                    }
                }
            }
            PackageInstaller.STATUS_SUCCESS -> {
                AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                if (task != null) updateAndReport(task, STATE_INSTALLED, "Installed successfully")
                else report(taskId, STATE_INSTALLED, "Installed successfully")
            }
            else -> {
                AgentAccessibilityService.getInstance()?.disarmOtaAutoConfirm()
                val err = "Install failed status=$status msg=$msg"
                RingLogBuffer.e("OTA", err)
                if (task != null) updateAndReport(task, STATE_FAILED, err)
                else report(taskId, STATE_FAILED, err)
            }
        }
    }

    private fun isUnmeteredWifi(): Boolean {
        return try {
            val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            val net = cm.activeNetwork ?: return false
            val caps = cm.getNetworkCapabilities(net) ?: return false
            caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
        } catch (_: Exception) {
            false
        }
    }

    private fun updateAndReport(task: OtaTaskState, newState: String, msg: String): OtaTaskState {
        val updated = task.copy(state = newState, message = msg)
        activeTask.set(updated)
        report(updated.taskId, newState, msg)
        return updated
    }

    private fun report(taskId: Long, state: String, message: String) {
        RingLogBuffer.i("OTA", "Task #$taskId -> $state: $message")
        try {
            onStateReport(taskId, state, message)
        } catch (_: Exception) {
        }
    }
}

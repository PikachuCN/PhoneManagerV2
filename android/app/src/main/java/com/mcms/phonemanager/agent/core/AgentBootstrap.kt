package com.mcms.phonemanager.agent.core

import android.content.Context
import org.json.JSONObject
import java.io.InputStream
import java.security.MessageDigest
import java.util.zip.ZipFile

/**
 * Reads optional pre-provisioned bootstrap configuration bundled at `assets/pm_bootstrap.json`
 * inside a re-signed enterprise APK.
 *
 * Clean OTA APKs have no `pm_bootstrap.json`, in which case [load] returns `null` and existing
 * device configuration is left 100% untouched.
 *
 * Strictly zero bloat: uses only Android `AssetManager`, JDK `ZipFile`, and `org.json`.
 */
object AgentBootstrap {

    const val ASSET_NAME = "pm_bootstrap.json"
    const val ZIP_ENTRY_PATH = "assets/pm_bootstrap.json"
    private const val MAX_BOOTSTRAP_BYTES = 128 * 1024

    data class BootstrapConfig(
        val schemaVersion: Int = 1,
        val bootstrapId: String = "",
        val serverUrls: List<String> = emptyList(),
        val preferLan: Boolean = true,
        val enrollmentToken: String = "",
        val opsPasswordHash: String = "",
        val generatedAt: String = ""
    ) {
        val hasAutoConnectConfig: Boolean
            get() = serverUrls.isNotEmpty() && enrollmentToken.isNotBlank()

        val hasValidOpsPasswordHash: Boolean
            get() = OpsPasswordGuard.isValidHashFormat(opsPasswordHash)
    }

    private val loadLock = Any()
    @Volatile private var cachedLoaded: Boolean = false
    @Volatile private var cachedConfig: BootstrapConfig? = null

    /** Pure-JVM test injection hook. When non-null, [load] immediately returns this config. */
    @Volatile
    internal var testBootstrapOverride: BootstrapConfig? = null

    internal fun resetForTest() {
        synchronized(loadLock) {
            cachedLoaded = false
            cachedConfig = null
        }
        testBootstrapOverride = null
    }

    /**
     * Loads and caches [BootstrapConfig] for this process.
     *
     * Reading order:
     * 1. [testBootstrapOverride] (JVM unit tests)
     * 2. `context.assets.open("pm_bootstrap.json")`
     * 3. `ZipFile(context.applicationInfo.sourceDir).getEntry("assets/pm_bootstrap.json")` fallback
     */
    fun load(context: Context?): BootstrapConfig? {
        testBootstrapOverride?.let { return it }
        val ctx = context ?: return null
        if (cachedLoaded) return cachedConfig

        return synchronized(loadLock) {
            testBootstrapOverride?.let { return@synchronized it }
            if (cachedLoaded) return@synchronized cachedConfig

            val raw = readRawFromAssets(ctx) ?: readRawFromApkZip(ctx)
            val parsed = if (raw.isNullOrBlank()) null else parseJson(raw)
            cachedConfig = parsed
            cachedLoaded = true
            parsed
        }
    }

    /** Parses the exact JSON schema produced by the Go APK bootstrap signer. */
    fun parseJson(raw: String): BootstrapConfig? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return null
        return try {
            val json = JSONObject(trimmed)
            val schemaVersion = json.optInt("schemaVersion", 1)
            val rawBootstrapId = json.optString("bootstrapId", "").trim()
            val urls = LinkedHashSet<String>()

            val rawArr = json.optJSONArray("serverUrls")
            if (rawArr != null) {
                for (i in 0 until rawArr.length()) {
                    val item = rawArr.optString(i, "")
                    for (normalized in ServerEndpointSelector.parseServerUrls(item)) {
                        urls.add(normalized)
                    }
                }
            } else {
                val rawStr = json.optString("serverUrls", "")
                    .ifBlank { json.optString("serverUrl", "") }
                urls.addAll(ServerEndpointSelector.parseServerUrls(rawStr))
            }

            val preferLan = if (json.has("preferLan")) {
                when (val v = json.opt("preferLan")) {
                    is Boolean -> v
                    is String -> !v.trim().equals("false", ignoreCase = true) && v.trim() != "0"
                    else -> true
                }
            } else {
                true
            }
            val enrollmentToken = json.optString("enrollmentToken", "").trim()
            val opsPasswordHash = json.optString("opsPasswordHash", "").trim()
            val generatedAt = json.optString("generatedAt", "").trim()

            if (rawBootstrapId.isEmpty() &&
                urls.isEmpty() &&
                enrollmentToken.isEmpty() &&
                opsPasswordHash.isEmpty()
            ) {
                return null
            }

            val effectiveId = rawBootstrapId.ifBlank {
                "auto-${shortSha256(trimmed)}"
            }

            BootstrapConfig(
                schemaVersion = schemaVersion,
                bootstrapId = effectiveId,
                serverUrls = urls.toList(),
                preferLan = preferLan,
                enrollmentToken = enrollmentToken,
                opsPasswordHash = opsPasswordHash,
                generatedAt = generatedAt
            )
        } catch (e: Exception) {
            RingLogBuffer.w("Bootstrap", "Failed parsing $ASSET_NAME: ${e.message}")
            null
        }
    }

    private fun readRawFromAssets(context: Context): String? {
        return try {
            val appCtx = context.applicationContext ?: context
            appCtx.assets.open(ASSET_NAME).use { input ->
                readBoundedUtf8(input)
            }
        } catch (_: Exception) {
            null
        }
    }

    private fun readRawFromApkZip(context: Context): String? {
        return try {
            val appCtx = context.applicationContext ?: context
            val sourceDir = appCtx.applicationInfo?.sourceDir
            if (sourceDir.isNullOrBlank()) return null
            ZipFile(sourceDir).use { zip ->
                val entry = zip.getEntry(ZIP_ENTRY_PATH) ?: return null
                if (entry.size > MAX_BOOTSTRAP_BYTES) return null
                zip.getInputStream(entry).use { input ->
                    readBoundedUtf8(input)
                }
            }
        } catch (_: Exception) {
            null
        }
    }

    private fun readBoundedUtf8(input: InputStream): String {
        val buf = ByteArray(4096)
        val out = java.io.ByteArrayOutputStream()
        var total = 0
        while (true) {
            val read = input.read(buf)
            if (read <= 0) break
            val allowed = minOf(read, MAX_BOOTSTRAP_BYTES - total)
            if (allowed > 0) {
                out.write(buf, 0, allowed)
                total += allowed
            }
            if (total >= MAX_BOOTSTRAP_BYTES) break
        }
        return String(out.toByteArray(), Charsets.UTF_8)
    }

    private fun shortSha256(text: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(text.toByteArray(Charsets.UTF_8))
        val digits = "0123456789abcdef"
        val chars = CharArray(16)
        for (i in 0 until 8) {
            val b = digest[i].toInt() and 0xFF
            chars[i * 2] = digits[b ushr 4]
            chars[i * 2 + 1] = digits[b and 0x0F]
        }
        return String(chars)
    }
}

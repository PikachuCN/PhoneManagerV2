package com.mcms.phonemanager.agent.core

import android.app.WallpaperManager
import android.content.Context
import android.graphics.BitmapFactory
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.IOException

/**
 * Remote wallpaper downloader and applier using the single shared [OkHttpClient].
 */
object WallpaperHelper {

    suspend fun applyFromUrl(
        context: Context,
        httpClient: OkHttpClient,
        imageUrl: String
    ) = withContext(Dispatchers.IO) {
        val baseUrl = AgentConfig.getServerUrl(context)
        val fullUrl = if (imageUrl.startsWith("http://", true) || imageUrl.startsWith("https://", true)) {
            imageUrl
        } else {
            val path = if (imageUrl.startsWith("/")) imageUrl else "/$imageUrl"
            "$baseUrl$path"
        }

        val req = Request.Builder()
            .url(fullUrl)
            .header("X-Device-UUID", AgentConfig.getDeviceUuid(context))
            .header("X-Device-Secret", AgentConfig.getDeviceSecret(context))
            .get()
            .build()

        httpClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("Wallpaper HTTP ${resp.code} @ $fullUrl")
            }
            val body = resp.body ?: throw IOException("Empty wallpaper body @ $fullUrl")
            val bitmap = body.byteStream().use { BitmapFactory.decodeStream(it) }
                ?: throw IOException("Failed to decode wallpaper image @ $fullUrl")
            try {
                val wm = WallpaperManager.getInstance(context)
                wm.setBitmap(
                    bitmap,
                    null,
                    true,
                    WallpaperManager.FLAG_SYSTEM or WallpaperManager.FLAG_LOCK
                )
                RingLogBuffer.i("Wallpaper", "Applied wallpaper ${bitmap.width}x${bitmap.height}")
            } finally {
                bitmap.recycle()
            }
        }
    }
}

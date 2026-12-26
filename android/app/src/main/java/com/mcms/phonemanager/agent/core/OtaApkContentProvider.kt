package com.mcms.phonemanager.agent.core

import android.content.ContentProvider
import android.content.ContentValues
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.OpenableColumns
import java.io.File
import java.io.FileNotFoundException

/**
 * Ultra-lightweight native read-only [ContentProvider] serving ONLY downloaded OTA `.apk`
 * files located strictly inside `filesDir/ota/`.
 *
 * Eliminates the need to pull `androidx.core` solely for `FileProvider`!
 */
class OtaApkContentProvider : ContentProvider() {

    companion object {
        const val AUTHORITY = "com.mcms.phonemanager.agent.otafile"
        const val MIME_APK = "application/vnd.android.package-archive"

        fun uriForApk(fileName: String): Uri =
            Uri.parse("content://$AUTHORITY/ota/${Uri.encode(fileName)}")
    }

    override fun onCreate(): Boolean = true

    private fun resolveSafeFile(uri: Uri): File {
        val ctx = context ?: throw FileNotFoundException("No context")
        val name = uri.lastPathSegment?.takeIf {
            it.endsWith(".apk", ignoreCase = true) && !it.contains("/") && !it.contains("..")
        } ?: throw FileNotFoundException("Invalid APK URI: $uri")
        val otaDir = File(ctx.filesDir, "ota").canonicalFile
        val target = File(otaDir, name).canonicalFile
        if (!target.path.startsWith(otaDir.path + File.separator) || !target.isFile) {
            throw FileNotFoundException("APK not found: $name")
        }
        return target
    }

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        if (mode != "r") throw SecurityException("Read-only provider")
        return ParcelFileDescriptor.open(resolveSafeFile(uri), ParcelFileDescriptor.MODE_READ_ONLY)
    }

    override fun query(
        uri: Uri,
        projection: Array<out String>?,
        selection: String?,
        selectionArgs: Array<out String>?,
        sortOrder: String?
    ): Cursor? {
        val file = try { resolveSafeFile(uri) } catch (_: Exception) { return null }
        val cols = projection ?: arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
        val cursor = MatrixCursor(cols, 1)
        val row = Array<Any?>(cols.size) { i ->
            when (cols[i]) {
                OpenableColumns.DISPLAY_NAME -> file.name
                OpenableColumns.SIZE -> file.length()
                else -> null
            }
        }
        cursor.addRow(row)
        return cursor
    }

    override fun getType(uri: Uri): String = MIME_APK
    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int = 0
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int = 0
}

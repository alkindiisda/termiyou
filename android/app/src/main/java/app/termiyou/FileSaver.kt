package app.termiyou

import android.Manifest
import android.app.DownloadManager
import android.content.ContentValues
import android.content.Context
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import android.util.Base64
import android.webkit.CookieManager
import android.webkit.MimeTypeMap
import android.webkit.URLUtil
import android.widget.Toast
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import java.io.File
import java.io.FileOutputStream
import java.io.InputStream
import java.io.OutputStream
import java.net.HttpURLConnection
import java.net.URL

/**
 * Saves files from the web view into the public Downloads folder.
 *
 * The Android WebView does nothing when a page downloads a file, so the app
 * handles it: server downloads (vault export, SFTP files and folder zips) are
 * fetched again here with the web view's cookies and streamed to disk, and
 * files made in the page (blob: URLs) arrive as data: URLs through the bridge.
 *
 * Progress and "Download complete" appear in the status bar (DownloadNotifier),
 * like a browser download; tapping the notification opens the file.
 *
 * Android 10 and newer use MediaStore and need no permission. Android 7 to 9
 * write to the Downloads folder directly, ask for the storage permission once,
 * and register the file with the system DownloadManager, which shows its own
 * "download complete" notification.
 */
class FileSaver(private val activity: FragmentActivity) {
    private val notifier = DownloadNotifier(activity)

    private fun toast(msg: String) =
        activity.runOnUiThread { Toast.makeText(activity, msg, Toast.LENGTH_LONG).show() }

    /** Called by the web view's DownloadListener. Only the in-app server is fetched. */
    fun download(url: String, contentDisposition: String?, mimeType: String?) {
        if (url.startsWith("blob:") || url.startsWith("data:")) {
            toast("This download is not supported here")
            return
        }
        val host = try { URL(url).host } catch (_: Exception) { "" }
        if (host != "localhost" && host != "127.0.0.1") {
            toast("Downloads are only allowed from Termiyou")
            return
        }
        if (!hasLegacyPermission()) return
        // URLUtil.guessFileName cannot read the server's header (it gives up on the
        // filename*= part and falls back to "download.bin"), so the name comes from
        // our own parser, then from the response itself below.
        var name = fileNameFrom(contentDisposition) ?: nameFromUrl(url) ?: URLUtil.guessFileName(url, null, mimeType)
        val id = notifier.newId()
        if (!notifier.enabled()) toast("Downloading $name…")
        notifier.progress(id, name, 0, -1)
        Thread {
            try {
                val conn = URL(url).openConnection() as HttpURLConnection
                CookieManager.getInstance().getCookie(url)?.let { conn.setRequestProperty("Cookie", it) }
                conn.instanceFollowRedirects = false
                conn.connectTimeout = 15000
                conn.readTimeout = 0 // large SFTP files and zips can take a while
                val code = conn.responseCode
                if (code != 200) {
                    val msg = conn.errorStream?.bufferedReader()?.use { it.readText() }?.take(200) ?: ""
                    throw Exception("server answered $code ${msg.trim()}")
                }
                fileNameFrom(conn.getHeaderField("Content-Disposition"))?.let { name = it }
                val type = conn.contentType?.substringBefore(';')?.trim() ?: mimeType
                val total = conn.contentLengthLong
                val saved = conn.inputStream.use { input ->
                    write(name, type, input) { done -> notifier.progress(id, name, done, total) }
                }
                finished(id, saved)
            } catch (e: Exception) {
                notifier.cancel(id)
                if (notifier.enabled()) notifier.failed(id, name, e.message ?: "error") else toast("Download failed: ${e.message}")
            }
        }.start()
    }

    /** Saves a data: URL sent by the page (see saveBlob in web/js/native.js). */
    fun saveDataUrl(name: String, dataUrl: String): Result<String> = try {
        if (!hasLegacyPermission()) throw Exception("Allow storage access, then try again")
        val comma = dataUrl.indexOf(',')
        if (!dataUrl.startsWith("data:") || comma < 0) throw Exception("invalid data")
        val meta = dataUrl.substring(5, comma)
        val mime = meta.substringBefore(';').ifEmpty { "application/octet-stream" }
        val body = dataUrl.substring(comma + 1)
        val bytes = if (meta.endsWith(";base64")) Base64.decode(body, Base64.DEFAULT)
        else java.net.URLDecoder.decode(body, "UTF-8").toByteArray()
        val safe = File(name).name.ifEmpty { "download" }
        val saved = write(safe, mime, bytes.inputStream()) {}
        finished(notifier.newId(), saved)
        Result.success(safe)
    } catch (e: Exception) {
        Result.failure(e)
    }

    /**
     * File name from a Content-Disposition header: filename*=UTF-8''... (RFC 5987)
     * first, then filename="..." or filename=token. Path parts are dropped.
     */
    private fun fileNameFrom(cd: String?): String? {
        if (cd.isNullOrBlank()) return null
        Regex("filename\\*\\s*=\\s*(?:UTF-8|utf-8)''([^;]+)").find(cd)?.let { m ->
            try { return safeName(java.net.URLDecoder.decode(m.groupValues[1].trim().replace("+", "%2B"), "UTF-8")) } catch (_: Exception) {}
        }
        Regex("filename\\s*=\\s*\"([^\"]*)\"").find(cd)?.let { return safeName(it.groupValues[1]) }
        Regex("filename\\s*=\\s*([^;\\s]+)").find(cd)?.let { return safeName(it.groupValues[1]) }
        return null
    }

    /** SFTP download links carry the remote path: use its last part. */
    private fun nameFromUrl(url: String): String? = try {
        Uri.parse(url).getQueryParameter("path")?.trimEnd('/')?.substringAfterLast('/')?.let { safeName(it) }
    } catch (_: Exception) { null }

    private fun safeName(s: String): String? =
        s.substringAfterLast('/').substringAfterLast('\\').filter { it >= ' ' }.trim().trimStart('.').takeIf { it.isNotEmpty() }

    /** A file written to Downloads. uri is set on Android 10+, file on older versions. */
    private class Saved(val name: String, val mime: String, val bytes: Long, val uri: Uri?, val file: File?)

    private fun finished(id: Int, s: Saved) {
        if (s.uri != null) {
            if (notifier.enabled()) notifier.complete(id, s.name, s.uri, s.mime, s.bytes)
            else toast("Saved to Downloads: ${s.name}")
            return
        }
        notifier.cancel(id)
        // Android 7 to 9: the system shows the notification and opens the file.
        try {
            val dm = activity.getSystemService(Context.DOWNLOAD_SERVICE) as DownloadManager
            @Suppress("DEPRECATION")
            dm.addCompletedDownload(s.name, "Saved by Termiyou", true, s.mime, s.file!!.absolutePath, s.bytes, true)
        } catch (_: Exception) {
            toast("Saved to Downloads: ${s.file?.name ?: s.name}")
        }
    }

    private fun write(name: String, mimeType: String?, input: InputStream, onProgress: (Long) -> Unit): Saved {
        // The type follows the file name's extension. MediaStore appends an extension
        // when the type and name disagree ("nginx.conf" sent as text/plain would be
        // saved as "nginx.conf.txt"), and keeps the name as is for octet-stream.
        val mime = MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
            ?: mimeType?.takeIf { it.isNotBlank() && !name.contains('.') && it != "application/octet-stream" }
            ?: "application/octet-stream"
        if (Build.VERSION.SDK_INT >= 29) {
            val resolver = activity.contentResolver
            val values = ContentValues().apply {
                put(MediaStore.Downloads.DISPLAY_NAME, name)
                put(MediaStore.Downloads.MIME_TYPE, mime)
                put(MediaStore.Downloads.IS_PENDING, 1)
            }
            val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                ?: throw Exception("cannot create the file")
            try {
                val n = resolver.openOutputStream(uri)?.use { out -> copy(input, out, onProgress) }
                    ?: throw Exception("cannot open the file")
                values.clear()
                values.put(MediaStore.Downloads.IS_PENDING, 0)
                resolver.update(uri, values, null, null)
                // MediaStore may have renamed it ("name (1).ext") if the name was taken.
                val shown = resolver.query(uri, arrayOf(MediaStore.Downloads.DISPLAY_NAME), null, null, null)
                    ?.use { c -> if (c.moveToFirst()) c.getString(0) else null } ?: name
                return Saved(shown, mime, n, uri, null)
            } catch (e: Exception) {
                resolver.delete(uri, null, null)
                throw e
            }
        } else {
            @Suppress("DEPRECATION")
            val dir = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS)
            dir.mkdirs()
            var file = File(dir, name)
            var k = 1
            val base = name.substringBeforeLast('.')
            val ext = name.substringAfterLast('.', "").let { if (it.isEmpty()) "" else ".$it" }
            while (file.exists()) file = File(dir, "$base (${k++})$ext")
            val n = FileOutputStream(file).use { out -> copy(input, out, onProgress) }
            return Saved(file.name, mime, n, null, file)
        }
    }

    /** Copies input to out and reports progress at most every 400 ms. Returns the byte count. */
    private fun copy(input: InputStream, out: OutputStream, onProgress: (Long) -> Unit): Long {
        val buf = ByteArray(64 * 1024)
        var total = 0L
        var last = 0L
        while (true) {
            val r = input.read(buf)
            if (r < 0) break
            out.write(buf, 0, r)
            total += r
            val now = System.currentTimeMillis()
            if (now - last > 400) { last = now; onProgress(total) }
        }
        return total
    }

    /** Android 7 to 9 need WRITE_EXTERNAL_STORAGE for the Downloads folder. */
    private fun hasLegacyPermission(): Boolean {
        if (Build.VERSION.SDK_INT >= 29) return true
        val p = Manifest.permission.WRITE_EXTERNAL_STORAGE
        if (ContextCompat.checkSelfPermission(activity, p) == PackageManager.PERMISSION_GRANTED) return true
        activity.runOnUiThread { ActivityCompat.requestPermissions(activity, arrayOf(p), 1) }
        toast("Allow storage access, then download again")
        return false
    }
}

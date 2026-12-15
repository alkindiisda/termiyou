package app.termiyou

import android.Manifest
import android.app.DownloadManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.core.app.ActivityCompat
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity

/**
 * Download notifications in the status bar, like a browser's: a progress
 * notification while a file downloads, then "Download complete". Tapping it
 * opens the file in a matching app, or the system Downloads screen when no
 * app can open that type. A "Show in Downloads" button is always there.
 *
 * Android 13 and newer ask once for the notification permission. Without it
 * the app falls back to a short toast.
 */
class DownloadNotifier(private val activity: FragmentActivity) {
    private val ctx: Context = activity.applicationContext
    private val nm = NotificationManagerCompat.from(ctx)
    private var nextId = 1000
    @Volatile private var asked = false

    init {
        if (Build.VERSION.SDK_INT >= 26) {
            val ch = NotificationChannel(CHANNEL, "Downloads", NotificationManager.IMPORTANCE_LOW)
            ch.description = "Files saved from Termiyou (vault exports and SFTP downloads)"
            ctx.getSystemService(NotificationManager::class.java).createNotificationChannel(ch)
        }
    }

    /** True if notifications can be shown. Asks once on Android 13+. */
    fun enabled(): Boolean {
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            if (!asked) {
                asked = true
                activity.runOnUiThread {
                    ActivityCompat.requestPermissions(activity, arrayOf(Manifest.permission.POST_NOTIFICATIONS), 2)
                }
            }
            return false
        }
        return nm.areNotificationsEnabled()
    }

    fun newId(): Int = synchronized(this) { nextId++ }

    fun cancel(id: Int) = nm.cancel(id)

    private fun base(name: String) = NotificationCompat.Builder(ctx, CHANNEL)
        .setSmallIcon(android.R.drawable.stat_sys_download_done)
        .setContentTitle(name)
        .setOnlyAlertOnce(true)

    /** Shows or updates the progress. total <= 0 means the size is unknown. */
    @android.annotation.SuppressLint("MissingPermission")
    fun progress(id: Int, name: String, done: Long, total: Long) {
        if (!enabled()) return
        val b = base(name).setOngoing(true).setSmallIcon(android.R.drawable.stat_sys_download)
        if (total > 0) {
            val pct = (done * 100 / total).toInt().coerceIn(0, 100)
            b.setProgress(100, pct, false).setContentText("${size(done)} of ${size(total)}")
        } else {
            b.setProgress(0, 0, true).setContentText(if (done > 0) size(done) else "Downloading…")
        }
        nm.notify(id, b.build())
    }

    /** Replaces the progress with "Download complete", opening uri when tapped. */
    @android.annotation.SuppressLint("MissingPermission")
    fun complete(id: Int, name: String, uri: Uri, mime: String, bytes: Long) {
        if (!enabled()) return
        val flags = PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        val view = Intent(Intent.ACTION_VIEW).setDataAndType(uri, mime)
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        val downloads = Intent(DownloadManager.ACTION_VIEW_DOWNLOADS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        val canOpen = view.resolveActivity(ctx.packageManager) != null
        val tap = PendingIntent.getActivity(ctx, id, if (canOpen) view else downloads, flags)
        val folder = PendingIntent.getActivity(ctx, id + 500000, downloads, flags)
        val b = base(name)
            .setContentText("Download complete · ${size(bytes)}")
            .setContentIntent(tap)
            .setAutoCancel(true)
            .addAction(0, "Show in Downloads", folder)
        if (canOpen) b.addAction(0, "Open", tap)
        nm.notify(id, b.build())
    }

    @android.annotation.SuppressLint("MissingPermission")
    fun failed(id: Int, name: String, message: String) {
        if (!enabled()) return
        nm.notify(id, base(name).setSmallIcon(android.R.drawable.stat_notify_error).setContentText("Download failed: $message").setAutoCancel(true).build())
    }

    companion object {
        private const val CHANNEL = "downloads"
        fun size(n: Long): String {
            val u = arrayOf("B", "KB", "MB", "GB", "TB")
            var v = n.toDouble(); var i = 0
            while (v >= 1024 && i < u.size - 1) { v /= 1024; i++ }
            return if (i == 0) "$n B" else String.format(if (v < 10) "%.1f %s" else "%.0f %s", v, u[i])
        }
    }
}

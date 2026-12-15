package app.termiyou

import android.annotation.SuppressLint
import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Bundle
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import mobile.Mobile

class MainActivity : FragmentActivity() {
    private lateinit var web: WebView
    private lateinit var files: FileSaver

    // File picker for <input type="file"> (vault import, SFTP upload, key import).
    private var pickerCallback: ValueCallback<Array<Uri>>? = null
    private val picker = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { r ->
        val uris = WebChromeClient.FileChooserParams.parseResult(r.resultCode, r.data)
        pickerCallback?.onReceiveValue(if (r.resultCode == Activity.RESULT_OK) uris else null)
        pickerCallback = null
    }

    private lateinit var bridge: NativeBridge

    // QR scanner for "Scan code" when joining a synced vault. The camera
    // permission is requested only when the person taps Scan.
    private var scanId: String? = null
    private val scanner = registerForActivityResult(ScanContract()) { r ->
        val id = scanId ?: return@registerForActivityResult
        scanId = null
        bridge.scanDone(id, r.contents)
    }
    private val cameraPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        val id = scanId ?: return@registerForActivityResult
        if (granted) launchScanner() else {
            scanId = null
            bridge.scanFailed(id, "Camera permission is needed to scan. Paste the link or open the file instead.")
        }
    }

    private fun launchScanner() {
        val o = ScanOptions()
            .setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            .setPrompt("Scan the code shown on your other device")
            .setBeepEnabled(false)
            .setOrientationLocked(false)
        scanner.launch(o)
    }

    private fun startScan(id: String) {
        runOnUiThread {
            scanId?.let { bridge.scanDone(it, null) }
            scanId = id
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) launchScanner()
            else cameraPermission.launch(Manifest.permission.CAMERA)
        }
    }

    @SuppressLint("SetJavaScriptEnabled", "JavascriptInterface")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        web = WebView(this)
        files = FileSaver(this)
        web.settings.javaScriptEnabled = true
        web.settings.domStorageEnabled = true
        web.settings.allowFileAccess = false
        web.settings.allowContentAccess = false

        // Only the in-app server may load in this web view: it has the native
        // bridge. Everything else opens in the system browser.
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val host = request.url.host
                if (host == "localhost" || host == "127.0.0.1") return false
                try { startActivity(Intent(Intent.ACTION_VIEW, request.url)) } catch (_: Exception) {}
                return true
            }
        }
        web.webChromeClient = object : WebChromeClient() {
            override fun onShowFileChooser(
                view: WebView,
                callback: ValueCallback<Array<Uri>>,
                params: FileChooserParams,
            ): Boolean {
                pickerCallback?.onReceiveValue(null)
                pickerCallback = callback
                return try {
                    picker.launch(params.createIntent())
                    true
                } catch (e: Exception) {
                    pickerCallback = null
                    Toast.makeText(this@MainActivity, "No file picker available", Toast.LENGTH_LONG).show()
                    false
                }
            }
        }
        // Downloads (vault export, SFTP files) are saved by FileSaver: the
        // WebView itself ignores them.
        web.setDownloadListener { url, _, contentDisposition, mimeType, _ ->
            files.download(url, contentDisposition, mimeType)
        }
        bridge = NativeBridge(web, BiometricVault(this), files, ::startScan)
        web.addJavascriptInterface(bridge, "TermiyouAndroid")
        setContentView(web)

        // Start the embedded Go server off the UI thread, then load the UI.
        Thread {
            try {
                val url = Mobile.start(filesDir.absolutePath + "/termiyou")
                runOnUiThread { web.loadUrl(url) }
            } catch (e: Exception) {
                runOnUiThread { Toast.makeText(this, "Termiyou failed to start: ${e.message}", Toast.LENGTH_LONG).show() }
            }
        }.start()
    }

    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        if (web.canGoBack()) web.goBack() else super.onBackPressed()
    }

    override fun onDestroy() {
        if (isFinishing) Mobile.stop()
        super.onDestroy()
    }
}

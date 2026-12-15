package app.termiyou

import android.webkit.JavascriptInterface
import android.webkit.WebView
import org.json.JSONObject

/**
 * Exposed to the page as window.TermiyouAndroid. Every method takes
 * (requestId, email, key) and answers by calling
 * window.__termiyouNativeDone(requestId, ok, value) (see web/js/native.js).
 * Only pages from the in-app localhost server can be loaded (MainActivity),
 * so only Termiyou's own UI can call this.
 */
class NativeBridge(
    private val web: WebView,
    private val vault: BiometricVault,
    private val files: FileSaver,
    private val startScan: (String) -> Unit,
) {
    private fun reply(id: String, ok: Boolean, value: Any?) {
        val v = when (value) {
            is Boolean -> value.toString()
            else -> JSONObject.quote(value?.toString() ?: "")
        }
        web.post { web.evaluateJavascript("window.__termiyouNativeDone(${JSONObject.quote(id)},$ok,$v)", null) }
    }

    /** Called by MainActivity when the scanner closes: text, or null if cancelled. */
    fun scanDone(id: String, text: String?) = reply(id, true, text)

    fun scanFailed(id: String, message: String) = reply(id, false, message)

    private fun finish(id: String, r: Result<String>) =
        r.fold({ reply(id, true, it) }, { reply(id, false, it.message ?: "Cancelled") })

    @JavascriptInterface
    fun available(id: String, email: String, key: String) = reply(id, true, vault.available())

    @JavascriptInterface
    fun has(id: String, email: String, key: String) = reply(id, true, vault.has(email))

    @JavascriptInterface
    fun save(id: String, email: String, key: String) = vault.save(email, key) { finish(id, it) }

    @JavascriptInterface
    fun unlock(id: String, email: String, key: String) = vault.unlock(email) { finish(id, it) }

    /** Saves a file made in the page: name and a data: URL (see saveBlob in native.js). */
    @JavascriptInterface
    fun saveFile(id: String, name: String, dataUrl: String) = finish(id, files.saveDataUrl(name, dataUrl))

    /** Opens the camera QR scanner. MainActivity asks for the camera permission first. */
    @JavascriptInterface
    fun scan(id: String, email: String, key: String) = startScan(id)

    @JavascriptInterface
    fun remove(id: String, email: String, key: String) {
        vault.remove(email)
        reply(id, true, true)
    }
}

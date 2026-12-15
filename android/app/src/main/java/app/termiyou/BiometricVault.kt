package app.termiyou

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.util.Base64
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import java.security.KeyStore
import java.security.MessageDigest
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Keeps the encryption key for each account encrypted with an Android Keystore
 * AES key that needs a fingerprint or face check for every use. The key is
 * invalidated if biometrics are added or removed on the device. Only the
 * ciphertext is stored in app-private preferences.
 */
class BiometricVault(private val activity: FragmentActivity) {
    private val prefs = activity.getSharedPreferences("termiyou_bio", Context.MODE_PRIVATE)
    private val authenticators = BiometricManager.Authenticators.BIOMETRIC_STRONG

    private fun id(email: String): String =
        MessageDigest.getInstance("SHA-256").digest(email.lowercase().toByteArray())
            .joinToString("") { "%02x".format(it) }

    private fun alias(email: String) = "termiyou.bio." + id(email)

    fun available(): Boolean =
        BiometricManager.from(activity).canAuthenticate(authenticators) == BiometricManager.BIOMETRIC_SUCCESS

    fun has(email: String): Boolean = prefs.contains(id(email) + ".ct") && keyStore().containsAlias(alias(email))

    fun remove(email: String) {
        prefs.edit().remove(id(email) + ".ct").remove(id(email) + ".iv").apply()
        val ks = keyStore()
        if (ks.containsAlias(alias(email))) ks.deleteEntry(alias(email))
    }

    /** Creates a fresh keystore key, asks for biometrics, and stores [secret] encrypted. */
    fun save(email: String, secret: String, done: (Result<String>) -> Unit) {
        try {
            remove(email)
            val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
            val spec = KeyGenParameterSpec.Builder(
                alias(email), KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .setUserAuthenticationRequired(true)
                .setInvalidatedByBiometricEnrollment(true)
            if (android.os.Build.VERSION.SDK_INT >= 30) {
                spec.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
            }
            gen.init(spec.build())
            val key = gen.generateKey()
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.ENCRYPT_MODE, key)
            prompt("Enable fingerprint or face unlock", cipher, { c ->
                try {
                    val ct = c.doFinal(secret.toByteArray(Charsets.UTF_8))
                    prefs.edit()
                        .putString(id(email) + ".iv", Base64.encodeToString(c.iv, Base64.NO_WRAP))
                        .putString(id(email) + ".ct", Base64.encodeToString(ct, Base64.NO_WRAP))
                        .apply()
                    done(Result.success("ok"))
                } catch (e: Exception) {
                    remove(email); done(Result.failure(e))
                }
            }, { e -> remove(email); done(Result.failure(e)) })
        } catch (e: Exception) {
            remove(email); done(Result.failure(e))
        }
    }

    /** Asks for biometrics and returns the stored secret. */
    fun unlock(email: String, done: (Result<String>) -> Unit) {
        try {
            val iv = prefs.getString(id(email) + ".iv", null)
            val ct = prefs.getString(id(email) + ".ct", null)
            if (iv == null || ct == null) { done(Result.failure(Exception("No saved key"))); return }
            val key = keyStore().getKey(alias(email), null) as? SecretKey
                ?: run { remove(email); done(Result.failure(Exception("No saved key"))); return }
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            try {
                cipher.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, Base64.decode(iv, Base64.NO_WRAP)))
            } catch (e: KeyPermanentlyInvalidatedException) {
                remove(email)
                done(Result.failure(Exception("Your biometrics changed, so the saved key was removed.")))
                return
            }
            prompt("Unlock Termiyou", cipher, { c ->
                try {
                    val plain = c.doFinal(Base64.decode(ct, Base64.NO_WRAP))
                    done(Result.success(String(plain, Charsets.UTF_8)))
                } catch (e: Exception) { done(Result.failure(e)) }
            }, { e -> done(Result.failure(e)) })
        } catch (e: Exception) {
            done(Result.failure(e))
        }
    }

    private fun keyStore(): KeyStore = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    private fun prompt(title: String, cipher: Cipher, ok: (Cipher) -> Unit, fail: (Exception) -> Unit) {
        activity.runOnUiThread {
            val executor = ContextCompat.getMainExecutor(activity)
            val bp = BiometricPrompt(activity, executor, object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                    val c = result.cryptoObject?.cipher
                    if (c == null) fail(Exception("Authentication failed")) else ok(c)
                }

                override fun onAuthenticationError(code: Int, msg: CharSequence) {
                    fail(Exception(msg.toString()))
                }
            })
            val info = BiometricPrompt.PromptInfo.Builder()
                .setTitle(title)
                .setSubtitle("Termiyou")
                .setNegativeButtonText("Cancel")
                .setAllowedAuthenticators(authenticators)
                .build()
            bp.authenticate(info, BiometricPrompt.CryptoObject(cipher))
        }
    }
}

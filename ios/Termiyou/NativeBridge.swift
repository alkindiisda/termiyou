import Foundation
import LocalAuthentication
import Security
import WebKit

/// Keeps each account's encryption key in the iOS Keychain, protected by an
/// access control that needs Face ID / Touch ID (the current enrolled set) and
/// a device passcode. The key never leaves this device.
final class BiometricVault {
    private let service = "app.termiyou.bio"

    private func query(_ email: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword,
         kSecAttrService as String: service,
         kSecAttrAccount as String: email.lowercased()]
    }

    func available() -> Bool {
        var err: NSError?
        return LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &err)
    }

    /// True if an item exists. Never shows a prompt.
    func has(_ email: String) -> Bool {
        let ctx = LAContext()
        ctx.interactionNotAllowed = true
        var q = query(email)
        q[kSecUseAuthenticationContext as String] = ctx
        q[kSecReturnAttributes as String] = true
        let status = SecItemCopyMatching(q as CFDictionary, nil)
        return status == errSecSuccess || status == errSecInteractionNotAllowed
    }

    func remove(_ email: String) {
        SecItemDelete(query(email) as CFDictionary)
    }

    func save(_ email: String, secret: String) throws {
        // Ask for the biometric first, so enabling needs the person present.
        try evaluate(reason: "Enable fingerprint or face unlock")
        var cfErr: Unmanaged<CFError>?
        guard let access = SecAccessControlCreateWithFlags(
            nil, kSecAttrAccessibleWhenPasscodeSetThisDeviceOnly, .biometryCurrentSet, &cfErr) else {
            throw (cfErr?.takeRetainedValue() as Error?) ?? BioError.failed("Could not create access control")
        }
        remove(email)
        var q = query(email)
        q[kSecValueData as String] = Data(secret.utf8)
        q[kSecAttrAccessControl as String] = access
        let status = SecItemAdd(q as CFDictionary, nil)
        guard status == errSecSuccess else {
            throw BioError.failed(status == errSecParam || status == errSecNotAvailable
                ? "Set a device passcode and enrol Face ID or Touch ID first."
                : "Keychain error \(status)")
        }
    }

    func unlock(_ email: String) throws -> String {
        let ctx = LAContext()
        ctx.localizedReason = "Unlock Termiyou"
        var q = query(email)
        q[kSecUseAuthenticationContext as String] = ctx
        q[kSecReturnData as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitOne
        var out: CFTypeRef?
        let status = SecItemCopyMatching(q as CFDictionary, &out)
        switch status {
        case errSecSuccess:
            guard let d = out as? Data, let s = String(data: d, encoding: .utf8) else { throw BioError.failed("Saved key is unreadable") }
            return s
        case errSecItemNotFound:
            throw BioError.failed("No saved key")
        case errSecUserCanceled, errSecAuthFailed:
            throw BioError.failed("Cancelled")
        default:
            throw BioError.failed("Keychain error \(status)")
        }
    }

    private func evaluate(reason: String) throws {
        let ctx = LAContext()
        var err: NSError?
        guard ctx.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &err) else {
            throw BioError.failed(err?.localizedDescription ?? "Biometrics are not available")
        }
        let sem = DispatchSemaphore(value: 0)
        var result: Error?
        ctx.evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, localizedReason: reason) { ok, e in
            if !ok { result = e ?? BioError.failed("Cancelled") }
            sem.signal()
        }
        sem.wait()
        if let result { throw result }
    }
}

enum BioError: LocalizedError {
    case failed(String)
    var errorDescription: String? { if case .failed(let m) = self { return m }; return nil }
}

/// Handles window.webkit.messageHandlers.termiyou.postMessage({op, email, key})
/// from web/js/native.js. Only the main frame of the in-app localhost server
/// is accepted.
final class NativeBridge: NSObject, WKScriptMessageHandlerWithReply {
    private let vault = BiometricVault()
    private let queue = DispatchQueue(label: "app.termiyou.bio", qos: .userInitiated)

    /// Decodes "data:<mime>[;base64],<data>".
    static func decodeDataURL(_ s: String) throws -> Data {
        guard s.hasPrefix("data:"), let comma = s.firstIndex(of: ",") else { throw BioError.failed("Invalid file data") }
        let meta = s[s.index(s.startIndex, offsetBy: 5)..<comma]
        let body = String(s[s.index(after: comma)...])
        if meta.hasSuffix(";base64") {
            guard let d = Data(base64Encoded: body, options: .ignoreUnknownCharacters) else { throw BioError.failed("Invalid file data") }
            return d
        }
        return Data((body.removingPercentEncoding ?? body).utf8)
    }

    func userContentController(_ c: WKUserContentController, didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        guard message.frameInfo.isMainFrame,
              message.frameInfo.securityOrigin.host == "localhost",
              let body = message.body as? [String: Any],
              let op = body["op"] as? String else {
            replyHandler(nil, "forbidden"); return
        }
        let email = (body["email"] as? String) ?? ""
        let key = (body["key"] as? String) ?? ""
        // The Keychain and LocalAuthentication calls block, so keep them off the main thread.
        queue.async {
            do {
                switch op {
                case "available": replyHandler(self.vault.available(), nil)
                case "has": replyHandler(self.vault.has(email), nil)
                case "remove": self.vault.remove(email); replyHandler(true, nil)
                case "save": try self.vault.save(email, secret: key); replyHandler("ok", nil)
                case "unlock": replyHandler(try self.vault.unlock(email), nil)
                case "scan":
                    // Replies from the scanner when it closes: the text, "" if cancelled, or an error.
                    QRScanController.present { text, error in
                        if let error { replyHandler(nil, error) } else { replyHandler(text ?? "", nil) }
                    }
                case "saveFile":
                    // email carries the file name and key a data: URL (saveBlob in native.js).
                    let file = try FileShare.temporaryURL(for: email)
                    try Self.decodeDataURL(key).write(to: file)
                    DownloadCenter.shared.deliver(file)
                    replyHandler(file.lastPathComponent, nil)
                default: replyHandler(nil, "unknown operation")
                }
            } catch {
                replyHandler(nil, error.localizedDescription)
            }
        }
    }
}

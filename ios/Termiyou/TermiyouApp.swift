import SwiftUI
import UIKit
import WebKit
import Mobile

@main
struct TermiyouApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    var body: some Scene {
        WindowGroup { ContentView().ignoresSafeArea(.container, edges: .bottom) }
    }
}

struct ContentView: View {
    @State private var url: URL?
    @State private var error: String?

    var body: some View {
        Group {
            if let url { WebView(url: url) }
            else if let error { Text("Termiyou failed to start: \(error)").padding() }
            else { ProgressView() }
        }
        .task {
            // Start the embedded Go server, then load the UI.
            let dir = FileManager.default
                .urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
                .appendingPathComponent("termiyou").path
            var err: NSError?
            let s = MobileStart(dir, &err)
            if let err { error = err.localizedDescription }
            else { url = URL(string: s) }
        }
    }
}

/// Share sheet and alerts. Finished downloads go through DownloadCenter
/// (Downloads.swift), which uses the share sheet only as a fallback.
enum FileShare {
    /// The view controller currently on screen.
    static func topController() -> UIViewController? {
        guard let root = UIApplication.shared.connectedScenes
            .compactMap({ $0 as? UIWindowScene })
            .flatMap({ $0.windows })
            .first(where: { $0.isKeyWindow })?.rootViewController else { return nil }
        var top = root
        while let p = top.presentedViewController { top = p }
        return top
    }

    static func present(_ file: URL) {
        DispatchQueue.main.async {
            guard let top = topController() else { return }
            let sheet = UIActivityViewController(activityItems: [file], applicationActivities: nil)
            // iPad shows the sheet as a popover, which needs an anchor.
            sheet.popoverPresentationController?.sourceView = top.view
            sheet.popoverPresentationController?.sourceRect = CGRect(x: top.view.bounds.midX, y: top.view.bounds.midY, width: 0, height: 0)
            sheet.popoverPresentationController?.permittedArrowDirections = []
            top.present(sheet, animated: true)
        }
    }

    /// A fresh temporary folder per file, so names never collide.
    static func temporaryURL(for name: String) throws -> URL {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let safe = (name as NSString).lastPathComponent
        return dir.appendingPathComponent(safe.isEmpty ? "download" : safe)
    }

    static func alert(_ message: String) {
        DispatchQueue.main.async {
            guard let top = topController() else { return }
            let a = UIAlertController(title: "Termiyou", message: message, preferredStyle: .alert)
            a.addAction(UIAlertAction(title: "OK", style: .default))
            top.present(a, animated: true)
        }
    }
}

struct WebView: UIViewRepresentable {
    let url: URL

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.userContentController.addScriptMessageHandler(NativeBridge(), contentWorld: .page, name: "termiyou")
        let w = WKWebView(frame: .zero, configuration: config)
        w.navigationDelegate = context.coordinator
        w.uiDelegate = context.coordinator
        w.load(URLRequest(url: url))
        return w
    }
    func updateUIView(_ uiView: WKWebView, context: Context) {}

    /// Keeps the native bridge to the in-app server (other links open in
    /// Safari) and turns file downloads (vault export, SFTP files) into
    /// WKDownloads that end in the share sheet. WKWebView ignores downloads
    /// otherwise.
    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
        private var destinations: [ObjectIdentifier: URL] = [:]

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                     decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            if let u = action.request.url, let host = u.host, host != "localhost", host != "127.0.0.1",
               u.scheme == "http" || u.scheme == "https" {
                UIApplication.shared.open(u)
                decisionHandler(.cancel)
            } else if action.shouldPerformDownload {
                // <a download> links.
                decisionHandler(.download)
            } else {
                decisionHandler(.allow)
            }
        }

        func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
                     decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
            // Responses sent as attachments, or that the web view cannot show.
            if let http = response.response as? HTTPURLResponse,
               let cd = http.value(forHTTPHeaderField: "Content-Disposition"),
               cd.lowercased().hasPrefix("attachment") {
                decisionHandler(.download)
            } else {
                decisionHandler(response.canShowMIMEType ? .allow : .download)
            }
        }

        func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
            download.delegate = self
        }

        func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
            download.delegate = self
        }

        // MARK: WKDownloadDelegate

        func download(_ download: WKDownload, decideDestinationUsing response: URLResponse,
                      suggestedFilename: String, completionHandler: @escaping (URL?) -> Void) {
            do {
                let dest = try FileShare.temporaryURL(for: suggestedFilename)
                destinations[ObjectIdentifier(download)] = dest
                completionHandler(dest)
            } catch {
                FileShare.alert("Download failed: \(error.localizedDescription)")
                completionHandler(nil)
            }
        }

        func downloadDidFinish(_ download: WKDownload) {
            if let dest = destinations.removeValue(forKey: ObjectIdentifier(download)) {
                DownloadCenter.shared.deliver(dest)
            }
        }

        func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
            destinations.removeValue(forKey: ObjectIdentifier(download))
            FileShare.alert("Download failed: \(error.localizedDescription)")
        }
    }
}

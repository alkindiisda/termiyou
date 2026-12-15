import Foundation
import QuickLook
import UIKit
import UserNotifications

/// Finished downloads (vault export, SFTP files, the recovery code file).
///
/// Files are kept in Documents/Downloads, which the Files app lists under
/// On My iPhone, Termiyou (UIFileSharingEnabled in project.yml). When a file is
/// ready a "Download complete" banner appears at the top of the screen, like a
/// browser download. Tapping it opens the file in a preview, with the share
/// button for Save to Files, AirDrop and other apps. If notifications are
/// turned off, the share sheet opens instead.
final class DownloadCenter: NSObject, UNUserNotificationCenterDelegate, QLPreviewControllerDataSource {
    static let shared = DownloadCenter()
    private var previewing: URL?

    /// Documents/Downloads, created on first use.
    private func folder() throws -> URL {
        let docs = try FileManager.default.url(for: .documentDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
        let dir = docs.appendingPathComponent("Downloads", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }

    /// dir/name, or "name (1).ext" when that exists.
    private func unique(_ dir: URL, _ name: String) -> URL {
        let base = (name as NSString).deletingPathExtension, ext = (name as NSString).pathExtension
        var url = dir.appendingPathComponent(name)
        var n = 1
        while FileManager.default.fileExists(atPath: url.path) {
            url = dir.appendingPathComponent(ext.isEmpty ? "\(base) (\(n))" : "\(base) (\(n)).\(ext)")
            n += 1
        }
        return url
    }

    /// Moves a finished file into Downloads and tells the user.
    func deliver(_ temp: URL) {
        let dest: URL
        do {
            dest = unique(try folder(), temp.lastPathComponent)
            try FileManager.default.moveItem(at: temp, to: dest)
        } catch {
            FileShare.present(temp) // keep the file reachable even if the move failed
            return
        }
        let center = UNUserNotificationCenter.current()
        center.getNotificationSettings { settings in
            switch settings.authorizationStatus {
            case .authorized, .provisional, .ephemeral:
                self.notify(dest)
            case .notDetermined:
                center.requestAuthorization(options: [.alert]) { ok, _ in
                    if ok { self.notify(dest) } else { FileShare.present(dest) }
                }
            default:
                FileShare.present(dest)
            }
        }
    }

    private func notify(_ file: URL) {
        let content = UNMutableNotificationContent()
        content.title = "Download complete"
        let size: Int? = (try? file.resourceValues(forKeys: [.fileSizeKey]))?.fileSize
        content.body = size.map { "\(file.lastPathComponent) · \(ByteCountFormatter.string(fromByteCount: Int64($0), countStyle: .file))" } ?? file.lastPathComponent
        content.userInfo = ["path": file.path]
        let req = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req) { error in
            if error != nil { FileShare.present(file) }
        }
    }

    // Show the banner while the app is open, as browsers do.
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .list])
    }

    // Tapping the banner opens the file.
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler completionHandler: @escaping () -> Void) {
        if let path = response.notification.request.content.userInfo["path"] as? String {
            open(URL(fileURLWithPath: path))
        }
        completionHandler()
    }

    /// Quick Look preview of the file; its share button offers Save to Files and other apps.
    func open(_ file: URL) {
        DispatchQueue.main.async {
            guard FileManager.default.fileExists(atPath: file.path), let top = FileShare.topController() else {
                FileShare.alert("The file is no longer in Downloads.")
                return
            }
            if QLPreviewController.canPreview(file as QLPreviewItem) {
                self.previewing = file
                let ql = QLPreviewController()
                ql.dataSource = self
                top.present(ql, animated: true)
            } else {
                FileShare.present(file)
            }
        }
    }

    func numberOfPreviewItems(in controller: QLPreviewController) -> Int { previewing == nil ? 0 : 1 }
    func previewController(_ controller: QLPreviewController, previewItemAt index: Int) -> QLPreviewItem {
        previewing! as QLPreviewItem
    }
}

/// Sets the notification delegate before the first notification arrives.
final class AppDelegate: NSObject, UIApplicationDelegate {
    func application(_ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = DownloadCenter.shared
        return true
    }
}

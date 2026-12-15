import AVFoundation
import UIKit

/// Full screen camera view that reads one QR code. Used by "Scan code" when
/// joining a synced vault (see nativeScan in web/js/native.js). The camera
/// permission prompt appears only when the person taps Scan.
final class QRScanController: UIViewController, AVCaptureMetadataOutputObjectsDelegate {
    private let session = AVCaptureSession()
    private var finish: ((String?, String?) -> Void)?

    /// Presents the scanner. done(text, nil) on a code, done(nil, nil) when
    /// cancelled, done(nil, message) when the camera cannot be used.
    static func present(done: @escaping (String?, String?) -> Void) {
        func show() {
            DispatchQueue.main.async {
                guard let top = FileShare.topController() else { done(nil, "Nothing to show the scanner on"); return }
                let c = QRScanController()
                c.finish = done
                c.modalPresentationStyle = .fullScreen
                top.present(c, animated: true)
            }
        }
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized: show()
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .video) { ok in
                if ok { show() } else { done(nil, "Camera access was denied. Paste the link or open the file instead.") }
            }
        default:
            done(nil, "Camera access is off. Allow it in Settings, or paste the link or open the file instead.")
        }
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        guard let device = AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device),
              session.canAddInput(input) else { return end(nil, "No camera available") }
        session.addInput(input)
        let output = AVCaptureMetadataOutput()
        guard session.canAddOutput(output) else { return end(nil, "Could not start the camera") }
        session.addOutput(output)
        output.setMetadataObjectsDelegate(self, queue: .main)
        output.metadataObjectTypes = [.qr]

        let preview = AVCaptureVideoPreviewLayer(session: session)
        preview.videoGravity = .resizeAspectFill
        preview.frame = view.bounds
        view.layer.addSublayer(preview)

        let cancel = UIButton(type: .system)
        cancel.setTitle("Cancel", for: .normal)
        cancel.setTitleColor(.white, for: .normal)
        cancel.titleLabel?.font = .preferredFont(forTextStyle: .headline)
        cancel.addTarget(self, action: #selector(cancelTapped), for: .touchUpInside)
        cancel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(cancel)
        NSLayoutConstraint.activate([
            cancel.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.bottomAnchor, constant: -24),
            cancel.centerXAnchor.constraint(equalTo: view.centerXAnchor),
        ])
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        view.layer.sublayers?.compactMap { $0 as? AVCaptureVideoPreviewLayer }.forEach { $0.frame = view.bounds }
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        DispatchQueue.global(qos: .userInitiated).async { [session] in session.startRunning() }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        if session.isRunning { session.stopRunning() }
        // A swipe down also dismisses: report it as a cancel.
        end(nil, nil, dismiss: false)
    }

    @objc private func cancelTapped() { end(nil, nil) }

    func metadataOutput(_ output: AVCaptureMetadataOutput, didOutput objects: [AVMetadataObject],
                        from connection: AVCaptureConnection) {
        guard let code = objects.compactMap({ $0 as? AVMetadataMachineReadableCodeObject }).first(where: { $0.type == .qr }),
              let text = code.stringValue, !text.isEmpty else { return }
        end(text, nil)
    }

    private func end(_ text: String?, _ error: String?, dismiss: Bool = true) {
        guard let done = finish else { return }
        finish = nil
        done(text, error)
        if dismiss { self.dismiss(animated: true) }
    }
}
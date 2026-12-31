import AVFoundation
import PhotosUI
import UIKit
import UniformTypeIdentifiers

final class PhotoPickerManager: NSObject,
    PHPickerViewControllerDelegate,
    UIImagePickerControllerDelegate,
    UINavigationControllerDelegate,
    UIAdaptivePresentationControllerDelegate
{
    private var pendingReply: PluginReply?
    private var pickerPresented = false
    private let onPickerDismissed: (() -> Void)?
    private let onCameraDismissed: (() -> Void)?
    private var keyboardFrameInScreen: CGRect = .zero
    private var keyboardObservers: [NSObjectProtocol] = []

    private static let maxLongEdge: CGFloat = 2048
    private static let jpegQuality: CGFloat = 0.85
    private static let keepOriginalMaxBytes: Int64 = 8 * 1024 * 1024

    init(
        onPickerDismissed: (() -> Void)? = nil,
        onCameraDismissed: (() -> Void)? = nil
    ) {
        self.onPickerDismissed = onPickerDismissed
        self.onCameraDismissed = onCameraDismissed
        super.init()
        let center = NotificationCenter.default
        let willChange = center.addObserver(
            forName: UIResponder.keyboardWillChangeFrameNotification,
            object: nil,
            queue: .main
        ) { [weak self] note in
            if let rect = note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect {
                self?.keyboardFrameInScreen = rect
            }
        }
        let willHide = center.addObserver(
            forName: UIResponder.keyboardWillHideNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.keyboardFrameInScreen = .zero
        }
        keyboardObservers = [willChange, willHide]
    }

    deinit {
        let center = NotificationCenter.default
        for token in keyboardObservers {
            center.removeObserver(token)
        }
    }

    func pick(args: [String: Any], reply: @escaping PluginReply) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            // Cancel any stale in-flight picker reply cleanly before presenting a new one.
            if let old = self.pendingReply {
                self.pendingReply = nil
                old(.success(["paths": [String]()]))
            }
            self.pendingReply = reply

            let rawLimit = args["limit"] as? Int ?? 9
            let selectionLimit = rawLimit < 0 ? 0 : rawLimit
            let allowCamera = args["allowCamera"] as? Bool ?? false
            let cameraTitle = Self.nonEmptyTitle(args["cameraTitle"], fallback: "拍照")
            let libraryTitle = Self.nonEmptyTitle(args["libraryTitle"], fallback: "从相册选取")
            let cancelTitle = Self.nonEmptyTitle(args["cancelTitle"], fallback: "取消")
            let anchorRect = Self.extractAnchorRect(from: args)

            if allowCamera && UIImagePickerController.isSourceTypeAvailable(.camera) {
                self.presentSourceSheet(
                    limit: selectionLimit,
                    cameraTitle: cameraTitle,
                    libraryTitle: libraryTitle,
                    cancelTitle: cancelTitle,
                    anchorRect: anchorRect
                )
            } else {
                self.openLibrary(limit: selectionLimit)
            }
        }
    }

    private func presentSourceSheet(
        limit: Int,
        cameraTitle: String,
        libraryTitle: String,
        cancelTitle: String,
        anchorRect: CGRect?
    ) {
        let alert = UIAlertController(title: nil, message: nil, preferredStyle: .actionSheet)
        alert.addAction(UIAlertAction(title: cameraTitle, style: .default) { [weak self] _ in
            self?.openCamera()
        })
        alert.addAction(UIAlertAction(title: libraryTitle, style: .default) { [weak self] _ in
            self?.openLibrary(limit: limit)
        })
        alert.addAction(UIAlertAction(title: cancelTitle, style: .cancel) { [weak self] _ in
            self?.finishReply(.success(["paths": [String]()]))
        })
        Self.presentFromTop(alert) { [weak self] presenter in
            // On iPhone, only anchor the popover when an explicit button rect is supplied;
            // otherwise let UIKit place the action sheet in the standard safe bottom position
            // (avoiding iOS 26 Liquid Glass anchoring it down over the voice toolbar).
            // On iPad, popoverPresentationController always requires sourceView/sourceRect.
            let needsPopoverAnchor = UIDevice.current.userInterfaceIdiom == .pad || anchorRect != nil
            guard needsPopoverAnchor,
                  let popover = alert.popoverPresentationController,
                  let view = presenter.view
            else {
                return
            }
            popover.sourceView = view
            let keyboardHeight = self?.keyboardOverlapHeight(in: view) ?? 0
            popover.sourceRect = Self.resolvePopoverSourceRect(
                bounds: view.bounds,
                safeAreaInsets: view.safeAreaInsets,
                keyboardHeight: keyboardHeight,
                anchorRect: anchorRect
            )
            popover.permittedArrowDirections = anchorRect != nil ? [.down, .up] : []
        }
    }

    private func keyboardOverlapHeight(in view: UIView) -> CGFloat {
        guard !keyboardFrameInScreen.isEmpty else { return 0 }
        let converted: CGRect
        if let window = view.window {
            let inWindow = window.convert(keyboardFrameInScreen, from: nil)
            converted = view.convert(inWindow, from: window)
        } else {
            converted = view.convert(keyboardFrameInScreen, from: nil)
        }
        let overlap = view.bounds.intersection(converted)
        guard !overlap.isNull, !overlap.isEmpty else { return 0 }
        if overlap.maxY >= view.bounds.maxY - 2 {
            return max(0, view.bounds.maxY - overlap.minY)
        }
        return 0
    }

    private static func extractAnchorRect(from args: [String: Any]) -> CGRect? {
        func numeric(_ key: String) -> CGFloat? {
            if let v = args[key] as? CGFloat { return v }
            if let v = args[key] as? Double { return CGFloat(v) }
            if let v = args[key] as? Int { return CGFloat(v) }
            if let v = args[key] as? NSNumber { return CGFloat(v.doubleValue) }
            return nil
        }
        guard let x = numeric("anchorX"),
              let y = numeric("anchorY"),
              let w = numeric("anchorW"),
              let h = numeric("anchorH"),
              w > 0, h > 0
        else {
            return nil
        }
        return CGRect(x: x, y: y, width: w, height: h)
    }

    static func resolvePopoverSourceRect(
        bounds: CGRect,
        safeAreaInsets: UIEdgeInsets,
        keyboardHeight: CGFloat,
        anchorRect: CGRect?
    ) -> CGRect {
        let edgePad: CGFloat = 16
        let hasAnchor = anchorRect.map { $0.width > 0 && $0.height > 0 } ?? false
        let bottomClearance: CGFloat = hasAnchor ? 24 : 110
        let bottomObstruction = max(max(0, safeAreaInsets.bottom), max(0, keyboardHeight))

        let safeMinX = min(bounds.minX + max(0, safeAreaInsets.left) + edgePad, bounds.midX)
        let safeMaxX = max(bounds.maxX - max(0, safeAreaInsets.right) - edgePad, safeMinX)
        let safeMinY = min(bounds.minY + max(0, safeAreaInsets.top) + edgePad, bounds.midY)
        let safeMaxY = max(bounds.maxY - bottomObstruction - bottomClearance, safeMinY)

        if hasAnchor, let anchor = anchorRect {
            let maxW = max(1, safeMaxX - safeMinX)
            let maxH = max(1, safeMaxY - safeMinY)
            let w = min(anchor.width, maxW)
            let h = min(anchor.height, maxH)
            let x = min(max(anchor.minX, safeMinX), max(safeMinX, safeMaxX - w))
            let y = min(max(anchor.minY, safeMinY), max(safeMinY, safeMaxY - h))
            return CGRect(x: x, y: y, width: w, height: h)
        }

        let centerX = (safeMinX + safeMaxX) * 0.5
        return CGRect(x: centerX, y: safeMaxY, width: 1, height: 1)
    }

    private func openLibrary(limit: Int) {
        var cfg = PHPickerConfiguration()
        cfg.filter = .images
        cfg.preferredAssetRepresentationMode = .compatible
        cfg.selectionLimit = limit

        let vc = PHPickerViewController(configuration: cfg)
        vc.delegate = self
        vc.presentationController?.delegate = self
        pickerPresented = true
        Self.presentFromTop(vc)
    }

    private func openCamera() {
        guard UIImagePickerController.isSourceTypeAvailable(.camera) else {
            finishReply(.failure(PluginFailure("NoCamera", "camera is unavailable on this device")))
            return
        }
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized:
            presentCameraPicker()
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .video) { [weak self] granted in
                DispatchQueue.main.async {
                    guard let self else { return }
                    if granted {
                        self.presentCameraPicker()
                    } else {
                        self.finishReply(.failure(PluginFailure("CameraDenied", "camera permission denied")))
                    }
                }
            }
        case .denied, .restricted:
            finishReply(.failure(PluginFailure("CameraDenied", "camera permission denied")))
        @unknown default:
            finishReply(.failure(PluginFailure("CameraDenied", "camera permission denied")))
        }
    }

    private func presentCameraPicker() {
        guard UIImagePickerController.isSourceTypeAvailable(.camera) else {
            finishReply(.failure(PluginFailure("NoCamera", "camera is unavailable on this device")))
            return
        }
        let picker = UIImagePickerController()
        picker.sourceType = .camera
        picker.mediaTypes = [UTType.image.identifier]
        picker.cameraCaptureMode = .photo
        picker.allowsEditing = false
        picker.delegate = self
        picker.presentationController?.delegate = self
        pickerPresented = true
        Self.presentFromTop(picker)
    }

    func presentationControllerDidDismiss(_ presentationController: UIPresentationController) {
        notifyPickerDismissedIfNeeded()
        finishReply(.success(["paths": [String]()]))
    }

    func imagePickerControllerDidCancel(_ picker: UIImagePickerController) {
        dismissPicker(picker)
        finishReply(.success(["paths": [String]()]))
    }

    func imagePickerController(
        _ picker: UIImagePickerController,
        didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]
    ) {
        let image = info[.originalImage] as? UIImage
        dismissPicker(picker)
        guard let reply = consumeReply() else { return }
        guard let image else {
            reply(.failure(PluginFailure("PhotoLoadFailed", "failed to load captured photo")))
            return
        }
        DispatchQueue.global(qos: .userInitiated).async {
            let dir = FileManager.default.temporaryDirectory
                .appendingPathComponent("mypeless-photos-\(UUID().uuidString)", isDirectory: true)
            try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            let ts = Int64(Date().timeIntervalSince1970 * 1000)
            let dest = dir.appendingPathComponent("photo-\(ts).jpg")
            guard let data = Self.fixedOrientationAndResizeJPEG(
                image,
                maxLongEdge: Self.maxLongEdge,
                quality: Self.jpegQuality
            ) else {
                try? FileManager.default.removeItem(at: dir)
                DispatchQueue.main.async {
                    reply(.failure(PluginFailure("PhotoLoadFailed", "failed to encode captured photo")))
                }
                return
            }
            do {
                try data.write(to: dest, options: .atomic)
                guard Self.isNonEmptyRegularFile(dest) else {
                    try? FileManager.default.removeItem(at: dir)
                    DispatchQueue.main.async {
                        reply(.failure(PluginFailure("PhotoLoadFailed", "captured photo file is empty")))
                    }
                    return
                }
                DispatchQueue.main.async {
                    reply(.success(["paths": [dest.path]]))
                }
            } catch {
                try? FileManager.default.removeItem(at: dir)
                DispatchQueue.main.async {
                    reply(.failure(PluginFailure("PhotoLoadFailed", "failed to save captured photo")))
                }
            }
        }
    }

    func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
        dismissPicker(picker)
        guard let reply = consumeReply() else { return }
        if results.isEmpty {
            reply(.success(["paths": [String]()]))
            return
        }

        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("mypeless-photos-\(UUID().uuidString)", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)

        let group = DispatchGroup()
        let lock = NSLock()
        var paths = [String?](repeating: nil, count: results.count)

        for (index, result) in results.enumerated() {
            group.enter()
            extractPhoto(provider: result.itemProvider, index: index, dir: dir) { path in
                if let path {
                    lock.lock()
                    paths[index] = path
                    lock.unlock()
                }
                group.leave()
            }
        }

        group.notify(queue: .main) {
            let resolved = paths.compactMap { $0 }
            if resolved.isEmpty {
                try? FileManager.default.removeItem(at: dir)
                reply(.failure(PluginFailure("PhotoLoadFailed", "failed to load selected photos")))
                return
            }
            reply(.success(["paths": resolved]))
        }
    }

    private func dismissPicker(_ vc: UIViewController) {
        if vc.presentingViewController == nil {
            notifyPickerDismissedIfNeeded()
            return
        }
        vc.dismiss(animated: true) { [weak self] in
            self?.notifyPickerDismissedIfNeeded()
        }
    }

    private func notifyPickerDismissedIfNeeded() {
        guard pickerPresented else { return }
        pickerPresented = false
        onPickerDismissed?()
        onCameraDismissed?()
    }

    private func consumeReply() -> PluginReply? {
        guard let reply = pendingReply else { return nil }
        pendingReply = nil
        return reply
    }

    private func finishReply(_ result: Result<Any?, PluginFailure>) {
        guard let reply = consumeReply() else { return }
        reply(result)
    }

    private static func nonEmptyTitle(_ raw: Any?, fallback: String) -> String {
        guard let s = (raw as? String)?.trimmingCharacters(in: .whitespacesAndNewlines), !s.isEmpty else {
            return fallback
        }
        return s
    }

    private static func topPresenterViewController() -> UIViewController? {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let activeScene = scenes.first { $0.activationState == .foregroundActive } ?? scenes.first
        let window = activeScene?.windows.first { $0.isKeyWindow } ?? activeScene?.windows.first
        guard var top = window?.rootViewController else { return nil }
        while let presented = top.presentedViewController {
            top = presented
        }
        return top
    }

    private static func presentFromTop(
        _ vc: UIViewController,
        tries: Int = 20,
        configure: ((UIViewController) -> Void)? = nil
    ) {
        guard let top = topPresenterViewController() else {
            if tries > 0 {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) {
                    presentFromTop(vc, tries: tries - 1, configure: configure)
                }
            } else {
                PluginHost.present(vc)
            }
            return
        }
        if (top.isBeingDismissed || top.isBeingPresented) && tries > 0 {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) {
                presentFromTop(vc, tries: tries - 1, configure: configure)
            }
            return
        }
        configure?(top)
        top.present(vc, animated: true)
    }

    private func extractPhoto(
        provider: NSItemProvider,
        index: Int,
        dir: URL,
        completion: @escaping (String?) -> Void
    ) {
        let suggestedName = provider.suggestedName ?? ""
        if let typeID = Self.preferredImageTypeIdentifier(for: provider) {
            let fallbackExt = UTType(typeID)?.preferredFilenameExtension ?? "jpg"
            provider.loadFileRepresentation(forTypeIdentifier: typeID) { url, _ in
                if let url,
                   let staged = Self.stageFileOrBundleImage(
                       from: url,
                       index: index,
                       dir: dir,
                       suggestedName: suggestedName,
                       fallbackExt: fallbackExt
                   )
                {
                    completion(staged)
                    return
                }
                Self.extractPhotoFallback(
                    provider: provider,
                    index: index,
                    dir: dir,
                    suggestedName: suggestedName,
                    completion: completion
                )
            }
            return
        }
        Self.extractPhotoFallback(
            provider: provider,
            index: index,
            dir: dir,
            suggestedName: suggestedName,
            completion: completion
        )
    }

    private static func extractPhotoFallback(
        provider: NSItemProvider,
        index: Int,
        dir: URL,
        suggestedName: String,
        completion: @escaping (String?) -> Void
    ) {
        if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
            provider.loadDataRepresentation(forTypeIdentifier: UTType.image.identifier) { data, _ in
                if let data, !data.isEmpty,
                   let staged = writeImageData(data, index: index, dir: dir, suggestedName: suggestedName)
                {
                    completion(staged)
                    return
                }
                loadUIImageFallback(
                    provider: provider,
                    index: index,
                    dir: dir,
                    suggestedName: suggestedName,
                    completion: completion
                )
            }
            return
        }
        loadUIImageFallback(
            provider: provider,
            index: index,
            dir: dir,
            suggestedName: suggestedName,
            completion: completion
        )
    }

    private static func loadUIImageFallback(
        provider: NSItemProvider,
        index: Int,
        dir: URL,
        suggestedName: String,
        completion: @escaping (String?) -> Void
    ) {
        guard provider.canLoadObject(ofClass: UIImage.self) else {
            completion(nil)
            return
        }
        provider.loadObject(ofClass: UIImage.self) { object, _ in
            guard let image = object as? UIImage else {
                completion(nil)
                return
            }
            let payload: Data?
            let ext: String
            if let jpg = fixedOrientationAndResizeJPEG(image, maxLongEdge: maxLongEdge, quality: jpegQuality) {
                payload = jpg
                ext = "jpg"
            } else if let png = image.pngData(), !png.isEmpty {
                payload = png
                ext = "png"
            } else {
                payload = nil
                ext = "jpg"
            }
            guard let data = payload else {
                completion(nil)
                return
            }
            let dest = buildDestinationURL(
                dir: dir,
                index: index,
                rawName: suggestedName,
                fallbackExt: ext,
                forceExt: ext
            )
            do {
                try data.write(to: dest, options: .atomic)
                completion(isNonEmptyRegularFile(dest) ? dest.path : nil)
            } catch {
                completion(nil)
            }
        }
    }

    /// Bakes `imageOrientation` into pixels, scales long edge down to `maxLongEdge`,
    /// and encodes as JPEG. Transparent images are composited onto a white background.
    static func fixedOrientationAndResizeJPEG(
        _ image: UIImage,
        maxLongEdge: CGFloat = 2048,
        quality: CGFloat = 0.85
    ) -> Data? {
        let size = image.size
        guard size.width > 0, size.height > 0 else { return nil }
        let pixelW = size.width * image.scale
        let pixelH = size.height * image.scale
        let longEdge = max(pixelW, pixelH)
        let ratio = longEdge > maxLongEdge ? (maxLongEdge / longEdge) : 1.0
        let targetSize = CGSize(
            width: max(1, (pixelW * ratio).rounded()),
            height: max(1, (pixelH * ratio).rounded())
        )
        let hasAlpha: Bool
        if let alpha = image.cgImage?.alphaInfo {
            switch alpha {
            case .first, .last, .premultipliedFirst, .premultipliedLast, .alphaOnly:
                hasAlpha = true
            default:
                hasAlpha = false
            }
        } else {
            hasAlpha = false
        }
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1.0
        format.opaque = true
        let renderer = UIGraphicsImageRenderer(size: targetSize, format: format)
        let rendered = renderer.image { ctx in
            if hasAlpha {
                UIColor.white.setFill()
                ctx.fill(CGRect(origin: .zero, size: targetSize))
            }
            image.draw(in: CGRect(origin: .zero, size: targetSize))
        }
        guard let data = rendered.jpegData(compressionQuality: quality), !data.isEmpty else {
            return nil
        }
        return data
    }

    private static func shouldKeepOriginal(image: UIImage, ext: String, byteCount: Int64) -> Bool {
        let lower = ext.lowercased()
        guard lower == "jpg" || lower == "jpeg" || lower == "png" else {
            return false
        }
        guard byteCount > 0 && byteCount <= keepOriginalMaxBytes else {
            return false
        }
        guard image.imageOrientation == .up else {
            return false
        }
        let longEdge = max(image.size.width, image.size.height) * image.scale
        return longEdge > 0 && longEdge <= maxLongEdge
    }

    /// Selects a flat, non-package image UTType offered by the provider, avoiding
    /// directory bundles like `com.apple.live-photo-bundle` (.pvt) that appear first
    /// in `registeredTypeIdentifiers` for iPhone Live Photos.
    static func preferredImageTypeIdentifier(for provider: NSItemProvider) -> String? {
        let concreteTypes: Set<UTType> = [.jpeg, .png, .gif, .webP, .heic, .heif, .tiff, .bmp]
        var genericImageMatch: String?

        for id in provider.registeredTypeIdentifiers {
            if id == "com.apple.live-photo-bundle" || id.hasPrefix("com.apple.private.") {
                continue
            }
            guard let ut = UTType(id) else { continue }
            if ut.conforms(to: .package) || ut.conforms(to: .directory) {
                continue
            }
            if concreteTypes.contains(ut) {
                return id
            }
            if genericImageMatch == nil && ut.conforms(to: .image) {
                genericImageMatch = id
            }
        }

        if let genericImageMatch {
            return genericImageMatch
        }
        if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
            return UTType.image.identifier
        }
        return nil
    }

    /// Extracts the primary still image file from a directory bundle such as a `.pvt`
    /// Live Photo package, if one exists.
    static func extractImageFileFromDirectory(_ dirURL: URL) -> URL? {
        let fm = FileManager.default
        guard let items = try? fm.contentsOfDirectory(
            at: dirURL,
            includingPropertiesForKeys: [.isRegularFileKey, .fileSizeKey],
            options: [.skipsHiddenFiles]
        ) else {
            return nil
        }
        let imageExts: [String] = ["jpg", "jpeg", "png", "heic", "heif", "webp", "gif", "tiff", "bmp"]
        let sorted = items.sorted { $0.lastPathComponent < $1.lastPathComponent }
        for ext in imageExts {
            if let match = sorted.first(where: {
                $0.pathExtension.lowercased() == ext && isNonEmptyRegularFile($0)
            }) {
                return match
            }
        }
        return nil
    }

    private static func stageFileOrBundleImage(
        from sourceURL: URL,
        index: Int,
        dir: URL,
        suggestedName: String,
        fallbackExt: String
    ) -> String? {
        let fm = FileManager.default
        var isDir: ObjCBool = false
        guard fm.fileExists(atPath: sourceURL.path, isDirectory: &isDir) else {
            return nil
        }
        let fileURL: URL
        if isDir.boolValue {
            guard let inner = extractImageFileFromDirectory(sourceURL) else {
                return nil
            }
            fileURL = inner
        } else {
            fileURL = sourceURL
        }
        guard isNonEmptyRegularFile(fileURL) else {
            return nil
        }

        let rawName = fileURL.lastPathComponent.isEmpty ? suggestedName : fileURL.lastPathComponent
        let effectiveExt = (fileURL.pathExtension.isEmpty ? fallbackExt : fileURL.pathExtension).lowercased()
        let fileSize = ((try? fm.attributesOfItem(atPath: fileURL.path)[.size]) as? NSNumber)?.int64Value ?? 0

        if effectiveExt != "gif" {
            let loadedImage = autoreleasepool { () -> (keep: Bool, jpeg: Data?)? in
                guard let img = UIImage(contentsOfFile: fileURL.path) else { return nil }
                if shouldKeepOriginal(image: img, ext: effectiveExt, byteCount: fileSize) {
                    return (true, nil)
                }
                let data = fixedOrientationAndResizeJPEG(img, maxLongEdge: maxLongEdge, quality: jpegQuality)
                return data != nil ? (false, data) : nil
            }
            if let loadedImage, !loadedImage.keep, let jpegData = loadedImage.jpeg {
                let jpgDest = buildDestinationURL(
                    dir: dir,
                    index: index,
                    rawName: rawName,
                    fallbackExt: "jpg",
                    forceExt: "jpg"
                )
                do {
                    try jpegData.write(to: jpgDest, options: .atomic)
                    if isNonEmptyRegularFile(jpgDest) {
                        return jpgDest.path
                    }
                } catch {}
            }
        }

        let dest = buildDestinationURL(dir: dir, index: index, rawName: rawName, fallbackExt: effectiveExt)
        do {
            try fm.copyItem(at: fileURL, to: dest)
            if isNonEmptyRegularFile(dest) {
                return dest.path
            }
        } catch {
            // Fall through to Data copy for providers where cross-container copyItem fails.
        }
        if let data = try? Data(contentsOf: fileURL), !data.isEmpty {
            return writeImageData(data, index: index, dir: dir, suggestedName: rawName)
        }
        return nil
    }

    private static func writeImageData(
        _ data: Data,
        index: Int,
        dir: URL,
        suggestedName: String
    ) -> String? {
        let ext = sniffImageExtension(data) ?? "jpg"
        if ext != "gif" {
            let normalized = autoreleasepool { () -> Data? in
                guard let img = UIImage(data: data) else { return nil }
                if shouldKeepOriginal(image: img, ext: ext, byteCount: Int64(data.count)) {
                    return nil
                }
                return fixedOrientationAndResizeJPEG(img, maxLongEdge: maxLongEdge, quality: jpegQuality)
            }
            if let normalized {
                let jpgDest = buildDestinationURL(
                    dir: dir,
                    index: index,
                    rawName: suggestedName,
                    fallbackExt: "jpg",
                    forceExt: "jpg"
                )
                do {
                    try normalized.write(to: jpgDest, options: .atomic)
                    if isNonEmptyRegularFile(jpgDest) {
                        return jpgDest.path
                    }
                } catch {}
            }
        }
        let dest = buildDestinationURL(dir: dir, index: index, rawName: suggestedName, fallbackExt: ext)
        do {
            try data.write(to: dest, options: .atomic)
            return isNonEmptyRegularFile(dest) ? dest.path : nil
        } catch {
            return nil
        }
    }

    private static func buildDestinationURL(
        dir: URL,
        index: Int,
        rawName: String,
        fallbackExt: String,
        forceExt: String? = nil
    ) -> URL {
        let cleanExt = (forceExt ?? fallbackExt).trimmingCharacters(in: CharacterSet(charactersIn: ". \t\r\n"))
        let ext = cleanExt.isEmpty ? "jpg" : cleanExt
        let trimmed = rawName.trimmingCharacters(in: .whitespacesAndNewlines)
        var base = trimmed.isEmpty ? "photo.\(ext)" : trimmed
        let currentExt = (base as NSString).pathExtension.lowercased()
        if let forceExt, !forceExt.isEmpty {
            if !currentExt.isEmpty {
                base = (base as NSString).deletingPathExtension + ".\(ext)"
            } else {
                base += ".\(ext)"
            }
        } else if currentExt.isEmpty {
            base += ".\(ext)"
        } else if currentExt == "pvt" {
            // Avoid keeping package extensions like ".pvt" on an extracted still image.
            base = (base as NSString).deletingPathExtension + ".\(ext)"
        }
        return dir.appendingPathComponent("\(index)-\(base)")
    }

    private static func sniffImageExtension(_ data: Data) -> String? {
        guard data.count >= 12 else { return nil }
        let bytes = [UInt8](data.prefix(12))
        if bytes[0] == 0xFF && bytes[1] == 0xD8 && bytes[2] == 0xFF {
            return "jpg"
        }
        if bytes[0] == 0x89 && bytes[1] == 0x50 && bytes[2] == 0x4E && bytes[3] == 0x47 {
            return "png"
        }
        if bytes[0] == 0x47 && bytes[1] == 0x49 && bytes[2] == 0x46 && bytes[3] == 0x38 {
            return "gif"
        }
        if bytes[0] == 0x52 && bytes[1] == 0x49 && bytes[2] == 0x46 && bytes[3] == 0x46 &&
            bytes[8] == 0x57 && bytes[9] == 0x45 && bytes[10] == 0x42 && bytes[11] == 0x50
        {
            return "webp"
        }
        if bytes[4] == 0x66 && bytes[5] == 0x74 && bytes[6] == 0x79 && bytes[7] == 0x70 {
            let brand = String(bytes: bytes[8..<12], encoding: .ascii) ?? ""
            if brand == "heic" || brand == "heix" || brand == "hevc" || brand == "hevx" || brand == "mif1" {
                return "heic"
            }
        }
        return nil
    }

    private static func isNonEmptyRegularFile(_ url: URL) -> Bool {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir), !isDir.boolValue else {
            return false
        }
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: url.path),
              let size = attrs[.size] as? NSNumber
        else {
            return false
        }
        return size.int64Value > 0
    }
}

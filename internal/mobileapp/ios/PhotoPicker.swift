import PhotosUI
import UIKit
import UniformTypeIdentifiers

final class PhotoPickerManager: NSObject, PHPickerViewControllerDelegate, UIAdaptivePresentationControllerDelegate {
    private var pendingReply: PluginReply?

    func pick(args: [String: Any], reply: @escaping PluginReply) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            // Cancel any stale in-flight picker reply cleanly before presenting a new one.
            if let old = self.pendingReply {
                self.pendingReply = nil
                old(.success(["paths": [String]()]))
            }
            self.pendingReply = reply

            var cfg = PHPickerConfiguration()
            cfg.filter = .images
            cfg.preferredAssetRepresentationMode = .compatible
            let limit = args["limit"] as? Int ?? 1
            cfg.selectionLimit = limit < 0 ? 0 : limit

            let vc = PHPickerViewController(configuration: cfg)
            vc.delegate = self
            vc.presentationController?.delegate = self
            PluginHost.present(vc)
        }
    }

    func presentationControllerDidDismiss(_ presentationController: UIPresentationController) {
        finishReply(.success(["paths": [String]()]))
    }

    func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
        picker.dismiss(animated: true)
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

    private func consumeReply() -> PluginReply? {
        guard let reply = pendingReply else { return nil }
        pendingReply = nil
        return reply
    }

    private func finishReply(_ result: Result<Any?, PluginFailure>) {
        guard let reply = consumeReply() else { return }
        reply(result)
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
            if let jpg = image.jpegData(compressionQuality: 0.92), !jpg.isEmpty {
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
                fallbackExt: ext
            )
            do {
                try data.write(to: dest, options: .atomic)
                completion(isNonEmptyRegularFile(dest) ? dest.path : nil)
            } catch {
                completion(nil)
            }
        }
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
        let effectiveExt = fileURL.pathExtension.isEmpty ? fallbackExt : fileURL.pathExtension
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
            do {
                try data.write(to: dest, options: .atomic)
                if isNonEmptyRegularFile(dest) {
                    return dest.path
                }
            } catch {}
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
        fallbackExt: String
    ) -> URL {
        let cleanExt = fallbackExt.trimmingCharacters(in: CharacterSet(charactersIn: ". \t\r\n"))
        let ext = cleanExt.isEmpty ? "jpg" : cleanExt
        let trimmed = rawName.trimmingCharacters(in: .whitespacesAndNewlines)
        var base = trimmed.isEmpty ? "photo.\(ext)" : trimmed
        // Avoid keeping package extensions like ".pvt" on an extracted still image.
        let currentExt = (base as NSString).pathExtension.lowercased()
        if currentExt.isEmpty {
            base += ".\(ext)"
        } else if currentExt == "pvt" {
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

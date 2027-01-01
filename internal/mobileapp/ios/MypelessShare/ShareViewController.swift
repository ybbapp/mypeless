import UIKit
import UniformTypeIdentifiers

private typealias Failure = ShareInbox.Failure

// All writer operations, including cleanup, run on the same queue. Provider
// callbacks must finish reading temporary URLs before returning to UIKit.
private final class Transfer {
    let queue = DispatchQueue(label: "MypelessShare.transfer")
    let cancellation = Progress(totalUnitCount: 1)
    var writer: ShareInbox.Writer?

    func copy(_ url: URL?, _ name: String?, _ type: UTType?) throws {
        guard let url, url.isFileURL, !cancellation.isCancelled else { throw Failure.unreadable }
        let scoped = url.startAccessingSecurityScopedResource()
        defer { if scoped { url.stopAccessingSecurityScopedResource() } }
        let actual = type ?? UTType(filenameExtension: url.pathExtension) ?? .data
        guard let writer else { throw Failure.unreadable }
        try writer.append(url, name: name, type: actual) { self.cancellation.isCancelled }
    }
}

final class ShareViewController: UIViewController {
    private let status = UILabel()
    private let cancelButton = UIButton(type: .system)
    private let transfer = Transfer()
    private var progress: Progress?
    private var providers = ArraySlice<NSItemProvider>()
    private var texts = [String]()
    private var fileCount = 0
    private var fileDescriptions = Set<String>()
    private var started = false
    private var hasURL = false
    private var stopped = false
    private var completed = false
    private let hint = "已准备就绪，请打开 Mypeless Remote 发送到电脑"

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        status.numberOfLines = 0
        status.textAlignment = .center
        status.text = "正在准备分享，完成后请打开 Mypeless Remote 发送到电脑"
        cancelButton.setTitle("取消", for: .normal)
        cancelButton.addTarget(self, action: #selector(cancel), for: .touchUpInside)
        let stack = UIStackView(arrangedSubviews: [status, cancelButton])
        stack.axis = .vertical
        stack.spacing = 16
        stack.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: view.layoutMarginsGuide.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: view.layoutMarginsGuide.trailingAnchor),
            stack.centerYAnchor.constraint(equalTo: view.centerYAnchor)
        ])
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        guard !started else { return }
        started = true
        let items = extensionContext?.inputItems as? [NSExtensionItem] ?? []
        var inputs = [NSItemProvider]()
        for item in items {
            let attachments = item.attachments ?? []
            inputs.append(contentsOf: attachments)
            if let body = item.attributedContentText?.string, !body.isEmpty,
               !attachments.contains(where: { $0.hasItemConformingToTypeIdentifier(UTType.plainText.identifier) }) {
                inputs.append(NSItemProvider(object: body as NSString))
            }
        }
        providers = inputs[...]
        guard !providers.isEmpty else { fail(Failure.empty); return }
        transfer.queue.async { [transfer] in
            do {
                transfer.writer = try ShareInbox.Writer(ShareInbox())
                DispatchQueue.main.async { self.next() }
            } catch { DispatchQueue.main.async { self.fail(error) } }
        }
    }

    @objc private func cancel() {
        guard !stopped else { return }
        stopped = true
        transfer.cancellation.cancel()
        progress?.cancel()
        transfer.queue.async { [transfer] in
            transfer.writer?.discard()
            DispatchQueue.main.async { self.extensionContext?.cancelRequest(withError: CocoaError(.userCancelled)) }
        }
    }

    private func fail(_ error: Error) {
        guard !stopped else { return }
        let failure = error as? Failure ?? ((error as NSError).code == NSFileWriteOutOfSpaceError ? .no_space : .unreadable)
        switch failure {
        case .too_many: status.text = "分享数量超限，请先处理待发送内容或减少附件。"
        case .too_large: status.text = "单个文件最多 25 MiB，合计最多 100 MiB，文字最多 64 KiB。"
        case .no_space: status.text = "可用空间不足，请清理后重试。"
        case .no_group: status.text = "共享目录不可用，请重新安装 Mypeless Remote。"
        default: status.text = "无法读取分享内容，请确认文件已下载并重试。"
        }
        transfer.queue.async { [transfer] in transfer.writer?.discard() }
        cancelButton.isEnabled = true
        cancelButton.setTitle("关闭", for: .normal)
    }

    private func next() {
        guard !stopped else { return }
        guard let provider = providers.popFirst() else { preview(); return }
        status.text = "正在读取第 " + String(fileCount + texts.count + 1) + " 项，完成后请打开 Mypeless Remote 发送到电脑"
        let types = provider.registeredTypeIdentifiers.compactMap { UTType($0) }
        let fileURL = types.contains(.fileURL)
        let namedText = provider.suggestedName?.lowercased().hasSuffix(".txt") == true
        let concrete = types.first { type in
            type.conforms(to: .data) && !type.conforms(to: .url) && type != .data &&
                (!type.conforms(to: .text) || namedText)
        }
        let genericFile = types.contains(.data) && !types.contains { $0.conforms(to: .text) || $0.conforms(to: .url) }
        if fileURL || concrete != nil || genericFile {
            fileCount += 1
            guard fileCount <= 9 else { fail(Failure.too_many); return }
            let name = provider.suggestedName
            let receive: (URL?, Error?) -> Void = { [transfer] url, error in
                let description = url?.absoluteString
                let result = transfer.queue.sync {
                    Result {
                        if let error { throw error }
                        try transfer.copy(url, name, fileURL ? nil : concrete)
                    }
                }
                DispatchQueue.main.async {
                    if case .failure(let failure) = result { self.fail(failure); return }
                    if let description { self.fileDescriptions.insert(description) }
                    self.next()
                }
            }
            if fileURL {
                provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, error in
                    receive(item as? URL, error)
                }
            } else {
                progress = provider.loadFileRepresentation(forTypeIdentifier: (concrete ?? .data).identifier, completionHandler: receive)
            }
        } else if provider.hasItemConformingToTypeIdentifier(UTType.url.identifier) {
            guard !hasURL else { fail(Failure.too_many); return }
            hasURL = true
            progress = provider.loadObject(ofClass: NSURL.self) { item, _ in
                DispatchQueue.main.async {
                    guard let url = item as? URL, ["http", "https"].contains(url.scheme?.lowercased() ?? ""),
                          url.host?.isEmpty == false else { self.fail(Failure.invalid); return }
                    self.add(url.absoluteString)
                }
            }
        } else {
            progress = provider.loadObject(ofClass: NSString.self) { item, _ in
                DispatchQueue.main.async {
                    guard let value = item as? NSString, value.length <= 65536,
                          value.isEqual(to: value as String) else { self.fail(Failure.invalid); return }
                    self.add(value as String)
                }
            }
        }
    }

    private func add(_ text: String) {
        guard !stopped else { return }
        texts.append(text)
        do { try ShareInbox.checkText(texts.joined(separator: "\n")); next() }
        catch { fail(error) }
    }

    private func preview() {
        texts.removeAll { fileDescriptions.contains($0) }
        guard !texts.isEmpty else { submit(); return }
        let message = fileCount > 0 ? "仅分享文件，正文未包含" : String(texts.joined(separator: "\n").prefix(512))
        let alert = UIAlertController(title: "分享到 Mypeless Remote", message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "取消", style: .cancel) { _ in self.cancel() })
        alert.addAction(UIAlertAction(title: "继续", style: .default) { _ in self.submit() })
        present(alert, animated: true)
    }

    private func submit() {
        cancelButton.isEnabled = false
        let text = fileCount == 0 ? texts.joined(separator: "\n") : nil
        transfer.queue.async { [transfer] in
            do {
                guard let writer = transfer.writer else { throw Failure.invalid }
                let id = try writer.commit(text: text)
                DispatchQueue.main.async { self.open(id) }
            } catch { DispatchQueue.main.async { self.fail(error) } }
        }
    }

    private func open(_ id: String) {
        stopped = true
        status.text = hint
        CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(ShareInbox.notification), nil, nil, true)
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { self.complete() }
        if let scheme = Bundle.main.object(forInfoDictionaryKey: "ShareURLScheme") as? String,
           let url = URL(string: scheme + "://share?id=" + id) {
            extensionContext?.open(url) { _ in DispatchQueue.main.async { self.complete() } }
        }
    }

    private func complete() {
        guard !completed else { return }
        completed = true
        extensionContext?.completeRequest(returningItems: nil)
    }
}

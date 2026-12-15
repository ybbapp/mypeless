import UIKit
import AVFoundation

final class KeyboardViewController: UIInputViewController {
    private let status = UILabel()
    private let voice = UIButton(type: .system)
    private let bridge = UIButton(type: .system)
    private var recorder: IMERecorder?
    private var ticket = 0
    private var busy = false
    private var host: [String: Any]?
    private var pending: String?

    override func viewDidLoad() {
        super.viewDidLoad()
        status.textAlignment = .center
        status.numberOfLines = 2
        status.font = .systemFont(ofSize: 13, weight: .medium)
        status.backgroundColor = .secondarySystemBackground
        status.layer.cornerRadius = 16
        status.clipsToBounds = true
        status.heightAnchor.constraint(greaterThanOrEqualToConstant: 34).isActive = true
        voice.addTarget(self, action: #selector(dictate), for: .touchUpInside)
        voice.titleLabel?.font = .boldSystemFont(ofSize: 17)
        bridge.setTitle("打开主 App 录音", for: .normal)
        bridge.addTarget(self, action: #selector(openApp), for: .touchUpInside)
        let row = UIStackView()
        row.distribution = .fillEqually
        row.spacing = 5
        for (label, action) in [("AI 润色", #selector(polish)), ("退格", #selector(erase)),
                                ("换行", #selector(newline)), ("🌐", #selector(nextKeyboard))] {
            let button = UIButton(type: .system)
            button.setTitle(label, for: .normal)
            button.addTarget(self, action: action, for: .touchUpInside)
            button.backgroundColor = .secondarySystemBackground
            button.layer.cornerRadius = 10
            row.addArrangedSubview(button)
        }
        let panel = UIStackView(arrangedSubviews: [status, voice, bridge, row])
        panel.axis = .vertical
        panel.spacing = 5
        panel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(panel)
        NSLayoutConstraint.activate([panel.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 8),
            panel.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -8),
            panel.topAnchor.constraint(equalTo: view.topAnchor, constant: 6),
            panel.bottomAnchor.constraint(equalTo: view.bottomAnchor, constant: -6),
            voice.heightAnchor.constraint(greaterThanOrEqualToConstant: 46),
            row.heightAnchor.constraint(greaterThanOrEqualToConstant: 44)])
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        host = IMEStore.load()
        if hasFullAccess { pending = IMEStore.take("result", within: 300) }
        reset()
    }

    override func viewWillDisappear(_ animated: Bool) {
        reset()
        super.viewWillDisappear(animated)
    }

    private func reset() {
        ticket += 1
        busy = false
        recorder?.stop()
        recorder = nil
        bridge.isHidden = true
        voice.setTitle(pending == nil ? "语音输入 (Mac 算力)" : "插入录音结果", for: .normal)
        status.text = hasFullAccess ? (host?["hostName"] as? String ?? "请在主 App 选择 Mac") : "请在键盘设置中开启「允许完全访问」"
    }

    @objc private func erase() { textDocumentProxy.deleteBackward() }
    @objc private func newline() { textDocumentProxy.insertText("\n") }
    @objc private func nextKeyboard() { advanceToNextInputMode() }

    @objc private func polish() {
        guard !busy, recorder == nil, hasFullAccess, let host = IMEStore.load() else { return }
        guard let before = textDocumentProxy.documentContextBeforeInput, !before.isEmpty,
              textDocumentProxy.selectedText?.isEmpty != false else { status.text = "请取消选区，将光标移到文字末尾"; return }
        submit(host, text: before)
    }

    @objc private func dictate() {
        guard !busy else { return }
        if let pending {
            textDocumentProxy.insertText(pending)
            self.pending = nil
            reset()
            return
        }
        if recorder == nil { host = IMEStore.load() }
        guard hasFullAccess, let host else { return }
        if let recorder {
            let audio = recorder.stop()
            self.recorder = nil
            if audio.isEmpty { fallback() } else { submit(host, audio: audio) }
            return
        }
        let mic = IMERecorder()
        do {
            try mic.start()
            recorder = mic
            voice.setTitle("停止并上屏", for: .normal)
            status.text = "录音中 · 最长 60 秒"
            DispatchQueue.main.asyncAfter(deadline: .now() + 60) { [weak self, weak mic] in
                if let mic, self?.recorder === mic { self?.dictate() }
            }
        } catch { mic.stop(); fallback() }
    }

    private func fallback() {
        reset()
        status.text = "系统限制键盘录音，请使用主 App"
        bridge.isHidden = false
    }

    @objc private func openApp() {
        guard let device = host?["deviceID"] as? String, let url = URL(string: "mypeless-remote://dictate") else { return }
        do {
            try IMEStore.save(["value": device, "time": Date().timeIntervalSince1970], account: "request")
            status.text = "如果系统未跳转，请在 90 秒内手动打开 Mypeless"
            extensionContext?.open(url, completionHandler: nil)
        } catch { status.text = "无法共享录音请求，请检查钥匙串权限" }
    }

    private func submit(_ config: [String: Any], text: String? = nil, audio: Data? = nil) {
        let document = textDocumentProxy.documentIdentifier
        let before = textDocumentProxy.documentContextBeforeInput
        let after = textDocumentProxy.documentContextAfterInput
        let current = ticket
        busy = true
        status.text = "Mac 处理中…"
        IMECompute().send(config, text: text, audio: audio) { [weak self] result in
            guard let self, self.ticket == current else { return }
            self.reset()
            guard let result else { self.status.text = "处理失败，请检查 Mac 连接"; return }
            let proxy = self.textDocumentProxy
            guard proxy.documentIdentifier == document, before == proxy.documentContextBeforeInput,
                  after == proxy.documentContextAfterInput, proxy.selectedText?.isEmpty != false else {
                self.status.text = "文字或光标已改变，未替换"
                return
            }
            if let text { for _ in text { proxy.deleteBackward() } }
            proxy.insertText(result)
        }
    }
}

import AVFoundation
import Security
import UIKit

enum IMEStore {
    static let captureBegin = "mypeless.ime.capture.begin" as CFString
    static let captureEnd = "mypeless.ime.capture.end" as CFString

    static func notifyCapture(_ active: Bool) {
        CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(active ? captureBegin : captureEnd), nil, nil, true)
    }

    private static let service = "com.ybbapp.mypeless.ime.config"
    private static let group: String? = {
        let probe: [String: Any] = [kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service + ".prefix", kSecAttrAccount as String: "prefix",
            kSecReturnAttributes as String: true]
        var attributes: CFTypeRef?
        var status = SecItemCopyMatching(probe as CFDictionary, &attributes)
        if status == errSecItemNotFound { status = SecItemAdd(probe as CFDictionary, &attributes) }
        guard status == errSecSuccess, let fields = attributes as? [String: Any],
              let access = fields[kSecAttrAccessGroup as String] as? String,
              let prefix = access.split(separator: ".").first else { return nil }
        return String(prefix) + "." + service
    }()

    private static func query(_ account: String) throws -> [String: Any] {
        guard let group else { throw NSError(domain: NSOSStatusErrorDomain, code: Int(errSecMissingEntitlement)) }
        return [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                kSecAttrAccessGroup as String: group, kSecAttrAccount as String: account]
    }

    static func save(_ value: [String: Any]?, account: String = "host") throws {
        var item = try query(account)
        var status: OSStatus
        if let value {
            let fields: [String: Any] = [kSecValueData as String: try JSONSerialization.data(withJSONObject: value),
                kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly]
            status = SecItemUpdate(item as CFDictionary, fields as CFDictionary)
            if status == errSecItemNotFound {
                item.merge(fields) { _, new in new }
                status = SecItemAdd(item as CFDictionary, nil)
            }
        } else {
            status = SecItemDelete(item as CFDictionary)
            if status == errSecItemNotFound { return }
        }
        if status != errSecSuccess { throw NSError(domain: NSOSStatusErrorDomain, code: Int(status)) }
    }

    static func load(_ account: String = "host") -> [String: Any]? {
        guard var item = try? query(account) else { return nil }
        item[kSecReturnData as String] = true
        var value: CFTypeRef?
        guard SecItemCopyMatching(item as CFDictionary, &value) == errSecSuccess, let data = value as? Data else { return nil }
        return (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
    }

    static let resultNotification = "mypeless.ime.result" as CFString

    static func take(_ account: String, within seconds: TimeInterval) -> [String: Any]? {
        guard let item = load(account), (try? save(nil, account: account)) != nil,
              let stamp = item["time"] as? Double, Date().timeIntervalSince1970 - stamp < seconds else { return nil }
        return item
    }
}

final class IMECompute: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }

    @discardableResult func send(_ config: [String: Any], text: String? = nil, audio: Data? = nil, preview: Bool = false,
                                 done: @escaping (String?) -> Void) -> URLSessionDataTask? {
        request(config, text: text, audio: audio, preview: preview) { json in
            guard let result = json?["finalText"] as? String, !result.isEmpty else { done(nil); return }
            done(result)
        }
    }

    @discardableResult func shared(_ config: [String: Any], _ action: String, id: String? = nil,
                                   done: @escaping ([String: Any]?) -> Void = { _ in }) -> URLSessionDataTask? {
        request(config, preview: action == "preview", action: action, id: id, done: done)
    }

    private func request(_ config: [String: Any], text: String? = nil, audio: Data? = nil, preview: Bool,
                         action: String? = nil, id: String? = nil,
                         done: @escaping ([String: Any]?) -> Void) -> URLSessionDataTask? {
        guard let ip = config["ip"] as? String, let port = config["computePort"] as? Int,
              let token = config["computeToken"] as? String, let device = config["deviceID"] as? String else { done(nil); return nil }
        var url = URLComponents()
        url.scheme = "http"
        url.host = ip.contains(":") ? "[\(ip)]" : ip
        url.port = port
        url.path = "/api/compute/" + (audio == nil ? "polish" : "dictate")
        let metadata = ["scene": "auto", "appName": "Mypeless Keyboard", "deviceName": UIDevice.current.name]
        if let action {
            url.path = "/api/compute/shared-dictate"
            url.queryItems = [URLQueryItem(name: "action", value: action)]
            if let id { url.queryItems?.append(URLQueryItem(name: "sessionId", value: id)) }
        } else if audio != nil {
            url.queryItems = metadata.map { URLQueryItem(name: $0.key, value: $0.value) } + [URLQueryItem(name: "format", value: preview ? "preview-pcm16" : "pcm16")]
            if preview { url.queryItems?.append(URLQueryItem(name: "preview", value: "1")) }
        }
        guard let endpoint = url.url else { done(nil); return nil }
        var request = URLRequest(url: endpoint, timeoutInterval: action == "start" ? 3 : preview ? 6 : 45)
        request.httpMethod = "POST"
        request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        request.setValue(device, forHTTPHeaderField: "X-Mypeless-Device-ID")
        if let audio {
            request.setValue("application/octet-stream", forHTTPHeaderField: "Content-Type")
            request.httpBody = audio
        } else if action == nil {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            var payload = metadata
            payload["text"] = text
            request.httpBody = try? JSONSerialization.data(withJSONObject: payload)
        }
        let session = URLSession(configuration: .ephemeral, delegate: self, delegateQueue: .main)
        let task = session.dataTask(with: request) { data, response, _ in
            guard (response as? HTTPURLResponse)?.statusCode == 200, let data,
                  let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
                  json["ok"] as? Bool == true else { done(nil); return }
            done(json)
        }
        task.resume()
        session.finishTasksAndInvalidate()
        return task
    }
}

final class IMERecorder {
    private let engine = AVAudioEngine()
    private let lock = NSLock()
    private var bytes = Data()
    private var tapped = false

    func owns(_ audio: AVAudioEngine) -> Bool { engine === audio }

    func start() throws {
        let session = AVAudioSession.sharedInstance()
        guard session.recordPermission == .granted else { throw CocoaError(.featureUnsupported) }
        try session.setCategory(.playAndRecord, options: [.mixWithOthers])
        try session.setActive(true)
        guard session.isInputAvailable else { throw CocoaError(.featureUnsupported) }
        try Self.installTap(engine) { [weak self] data in self?.append(data) }
        tapped = true
        try engine.start()
    }

    func append(_ data: Data) {
        lock.lock()
        defer { lock.unlock() }
        bytes.append(data.prefix(60 * 32000 - bytes.count))
    }

    static func installTap(_ engine: AVAudioEngine, receive: @escaping (Data) -> Void) throws {
        let input = engine.inputNode
        let source = input.outputFormat(forBus: 0)
        guard source.sampleRate > 0, source.channelCount > 0,
              let target = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: false),
              let converter = AVAudioConverter(from: source, to: target) else { throw CocoaError(.featureUnsupported) }
        input.installTap(onBus: 0, bufferSize: 960, format: source) { buffer, _ in
            let frames = AVAudioFrameCount(ceil(Double(buffer.frameLength) * 16000 / source.sampleRate)) + 32
            guard let output = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: frames) else { return }
            var supplied = false
            let result = converter.convert(to: output, error: nil) { _, status in
                if supplied { status.pointee = .noDataNow; return nil }
                supplied = true
                status.pointee = .haveData
                return buffer
            }
            guard result != .error, output.frameLength > 0, let samples = output.int16ChannelData else { return }
            receive(Data(bytes: samples[0], count: Int(output.frameLength) * 2))
        }
    }

    @discardableResult func stop() -> Data {
        if tapped { engine.inputNode.removeTap(onBus: 0); tapped = false }
        engine.stop()
        lock.lock()
        defer { lock.unlock() }
        return bytes
    }
}

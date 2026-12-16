import AVFoundation
import Security
import UIKit
import Darwin

func mypelessDeviceName() -> String {
    var system = utsname()
    guard uname(&system) == 0 else { return UIDevice.current.name }
    let machineSize = MemoryLayout.size(ofValue: system.machine)
    let machine = withUnsafePointer(to: &system.machine) {
        $0.withMemoryRebound(to: CChar.self, capacity: machineSize) {
            String(cString: $0)
        }
    }
    let models: [String: String] = [
        "iPhone12,1": "iPhone 11", "iPhone12,3": "iPhone 11 Pro", "iPhone12,5": "iPhone 11 Pro Max",
        "iPhone12,8": "iPhone SE (2nd generation)",
        "iPhone13,1": "iPhone 12 mini", "iPhone13,2": "iPhone 12", "iPhone13,3": "iPhone 12 Pro", "iPhone13,4": "iPhone 12 Pro Max",
        "iPhone14,4": "iPhone 13 mini", "iPhone14,5": "iPhone 13", "iPhone14,2": "iPhone 13 Pro", "iPhone14,3": "iPhone 13 Pro Max", "iPhone14,6": "iPhone SE (3rd generation)",
        "iPhone14,7": "iPhone 14", "iPhone14,8": "iPhone 14 Plus", "iPhone15,2": "iPhone 14 Pro", "iPhone15,3": "iPhone 14 Pro Max",
        "iPhone15,4": "iPhone 15", "iPhone15,5": "iPhone 15 Plus", "iPhone16,1": "iPhone 15 Pro", "iPhone16,2": "iPhone 15 Pro Max",
        "iPhone16,3": "iPhone 16e", "iPhone17,3": "iPhone 16", "iPhone17,4": "iPhone 16 Plus", "iPhone17,1": "iPhone 16 Pro", "iPhone17,2": "iPhone 16 Pro Max",
        "iPhone18,3": "iPhone 17", "iPhone18,4": "iPhone 17 Pro", "iPhone18,1": "iPhone 17 Pro", "iPhone18,2": "iPhone 17 Pro Max", "iPhone18,5": "iPhone Air"
    ]
    let tablets: [String: String] = [
        "iPad11,1": "iPad mini (5th generation)", "iPad11,2": "iPad mini (5th generation)", "iPad11,3": "iPad Air (3rd generation)", "iPad11,4": "iPad Air (3rd generation)",
        "iPad11,6": "iPad (8th generation)", "iPad11,7": "iPad (8th generation)", "iPad12,1": "iPad (9th generation)", "iPad12,2": "iPad (9th generation)",
        "iPad13,1": "iPad Air (4th generation)", "iPad13,2": "iPad Air (4th generation)", "iPad13,4": "iPad Pro 11-inch (3rd generation)", "iPad13,5": "iPad Pro 11-inch (3rd generation)", "iPad13,6": "iPad Pro 11-inch (3rd generation)", "iPad13,7": "iPad Pro 11-inch (3rd generation)", "iPad13,8": "iPad Pro 12.9-inch (5th generation)", "iPad13,9": "iPad Pro 12.9-inch (5th generation)", "iPad13,10": "iPad Pro 12.9-inch (5th generation)", "iPad13,11": "iPad Pro 12.9-inch (5th generation)",
        "iPad13,16": "iPad Air (5th generation)", "iPad13,17": "iPad Air (5th generation)", "iPad13,18": "iPad (10th generation)", "iPad13,19": "iPad (10th generation)",
        "iPad14,1": "iPad mini (6th generation)", "iPad14,2": "iPad mini (6th generation)", "iPad14,3": "iPad Pro 11-inch (4th generation)", "iPad14,4": "iPad Pro 11-inch (4th generation)", "iPad14,5": "iPad Pro 12.9-inch (6th generation)", "iPad14,6": "iPad Pro 12.9-inch (6th generation)",
        "iPad14,8": "iPad Air 11-inch (M2)", "iPad14,9": "iPad Air 11-inch (M2)", "iPad14,10": "iPad Air 13-inch (M2)", "iPad14,11": "iPad Air 13-inch (M2)",
        "iPad16,3": "iPad Pro 11-inch (M4)", "iPad16,4": "iPad Pro 11-inch (M4)", "iPad16,5": "iPad Pro 13-inch (M4)", "iPad16,6": "iPad Pro 13-inch (M4)",
        "iPad16,1": "iPad mini (A17 Pro)", "iPad16,2": "iPad mini (A17 Pro)", "iPad15,3": "iPad Air 11-inch (M3)", "iPad15,4": "iPad Air 11-inch (M3)", "iPad15,5": "iPad Air 13-inch (M3)", "iPad15,6": "iPad Air 13-inch (M3)"
    ]
    if let name = models[machine] { return name }
    if let name = tablets[machine] { return name }
    if machine.hasPrefix("iPhone") || machine.hasPrefix("iPad") { return machine }
    return UIDevice.current.model
}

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
        let metadata = ["scene": "auto", "appName": "Mypeless Keyboard", "deviceName": mypelessDeviceName()]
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

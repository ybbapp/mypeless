import CryptoKit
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

enum PolishStyle: String, CaseIterable, Equatable, Sendable {
    case natural = ""
    case concise = "concise"
    case structured = "structured"
    case rich = "rich"

    var label: String {
        switch self {
        case .natural: return "自然"
        case .concise: return "精简"
        case .structured: return "结构化"
        case .rich: return "丰富"
        }
    }

    var accessibilityLabel: String {
        switch self {
        case .natural: return "自然润色"
        case .concise: return "精简润色"
        case .structured: return "结构化润色"
        case .rich: return "丰富润色"
        }
    }

    static func apply(to payload: inout [String: Any], style: PolishStyle) {
        apply(to: &payload, rawStyle: style.rawValue)
    }

    static func apply(to payload: inout [String: Any], rawStyle: String) {
        let trimmed = rawStyle.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            payload.removeValue(forKey: "polishStyle")
            return
        }
        payload["polishStyle"] = trimmed
    }

    static func from(rawValue: String) -> PolishStyle {
        PolishStyle(rawValue: rawValue.trimmingCharacters(in: .whitespacesAndNewlines)) ?? .natural
    }
}

enum IMEStore {
    private static let channelSuffix = MypelessBundleIdentity.notificationSuffix()

    static let captureBegin = ("mypeless.ime.capture.begin" + channelSuffix) as CFString
    static let captureEnd = ("mypeless.ime.capture.end" + channelSuffix) as CFString
    static let configUpdatedNotification = ("mypeless.ime.config.updated" + channelSuffix) as CFString

    static func notifyCapture(_ active: Bool) {
        CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(active ? captureBegin : captureEnd), nil, nil, true)
    }

    static func notifyConfigUpdated() {
        CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(configUpdatedNotification), nil, nil, true)
    }

    static func tokenID(_ token: String) -> String {
        guard !token.isEmpty else { return "" }
        return SHA256.hash(data: Data(token.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    static func legacyBase64TokenID(_ token: String) -> String {
        guard !token.isEmpty else { return "" }
        return Data(SHA256.hash(data: Data(token.utf8))).base64EncodedString()
    }

    static func matchesHostID(_ token: String, id: String?) -> Bool {
        guard let id, !id.isEmpty, !token.isEmpty else { return false }
        let lower = id.lowercased()
        return tokenID(token) == lower || legacyBase64TokenID(token) == id
    }

    // Store large audio payloads strictly in an App Group temporary file (never Shared Keychain).
    static func writeTempProxyAudio(_ data: Data, id: String) -> URL? {
        guard let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
              let container = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group) else {
            return nil
        }
        let dir = container.appendingPathComponent("proxy-audio", isDirectory: true)
        do {
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            let safe = id.filter { $0.isLetter || $0.isNumber || $0 == "-" || $0 == "_" }
            guard !safe.isEmpty else { return nil }
            let url = dir.appendingPathComponent("\(safe).pcm")
            try data.write(to: url, options: .atomic)
            return url
        } catch {
            return nil
        }
    }

    static func removeTempProxyAudio(_ path: String?) {
        guard let path, !path.isEmpty else { return }
        try? FileManager.default.removeItem(atPath: path)
    }

    private static let service = MypelessBundleIdentity.sharedKeychainService()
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

    static func query(_ account: String) throws -> [String: Any] {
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

    static let resultNotification = ("mypeless.ime.result" + channelSuffix) as CFString

    static func take(_ account: String, within seconds: TimeInterval) -> [String: Any]? {
        guard let item = load(account), (try? save(nil, account: account)) != nil,
              let stamp = item["time"] as? Double, Date().timeIntervalSince1970 - stamp < seconds else { return nil }
        return item
    }
}

// Probe in parallel, then submit audio/text exactly once. Lock-protected so
// background discovery can register probes safely while the main queue cancels.
final class IMERouteTask {
    private let lock = NSLock()
    private var _probes: [URLSessionDataTask] = []
    private var _selected: URLSessionDataTask?
    private var _finished = false

    var probes: [URLSessionDataTask] {
        get { lock.lock(); defer { lock.unlock() }; return _probes }
        set { lock.lock(); _probes = newValue; lock.unlock() }
    }

    var selected: URLSessionDataTask? {
        get { lock.lock(); defer { lock.unlock() }; return _selected }
        set { lock.lock(); _selected = newValue; lock.unlock() }
    }

    var finished: Bool {
        get { lock.lock(); defer { lock.unlock() }; return _finished }
        set { lock.lock(); _finished = newValue; lock.unlock() }
    }

    @discardableResult
    func addProbe(_ task: URLSessionDataTask) -> Bool {
        lock.lock()
        if _finished {
            lock.unlock()
            task.cancel()
            return false
        }
        _probes.append(task)
        lock.unlock()
        return true
    }

    func cancel() {
        lock.lock()
        _finished = true
        let tasks = _probes
        let current = _selected
        _probes.removeAll()
        lock.unlock()
        tasks.forEach { $0.cancel() }
        current?.cancel()
    }
}

struct IMEStreamTelemetry: Equatable {
    var stt: String?
    var sttModel: String?
    var sttLabel: String?
    var aiConfigured: Bool?
    var aiProvider: String?
    var aiModel: String?
    var aiModelFull: String?
    var aiSessionTurns: Int?
    var aiSessionInputTokens: Int?
    var aiSessionCachePct: Int?
    var capsulePhase: String?
    var capsuleStage: String?
    var capsuleStageDetail: String?
    var sharedMicActive: Bool?

    var isEmpty: Bool {
        stt == nil && sttModel == nil && sttLabel == nil && aiConfigured == nil &&
        aiProvider == nil && aiModel == nil && aiModelFull == nil &&
        aiSessionTurns == nil && aiSessionInputTokens == nil && aiSessionCachePct == nil &&
        capsulePhase == nil && capsuleStage == nil && capsuleStageDetail == nil &&
        sharedMicActive == nil
    }

    static func parse(from json: [String: Any]) -> IMEStreamTelemetry {
        func nonEmptyString(_ key: String) -> String? {
            guard let raw = json[key] as? String else { return nil }
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            return trimmed.isEmpty ? nil : trimmed
        }
        func optionalInt(_ key: String) -> Int? {
            if let v = json[key] as? Int { return v }
            if let n = json[key] as? NSNumber, !(json[key] is Bool) { return n.intValue }
            return nil
        }
        let aiCfg = (json["aiConfigured"] as? Bool) ?? (json["ai"] as? Bool)
        return IMEStreamTelemetry(
            stt: nonEmptyString("stt"),
            sttModel: nonEmptyString("sttModel"),
            sttLabel: nonEmptyString("sttLabel"),
            aiConfigured: aiCfg,
            aiProvider: nonEmptyString("aiProvider"),
            aiModel: nonEmptyString("aiModel"),
            aiModelFull: nonEmptyString("aiModelFull"),
            aiSessionTurns: optionalInt("aiSessionTurns"),
            aiSessionInputTokens: optionalInt("aiSessionInputTokens"),
            aiSessionCachePct: optionalInt("aiSessionCachePct"),
            capsulePhase: nonEmptyString("capsulePhase"),
            capsuleStage: nonEmptyString("capsuleStage"),
            capsuleStageDetail: nonEmptyString("capsuleStageDetail"),
            sharedMicActive: json["sharedMicActive"] as? Bool
        )
    }

    mutating func merge(_ other: IMEStreamTelemetry) {
        if let v = other.stt { stt = v }
        if let v = other.sttModel { sttModel = v }
        if let v = other.sttLabel { sttLabel = v }
        if let v = other.aiConfigured { aiConfigured = v }
        if let v = other.aiProvider { aiProvider = v }
        if let v = other.aiModel { aiModel = v }
        if let v = other.aiModelFull { aiModelFull = v }
        if let v = other.aiSessionTurns { aiSessionTurns = v }
        if let v = other.aiSessionInputTokens { aiSessionInputTokens = v }
        if let v = other.aiSessionCachePct { aiSessionCachePct = v }
        if let v = other.capsulePhase { capsulePhase = v }
        if let v = other.capsuleStage { capsuleStage = v }
        if let v = other.capsuleStageDetail { capsuleStageDetail = v }
        if let v = other.sharedMicActive { sharedMicActive = v }
    }

    func toDictionary() -> [String: Any] {
        var out = [String: Any]()
        if let v = stt { out["stt"] = v }
        if let v = sttModel { out["sttModel"] = v }
        if let v = sttLabel { out["sttLabel"] = v }
        if let v = aiConfigured { out["aiConfigured"] = v }
        if let v = aiProvider { out["aiProvider"] = v }
        if let v = aiModel { out["aiModel"] = v }
        if let v = aiModelFull { out["aiModelFull"] = v }
        if let v = aiSessionTurns { out["aiSessionTurns"] = v }
        if let v = aiSessionInputTokens { out["aiSessionInputTokens"] = v }
        if let v = aiSessionCachePct { out["aiSessionCachePct"] = v }
        if let v = capsulePhase { out["capsulePhase"] = v }
        if let v = capsuleStage { out["capsuleStage"] = v }
        if let v = capsuleStageDetail { out["capsuleStageDetail"] = v }
        if let v = sharedMicActive { out["sharedMicActive"] = v }
        return out
    }
}

enum IMEStreamEvent {
    case phase(name: String, rawText: String?, aiModel: String?)
    case delta(String)
}

struct IMEStreamResult {
    let text: String
    let rawText: String?
    let aiModel: String?
    let polished: Bool
    let rawJSON: [String: Any]
    let telemetry: IMEStreamTelemetry

    static func parse(from json: [String: Any], fallbackRawText: String?, fallbackAIModel: String?,
                      sawDelta: Bool, fallbackTelemetry: IMEStreamTelemetry = IMEStreamTelemetry()) -> IMEStreamResult? {
        let finalText = (json["finalText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        let plainText = (json["text"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        guard let resolved = finalText ?? plainText else { return nil }
        let raw = (json["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? fallbackRawText
        let model = (json["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? fallbackAIModel
        let polished: Bool
        if let explicit = json["polished"] as? Bool {
            polished = explicit
        } else if let raw, !raw.isEmpty {
            polished = sawDelta && raw != resolved
        } else {
            polished = false
        }
        var mergedTelemetry = fallbackTelemetry
        mergedTelemetry.merge(IMEStreamTelemetry.parse(from: json))
        return IMEStreamResult(text: resolved, rawText: raw, aiModel: model, polished: polished, rawJSON: json, telemetry: mergedTelemetry)
    }
}

final class IMECompute: NSObject, URLSessionTaskDelegate {
    typealias Route = IMEEndpoint

    private static let sessionQueue: OperationQueue = {
        let queue = OperationQueue()
        queue.name = "mypeless.ime.session"
        queue.qualityOfService = .userInitiated
        queue.maxConcurrentOperationCount = 1
        return queue
    }()

    private static let discoverQueue = DispatchQueue(label: "mypeless.ime.discover", qos: .utility)

    private static let sessionDelegate = IMESharedSessionDelegate()

    // Process-wide shared ephemeral URLSession: keeps HTTP/1.1 Keep-Alive sockets warm
    // across requests and keyboard dismiss/reappear without disk cache, cookies, or
    // credential storage (stays well inside the iOS keyboard 50-70MB Jetsam budget).
    private static let sharedSession: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.urlCache = nil
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        config.httpShouldSetCookies = false
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.httpMaximumConnectionsPerHost = 6
        config.waitsForConnectivity = false
        return URLSession(configuration: config, delegate: sessionDelegate, delegateQueue: sessionQueue)
    }()

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }

    @discardableResult func send(_ config: [String: Any], text: String? = nil, audio: Data? = nil, preview: Bool = false,
                                 polishStyle: String = "",
                                 delta: ((String) -> Void)? = nil, done: @escaping (String?) -> Void) -> IMERouteTask? {
        request(config, text: text, audio: audio, preview: preview, polishStyle: polishStyle, delta: delta) { json in
            let result = (json?["finalText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                ?? (json?["text"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            done(result)
        }
    }

    @discardableResult func sendStream(_ config: [String: Any], text: String? = nil, audio: Data? = nil,
                                       polishStyle: String = "",
                                       onEvent: ((IMEStreamEvent) -> Void)? = nil,
                                       onTelemetry: ((IMEStreamTelemetry) -> Void)? = nil,
                                       done: @escaping (IMEStreamResult?) -> Void) -> IMERouteTask? {
        var latestRaw: String?
        var latestModel: String?
        var sawDelta = false
        var latestTelemetry = IMEStreamTelemetry()
        let wrappedEvent: (IMEStreamEvent) -> Void = { event in
            switch event {
            case .phase(_, let rawText, let aiModel):
                if let rawText, !rawText.isEmpty { latestRaw = rawText }
                if let aiModel, !aiModel.isEmpty { latestModel = aiModel }
            case .delta:
                sawDelta = true
            }
            onEvent?(event)
        }
        let wrappedTelemetry: (IMEStreamTelemetry) -> Void = { patch in
            latestTelemetry.merge(patch)
            onTelemetry?(patch)
        }
        return request(config, text: text, audio: audio, preview: false, polishStyle: polishStyle, onEvent: wrappedEvent, onTelemetry: wrappedTelemetry) { json in
            guard let json else { done(nil); return }
            done(IMEStreamResult.parse(from: json, fallbackRawText: latestRaw, fallbackAIModel: latestModel, sawDelta: sawDelta, fallbackTelemetry: latestTelemetry))
        }
    }

    @discardableResult func shared(_ config: [String: Any], _ action: String, id: String? = nil,
                                   delta: ((String) -> Void)? = nil, done: @escaping ([String: Any]?) -> Void = { _ in }) -> IMERouteTask? {
        request(config, preview: action == "preview", action: action, id: id, delta: delta, done: done)
    }

    @discardableResult func sharedStream(_ config: [String: Any], _ action: String, id: String? = nil,
                                         onEvent: ((IMEStreamEvent) -> Void)? = nil,
                                         onTelemetry: ((IMEStreamTelemetry) -> Void)? = nil,
                                         done: @escaping (IMEStreamResult?) -> Void) -> IMERouteTask? {
        var latestRaw: String?
        var latestModel: String?
        var sawDelta = false
        var latestTelemetry = IMEStreamTelemetry()
        let wrappedEvent: (IMEStreamEvent) -> Void = { event in
            switch event {
            case .phase(_, let rawText, let aiModel):
                if let rawText, !rawText.isEmpty { latestRaw = rawText }
                if let aiModel, !aiModel.isEmpty { latestModel = aiModel }
            case .delta:
                sawDelta = true
            }
            onEvent?(event)
        }
        let wrappedTelemetry: (IMEStreamTelemetry) -> Void = { patch in
            latestTelemetry.merge(patch)
            onTelemetry?(patch)
        }
        return request(config, preview: action == "preview", action: action, id: id, onEvent: wrappedEvent, onTelemetry: wrappedTelemetry) { json in
            guard let json else { done(nil); return }
            done(IMEStreamResult.parse(from: json, fallbackRawText: latestRaw, fallbackAIModel: latestModel, sawDelta: sawDelta, fallbackTelemetry: latestTelemetry))
        }
    }

    private func request(_ config: [String: Any], text: String? = nil, audio: Data? = nil, preview: Bool,
                         action: String? = nil, id: String? = nil,
                         polishStyle: String = "",
                         delta: ((String) -> Void)? = nil,
                         onEvent: ((IMEStreamEvent) -> Void)? = nil,
                         onTelemetry: ((IMEStreamTelemetry) -> Void)? = nil,
                         done: @escaping ([String: Any]?) -> Void) -> IMERouteTask? {
        let route = IMERouteTask()
        func submit(_ ip: String) {
            guard !route.finished else { return }
            route.finished = true
            route.probes.forEach { $0.cancel() }
            route.probes.removeAll()
            var target = config
            target["ip"] = ip
            route.selected = self.submit(target, text: text, audio: audio, preview: preview,
                                         action: action, id: id, polishStyle: polishStyle,
                                         delta: delta, onEvent: onEvent, onTelemetry: onTelemetry, done: done)
        }
        guard let primary = config["ip"] as? String, let port = config["computePort"] as? Int,
              let token = config["computeToken"] as? String else { done(nil); return nil }
        let strict = config["verifyRoute"] as? Bool == true
        guard let ips = config["ips"] as? [String], !ips.isEmpty, strict || ips.count > 1 else {
            submit(primary)
            return route
        }
        let session = Self.sharedSession
        let nonce = UUID().uuidString
        let key = SymmetricKey(data: Data(token.utf8))
        let proof = Data(HMAC<SHA256>.authenticationCode(for: Data(("mypeless-route:" + nonce).utf8), using: key)).base64EncodedString()
        var remaining = ips.count
        var legacy = false
        for ip in ips {
            var url = URLComponents()
            url.scheme = "http"
            url.host = ip.contains(":") ? "[\(ip)]" : ip
            url.port = port
            url.path = "/api/compute/route"
            guard let endpoint = url.url else { remaining -= 1; continue }
            var probe = URLRequest(url: endpoint, timeoutInterval: 1.5)
            probe.setValue(nonce, forHTTPHeaderField: "X-Mypeless-Nonce")
            let task = session.dataTask(with: probe) { _, response, _ in
                let http = response as? HTTPURLResponse
                let status = http?.statusCode
                let validProof = status == 204 && http?.value(forHTTPHeaderField: "X-Mypeless-Proof") == proof
                DispatchQueue.main.async {
                    guard !route.finished else { return }
                    if validProof {
                        submit(ip)
                        return
                    }
                    if !strict && ip == primary && status == 401 { legacy = true }
                    remaining -= 1
                    if remaining == 0 {
                        if legacy { submit(primary) } else { done(nil) }
                    }
                }
            }
            if route.addProbe(task) {
                task.resume()
            }
        }
        if remaining == 0 { done(nil) }
        return route
    }

    private func submit(_ config: [String: Any], text: String? = nil, audio: Data? = nil, preview: Bool,
                         action: String? = nil, id: String? = nil,
                         polishStyle: String = "",
                         delta: ((String) -> Void)? = nil,
                         onEvent: ((IMEStreamEvent) -> Void)? = nil,
                         onTelemetry: ((IMEStreamTelemetry) -> Void)? = nil,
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
            var payload: [String: Any] = metadata
            payload["text"] = text ?? ""
            PolishStyle.apply(to: &payload, rawStyle: polishStyle)
            request.httpBody = try? JSONSerialization.data(withJSONObject: payload)
        }
        if delta != nil || onEvent != nil || onTelemetry != nil {
            request.setValue("application/x-ndjson", forHTTPHeaderField: "Accept")
            let receiver = IMEStream(delta: delta, onEvent: onEvent, onTelemetry: onTelemetry, done: done)
            let task = Self.sharedSession.dataTask(with: request)
            Self.sessionDelegate.registerStream(receiver, for: task.taskIdentifier)
            task.resume()
            return task
        }
        let task = Self.sharedSession.dataTask(with: request) { data, response, _ in
            let parsed: [String: Any]?
            if (response as? HTTPURLResponse)?.statusCode == 200, let data,
               let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
               json["ok"] as? Bool == true {
                parsed = json
            } else {
                parsed = nil
            }
            DispatchQueue.main.async { done(parsed) }
        }
        task.resume()
        return task
    }
}

// Shared URLSession delegate routing streaming NDJSON callbacks per taskIdentifier.
// Entries are atomically removed on completion/error/cancellation to avoid leaks.
private final class IMESharedSessionDelegate: NSObject, URLSessionDataDelegate {
    private let lock = NSLock()
    private var streams = [Int: IMEStream]()

    var activeStreamCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return streams.count
    }

    func registerStream(_ stream: IMEStream, for taskIdentifier: Int) {
        lock.lock()
        streams[taskIdentifier] = stream
        lock.unlock()
    }

    private func stream(for taskIdentifier: Int) -> IMEStream? {
        lock.lock()
        defer { lock.unlock() }
        return streams[taskIdentifier]
    }

    private func takeStream(for taskIdentifier: Int) -> IMEStream? {
        lock.lock()
        defer { lock.unlock() }
        return streams.removeValue(forKey: taskIdentifier)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        stream(for: dataTask.taskIdentifier)?.receiveData(data)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        takeStream(for: task.taskIdentifier)?.complete(response: task.response, error: error)
    }
}

// Keep UTF-8 bytes until a complete JSON line arrives. Supports NDJSON phase
// events (transcribing / polishing), delta chunks, and terminal ok payloads.
// Older Macs return delta + ok or a single JSON object without trailing newline.
// Runs serially on IMECompute.sessionQueue and dispatches caller callbacks on main.
private final class IMEStream {
    private var buffer = Data()
    private var result: [String: Any]?
    private var invalid = false
    private let delta: ((String) -> Void)?
    private let onEvent: ((IMEStreamEvent) -> Void)?
    private let onTelemetry: ((IMEStreamTelemetry) -> Void)?
    private let done: ([String: Any]?) -> Void

    init(delta: ((String) -> Void)?, onEvent: ((IMEStreamEvent) -> Void)?,
         onTelemetry: ((IMEStreamTelemetry) -> Void)?, done: @escaping ([String: Any]?) -> Void) {
        self.delta = delta
        self.onEvent = onEvent
        self.onTelemetry = onTelemetry
        self.done = done
    }

    func receiveData(_ data: Data) {
        buffer.append(data)
        while let end = buffer.firstIndex(of: 10) {
            consume(buffer[..<end])
            buffer.removeSubrange(...end)
        }
    }

    private func consume(_ line: Data) {
        guard !invalid, !line.isEmpty else { return }
        var slice = line
        while let last = slice.last, last == 13 || last == 32 || last == 9 {
            slice = slice.dropLast()
        }
        guard !slice.isEmpty else { return }
        guard result == nil, let json = (try? JSONSerialization.jsonObject(with: slice)) as? [String: Any] else {
            invalid = true
            return
        }
        if let ok = json["ok"] as? Bool {
            if ok {
                let patch = IMEStreamTelemetry.parse(from: json)
                if !patch.isEmpty, let onTelemetry {
                    DispatchQueue.main.async { onTelemetry(patch) }
                }
                result = json
            } else {
                invalid = true
            }
        } else if let chunk = json["delta"] as? String {
            let deltaCB = delta
            let eventCB = onEvent
            if deltaCB != nil || eventCB != nil {
                DispatchQueue.main.async {
                    deltaCB?(chunk)
                    eventCB?(.delta(chunk))
                }
            }
        } else if let phase = json["phase"] as? String, !phase.isEmpty {
            let patch = IMEStreamTelemetry.parse(from: json)
            let rawText = (json["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            let aiModel = (json["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            let telemetryCB = onTelemetry
            let eventCB = onEvent
            if (!patch.isEmpty && telemetryCB != nil) || eventCB != nil {
                DispatchQueue.main.async {
                    if !patch.isEmpty { telemetryCB?(patch) }
                    eventCB?(.phase(name: phase, rawText: rawText, aiModel: aiModel))
                }
            }
        } else {
            invalid = true
        }
    }

    func complete(response: URLResponse?, error: Error?) {
        consume(buffer)
        buffer.removeAll(keepingCapacity: false)
        let payload = error == nil && !invalid && (response as? HTTPURLResponse)?.statusCode == 200 ? result : nil
        result = nil
        let doneCB = done
        DispatchQueue.main.async { doneCB(payload) }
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

struct IMEPredictCandidateItem: Equatable {
    let text: String
    let reason: String
}

struct IMEPredictResult: Equatable {
    let candidates: [IMEPredictCandidateItem]
    let latencyMs: Int
}

struct IMEEndpoint {
    let index: Int
    let config: [String: Any]
    let local: Bool
    let milliseconds: Int
    let ai: Bool?
    let caps: [String]
    let stt: String
    let sttModel: String
    let sttLabel: String
    let aiProvider: String
    let aiModel: String
    let aiModelFull: String
    let aiSessionTurns: Int
    let aiSessionInputTokens: Int
    let aiSessionCachePct: Int
    let capsulePhase: String
    let capsuleStage: String
    let capsuleStageDetail: String
    let sharedMicActive: Bool

    var aiPredictSupported: Bool {
        caps.contains("ime_predict")
    }

    init(
        index: Int,
        config: [String: Any],
        local: Bool,
        milliseconds: Int,
        ai: Bool?,
        caps: [String] = [],
        stt: String = "",
        sttModel: String = "",
        sttLabel: String = "",
        aiProvider: String = "",
        aiModel: String = "",
        aiModelFull: String = "",
        aiSessionTurns: Int = 0,
        aiSessionInputTokens: Int = 0,
        aiSessionCachePct: Int = -1,
        capsulePhase: String = "",
        capsuleStage: String = "",
        capsuleStageDetail: String = "",
        sharedMicActive: Bool = false
    ) {
        self.index = index
        self.config = config
        self.local = local
        self.milliseconds = milliseconds
        self.ai = ai
        self.caps = caps
        self.stt = stt
        self.sttModel = sttModel
        self.sttLabel = sttLabel
        self.aiProvider = aiProvider
        self.aiModel = aiModel
        self.aiModelFull = aiModelFull
        self.aiSessionTurns = aiSessionTurns
        self.aiSessionInputTokens = aiSessionInputTokens
        self.aiSessionCachePct = aiSessionCachePct
        self.capsulePhase = capsulePhase
        self.capsuleStage = capsuleStage
        self.capsuleStageDetail = capsuleStageDetail
        self.sharedMicActive = sharedMicActive
    }

    init(index: Int, config: [String: Any], local: Bool, milliseconds: Int, pingJSON json: [String: Any]) {
        func str(_ key: String) -> String {
            (json[key] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        }
        func optInt(_ key: String) -> Int? {
            if let v = json[key] as? Int { return v }
            if let n = json[key] as? NSNumber, !(json[key] is Bool) { return n.intValue }
            return nil
        }
        let aiConfigured = (json["aiConfigured"] as? Bool) ?? (json["ai"] as? Bool)
        let caps = (json["caps"] as? [String]) ?? []
        self.init(
            index: index,
            config: config,
            local: local,
            milliseconds: milliseconds,
            ai: aiConfigured,
            caps: caps,
            stt: str("stt"),
            sttModel: str("sttModel"),
            sttLabel: str("sttLabel"),
            aiProvider: str("aiProvider"),
            aiModel: str("aiModel"),
            aiModelFull: str("aiModelFull"),
            aiSessionTurns: max(0, optInt("aiSessionTurns") ?? 0),
            aiSessionInputTokens: max(0, optInt("aiSessionInputTokens") ?? 0),
            aiSessionCachePct: optInt("aiSessionCachePct") ?? -1,
            capsulePhase: str("capsulePhase"),
            capsuleStage: str("capsuleStage"),
            capsuleStageDetail: str("capsuleStageDetail"),
            sharedMicActive: json["sharedMicActive"] as? Bool ?? false
        )
    }

    func precedes(_ other: Self) -> Bool {
        if local != other.local { return local }
        return (milliseconds, index) < (other.milliseconds, other.index)
    }

    var tokenID: String {
        guard let token = config["computeToken"] as? String else { return "" }
        return IMEStore.tokenID(token)
    }

    // Strictly non-sensitive route metadata snapshot suitable for App Group UserDefaults.
    func snapshotDictionary() -> [String: Any] {
        var out: [String: Any] = [
            "tokenID": tokenID,
            "ip": (config["ip"] as? String) ?? "",
            "local": local,
            "milliseconds": milliseconds,
            "caps": caps,
            "stt": stt,
            "sttModel": sttModel,
            "sttLabel": sttLabel,
            "aiProvider": aiProvider,
            "aiModel": aiModel,
            "aiModelFull": aiModelFull,
            "aiSessionTurns": aiSessionTurns,
            "aiSessionInputTokens": aiSessionInputTokens,
            "aiSessionCachePct": aiSessionCachePct,
            "capsulePhase": capsulePhase,
            "capsuleStage": capsuleStage,
            "capsuleStageDetail": capsuleStageDetail,
            "sharedMicActive": sharedMicActive
        ]
        if let ai { out["ai"] = ai }
        return out
    }

    static func fromSnapshot(_ dict: [String: Any], hosts: [[String: Any]]) -> IMEEndpoint? {
        guard let tid = dict["tokenID"] as? String, !tid.isEmpty,
              let ip = dict["ip"] as? String, !ip.isEmpty,
              let idx = hosts.firstIndex(where: {
                  guard let token = $0["computeToken"] as? String else { return false }
                  return IMEStore.matchesHostID(token, id: tid)
              }) else {
            return nil
        }
        var target = hosts[idx]
        target["ip"] = ip
        target["ips"] = [ip]
        target["verifyRoute"] = true
        return IMEEndpoint(
            index: idx,
            config: target,
            local: dict["local"] as? Bool ?? false,
            milliseconds: dict["milliseconds"] as? Int ?? 0,
            ai: dict["ai"] as? Bool,
            caps: dict["caps"] as? [String] ?? [],
            stt: dict["stt"] as? String ?? "",
            sttModel: dict["sttModel"] as? String ?? "",
            sttLabel: dict["sttLabel"] as? String ?? "",
            aiProvider: dict["aiProvider"] as? String ?? "",
            aiModel: dict["aiModel"] as? String ?? "",
            aiModelFull: dict["aiModelFull"] as? String ?? "",
            aiSessionTurns: max(0, dict["aiSessionTurns"] as? Int ?? 0),
            aiSessionInputTokens: max(0, dict["aiSessionInputTokens"] as? Int ?? 0),
            aiSessionCachePct: dict["aiSessionCachePct"] as? Int ?? -1,
            capsulePhase: dict["capsulePhase"] as? String ?? "",
            capsuleStage: dict["capsuleStage"] as? String ?? "",
            capsuleStageDetail: dict["capsuleStageDetail"] as? String ?? "",
            sharedMicActive: dict["sharedMicActive"] as? Bool ?? false
        )
    }

    static func rankEndpoints(
        _ endpoints: [IMEEndpoint],
        pinnedID: String? = nil,
        activeHostID: String? = nil
    ) -> [IMEEndpoint] {
        endpoints.sorted { a, b in
            if let pinnedID, !pinnedID.isEmpty {
                let aPin = a.config["computeToken"].flatMap { $0 as? String }.map { IMEStore.matchesHostID($0, id: pinnedID) } ?? false
                let bPin = b.config["computeToken"].flatMap { $0 as? String }.map { IMEStore.matchesHostID($0, id: pinnedID) } ?? false
                if aPin != bPin { return aPin }
            }
            if let activeHostID, !activeHostID.isEmpty {
                let aAct = a.config["computeToken"].flatMap { $0 as? String }.map { IMEStore.matchesHostID($0, id: activeHostID) } ?? false
                let bAct = b.config["computeToken"].flatMap { $0 as? String }.map { IMEStore.matchesHostID($0, id: activeHostID) } ?? false
                if aAct != bAct { return aAct }
            }
            return a.precedes(b)
        }
    }

    // Match a directly attached Wi-Fi/Ethernet subnet, excluding VPN tunnels.
    static func onLink(_ ip: String) -> Bool {
        var head: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&head) == 0 else { return false }
        defer { freeifaddrs(head) }
        var cursor = head
        while let entry = cursor?.pointee {
            cursor = entry.ifa_next
            guard String(cString: entry.ifa_name).hasPrefix("en"),
                  entry.ifa_flags & UInt32(IFF_UP) != 0,
                  let addr = entry.ifa_addr, let mask = entry.ifa_netmask else { continue }
            let family = Int32(addr.pointee.sa_family)
            guard family == AF_INET || family == AF_INET6 else { continue }
            let count = family == AF_INET ? 4 : 16
            let offset = family == AF_INET ? 4 : 8
            var bytes = [UInt8](repeating: 0, count: count)
            guard inet_pton(family, ip, &bytes) == 1 else { continue }
            let a = UnsafeRawPointer(addr).assumingMemoryBound(to: UInt8.self)
            let m = UnsafeRawPointer(mask).assumingMemoryBound(to: UInt8.self)
            if (0..<count).allSatisfy({ (bytes[$0] ^ a[offset+$0]) & m[offset+$0] == 0 }) { return true }
        }
        return false
    }
}

extension IMECompute {
    // No bearer or device identity leaves the phone before a fresh proof.
    // All network callbacks, JSON parsing, and getifaddrs(onLink) run on a
    // dedicated background OperationQueue; only the final sorted summary
    // dispatches back to DispatchQueue.main.
    func discover(_ hosts: [[String: Any]], done: @escaping ([IMEEndpoint]) -> Void) -> IMERouteTask {
        let batch = IMERouteTask()
        let session = Self.sharedSession
        let group = DispatchGroup()
        let resultsLock = NSLock()
        var results = [IMEEndpoint]()
        group.enter()
        Self.discoverQueue.async {
            defer { group.leave() }
            guard !batch.finished else { return }
            for (index, config) in hosts.enumerated() {
                guard !batch.finished else { break }
                guard let token = config["computeToken"] as? String, !token.isEmpty,
                      let device = config["deviceID"] as? String, !device.isEmpty,
                      let port = config["computePort"] as? Int, (1...65535).contains(port),
                      let primary = config["ip"] as? String else { continue }
                for ip in Set((config["ips"] as? [String] ?? []) + [primary]) {
                    guard !batch.finished else { break }
                    var addr = in6_addr()
                    guard inet_pton(AF_INET, ip, &addr) == 1 || inet_pton(AF_INET6, ip, &addr) == 1 else { continue }
                    var url = URLComponents()
                    url.scheme = "http"
                    url.host = ip.contains(":") ? "[\(ip)]" : ip
                    url.port = port
                    url.path = "/api/compute/route"
                    guard let endpoint = url.url else { continue }
                    url.path = "/api/compute/ping"
                    guard let ping = url.url else { continue }
                    let nonce = UUID().uuidString
                    let proof = Data(HMAC<SHA256>.authenticationCode(for: Data(("mypeless-route:" + nonce).utf8),
                        using: SymmetricKey(data: Data(token.utf8)))).base64EncodedString()
                    var probe = URLRequest(url: endpoint, timeoutInterval: 1.5)
                    probe.setValue(nonce, forHTTPHeaderField: "X-Mypeless-Nonce")
                    let start = ProcessInfo.processInfo.systemUptime
                    let task = session.dataTask(with: probe) { _, response, _ in
                        defer { group.leave() }
                        guard !batch.finished, let http = response as? HTTPURLResponse, http.statusCode == 204,
                              http.value(forHTTPHeaderField: "X-Mypeless-Proof") == proof else { return }
                        var request = URLRequest(url: ping, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 2)
                        request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
                        request.setValue(device, forHTTPHeaderField: "X-Mypeless-Device-ID")
                        let check = session.dataTask(with: request) { data, response, _ in
                            defer { group.leave() }
                            guard !batch.finished, (response as? HTTPURLResponse)?.statusCode == 200,
                                  let data, data.count <= 16384,
                                  let json = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                                  json["ok"] as? Bool == true else { return }
                            var target = config
                            target["ip"] = ip
                            target["ips"] = [ip]
                            target["verifyRoute"] = true
                            let ms = Int((ProcessInfo.processInfo.systemUptime - start) * 1000)
                            let found = IMEEndpoint(index: index, config: target, local: IMEEndpoint.onLink(ip), milliseconds: ms, pingJSON: json)
                            resultsLock.lock()
                            results.append(found)
                            resultsLock.unlock()
                        }
                        group.enter()
                        if batch.addProbe(check) {
                            check.resume()
                        } else {
                            group.leave()
                        }
                    }
                    group.enter()
                    if batch.addProbe(task) {
                        task.resume()
                    } else {
                        group.leave()
                    }
                }
            }
        }
        group.notify(queue: .main) {
            guard !batch.finished else { return }
            resultsLock.lock()
            let sorted = results.sorted { $0.precedes($1) }
            resultsLock.unlock()
            done(sorted)
        }
        return batch
    }

    // Low-latency private LAN sentence rerank/predict (`POST /api/compute/ime/predict`).
    // Uses process-wide HTTP/1.1 Keep-Alive `sharedSession` with a strict 1400ms client timeout.
    // Returns nil silently on 204 No Content, timeout, cancellation, or error.
    @discardableResult
    func predictIMECandidate(
        _ config: [String: Any],
        rawPinyin: String,
        selectedPrefix: String,
        topLocal: [String],
        contextBefore: String,
        hostID: String = "",
        timeout: TimeInterval = 1.4,
        done: @escaping (IMEPredictResult?) -> Void
    ) -> URLSessionDataTask? {
        guard let ip = (config["ip"] as? String).flatMap({ $0.isEmpty ? nil : $0 }),
              let port = (config["computePort"] as? Int) ?? (config["computePort"] as? NSNumber)?.intValue,
              (1...65535).contains(port),
              let token = (config["computeToken"] as? String).flatMap({ $0.isEmpty ? nil : $0 }),
              let device = (config["deviceID"] as? String).flatMap({ $0.isEmpty ? nil : $0 }) else {
            DispatchQueue.main.async { done(nil) }
            return nil
        }
        var comps = URLComponents()
        comps.scheme = "http"
        comps.host = ip.contains(":") ? "[\(ip)]" : ip
        comps.port = port
        comps.path = "/api/compute/ime/predict"
        guard let endpoint = comps.url else {
            DispatchQueue.main.async { done(nil) }
            return nil
        }

        var payload: [String: Any] = [
            "rawPinyin": rawPinyin,
            "topLocal": Array(topLocal.prefix(3))
        ]
        if !selectedPrefix.isEmpty {
            payload["selectedPrefix"] = String(selectedPrefix.prefix(32))
        }
        if !contextBefore.isEmpty {
            payload["contextBefore"] = String(contextBefore.suffix(40))
        }
        if !hostID.isEmpty {
            payload["hostId"] = hostID
        }
        guard let body = try? JSONSerialization.data(withJSONObject: payload), body.count <= 4096 else {
            DispatchQueue.main.async { done(nil) }
            return nil
        }

        var req = URLRequest(url: endpoint, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: timeout)
        req.httpMethod = "POST"
        req.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        req.setValue(device, forHTTPHeaderField: "X-Mypeless-Device-ID")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = body

        let task = Self.sharedSession.dataTask(with: req) { data, response, error in
            guard error == nil,
                  let http = response as? HTTPURLResponse,
                  http.statusCode == 200,
                  let data, data.count <= 16384,
                  let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
                  json["ok"] as? Bool == true,
                  let rawCands = json["candidates"] as? [[String: Any]] else {
                DispatchQueue.main.async { done(nil) }
                return
            }
            var items = [IMEPredictCandidateItem]()
            for entry in rawCands {
                if let text = (entry["text"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
                   !text.isEmpty {
                    let reason = (entry["reason"] as? String) ?? ""
                    items.append(IMEPredictCandidateItem(text: text, reason: reason))
                }
            }
            let latencyMs = (json["latencyMs"] as? Int) ?? (json["latencyMs"] as? NSNumber)?.intValue ?? 0
            let parsed: IMEPredictResult? = items.isEmpty ? nil : IMEPredictResult(candidates: items, latencyMs: latencyMs)
            DispatchQueue.main.async { done(parsed) }
        }
        task.resume()
        return task
    }
}

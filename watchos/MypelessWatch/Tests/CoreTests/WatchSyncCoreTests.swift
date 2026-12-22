import CryptoKit
import Foundation
import Testing
@testable import MypelessWatchCore

@Suite("SyncedDevice & RouteVerifier")
struct WatchSyncAuthTests {
    let roomCode = "0123456789abcdef0123456789abcdef"

    @Test("rid 与 computeToken 派生公式确定且与跨端契约一致")
    func ridDeterministicFormula() {
        let token = PairingAuth.deriveBearerToken(from: roomCode)!
        let expectedToken = SHA256.hash(data: Data("mypeless-compute-v1:\(roomCode)".utf8))
            .map { String(format: "%02x", $0) }.joined()
        #expect(token == expectedToken)
        #expect(token.count == 64)

        let rid = PairingAuth.deviceID(fromComputeToken: token)
        let expectedRID = String(
            SHA256.hash(data: Data("mypeless-rid-v1:\(expectedToken)".utf8))
                .map { String(format: "%02x", $0) }.joined()
                .prefix(16)
        )
        #expect(rid == expectedRID)
        #expect(rid?.count == 16)
        #expect(PairingAuth.deviceID(fromComputeToken: token.uppercased()) == expectedRID)
        #expect(PairingAuth.deviceID(fromComputeToken: "short") == nil)
    }

    @Test("RouteVerifier 使用 64 字节 UTF-8 token 计算与校验 HMAC-SHA256 证明")
    func routeVerifierHMACUsesUTF8Key() {
        let token = PairingAuth.deriveBearerToken(from: roomCode)!
        let nonce = RouteVerifier.generateNonce()
        #expect(nonce.count == 36)
        #expect(nonce.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) })

        let proof = RouteVerifier.computeProof(computeToken: token, nonce: nonce)
        #expect(proof != nil)

        // Independent computation using 64-byte UTF-8 key string (not raw 32 bytes).
        let key = SymmetricKey(data: Data(token.utf8))
        let expected = Data(HMAC<SHA256>.authenticationCode(for: Data("mypeless-route:\(nonce)".utf8), using: key))
            .base64EncodedString()
        #expect(proof == expected)
        #expect(RouteVerifier.verifyProof(computeToken: token, nonce: nonce, receivedProof: expected))

        // Raw 32-byte key must NOT match.
        var rawBytes = [UInt8]()
        var idx = token.startIndex
        while idx < token.endIndex {
            let next = token.index(idx, offsetBy: 2)
            rawBytes.append(UInt8(token[idx..<next], radix: 16)!)
            idx = next
        }
        let wrongProof = Data(HMAC<SHA256>.authenticationCode(
            for: Data("mypeless-route:\(nonce)".utf8),
            using: SymmetricKey(data: Data(rawBytes))
        )).base64EncodedString()
        #expect(!RouteVerifier.verifyProof(computeToken: token, nonce: nonce, receivedProof: wrongProof))

        // Wrong nonce or invalid token fails.
        #expect(!RouteVerifier.verifyProof(computeToken: token, nonce: RouteVerifier.generateNonce(), receivedProof: expected))
        #expect(!RouteVerifier.verifyProof(computeToken: "deadbeef", nonce: nonce, receivedProof: expected))
    }

    @Test("WatchSyncPayload 兼容 NSNumber/Int64 updatedAt 与 version")
    func decodeApplicationContextNumericTypes() throws {
        let token = PairingAuth.deriveBearerToken(from: roomCode)!
        let rid = PairingAuth.deviceID(fromComputeToken: token)!
        let json = """
        {
          "version": 1,
          "updatedAt": 1734567890,
          "devices": [
            {
              "id": "\(rid)",
              "name": "Evlic Mac.local",
              "os": "macos",
              "channel": "beta",
              "endpoints": [{"host": "192.168.1.10", "port": 19421}],
              "computeToken": "\(token)",
              "lastUsedAt": 1734567890123
            }
          ]
        }
        """
        let context: [String: Any] = [
            "version": NSNumber(value: Int64(1)),
            "updatedAt": NSNumber(value: Int64(1_734_567_900)),
            "payload": Data(json.utf8),
        ]
        let decoded = WatchSyncPayload.decode(applicationContext: context)
        #expect(decoded != nil)
        #expect(decoded?.version == 1)
        #expect(decoded?.updatedAt == 1_734_567_900)
        #expect(decoded?.devices.count == 1)
        #expect(decoded?.devices.first?.id == rid)
        #expect(decoded?.devices.first?.lastUsedDate == Date(timeIntervalSince1970: 1_734_567_890.123))
    }

    @Test("WatchSyncPayload 区分无 payload 回复与有效空快照")
    func distinguishMissingPayloadReplyFromValidEmptySnapshot() {
        // Missing payload reply (e.g. phone cache not yet populated) must return nil.
        #expect(WatchSyncPayload.decode(applicationContext: [:]) == nil)
        #expect(WatchSyncPayload.decode(applicationContext: ["version": 1]) == nil)
        #expect(WatchSyncPayload.decode(applicationContext: ["version": 1, "updatedAt": 1_734_567_900]) == nil)

        // Valid version-1 empty snapshot decodes cleanly with empty devices array.
        let emptyJSON = #"{"version":1,"updatedAt":1734567900,"devices":[]}"#
        let validEmpty: [String: Any] = [
            "version": 1,
            "updatedAt": 1_734_567_900,
            "payload": Data(emptyJSON.utf8),
        ]
        let decoded = WatchSyncPayload.decode(applicationContext: validEmpty)
        #expect(decoded != nil)
        #expect(decoded?.updatedAt == 1_734_567_900)
        #expect(decoded?.devices.isEmpty == true)
    }
}

@Suite("DeviceMerger")
struct DeviceMergerTests {
    func token(seed: String) -> String {
        PairingAuth.deriveBearerToken(from: seed)!
    }

    let seedA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    let seedB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
    let seedC = "cccccccccccccccccccccccccccccccc"

    @Test("iPhone 快照合并保留上次 matchedEndpoint 在首位、去重最多 6 个、不删 manual 设备")
    func mergePreservesMatchedAndManual() {
        let tokenA = token(seed: seedA)
        let idA = PairingAuth.deviceID(fromComputeToken: tokenA)!
        let tokenB = token(seed: seedB)
        let idB = PairingAuth.deviceID(fromComputeToken: tokenB)!
        let tokenC = token(seed: seedC)
        let idC = PairingAuth.deviceID(fromComputeToken: tokenC)!

        let matchedA = MacEndpoint(host: "10.0.0.99", port: 19421, isBonjour: true)
        let existing: [SyncedMacDevice] = [
            SyncedMacDevice(
                id: idA,
                name: "Old Name",
                channel: "stable",
                endpoints: [
                    MacEndpoint(host: "10.0.0.1", port: 19421),
                    MacEndpoint(host: "10.0.0.2", port: 19421),
                ],
                computeToken: tokenA,
                lastUsedAt: Date(timeIntervalSince1970: 100),
                source: .iphoneSync
            ),
            SyncedMacDevice(
                id: idB,
                name: "Removed Mac",
                endpoints: [MacEndpoint(host: "10.0.0.20", port: 19421)],
                computeToken: tokenB,
                lastUsedAt: Date(timeIntervalSince1970: 90),
                source: .iphoneSync
            ),
            SyncedMacDevice(
                id: idC,
                name: "Manual Mac",
                endpoints: [MacEndpoint(host: "10.0.0.30", port: 19421)],
                computeToken: tokenC,
                lastUsedAt: Date(timeIntervalSince1970: 80),
                source: .manual
            ),
        ]

        let payload = WatchSyncPayload(
            updatedAt: 200,
            devices: [
                WatchSyncDeviceDTO(
                    id: idA,
                    name: "MacBook Pro.local",
                    os: "macos",
                    channel: "beta",
                    endpoints: [
                        WatchSyncEndpointDTO(host: "10.0.0.10", port: 19421),
                        WatchSyncEndpointDTO(host: "10.0.0.11", port: 19421),
                        WatchSyncEndpointDTO(host: "10.0.0.12", port: 19421),
                        WatchSyncEndpointDTO(host: "10.0.0.13", port: 19421),
                        WatchSyncEndpointDTO(host: "10.0.0.14", port: 19421),
                        WatchSyncEndpointDTO(host: "10.0.0.15", port: 19421),
                        WatchSyncEndpointDTO(host: "10.0.0.99", port: 19421),
                    ],
                    computeToken: tokenA,
                    lastUsedAt: 150
                ),
            ]
        )

        let result = DeviceMerger.mergeSyncPayload(
            payload,
            into: existing,
            matchedEndpoints: [idA: matchedA],
            lastSelectedDeviceID: idB,
            probeStates: [:]
        )

        #expect(result.removedDeviceIDs == [idB])
        #expect(result.devices.count == 2)
        #expect(result.lastSelectedDeviceID == idA) // fell back from deleted idB to latest lastUsedAt (idA)

        let mergedA = result.devices.first { $0.id == idA }!
        #expect(mergedA.name == "MacBook Pro")
        #expect(mergedA.channel == "beta")
        #expect(mergedA.endpoints.count == 6)
        #expect(mergedA.endpoints.first == matchedA)
        #expect(result.devices.contains { $0.id == idC && $0.source == .manual })
    }

    @Test("删除选中设备时优先回退到首个在线可用设备")
    func deletedSelectionFallsBackToOnlineDevice() {
        let tokenA = token(seed: seedA)
        let idA = PairingAuth.deviceID(fromComputeToken: tokenA)!
        let tokenB = token(seed: seedB)
        let idB = PairingAuth.deviceID(fromComputeToken: tokenB)!
        let tokenC = token(seed: seedC)
        let idC = PairingAuth.deviceID(fromComputeToken: tokenC)!

        let existing = [
            SyncedMacDevice(id: idA, name: "A", endpoints: [], computeToken: tokenA, lastUsedAt: Date(timeIntervalSince1970: 500), source: .iphoneSync),
            SyncedMacDevice(id: idB, name: "B", endpoints: [], computeToken: tokenB, lastUsedAt: Date(timeIntervalSince1970: 100), source: .manual),
            SyncedMacDevice(id: idC, name: "C", endpoints: [], computeToken: tokenC, lastUsedAt: Date(timeIntervalSince1970: 400), source: .manual),
        ]
        let probes: [String: DeviceProbeState] = [
            idB: DeviceProbeState(status: .online(latencyMs: 8, hostName: "B", remoteEnabled: true, injectEnabled: true, matchedEndpoint: MacEndpoint(host: "10.0.0.2", port: 19421))),
            idC: DeviceProbeState(status: .offline(reason: "离线")),
        ]
        let payload = WatchSyncPayload(updatedAt: 999, devices: [])
        let result = DeviceMerger.mergeSyncPayload(payload, into: existing, lastSelectedDeviceID: idA, probeStates: probes)
        #expect(result.removedDeviceIDs == [idA])
        #expect(result.lastSelectedDeviceID == idB)
    }

    @Test("Bonjour TXT 含 rid 时置顶刷新端点；无 rid 时不盲目绑定")
    func bonjourRecordMerging() {
        let tokenA = token(seed: seedA)
        let idA = PairingAuth.deviceID(fromComputeToken: tokenA)!
        let devices = [
            SyncedMacDevice(
                id: idA,
                name: "",
                channel: "stable",
                endpoints: [MacEndpoint(host: "192.168.1.5", port: 19421)],
                computeToken: tokenA
            ),
        ]

        let matchedRecord = BonjourTXTRecord.parse(
            serviceName: "Studio",
            txt: ["host": "Studio.local", "ch": "beta", "rid": idA],
            resolvedHost: "192.168.1.88",
            resolvedPort: 54321
        )
        let matched = DeviceMerger.applyBonjourRecord(matchedRecord, to: devices)
        #expect(matched.matchedDeviceID == idA)
        #expect(matched.devices[0].endpoints.first == MacEndpoint(host: "192.168.1.88", port: 54321, isBonjour: true))
        #expect(matched.devices[0].channel == "beta")
        #expect(matched.devices[0].name == "Studio")

        let legacyRecord = BonjourTXTRecord.parse(
            serviceName: "OldMac",
            txt: ["host": "OldMac.local"],
            resolvedHost: "192.168.1.99",
            resolvedPort: 19421
        )
        let unmatched = DeviceMerger.applyBonjourRecord(legacyRecord, to: devices)
        #expect(unmatched.matchedDeviceID == nil)
        #expect(unmatched.devices == devices)
    }

    @Test("输入法式排序：在线延迟升序 > 需权限 > 探测中保序 > 离线按 lastUsedAt 倒序")
    func switcherSortingOrder() {
        let ep = MacEndpoint(host: "10.0.0.1", port: 19421)
        let slowReady = SyncedMacDevice(id: "d1", name: "Slow", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 1))
        let fastReady = SyncedMacDevice(id: "d2", name: "Fast", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 1))
        let permNeeded = SyncedMacDevice(id: "d3", name: "Perm", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 1))
        let probingFirst = SyncedMacDevice(id: "d4", name: "Probe1", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 1))
        let probingSecond = SyncedMacDevice(id: "d5", name: "Probe2", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 999))
        let offlineOld = SyncedMacDevice(id: "d6", name: "OffOld", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 10))
        let offlineNew = SyncedMacDevice(id: "d7", name: "OffNew", endpoints: [ep], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 500))

        let states: [String: DeviceProbeState] = [
            "d1": DeviceProbeState(status: .online(latencyMs: 35, hostName: "Slow", remoteEnabled: true, injectEnabled: true, matchedEndpoint: ep)),
            "d2": DeviceProbeState(status: .online(latencyMs: 7, hostName: "Fast", remoteEnabled: true, injectEnabled: true, matchedEndpoint: ep)),
            "d3": DeviceProbeState(status: .online(latencyMs: 3, hostName: "Perm", remoteEnabled: true, injectEnabled: false, matchedEndpoint: ep)),
            "d4": DeviceProbeState(status: .probing),
            "d5": DeviceProbeState(status: .probing),
            "d6": DeviceProbeState(status: .offline(reason: "离线")),
            "d7": DeviceProbeState(status: .offline(reason: "离线")),
        ]

        let sorted = DeviceMerger.sortForSwitcher(
            [offlineOld, probingFirst, slowReady, offlineNew, probingSecond, permNeeded, fastReady],
            probeStates: states,
            preserveOrderIDs: ["d4", "d5"]
        )
        #expect(sorted.map(\.id) == ["d2", "d1", "d3", "d4", "d5", "d7", "d6"])
    }

    @Test("旧版 Phase-0 数据迁移成功并支持重复安全合并")
    func legacyPhase0Migration() {
        let legacy = LegacyPhase0Config(
            macHost: "http://192.168.1.42:19421",
            macPort: 19421,
            macName: "DeskMac.local",
            pairingInput: seedA
        )
        let migrated = DeviceMerger.migrateLegacyPhase0(legacy, into: [], lastSelectedDeviceID: nil, now: Date(timeIntervalSince1970: 123))
        #expect(migrated.didMigrate)
        #expect(migrated.devices.count == 1)
        #expect(migrated.devices[0].name == "DeskMac")
        #expect(migrated.devices[0].source == .manual)
        #expect(migrated.devices[0].endpoints == [MacEndpoint(host: "192.168.1.42", port: 19421)])
        #expect(migrated.lastSelectedDeviceID == migrated.devices[0].id)

        let invalid = LegacyPhase0Config(macHost: "", macPort: 19421, macName: "", pairingInput: "bad")
        let skipped = DeviceMerger.migrateLegacyPhase0(invalid, into: migrated.devices, lastSelectedDeviceID: migrated.lastSelectedDeviceID)
        #expect(!skipped.didMigrate)
        #expect(skipped.devices.count == 1)
    }

    @Test("isLocalLANHost 准确区分局域网地址与 Tailscale/公网地址")
    func localLANHostClassification() {
        #expect(DeviceMerger.isLocalLANHost("192.168.1.20"))
        #expect(DeviceMerger.isLocalLANHost("10.0.0.5"))
        #expect(DeviceMerger.isLocalLANHost("172.16.0.1"))
        #expect(DeviceMerger.isLocalLANHost("172.31.255.254"))
        #expect(DeviceMerger.isLocalLANHost("elo.local"))
        #expect(DeviceMerger.isLocalLANHost("fe80::1"))
        #expect(DeviceMerger.isLocalLANHost("fd12:3456::1"))

        #expect(!DeviceMerger.isLocalLANHost("100.64.0.10"))
        #expect(!DeviceMerger.isLocalLANHost("100.101.2.3"))
        #expect(!DeviceMerger.isLocalLANHost("198.18.0.1"))
        #expect(!DeviceMerger.isLocalLANHost("172.15.0.1"))
        #expect(!DeviceMerger.isLocalLANHost("172.32.0.1"))
        #expect(!DeviceMerger.isLocalLANHost("8.8.8.8"))
        #expect(!DeviceMerger.isLocalLANHost("mac.example.com"))
        #expect(!DeviceMerger.isLocalLANHost("fd7a:115c:a1e0::1"))
    }

    @Test("autoSelectDeviceID：当前离线时自动切到在线局域网 Mac；当前在线就绪时尊重手动选择不乱切")
    func autoSelectSwitchesWhenOfflineAndRespectsOnlineSelection() {
        let epHome = MacEndpoint(host: "192.168.1.10", port: 19421, isBonjour: false)
        let epEloBonjour = MacEndpoint(host: "192.168.50.8", port: 19421, isBonjour: true)
        let homeMac = SyncedMacDevice(id: "home", name: "HomeMac", endpoints: [epHome], computeToken: token(seed: seedA), lastUsedAt: Date(timeIntervalSince1970: 500))
        let eloMac = SyncedMacDevice(id: "elo", name: "elo", endpoints: [epEloBonjour], computeToken: token(seed: seedB), lastUsedAt: Date(timeIntervalSince1970: 100))

        // Current is offline, another paired LAN Mac is online & ready -> switch to elo.
        let offlineCurrentStates: [String: DeviceProbeState] = [
            "home": DeviceProbeState(status: .offline(reason: "离线")),
            "elo": DeviceProbeState(status: .online(latencyMs: 12, hostName: "elo", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epEloBonjour)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "home",
            devices: [homeMac, eloMac],
            probeStates: offlineCurrentStates
        ) == "elo")

        // Current is online & ready -> keep current even if another Mac has Bonjour & lower latency.
        let bothOnlineStates: [String: DeviceProbeState] = [
            "home": DeviceProbeState(status: .online(latencyMs: 45, hostName: "HomeMac", remoteEnabled: true, injectEnabled: true, matchedEndpoint: MacEndpoint(host: "100.64.0.9", port: 19421, isBonjour: false))),
            "elo": DeviceProbeState(status: .online(latencyMs: 5, hostName: "elo", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epEloBonjour)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "home",
            devices: [homeMac, eloMac],
            probeStates: bothOnlineStates
        ) == "home")

        // Current is still probing -> do not hijack before probe finishes.
        let probingCurrentStates: [String: DeviceProbeState] = [
            "home": DeviceProbeState(status: .probing),
            "elo": DeviceProbeState(status: .online(latencyMs: 5, hostName: "elo", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epEloBonjour)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "home",
            devices: [homeMac, eloMac],
            probeStates: probingCurrentStates
        ) == "home")

        // All offline -> keep currentSelectedID.
        let allOfflineStates: [String: DeviceProbeState] = [
            "home": DeviceProbeState(status: .offline(reason: "离线")),
            "elo": DeviceProbeState(status: .offline(reason: "离线")),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "home",
            devices: [homeMac, eloMac],
            probeStates: allOfflineStates
        ) == "home")
    }

    @Test("autoSelectDeviceID：多台在线时优先 Bonjour/LAN 且低延迟，并支持权限降级与第 2 档兜底")
    func autoSelectPrefersBonjourLANAndLatencyAndTiers() {
        let epTailscale = MacEndpoint(host: "100.64.0.5", port: 19421, isBonjour: false)
        let epLAN = MacEndpoint(host: "192.168.1.30", port: 19421, isBonjour: false)
        let epBonjourSlow = MacEndpoint(host: "192.168.1.40", port: 19421, isBonjour: true)
        let epBonjourFast = MacEndpoint(host: "192.168.1.41", port: 19421, isBonjour: true)

        let devOff = SyncedMacDevice(id: "off", name: "Off", endpoints: [epLAN], computeToken: token(seed: seedA))
        let devTS = SyncedMacDevice(id: "ts", name: "Tailscale", endpoints: [epTailscale], computeToken: token(seed: seedA))
        let devLAN = SyncedMacDevice(id: "lan", name: "LAN", endpoints: [epLAN], computeToken: token(seed: seedB))
        let devBSlow = SyncedMacDevice(id: "bslow", name: "BSlow", endpoints: [epBonjourSlow], computeToken: token(seed: seedC))
        let devBFast = SyncedMacDevice(id: "bfast", name: "BFast", endpoints: [epBonjourFast], computeToken: token(seed: seedC))

        // Bonjour fast beats Bonjour slow, private LAN, and lower-latency Tailscale.
        let tier1States: [String: DeviceProbeState] = [
            "off": DeviceProbeState(status: .offline(reason: "离线")),
            "ts": DeviceProbeState(status: .online(latencyMs: 3, hostName: "Tailscale", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epTailscale)),
            "lan": DeviceProbeState(status: .online(latencyMs: 6, hostName: "LAN", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epLAN)),
            "bslow": DeviceProbeState(status: .online(latencyMs: 18, hostName: "BSlow", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epBonjourSlow)),
            "bfast": DeviceProbeState(status: .online(latencyMs: 9, hostName: "BFast", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epBonjourFast)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "off",
            devices: [devOff, devTS, devLAN, devBSlow, devBFast],
            probeStates: tier1States
        ) == "bfast")

        // Without Bonjour, private LAN (20ms) beats Tailscale (3ms).
        let lanVsTSStates: [String: DeviceProbeState] = [
            "off": DeviceProbeState(status: .offline(reason: "离线")),
            "ts": DeviceProbeState(status: .online(latencyMs: 3, hostName: "Tailscale", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epTailscale)),
            "lan": DeviceProbeState(status: .online(latencyMs: 20, hostName: "LAN", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epLAN)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "off",
            devices: [devOff, devTS, devLAN],
            probeStates: lanVsTSStates
        ) == "lan")

        // Current online but missing inject permission -> switches to Tier 1 ready Mac.
        let permStatesWithReady: [String: DeviceProbeState] = [
            "lan": DeviceProbeState(status: .online(latencyMs: 5, hostName: "LAN", remoteEnabled: true, injectEnabled: false, matchedEndpoint: epLAN)),
            "bslow": DeviceProbeState(status: .online(latencyMs: 18, hostName: "BSlow", remoteEnabled: true, injectEnabled: true, matchedEndpoint: epBonjourSlow)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "lan",
            devices: [devLAN, devBSlow],
            probeStates: permStatesWithReady
        ) == "bslow")

        // Current online (missing permission) and no Tier 1 available -> keep current (do not jump to another Tier 2).
        let permStatesNoTier1: [String: DeviceProbeState] = [
            "lan": DeviceProbeState(status: .online(latencyMs: 25, hostName: "LAN", remoteEnabled: true, injectEnabled: false, matchedEndpoint: epLAN)),
            "bfast": DeviceProbeState(status: .online(latencyMs: 5, hostName: "BFast", remoteEnabled: false, injectEnabled: true, matchedEndpoint: epBonjourFast)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "lan",
            devices: [devLAN, devBFast],
            probeStates: permStatesNoTier1
        ) == "lan")

        // Current completely offline and no Tier 1 -> fall back to Tier 2 (LAN/Bonjour preferred).
        let tier2FallbackStates: [String: DeviceProbeState] = [
            "off": DeviceProbeState(status: .offline(reason: "离线")),
            "ts": DeviceProbeState(status: .online(latencyMs: 4, hostName: "Tailscale", remoteEnabled: true, injectEnabled: false, matchedEndpoint: epTailscale)),
            "bslow": DeviceProbeState(status: .online(latencyMs: 22, hostName: "BSlow", remoteEnabled: true, injectEnabled: false, matchedEndpoint: epBonjourSlow)),
        ]
        #expect(DeviceMerger.autoSelectDeviceID(
            currentSelectedID: "off",
            devices: [devOff, devTS, devBSlow],
            probeStates: tier2FallbackStates
        ) == "bslow")
    }
}

private final class MockProbeState: @unchecked Sendable {
    private let lock = NSLock()
    var requests: [URLRequest] = []
    var delaySeconds: TimeInterval = 0
    var handler: ((URLRequest) throws -> (HTTPURLResponse, Data))?

    func record(_ request: URLRequest) {
        lock.lock()
        requests.append(request)
        lock.unlock()
    }

    func snapshot() -> [URLRequest] {
        lock.lock()
        defer { lock.unlock() }
        return requests
    }

    func setDelay(_ seconds: TimeInterval) {
        lock.lock()
        delaySeconds = seconds
        lock.unlock()
    }

    func getDelay() -> TimeInterval {
        lock.lock()
        defer { lock.unlock() }
        return delaySeconds
    }

    func setHandler(_ handler: @escaping (URLRequest) throws -> (HTTPURLResponse, Data)) {
        lock.lock()
        self.handler = handler
        lock.unlock()
    }

    func handle(_ request: URLRequest) throws -> (HTTPURLResponse, Data) {
        record(request)
        lock.lock()
        let fn = handler
        lock.unlock()
        guard let fn else {
            throw URLError(.badServerResponse)
        }
        return try fn(request)
    }
}

private final class MockURLProtocol: URLProtocol, @unchecked Sendable {
    static let stateLock = NSLock()
    nonisolated(unsafe) static var states: [String: MockProbeState] = [:]
    private let cancelledLock = NSLock()
    private var isCancelled = false

    static func register(_ state: MockProbeState, forToken headerValue: String) {
        stateLock.lock()
        states[headerValue] = state
        stateLock.unlock()
    }

    static func unregister(_ headerValue: String) {
        stateLock.lock()
        states.removeValue(forKey: headerValue)
        stateLock.unlock()
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        let key = request.url?.host ?? ""
        Self.stateLock.lock()
        let state = Self.states.first { key.hasPrefix($0.key) || key == $0.key }?.value
            ?? Self.states["__default__"]
        Self.stateLock.unlock()
        guard let state else {
            client?.urlProtocol(self, didFailWithError: URLError(.cannotFindHost))
            return
        }
        let capturedRequest = request
        let delay = state.getDelay()
        let deliver: @Sendable () -> Void = { [weak self] in
            guard let self else { return }
            self.cancelledLock.lock()
            let stopped = self.isCancelled
            self.cancelledLock.unlock()
            if stopped { return }
            do {
                let (response, data) = try state.handle(capturedRequest)
                self.client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
                self.client?.urlProtocol(self, didLoad: data)
                self.client?.urlProtocolDidFinishLoading(self)
            } catch {
                self.client?.urlProtocol(self, didFailWithError: error)
            }
        }
        if delay > 0 {
            DispatchQueue.global().asyncAfter(deadline: .now() + delay, execute: deliver)
        } else {
            DispatchQueue.global().async(execute: deliver)
        }
    }

    override func stopLoading() {
        cancelledLock.lock()
        isCancelled = true
        cancelledLock.unlock()
    }
}

private final class SequenceBox: @unchecked Sendable {
    private let lock = NSLock()
    var values: [String] = []
    func append(_ value: String) {
        lock.lock()
        values.append(value)
        lock.unlock()
    }
    func snapshot() -> [String] {
        lock.lock()
        defer { lock.unlock() }
        return values
    }
}

@Suite("DeviceProbeClient", .serialized)
struct DeviceProbeClientTests {
    func makeSession() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockURLProtocol.self]
        config.timeoutIntervalForRequest = 1.2
        return URLSession(configuration: config, delegate: NoRedirectSessionDelegate(), delegateQueue: nil)
    }

    @Test("route HMAC 校验失败时绝不发送 Authorization 头")
    func failedRouteNeverSendsAuthorization() async {
        let state = MockProbeState()
        let host = "bad-route-\(UUID().uuidString.prefix(6)).local"
        MockURLProtocol.register(state, forToken: host)
        defer { MockURLProtocol.unregister(host) }

        state.setHandler { request in
            let url = request.url!
            if url.path == "/api/compute/route" {
                let response = HTTPURLResponse(
                    url: url,
                    statusCode: 204,
                    httpVersion: "HTTP/1.1",
                    headerFields: ["X-Mypeless-Proof": Data(repeating: 7, count: 32).base64EncodedString()]
                )!
                return (response, Data())
            }
            let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: nil)!
            return (response, Data())
        }

        let token = PairingAuth.deriveBearerToken(from: "0123456789abcdef0123456789abcdef")!
        let client = DeviceProbeClient(timeout: 0.8, session: makeSession())
        let result = await client.verifyAndPing(
            endpoint: MacEndpoint(host: host, port: 19421),
            computeToken: token,
            deviceID: "watch-test1234"
        )

        if case .failure(let error) = result {
            #expect(error == .routeVerificationFailed)
        } else {
            Issue.record("Expected routeVerificationFailed, got \(result)")
        }
        let requests = state.snapshot()
        #expect(requests.count == 1)
        #expect(requests.first?.url?.path == "/api/compute/route")
        #expect(requests.allSatisfy { $0.value(forHTTPHeaderField: "Authorization") == nil })
    }

    @Test("route 通过后携带 Bearer 与设备 ID 完成 ping 并正确并发竞速")
    func routeVerifiedThenPingAndProgressiveConcurrency() async {
        let tokenFast = PairingAuth.deriveBearerToken(from: "11111111111111111111111111111111")!
        let tokenSlow = PairingAuth.deriveBearerToken(from: "22222222222222222222222222222222")!
        let hostFast = "fast-\(UUID().uuidString.prefix(6)).local"
        let hostDead = "dead-\(UUID().uuidString.prefix(6)).local"

        let fastState = MockProbeState()
        let deadState = MockProbeState()
        MockURLProtocol.register(fastState, forToken: hostFast)
        MockURLProtocol.register(deadState, forToken: hostDead)
        defer {
            MockURLProtocol.unregister(hostFast)
            MockURLProtocol.unregister(hostDead)
        }

        fastState.setHandler { request in
            let url = request.url!
            if url.path == "/api/compute/route" {
                let nonce = request.value(forHTTPHeaderField: "X-Mypeless-Nonce")!
                let proof = RouteVerifier.computeProof(computeToken: tokenFast, nonce: nonce)!
                let response = HTTPURLResponse(
                    url: url,
                    statusCode: 204,
                    httpVersion: "HTTP/1.1",
                    headerFields: ["X-Mypeless-Proof": proof]
                )!
                return (response, Data())
            }
            let body = Data(#"{"ok":true,"hostName":"FastMac","remoteEnabled":true,"injectEnabled":true}"#.utf8)
            let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: nil)!
            return (response, body)
        }

        deadState.setDelay(0.25)
        deadState.setHandler { request in
            let response = HTTPURLResponse(url: request.url!, statusCode: 503, httpVersion: "HTTP/1.1", headerFields: nil)!
            return (response, Data())
        }

        let devFast = SyncedMacDevice(
            id: PairingAuth.deviceID(fromComputeToken: tokenFast)!,
            name: "Fast",
            endpoints: [MacEndpoint(host: hostDead, port: 19421), MacEndpoint(host: hostFast, port: 19421)],
            computeToken: tokenFast
        )
        let devSlow = SyncedMacDevice(
            id: PairingAuth.deviceID(fromComputeToken: tokenSlow)!,
            name: "Slow",
            endpoints: [MacEndpoint(host: hostDead, port: 19421)],
            computeToken: tokenSlow
        )

        let order = SequenceBox()
        let client = DeviceProbeClient(timeout: 0.8, session: makeSession())
        await client.probeAllDevices([devSlow, devFast], deviceID: "watch-abcd1234", timeout: 0.8) { id, _ in
            order.append(id)
        }

        // Fast device delivers progress before slow offline device completes.
        #expect(order.snapshot().first == devFast.id)
        #expect(order.snapshot().count == 2)

        let pingReq = fastState.snapshot().first { $0.url?.path == "/api/compute/ping" }
        #expect(pingReq?.value(forHTTPHeaderField: "Authorization") == "Bearer \(tokenFast)")
        #expect(pingReq?.value(forHTTPHeaderField: "X-Mypeless-Device-ID") == "watch-abcd1234")
    }

    @Test("未知 rid 的 Bonjour 端点仅通过 route HMAC 认亲且不发 Authorization")
    func identifyBonjourEndpointUsesZeroLeakRoute() async {
        let tokenA = PairingAuth.deriveBearerToken(from: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")!
        let tokenB = PairingAuth.deriveBearerToken(from: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")!
        let host = "bonjour-\(UUID().uuidString.prefix(6)).local"

        let state = MockProbeState()
        MockURLProtocol.register(state, forToken: host)
        defer { MockURLProtocol.unregister(host) }

        state.setHandler { request in
            let nonce = request.value(forHTTPHeaderField: "X-Mypeless-Nonce")!
            let proof = RouteVerifier.computeProof(computeToken: tokenB, nonce: nonce)!
            let response = HTTPURLResponse(
                url: request.url!,
                statusCode: 204,
                httpVersion: "HTTP/1.1",
                headerFields: ["X-Mypeless-Proof": proof]
            )!
            return (response, Data())
        }

        let devA = SyncedMacDevice(id: PairingAuth.deviceID(fromComputeToken: tokenA)!, name: "A", endpoints: [], computeToken: tokenA)
        let devB = SyncedMacDevice(id: PairingAuth.deviceID(fromComputeToken: tokenB)!, name: "B", endpoints: [], computeToken: tokenB)

        let client = DeviceProbeClient(timeout: 0.8, session: makeSession())
        let matched = await client.identifyBonjourEndpoint(MacEndpoint(host: host, port: 19421, isBonjour: true), among: [devA, devB])
        #expect(matched?.id == devB.id)
        #expect(state.snapshot().allSatisfy { $0.value(forHTTPHeaderField: "Authorization") == nil })
        #expect(state.snapshot().allSatisfy { $0.url?.path == "/api/compute/route" })
    }
}

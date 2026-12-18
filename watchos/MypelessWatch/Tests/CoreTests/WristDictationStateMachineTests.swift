import Foundation
import Testing
@testable import MypelessWatchCore

@Suite("WristDictationStateMachine")
struct WristDictationStateMachineTests {
    let base = Date(timeIntervalSince1970: 1_700_000_000)

    @Test("抬腕自动开麦并在 1.5 秒无声后静默取消且不震动")
    func silentRaiseCancelsQuietly() {
        var machine = WristDictationStateMachine()
        let startEffects = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))
        #expect(startEffects == [.startRecording, .hapticStart])
        #expect(machine.phase == .probing(startedAt: base))

        let midEffects = machine.handle(.audioLevel(rms: 0.01, at: base.addingTimeInterval(1.0)))
        #expect(midEffects.isEmpty)
        #expect(machine.phase == .probing(startedAt: base))

        let timeoutEffects = machine.handle(.audioLevel(rms: 0.01, at: base.addingTimeInterval(1.5)))
        #expect(timeoutEffects == [.cancelRecordingSilent, .returnedToIdle])
        #expect(!timeoutEffects.contains(.hapticFailure))
        #expect(!timeoutEffects.contains(.hapticStop))
        #expect(machine.phase == .idle)
    }

    @Test("检测到人声后锁定录音，垂腕自动结束并发送")
    func speechLocksThenWristLowerSends() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))

        let lockEffects = machine.handle(.audioLevel(rms: 0.08, at: base.addingTimeInterval(0.4)))
        #expect(lockEffects == [.speechLocked])
        #expect(machine.phase == .recording(startedAt: base))

        // Silence after speech lock must NOT cancel recording.
        let silentLater = machine.handle(.audioLevel(rms: 0.0, at: base.addingTimeInterval(3.0)))
        #expect(silentLater.isEmpty)
        #expect(machine.phase == .recording(startedAt: base))

        let stopEffects = machine.handle(.wristLowered(at: base.addingTimeInterval(4.0)))
        #expect(stopEffects == [.finishAndSend, .hapticStop])
        #expect(machine.phase == .sending)
    }

    @Test("防误触窗口内垂腕直接静默取消")
    func lowerDuringProbeCancelsSilently() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))

        let effects = machine.handle(.wristLowered(at: base.addingTimeInterval(0.5)))
        #expect(effects == [.cancelRecordingSilent, .returnedToIdle])
        #expect(machine.phase == .idle)
    }

    @Test("提交完成后 2 秒冷却期内抬腕不重复触发")
    func cooldownPreventsImmediateRetrigger() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.manualToggle(at: base))
        _ = machine.handle(.manualToggle(at: base.addingTimeInterval(1.0)))

        let doneAt = base.addingTimeInterval(2.0)
        let okEffects = machine.handle(.sendCompleted(.success, at: doneAt))
        #expect(okEffects == [.hapticSuccess])
        #expect(machine.phase == .succeeded(until: doneAt.addingTimeInterval(1.2)))

        let returnEffects = machine.handle(.tick(at: doneAt.addingTimeInterval(1.2)))
        #expect(returnEffects == [.returnedToIdle])
        #expect(machine.phase == .idle)

        // Still inside 2s cooldown after completion.
        let earlyRaise = machine.handle(.wristRaised(at: doneAt.addingTimeInterval(1.8), autoRecordEnabled: true))
        #expect(earlyRaise.isEmpty)
        #expect(machine.phase == .idle)

        // After cooldown expires, raising wrist starts normally.
        let readyRaise = machine.handle(.wristRaised(at: doneAt.addingTimeInterval(2.0), autoRecordEnabled: true))
        #expect(readyRaise == [.startRecording, .hapticStart])
        #expect(machine.phase == .probing(startedAt: doneAt.addingTimeInterval(2.0)))
    }

    @Test("关闭抬腕自动录音时不自动开麦，但 Double Tap 仍可用")
    func autoRecordDisabledStillAllowsManualToggle() {
        var machine = WristDictationStateMachine()
        let raised = machine.handle(.wristRaised(at: base, autoRecordEnabled: false))
        #expect(raised.isEmpty)
        #expect(machine.phase == .idle)

        let tapped = machine.handle(.manualToggle(at: base.addingTimeInterval(0.5)))
        #expect(tapped == [.startRecording, .hapticStart])
        #expect(machine.phase == .recording(startedAt: base.addingTimeInterval(0.5)))

        let stopped = machine.handle(.manualToggle(at: base.addingTimeInterval(2.0)))
        #expect(stopped == [.finishAndSend, .hapticStop])
        #expect(machine.phase == .sending)
    }

    @Test("手动取消进入冷却期并清理状态")
    func manualCancelSetsCooldown() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.manualToggle(at: base))
        let cancelAt = base.addingTimeInterval(0.8)
        let effects = machine.handle(.manualCancel(at: cancelAt))
        #expect(effects == [.cancelRecording, .returnedToIdle])
        #expect(machine.phase == .idle)
        #expect(machine.handle(.wristRaised(at: cancelAt.addingTimeInterval(1.0), autoRecordEnabled: true)).isEmpty)
    }

    @Test("失败提示展示 1.8 秒后自动回表盘")
    func failureAutoDismisses() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.manualToggle(at: base))
        _ = machine.handle(.manualToggle(at: base.addingTimeInterval(1.0)))

        let failedAt = base.addingTimeInterval(1.5)
        let effects = machine.handle(.sendCompleted(.failure(message: "未连上 Mac"), at: failedAt))
        #expect(effects == [.hapticFailure])
        #expect(machine.phase == .failed(message: "未连上 Mac", until: failedAt.addingTimeInterval(1.8)))
        #expect(machine.handle(.tick(at: failedAt.addingTimeInterval(1.7))).isEmpty)
        #expect(machine.handle(.tick(at: failedAt.addingTimeInterval(1.8))) == [.returnedToIdle])
    }

    @Test("录音达到上限 60 秒自动结束发送")
    func maxDurationFinishesRecording() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.manualToggle(at: base))
        #expect(machine.handle(.tick(at: base.addingTimeInterval(59.9))).isEmpty)
        #expect(machine.handle(.tick(at: base.addingTimeInterval(60.0))) == [.finishAndSend, .hapticStop])
        #expect(machine.phase == .sending)
    }

    @Test("配对码、邀请链接和 Bearer Token 均可解析")
    func pairingTokenDerivation() {
        let code = "0123456789abcdef0123456789abcdef"
        let tokenFromCode = PairingAuth.deriveBearerToken(from: code)
        let tokenFromInvite = PairingAuth.deriveBearerToken(from: "https://stream.example.com/m#\(code.uppercased())")
        #expect(tokenFromCode?.count == 64)
        #expect(tokenFromCode == tokenFromInvite)
        #expect(PairingAuth.deriveBearerToken(from: tokenFromCode ?? "") == tokenFromCode)
        #expect(PairingAuth.deriveBearerToken(from: "bad") == nil)
        #expect(PairingAuth.cleanHost("http://192.168.1.5:19421/api") == "192.168.1.5")
        #expect(PairingAuth.cleanHost("fe80::1%en0") == "fe80::1")
    }

    @Test("PCM16 小端编码与音浪归一化")
    func audioEncodingAndWaveform() {
        let encoded = AudioPCM.encodeLittleEndian([0, 16384, -32768])
        #expect(encoded == Data([0x00, 0x00, 0x00, 0x40, 0x00, 0x80]))
        #expect(AudioPCM.rms(samples: []) == 0)
        #expect(AudioPCM.rms(samples: [16384, -16384]) > 0.49)

        var wave = WaveformLevels(barCount: 9)
        wave.push(rms: 0.12)
        #expect(wave.bars.count == 9)
        #expect(wave.bars.last ?? 0 > 0.9)
        wave.reset()
        #expect(wave.bars.allSatisfy { abs($0 - 0.14) < 0.001 })
    }
}

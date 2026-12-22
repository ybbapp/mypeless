import Foundation
import Testing
@testable import MypelessWatchCore

@Suite("WristDictationStateMachine")
struct WristDictationStateMachineTests {
    let base = Date(timeIntervalSince1970: 1_700_000_000)

    @Test("抬腕自动开麦并在 4.0 秒无声后静默取消且不震动")
    func silentRaiseCancelsQuietly() {
        var machine = WristDictationStateMachine()
        #expect(machine.config.noSpeechTimeout == 4.0)
        #expect(machine.config.speechThreshold == 0.012)
        #expect(machine.config.maxDuration == 300)

        let startEffects = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))
        #expect(startEffects == [.startRecording, .hapticStart])
        #expect(machine.phase == .probing(startedAt: base))

        let midEffects = machine.handle(.audioLevel(rms: 0.005, at: base.addingTimeInterval(3.9)))
        #expect(midEffects.isEmpty)
        #expect(machine.phase == .probing(startedAt: base))

        let timeoutEffects = machine.handle(.audioLevel(rms: 0.005, at: base.addingTimeInterval(4.0)))
        #expect(timeoutEffects == [.cancelRecordingSilent, .returnedToIdle])
        #expect(!timeoutEffects.contains(.hapticFailure))
        #expect(!timeoutEffects.contains(.hapticStop))
        #expect(machine.phase == .idle)
    }

    @Test("captureStarted 重置 probing 起点，麦克风冷启 1.2 秒不吃掉 4.0 秒开口窗口")
    func captureStartedResetsProbingWindow() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))
        #expect(machine.phase == .probing(startedAt: base))

        // AVAudioEngine finishes cold start 1.2s later.
        let captureAt = base.addingTimeInterval(1.2)
        let captureEffects = machine.handle(.captureStarted(at: captureAt))
        #expect(captureEffects.isEmpty)
        #expect(machine.phase == .probing(startedAt: captureAt))

        // 4.0s after wrist raise (only 2.8s after captureStarted) must NOT cancel yet.
        #expect(machine.handle(.tick(at: base.addingTimeInterval(4.0))).isEmpty)
        #expect(machine.handle(.audioLevel(rms: 0.004, at: captureAt.addingTimeInterval(3.9))).isEmpty)
        #expect(machine.phase == .probing(startedAt: captureAt))

        // 4.0s after captureStarted (base + 5.2s) cancels silently.
        let timeoutEffects = machine.handle(.tick(at: captureAt.addingTimeInterval(4.0)))
        #expect(timeoutEffects == [.cancelRecordingSilent, .returnedToIdle])
        #expect(machine.phase == .idle)
    }

    @Test("正常腕部说话音量 rms = 0.015 成功锁定语音")
    func normalWristSpeechVolumeLocksSpeech() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))

        let lockEffects = machine.handle(.audioLevel(rms: 0.015, at: base.addingTimeInterval(0.6)))
        #expect(lockEffects == [.speechLocked])
        #expect(machine.phase == .recording(startedAt: base))
    }

    @Test("收到流式 partial 文本时即使本地音量极低也立即锁定语音")
    func partialTranscriptLocksSpeechEvenAtLowVolume() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))

        #expect(machine.handle(.audioLevel(rms: 0.002, at: base.addingTimeInterval(0.8))).isEmpty)
        #expect(machine.phase == .probing(startedAt: base))

        let partialEffects = machine.handle(.partialTranscriptReceived(at: base.addingTimeInterval(1.0)))
        #expect(partialEffects == [.speechLocked])
        #expect(machine.phase == .recording(startedAt: base))

        // Subsequent silence does NOT cancel recording once locked by partial transcript.
        #expect(machine.handle(.tick(at: base.addingTimeInterval(6.0))).isEmpty)
        #expect(machine.phase == .recording(startedAt: base))
    }

    @Test("AOD 屏幕变暗时正在说话不被误杀，变暗后持续静音 1.8 秒才收尾发送")
    func aodDimProtectsActiveSpeechAndFinishesAfterDimmedSilence() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.wristRaised(at: base, autoRecordEnabled: true))
        _ = machine.handle(.audioLevel(rms: 0.02, at: base.addingTimeInterval(0.5)))
        #expect(machine.phase == .recording(startedAt: base))

        // Screen dims at t=2.5s while user is still speaking.
        let dimAt = base.addingTimeInterval(2.5)
        #expect(machine.handle(.screenDimmed(at: dimAt)).isEmpty)
        #expect(machine.phase == .recording(startedAt: base))

        // User continues speaking at t=3.5s, 4.5s, 5.5s (past 2~3s AOD window).
        let lastSpeechAt = base.addingTimeInterval(5.5)
        #expect(machine.handle(.audioLevel(rms: 0.018, at: base.addingTimeInterval(3.5))).isEmpty)
        #expect(machine.handle(.partialTranscriptReceived(at: base.addingTimeInterval(4.5))).isEmpty)
        #expect(machine.handle(.audioLevel(rms: 0.015, at: lastSpeechAt)).isEmpty)
        #expect(machine.phase == .recording(startedAt: base))

        // User stops speaking after t=5.5s while screen remains dimmed.
        #expect(machine.handle(.tick(at: lastSpeechAt.addingTimeInterval(1.7))).isEmpty)
        #expect(machine.phase == .recording(startedAt: base))

        // At 1.8s continuous silence after last speech, finish and send.
        let finishEffects = machine.handle(.tick(at: lastSpeechAt.addingTimeInterval(1.8)))
        #expect(finishEffects == [.finishAndSend, .hapticStop])
        #expect(machine.phase == .sending)
    }

    @Test("AOD 变暗后若屏幕重新点亮则取消静音收尾；未说话阶段变暗持续静音静默取消")
    func aodDimBrightenCancelsTimeoutAndProbingDimCancelsSilently() {
        // Case 1: Brighten clears dimmed timer during recording.
        var recMachine = WristDictationStateMachine()
        _ = recMachine.handle(.manualToggle(at: base))
        _ = recMachine.handle(.screenDimmed(at: base.addingTimeInterval(2.0)))
        _ = recMachine.handle(.tick(at: base.addingTimeInterval(3.5)))
        #expect(recMachine.phase == .recording(startedAt: base))
        _ = recMachine.handle(.screenBrightened(at: base.addingTimeInterval(3.6)))
        #expect(recMachine.handle(.tick(at: base.addingTimeInterval(10.0))).isEmpty)
        #expect(recMachine.phase == .recording(startedAt: base))

        // Case 2: Screen dims while still probing (never spoke) -> silent cancel after 1.8s dimmed silence.
        var probeMachine = WristDictationStateMachine()
        _ = probeMachine.handle(.wristRaised(at: base, autoRecordEnabled: true))
        let probeDimAt = base.addingTimeInterval(1.0)
        _ = probeMachine.handle(.screenDimmed(at: probeDimAt))
        #expect(probeMachine.handle(.tick(at: probeDimAt.addingTimeInterval(1.7))).isEmpty)
        let cancelEffects = probeMachine.handle(.tick(at: probeDimAt.addingTimeInterval(1.8)))
        #expect(cancelEffects == [.cancelRecordingSilent, .returnedToIdle])
        #expect(probeMachine.phase == .idle)

        // Case 3: True wristLowered while dimmed still finishes immediately.
        var lowerMachine = WristDictationStateMachine()
        _ = lowerMachine.handle(.wristRaised(at: base, autoRecordEnabled: true))
        _ = lowerMachine.handle(.audioLevel(rms: 0.02, at: base.addingTimeInterval(0.4)))
        _ = lowerMachine.handle(.screenDimmed(at: base.addingTimeInterval(2.0)))
        let lowerEffects = lowerMachine.handle(.wristLowered(at: base.addingTimeInterval(2.3)))
        #expect(lowerEffects == [.finishAndSend, .hapticStop])
        #expect(lowerMachine.phase == .sending)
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

    @Test("录音达到上限 300 秒（5 分钟）自动结束发送")
    func maxDurationFinishesRecording() {
        var machine = WristDictationStateMachine()
        _ = machine.handle(.manualToggle(at: base))
        #expect(machine.handle(.tick(at: base.addingTimeInterval(299.9))).isEmpty)
        #expect(machine.handle(.tick(at: base.addingTimeInterval(300.0))) == [.finishAndSend, .hapticStop])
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

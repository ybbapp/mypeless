import Foundation

public enum AudioPCM {
    public static let sampleRate: Double = 16_000
    public static let channels: UInt32 = 1

    public static func rms(samples: [Int16]) -> Float {
        guard !samples.isEmpty else { return 0 }
        var sum: Double = 0
        for sample in samples {
            let normalized = Double(sample) / 32768.0
            sum += normalized * normalized
        }
        return Float((sum / Double(samples.count)).squareRoot())
    }

    public static func encodeLittleEndian(_ samples: [Int16]) -> Data {
        var data = Data(capacity: samples.count * 2)
        for sample in samples {
            var le = sample.littleEndian
            withUnsafeBytes(of: &le) { bytes in
                data.append(contentsOf: bytes)
            }
        }
        return data
    }

    public static func normalizedLevel(fromRMS rms: Float) -> Float {
        let clamped = max(0, min(1, rms * 8.0))
        return max(0.14, min(1.0, sqrt(clamped)))
    }
}

public struct WaveformLevels: Equatable, Sendable {
    public private(set) var bars: [Float]

    public init(barCount: Int = 9) {
        self.bars = Array(repeating: 0.14, count: max(1, barCount))
    }

    public mutating func push(rms: Float) {
        let level = AudioPCM.normalizedLevel(fromRMS: rms)
        if bars.count > 1 {
            bars.removeFirst()
        } else {
            bars.removeAll()
        }
        bars.append(level)
    }

    public mutating func reset() {
        bars = Array(repeating: 0.14, count: bars.count)
    }
}

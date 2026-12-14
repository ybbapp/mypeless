import AVFoundation
import Foundation
import Speech

struct Reply: Encodable {
    let status: String
    var language: String?
    var text: String?
}

@available(macOS 26.0, *)
func recognize() async throws -> Reply {
    let args = CommandLine.arguments
    guard args.count >= 2 else { return Reply(status: "invalidArguments") }
    let probe = args[1] == "probe"
    guard probe || (args[1] == "transcribe" && args.count >= 4) else {
        return Reply(status: "invalidArguments")
    }
    let identifier = probe ? (args.count > 2 ? args[2] : "zh-CN") : args[3]
    let requested = identifier.isEmpty ? Locale.current : Locale(identifier: identifier)
    guard let locale = await DictationTranscriber.supportedLocale(equivalentTo: requested) else {
        return Reply(status: "unsupportedLocale")
    }
    let module = DictationTranscriber(locale: locale, preset: .longDictation)
    let status = await AssetInventory.status(forModules: [module])
    guard !probe, status == .installed || status == .supported || status == .downloading else {
        return Reply(status: String(describing: status), language: locale.identifier)
    }
    let file = try AVAudioFile(forReading: URL(fileURLWithPath: args[2]))
    let data = args.count > 4 ? Data(args[4].utf8) : FileHandle.standardInput.readDataToEndOfFile()
    let words = data.isEmpty ? [] : try JSONDecoder().decode([String].self, from: data)
    if status != .installed, let request = try await AssetInventory.assetInstallationRequest(supporting: [module]) {
        try await request.downloadAndInstall()
    }
    let analyzer = SpeechAnalyzer(modules: [module])
    let context = AnalysisContext()
    context.contextualStrings[.general] = Array(words.prefix(100))
    try await analyzer.setContext(context)
    let results = Task {
        var text = ""
        for try await result in module.results where result.isFinal {
            text += String(result.text.characters)
        }
        return text
    }
    defer { results.cancel() }
    _ = try await analyzer.analyzeSequence(from: file)
    try await analyzer.finalizeAndFinishThroughEndOfInput()
    return Reply(status: "ok", language: locale.identifier, text: try await results.value)
}

let reply: Reply
if #available(macOS 26.0, *) {
    reply = (try? await recognize()) ?? Reply(status: "failed")
} else {
    reply = Reply(status: "unsupportedOS")
}
FileHandle.standardOutput.write(try JSONEncoder().encode(reply))

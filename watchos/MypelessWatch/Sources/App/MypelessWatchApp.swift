import Foundation
import SwiftUI

@main
struct MypelessWatchApp: App {
    @StateObject private var viewModel = WatchViewModel()

    var body: some Scene {
        WindowGroup {
            RootWatchView(viewModel: viewModel)
        }
    }
}

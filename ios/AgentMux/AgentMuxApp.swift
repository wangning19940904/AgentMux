import SwiftUI

@main
struct AgentMuxApp: App {
    @UIApplicationDelegateAdaptor(PhoneDelegate.self) private var delegate

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(delegate.model)
                // agentmux://hub?url=…&fp=… from the camera app or a message.
                .onOpenURL { url in
                    if url.scheme == "agentmux" { delegate.model.useLink(url.absoluteString) }
                }
        }
    }
}

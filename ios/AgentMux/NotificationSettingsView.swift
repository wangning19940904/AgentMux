import SwiftUI
import UIKit

struct NotificationSettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL

    var body: some View {
        Form {
            #if AGENTMUX_PERSONAL_SIGNING
            Text("Personal signing does not support lock screen notifications. Open Messages to check your inbox. Administrators can review requests in Approvals.")
            #else
            Section {
                if model.subscription == nil {
                    Button("Enable notifications") { Task { await model.enablePush() } }
                } else {
                    Button("Send test notification") { Task { await model.testPush() } }
                    Button("Disable notifications", role: .destructive) { Task { await model.disablePush() } }
                }
                if model.pushBusy { ProgressView() }
                if let notice = model.pushNotice { Text(notice).font(.callout).foregroundStyle(.secondary) }
            }
            .disabled(model.pushBusy)
            Button("Open iOS notification settings") {
                if let url = URL(string: UIApplication.openNotificationSettingsURLString) { openURL(url) }
            }
            #endif
        }
        .navigationTitle("Notifications")
        .toolbar { Button("Done") { dismiss() } }
    }
}

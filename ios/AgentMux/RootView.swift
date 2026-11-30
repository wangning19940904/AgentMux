import SwiftUI

struct RootView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        @Bindable var model = model
        Group {
            switch model.screen {
            case .connect:
                NavigationStack { ConnectView() }
            case let .signIn(link):
                NavigationStack { SignInView(link: link) }
            case let .inbox(link, account):
                TabView(selection: $model.tab) {
                    InboxView(link: link, account: account)
                        .id(model.notificationOpens[.messages, default: 0])
                        .tabItem { Label("Messages", systemImage: "bubble.left.and.bubble.right") }.tag(PhoneTab.messages)
                    if account.role == "admin" {
                        NavigationStack { ApprovalsView() }
                            .id(model.notificationOpens[.approvals, default: 0])
                            .tabItem { Label("Approvals", systemImage: "checkmark.shield") }.tag(PhoneTab.approvals)
                        TicketHistoryView(notificationTicketID: model.noticeTicketID)
                            .id(model.notificationOpens[.tickets, default: 0])
                            .tabItem { Label("Tickets", systemImage: "checklist") }.tag(PhoneTab.tickets)
                        NavigationStack { AgentsView() }
                            .tabItem { Label("Agents", systemImage: "terminal") }.tag(PhoneTab.agents)
                    }
                    NavigationStack { DeviceList(admin: account.role == "admin") }
                        .id(model.notificationOpens[.devices, default: 0])
                        .tabItem { Label("Devices", systemImage: "desktopcomputer") }.tag(PhoneTab.devices)
                }
                .id(account.id + link.url.absoluteString)
            }
        }
        .alert("AgentMux", isPresented: Binding(get: { model.error != nil }, set: { if !$0 { model.error = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(model.error ?? "")
        }
    }
}

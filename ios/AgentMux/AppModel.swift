import AgentMuxKit
import AuthenticationServices
import Foundation
import Observation
import UIKit
import UserNotifications

/// What the app shows.
enum Screen: Equatable {
    /// No hub yet: scan or paste its link.
    case connect
    case signIn(HubLink)
    case inbox(HubLink, AccountIdentity)
}

@MainActor
@Observable
final class AppModel {
    private(set) var screen: Screen = .connect
    private(set) var mailbox: MailOverview?
    private(set) var busy = false
    var error: String?
    /// How the hub lets people sign in besides a password, from its auth
    /// session: Google, and a reset link by email.
    private(set) var signInOptions: AuthSession?
    /// A message for the person that is not an error (a reset link sent).
    var notice: String?
    @ObservationIgnored private let webSignIn = WebSignIn()

    private let sessions: SessionStore
    private let defaults: UserDefaults
    private(set) var client: HubClient?
    var tab = PhoneTab.messages
    private(set) var noticeTicketID: String?
    private(set) var notificationOpens: [PhoneTab: Int] = [:]
    @ObservationIgnored private var pendingHub: HubLink?
    @ObservationIgnored private var isSwitchingHub = false
    private(set) var subscription: PhoneSubscription?
    private(set) var pushBusy = false
    var pushNotice: String?
    @ObservationIgnored private var pushPending = false
    @ObservationIgnored private var tokenTimeout: Task<Void, Never>?
    @ObservationIgnored private var registrationTask: Task<Void, Never>?
    @ObservationIgnored private var pushGeneration = UUID()
    @ObservationIgnored private var notificationRoute: (String, String, String?)?
    private static let subscriptionKey = "hub.apns-subscription"
    private static let linkKey = "hub.link"

    init(sessions: SessionStore = KeychainSessionStore(), defaults: UserDefaults = .standard) {
        self.sessions = sessions
        self.defaults = defaults
        if let record = defaults.data(forKey: Self.subscriptionKey) {
            subscription = try? JSONDecoder().decode(PhoneSubscription.self, from: record)
        }
        if let data = defaults.data(forKey: Self.linkKey),
           let link = try? JSONDecoder().decode(HubLink.self, from: data) {
            connect(link)
        }
    }

    /// A link from the QR scanner, a deep link or the paste field.
    func useLink(_ text: String) {
        do {
            let link = try HubLink.parse(text)
            pendingHub = link
            switchHubWhenReady()
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func switchHubWhenReady() {
        guard !isSwitchingHub, !busy, let link = pendingHub else { return }
        pendingHub = nil
        guard link != client?.link else { return }
        isSwitchingHub = true
        Task {
            await leaveCurrentHub()
            do {
                defaults.set(try JSONEncoder().encode(link), forKey: Self.linkKey)
                connect(link)
            } catch { self.error = error.localizedDescription }
            isSwitchingHub = false
            switchHubWhenReady()
        }
    }

    func signIn(login: String, password: String) {
        perform { client in
            let account = try await client.signIn(login: login.trimmingCharacters(in: .whitespaces), password: password)
            try await self.showInbox(client, account)
        }
    }

    /// Signs in with Google: the hub's Google page runs in the system's
    /// authentication browser with this app's challenge, and the app then
    /// collects the session with the verifier.
    func signInWithGoogle() {
        guard let start = signInOptions?.googleStartUrl, var components = URLComponents(string: start) else { return }
        let pkce = HubClient.newPKCE()
        components.queryItems = (components.queryItems ?? []) + [
            URLQueryItem(name: "app_challenge", value: pkce.challenge),
            URLQueryItem(name: "app_return", value: "agentmux"),
        ]
        guard let url = components.url else { return }
        perform { client in
            let callback: URL
            do {
                callback = try await self.webSignIn.start(url)
            } catch let failure as ASWebAuthenticationSessionError where failure.code == .canceledLogin {
                return
            }
            let items = URLComponents(url: callback, resolvingAgainstBaseURL: false)?.queryItems ?? []
            let status = items.first { $0.name == "status" }?.value ?? "ok"
            let message = items.first { $0.name == "message" }?.value
            switch status {
            case "pending":
                self.notice = message ?? "Your account is waiting for an administrator's approval."
                return
            case "error":
                throw HubError.forbidden(message ?? "Google sign-in did not finish.")
            default:
                break
            }
            // The hub may take a moment to record the sign-in.
            for _ in 0..<10 {
                if let account = try await client.googleExchange(verifier: pkce.verifier) {
                    try await self.showInbox(client, account)
                    return
                }
                try await Task.sleep(for: .seconds(1))
            }
            throw HubError.http(202, "Google sign-in did not reach the hub. Try again.")
        }
    }

    /// Asks the hub to email a reset link.
    func forgotPassword(login: String) {
        perform { client in
            self.notice = try await client.forgotPassword(login: login.trimmingCharacters(in: .whitespaces))
        }
    }

    /// Changes the signed-in account's password; `done` runs once it has.
    func changePassword(current: String, new: String, done: @escaping @MainActor () -> Void) {
        perform { client in
            try await client.changePassword(current: current, new: new)
            self.notice = "Password changed. Your other sessions were signed out."
            done()
        }
    }

    func refresh() async {
        guard let client, case .inbox = screen else { return }
        await run { self.mailbox = try await client.mailbox() }
    }

    func signOut() {
        perform { client in
            await self.disconnectPush(client)
            await client.signOut()
            self.tab = .messages
            self.mailbox = nil
            self.screen = .signIn(client.link)
        }
    }

    func forgetHub() {
        guard !busy else { return }
        Task {
            await leaveCurrentHub()
            defaults.removeObject(forKey: Self.linkKey)
            screen = .connect
        }
    }

    func messages(with peer: String) async throws -> [MailMessage] {
        guard let client else { return [] }
        return try await client.messages(with: peer)
    }

    func send(_ text: String, to peer: String) async throws {
        guard let client else { return }
        try await client.send(text: text, to: peer)
    }

    /// Reports a failure from a view's own call the way the model's are.
    func report(_ error: Error) {
        if case HubError.unauthorized = error, let client {
            clearPush()
            mailbox = nil
            screen = .signIn(client.link)
        }
        self.error = error.localizedDescription
    }

    private func leaveCurrentHub() async {
        busy = true
        defer { busy = false }
        if let client, sessions.sessionToken != nil {
            await disconnectPush(client)
            await client.signOut()
        } else { clearPush() }
        sessions.sessionToken = nil
        client = nil
        mailbox = nil
        tab = .messages
    }

    func enablePush(requestPermission: Bool = true) async {
        guard case let .inbox(link, account) = screen else { return }
        let generation = pushGeneration
        pushNotice = nil
        pushBusy = true
        do {
            let center = UNUserNotificationCenter.current()
            var status = await center.notificationSettings().authorizationStatus
            if status == .notDetermined && requestPermission {
                _ = try await center.requestAuthorization(options: [.alert, .badge, .sound])
                status = await center.notificationSettings().authorizationStatus
            }
            guard status == .authorized || status == .provisional || status == .ephemeral else {
                pushBusy = false
                pushNotice = String(localized: "Allow notifications in iOS Settings.")
                return
            }
            guard generation == pushGeneration, screen == .inbox(link, account) else { return }
            pushPending = true
            tokenTimeout?.cancel()
            tokenTimeout = Task {
                do { try await Task.sleep(for: .seconds(30)) } catch { return }
                guard pushPending, generation == pushGeneration else { return }
                pushNotice = String(localized: "Apple Push Notification service has not responded. Check the connection and try again.")
                pushBusy = false
            }
            UIApplication.shared.registerForRemoteNotifications()
        } catch { pushFailure(error) }
    }

    func receivedPushToken(_ token: String) {
        guard let client, case let .inbox(link, account) = screen, pushPending || subscription != nil else { return }
        tokenTimeout?.cancel()
        let generation = pushGeneration
        let previous = registrationTask
        registrationTask = Task {
            await previous?.value
            guard generation == pushGeneration else { return }
            defer { if generation == pushGeneration { pushBusy = false; pushPending = false } }
            do {
                let language = Bundle.main.preferredLocalizations.first ?? "en"
                let id = try await client.registerPush(token: token, environment: APNsProfile.environment, label: UIDevice.current.model,
                                                       lang: language.hasPrefix("zh") ? "zh" : "en", admin: account.role == "admin")
                guard generation == pushGeneration, self.client === client, case let .inbox(_, current) = screen, current.id == account.id else {
                    try? await client.removePush(id: id)
                    return
                }
                let previous = subscription
                let record = PhoneSubscription(id: id, hub: link, accountID: account.id)
                defaults.set(try JSONEncoder().encode(record), forKey: Self.subscriptionKey)
                subscription = record
                pushNotice = nil
                if let previous, previous.id != id { try? await client.removePush(id: previous.id) }
            } catch { if generation == pushGeneration { pushFailure(error) } }
        }
    }

    func pushFailure(_ error: Error) {
        tokenTimeout?.cancel()
        pushBusy = false
        pushPending = false
        pushNotice = error.localizedDescription
    }

    func disablePush() async {
        guard let client else { return }
        pushBusy = true
        defer { pushBusy = false }
        do {
            if let subscription { try await client.removePush(id: subscription.id) }
            clearPush()
        } catch { pushFailure(error) }
    }

    func testPush() async {
        guard let client, let subscription else { return }
        pushBusy = true
        defer { pushBusy = false }
        do {
            try await client.testPush(id: subscription.id)
            pushNotice = String(localized: "Test notification sent.")
        } catch { pushFailure(error) }
    }

    func recognizes(subscriptionID: String?) -> Bool {
        guard let subscriptionID, subscription?.id == subscriptionID else { return false }
        return subscription?.hub == client?.link
    }

    func openNotification(kind: String?, subscriptionID: String?, tag: String?) {
        guard let kind, let subscriptionID, recognizes(subscriptionID: subscriptionID) else { return }
        guard case let .inbox(_, account) = screen else { notificationRoute = (kind, subscriptionID, tag); return }
        switch kind {
        case "waiting" where account.role == "admin": tab = .approvals
        case "machines" where account.role == "admin": tab = .devices
        case "tickets" where account.role == "admin":
            noticeTicketID = tag.flatMap { $0.hasPrefix("ticket:") && $0.count > 7 ? String($0.dropFirst(7)) : nil }
            tab = .tickets
        case "messages": tab = .messages; Task { await refresh() }
        default: return
        }
        notificationOpens[tab, default: 0] += 1
    }

    private func disconnectPush(_ client: HubClient) async {
        let pending = registrationTask
        let id = subscription?.id
        clearPush()
        await pending?.value
        if let id { try? await client.removePush(id: id) }
    }

    private func clearPush() {
        pushGeneration = UUID()
        tokenTimeout?.cancel()
        tokenTimeout = nil
        registrationTask = nil
        subscription = nil
        pushPending = false
        pushBusy = false
        pushNotice = nil
        notificationRoute = nil
        noticeTicketID = nil
        defaults.removeObject(forKey: Self.subscriptionKey)
        UIApplication.shared.unregisterForRemoteNotifications()
        UNUserNotificationCenter.current().removeAllDeliveredNotifications()
    }

    // MARK: -

    private func connect(_ link: HubLink) {
        let phone = UIDevice.current
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "1"
        let client = HubClient(link: link, sessions: sessions, userAgent: "AgentMux-iOS/\(version) (\(phone.model); \(phone.systemName) \(phone.systemVersion))")
        self.client = client
        mailbox = nil
        screen = .signIn(link)
        // Open on the inbox when the stored session is still good.
        signInOptions = nil
        perform(quiet: true) { client in
            let state = try await client.authSession()
            if self.client === client { self.signInOptions = state }
            if state.authenticated == true, let account = state.account {
                try await self.showInbox(client, account)
            } else if self.subscription != nil {
                self.clearPush()
            }
        }
    }

    private func showInbox(_ client: HubClient, _ account: AccountIdentity) async throws {
        guard self.client === client else { return }
        screen = .inbox(client.link, account)
        if let subscription {
            if subscription.hub == client.link && subscription.accountID == account.id {
                await enablePush(requestPermission: false)
            } else { clearPush() }
        }
        if let (kind, id, tag) = notificationRoute {
            notificationRoute = nil
            openNotification(kind: kind, subscriptionID: id, tag: tag)
        }
        let overview = try await client.mailbox()
        if self.client === client { mailbox = overview }
    }

    private func perform(quiet: Bool = false, _ body: @escaping @MainActor (HubClient) async throws -> Void) {
        guard let client else { return }
        Task { await run(quiet: quiet) { try await body(client) } }
    }

    private func run(quiet: Bool = false, _ body: @MainActor () async throws -> Void) async {
        busy = true
        defer { busy = false; switchHubWhenReady() }
        do {
            try await body()
        } catch HubError.unauthorized(let message) {
            clearPush()
            mailbox = nil
            if let client { screen = .signIn(client.link) }
            if !quiet { error = message }
        } catch {
            self.error = error.localizedDescription
        }
    }
}

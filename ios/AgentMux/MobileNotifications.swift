import AgentMuxKit
import SwiftUI
import UIKit
import UserNotifications

struct PhoneSubscription: Codable, Equatable {
    let id: String
    let hub: HubLink
    let accountID: String
}

enum PhoneTab { case messages, devices, agents, approvals, tickets }

@MainActor
final class PhoneDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    let model = AppModel()

    func application(_ application: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        model.receivedPushToken(token.map { String(format: "%02x", $0) }.joined())
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        model.pushFailure(error)
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        let id = notification.request.content.userInfo["subscription_id"] as? String
        return await model.recognizes(subscriptionID: id) ? [.banner, .sound, .list] : []
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let payload = response.notification.request.content.userInfo
        let kind = payload["kind"] as? String
        let id = payload["subscription_id"] as? String
        let tag = payload["tag"] as? String
        await model.openNotification(kind: kind, subscriptionID: id, tag: tag)
    }
}

enum APNsProfile {
    // A development-signed Release build uses the sandbox too. Read the profile
    // used to sign the app. App Store installs have no embedded profile.
    static var environment: String {
        #if targetEnvironment(simulator)
        return "sandbox"
        #else
        guard let profile = Bundle.main.url(forResource: "embedded", withExtension: "mobileprovision"),
              let bytes = try? Data(contentsOf: profile),
              let start = bytes.range(of: Data("<plist".utf8)),
              let end = bytes.range(of: Data("</plist>".utf8), in: start.lowerBound..<bytes.endIndex),
              let plist = try? PropertyListSerialization.propertyList(from: bytes[start.lowerBound..<end.upperBound], format: nil) as? [String: Any],
              let entitlements = plist["Entitlements"] as? [String: Any] else { return "production" }
        return entitlements["aps-environment"] as? String == "development" ? "sandbox" : "production"
        #endif
    }
}

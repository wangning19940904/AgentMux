# AgentMux for iPhone and iPad

A SwiftUI client for an AgentMux hub, for iOS and iPadOS 17 or later. It
reaches the hub on its device port (`[hub] addr`, usually behind the relay),
which serves the API to phones when the hub has `[hub] client_api = true`. It
connects the same way as the [Android app](../android/README.md).

## How it connects

1. A signed-in person opens **Devices → Connect a phone** in the Console to display the hub link from
   `GET /api/v1/hub/client-link`:
   `agentmux://hub?url=<hub address>&fp=<certificate SHA-256>`.
2. The app scans it as a QR code (VisionKit), opens it from the Camera app
   or Messages (the `agentmux` URL scheme), or takes it pasted. Only
   `https://` hub addresses are accepted.
3. Every connection is checked against `fp`: the hub's certificate is
   self-signed, so the app trusts exactly that certificate, as paired
   machines do (`PinnedTrust.swift`). A link without `fp` falls back to the
   system's trust evaluation.
4. The person signs in with their AgentMux account. The session goes into
   the Keychain (this device only, never in backups) and is sent as the
   `agentmux_console` cookie with the `X-AgentMux-Console: 1` header. The
   shared cookie jar is not used.

On iPad the inbox and the open conversation sit side by side; on iPhone the
conversation is pushed. A conversation shows its messages and lets the person
write back.

**Devices** shows the hub’s machines for an administrator or the member’s own
paired machines, plus signed-in phones. Administrators can also open **Agents**
to browse agents by machine, search sessions and read their transcripts.
**Approvals** lists pending requests on the hub and connected machines. Open a
request to inspect its command, directory and reason, allow once, decline, or
answer its questions. Session-wide approval asks for confirmation and is only
available for eligible requests. Use the local Console for secret input.

## Native notifications

Sign the application with a provisioning profile that includes Push Notifications
for its bundle ID. Configure APNs on the hub for that same bundle ID. The app
uses the sandbox for development signatures and production for distribution
signatures. Apple’s [registration guide](https://developer.apple.com/documentation/usernotifications/registering-your-app-with-apns)
describes the App ID and signing setup.

In **Messages → Account → Notifications**, choose **Enable notifications** and
allow iOS alerts. **Send test notification** checks the hub-to-APNs path; check
the alert on the signed-in phone. Tap a waiting notification to open pending
approvals. Tap a ticket alert to see the affected ticket or grouped task history.
Administrators can also receive machine changes, and any account can
receive its own mailbox alerts. Disabling notifications or signing out removes
the subscription. Sign in again to renew an expired account session.

## Layout

| Part | Where |
| --- | --- |
| Link, pinning, Keychain session, API client | `AgentMuxKit/` (a Swift package, tested with `swift test`) |
| App, screens, QR scanner | `AgentMux/` |
| URL scheme | `AgentMux-Info.plist` |
| Chinese strings | `AgentMux/Localizable.xcstrings` |

The project uses folder-synchronized groups, so a new file in `AgentMux/` is
part of the app without editing the project.

## Build and test

```bash
cd ios/AgentMuxKit && swift test          # runs on the Mac, no simulator needed
cd ios && xcodebuild -project AgentMux.xcodeproj -scheme AgentMux \
  -destination 'platform=iOS Simulator,name=iPhone 17' build
```

Building the app needs the iOS platform installed in Xcode (Settings →
Components, or `xcodebuild -downloadPlatform iOS`). To run it on your own
iPhone or iPad, open `AgentMux.xcodeproj`, choose your team under Signing &
Capabilities, and run it on the connected device.

### Install with a free personal Apple account

If you already have the personal IPA, start with step 1. To build it yourself,
run this from the repository root on a Mac with Xcode 16 or later and its iOS SDK:

```bash
ios/scripts/build-personal-ipa.sh ~/Downloads/AgentMux-personal.ipa
```

1. Run AltServer on your Mac. Connect and unlock your iPhone, then trust the Mac.
2. Hold **Option** while clicking the AltServer menu bar icon. Choose
   **Sideload .ipa…**, select the phone and IPA, and sign with your Apple account.
3. On the phone, trust your account under **Settings → General → VPN & Device
   Management** and enable **Settings → Privacy & Security → Developer Mode**.
   After restarting and confirming, open AgentMux and scan the hub QR code.

Repeat the AltServer installation before the free signature expires in seven
days. The personal build supports checking messages and approvals in the app.
Remote push notifications require a build signed with the APNs capability.
See the [AltServer instructions](https://faq.altstore.io/release-notes/altserver).

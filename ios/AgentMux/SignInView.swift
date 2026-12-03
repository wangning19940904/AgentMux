import AgentMuxKit
import SwiftUI

struct SignInView: View {
    @Environment(AppModel.self) private var model
    let link: HubLink
    @State private var login = ""
    @State private var password = ""
    @State private var forgetting = false

    var body: some View {
        Form {
            Section {
                LabeledContent("Hub", value: link.url.absoluteString)
                if let fingerprint = link.fingerprint {
                    LabeledContent("Certificate pinned", value: String(fingerprint.prefix(16)) + "…")
                        .font(.footnote)
                }
            }
            Section {
                TextField("Email or login name", text: $login)
                    .textContentType(.username)
                    .keyboardType(.emailAddress)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                SecureField("Password", text: $password)
                    .textContentType(.password)
                    .onSubmit(signIn)
            } footer: {
                if model.signInOptions?.passwordReset == true {
                    Button("Forgot password?") { forgetting = true }
                        .font(.footnote)
                }
            }
            Section {
                Button("Sign in", action: signIn)
                    .disabled(model.busy || login.trimmingCharacters(in: .whitespaces).isEmpty || password.isEmpty)
                if model.busy { ProgressView() }
            }
            if model.signInOptions?.googleStartUrl != nil {
                Section {
                    Button {
                        model.signInWithGoogle()
                    } label: {
                        Label("Continue with Google", systemImage: "globe")
                    }
                    .disabled(model.busy)
                }
            }
            if let notice = model.notice {
                Section { Text(notice).font(.footnote) }
            }
            Section {
                Button("Use another hub", role: .destructive) { model.forgetHub() }
            }
        }
        .navigationTitle("Sign in")
        .sheet(isPresented: $forgetting) {
            ForgotPasswordView(login: login)
        }
    }

    private func signIn() {
        model.notice = nil
        model.signIn(login: login, password: password)
    }
}

/// Asks the hub to email a reset link to the account's confirmed address.
struct ForgotPasswordView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State var login: String

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Email or login name", text: $login)
                        .keyboardType(.emailAddress)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                } footer: {
                    Text("If the account has a confirmed email address, a link to choose a new password is sent there. It works for an hour.")
                }
                Section {
                    Button("Send reset link") { model.forgotPassword(login: login) }
                        .disabled(model.busy || login.trimmingCharacters(in: .whitespaces).isEmpty)
                }
                if let notice = model.notice {
                    Section { Text(notice).font(.footnote) }
                }
            }
            .navigationTitle("Reset password")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Done") { dismiss() } }
            }
        }
    }
}

/// Changes the signed-in account's password. An account that signs in only
/// with Google leaves the current password empty to set its first one.
struct ChangePasswordView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var current = ""
    @State private var new = ""
    @State private var confirm = ""

    private var problem: String? {
        if new.isEmpty { return nil }
        if new.count < 10 { return "A password must be at least 10 characters." }
        if !confirm.isEmpty && confirm != new { return "The two passwords differ." }
        return nil
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    SecureField("Current password", text: $current)
                        .textContentType(.password)
                } footer: {
                    Text("Leave it empty if this account signs in only with Google.")
                }
                Section {
                    SecureField("New password", text: $new).textContentType(.newPassword)
                    SecureField("Repeat password", text: $confirm).textContentType(.newPassword)
                } footer: {
                    if let problem { Text(problem) }
                }
                Section {
                    Button("Change password") {
                        model.changePassword(current: current, new: new) { dismiss() }
                    }
                    .disabled(model.busy || new.count < 10 || confirm != new)
                }
            }
            .navigationTitle("Change password")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
            }
        }
    }
}

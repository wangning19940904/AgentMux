import AgentMuxKit
import SwiftUI

struct ApprovalsView: View {
    @State private var revision = 0
    var body: some View {
        HubList(revision: revision, interval: .seconds(10)) { try await $0.approvals() } rows: { groups in
            if groups.allSatisfy({ $0.failure == nil && $0.items.isEmpty }) {
                Text("No pending requests").foregroundStyle(.secondary)
            }
            ForEach(groups) { group in
                MachineSection(result: group, matches: { _ in true }) { item in
                    NavigationLink {
                        ApprovalDetail(machine: group.id, machineName: group.name, item: item) { revision += 1 }
                    } label: {
                        VStack(alignment: .leading, spacing: 4) {
                            Text(item.request.title ?? item.request.kind)
                            if let preview = item.request.command ?? item.request.description {
                                Text(preview).font(.caption).foregroundStyle(.secondary).lineLimit(2)
                            }
                        }
                    }
                }
            }
        }
        .navigationTitle("Approvals")
    }
}

private struct ApprovalDetail: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let machine: String
    let machineName: String
    let item: Interaction
    let answered: () -> Void
    @State private var answers: [String: String] = [:]
    @State private var busy = false
    @State private var completed = false
    @State private var confirmSession = false

    private var questions: [Question] { item.request.questions ?? [] }
    private var needsLocalInput: Bool { questions.contains { $0.secret == true } }

    var body: some View {
        Form {
            Section {
                LabeledContent("Machine", value: machineName)
                if let title = item.request.title { Text(title).font(.headline) }
                if item.request.highRisk == true { Label("High risk", systemImage: "exclamationmark.triangle").foregroundStyle(.red) }
                if let description = item.request.description { Text(description) }
                if let command = item.request.command { Text(command).font(.body.monospaced()).textSelection(.enabled) }
                if let dir = item.request.cwd { LabeledContent("Directory", value: dir) }
                if let reason = item.request.reason { Text(reason) }
                if let expires = item.expiresAt { LabeledContent("Expires", value: expires.formatted()) }
            }
            ForEach(needsLocalInput ? [] : questions) { question in
                Section {
                    if let options = question.options, !options.isEmpty {
                        ForEach(options, id: \.label) { option in
                            Button {
                                answers[question.id] = option.label
                            } label: {
                                HStack {
                                    VStack(alignment: .leading) {
                                        Text(option.label)
                                        if let detail = option.description { Text(detail).font(.caption).foregroundStyle(.secondary) }
                                    }
                                    Spacer()
                                    if answers[question.id] == option.label { Image(systemName: "checkmark") }
                                }
                            }
                        }
                    }
                    if question.options?.isEmpty != false || question.other == true {
                        let answer = Binding(get: { answers[question.id] ?? "" }, set: { answers[question.id] = $0 })
                        TextField("Answer", text: answer, axis: .vertical)
                    }
                } header: { Text(question.question) }
            }
            Section {
                if needsLocalInput {
                    Label("Enter the secret in the local Console.", systemImage: "lock")
                } else if item.request.kind == "user_input" {
                    Button("Send answers") { submit("") }
                        .disabled(questions.isEmpty || questions.contains { answers[$0.id]?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty != false })
                } else if item.request.supportsApproval {
                    Button("Allow once") { submit("accept") }
                    if item.request.highRisk != true {
                        Button("Allow for session") { confirmSession = true }
                    }
                    Button("Decline", role: .destructive) { submit("decline") }
                } else {
                    Text("Open the Console to review this request type.")
                    Button("Decline", role: .destructive) { submit("decline") }
                }
                if busy { ProgressView() }
            }
        }
        .disabled(busy || completed)
        .navigationTitle("Request")
        .confirmationDialog("Allow for this session?", isPresented: $confirmSession) {
            Button("Allow for session") { submit("acceptForSession") }
            Button("Cancel", role: .cancel) {}
        }
    }

    private func submit(_ decision: String) {
        guard let client = model.client, !busy, !completed else { return }
        busy = true
        Task {
            defer { busy = false }
            do {
                try await client.respond(machine: machine, interaction: item, decision: decision, answers: answers.mapValues { [$0] })
                completed = true
                answered()
                dismiss()
            } catch {
                model.report(error)
                if case HubError.http(409, _) = error { completed = true; answered(); dismiss() }
            }
        }
    }
}

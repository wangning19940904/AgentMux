import AgentMuxKit
import SwiftUI

/// Reloads when the view becomes active and lets a person retry or pull to refresh.
struct HubList<Value, Rows: View>: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var data: Value?
    @State private var error: String?
    @State private var requestID: UUID?
    var revision = 0
    var interval: Duration = .seconds(20)
    let load: (HubClient) async throws -> Value
    @ViewBuilder var rows: (Value) -> Rows

    private struct RefreshKey: Equatable { let phase: ScenePhase; let revision: Int }

    var body: some View {
        List {
            if let error {
                Section {
                    Text(error).foregroundStyle(.secondary)
                    Button("Retry") { Task { await refresh() } }
                }
            }
            if let data {
                rows(data)
            } else if error == nil {
                ProgressView().frame(maxWidth: .infinity)
            }
        }
        .refreshable { await refresh() }
        .task(id: RefreshKey(phase: phase, revision: revision)) {
            guard phase == .active else { return }
            while !Task.isCancelled {
                await refresh()
                do { try await Task.sleep(for: interval) } catch { return }
            }
        }
    }

    @MainActor private func refresh() async {
        guard let client = model.client else { return }
        let id = UUID()
        requestID = id
        do {
            let result = try await load(client)
            guard id == requestID, !Task.isCancelled, model.client === client else { return }
            error = nil
            data = result
        } catch {
            guard id == requestID, !Task.isCancelled, model.client === client else { return }
            if case HubError.unauthorized = error { model.report(error) }
            self.error = error.localizedDescription
        }
    }
}

struct DeviceList: View {
    let admin: Bool

    private struct Devices { let machines: [Machine]; let phones: [Phone] }

    var body: some View {
        HubList { hub in
            async let machines = hub.machines(admin: admin)
            async let phones = hub.phones()
            return try await Devices(machines: machines, phones: phones)
        } rows: { devices in
            Section("Computers and servers") {
                if devices.machines.isEmpty { Text("No machines").foregroundStyle(.secondary) }
                ForEach(devices.machines) { machine in
                    VStack(alignment: .leading) {
                        Text(machine.shownName)
                        Text([machine.hubRole, machine.version].compactMap { $0 }.joined(separator: " · ")).font(.caption)
                        Text(machine.online ? "Online" : "Offline").font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            Section("Phones") {
                if devices.phones.isEmpty { Text("No phones").foregroundStyle(.secondary) }
                ForEach(devices.phones) { phone in
                    VStack(alignment: .leading) {
                        Text(phone.name ?? phone.platform)
                        Text([phone.os, phone.accountName].compactMap { $0 }.joined(separator: " · ")).font(.caption)
                        if phone.current == true { Text("This device").font(.caption).foregroundStyle(.secondary) }
                    }
                }
            }
        }
        .navigationTitle("Devices")
    }
}

struct MachineSection<Item, Row: View>: View where Item: Decodable & Identifiable & Sendable {
    let result: MachineItems<Item>
    let matches: (Item) -> Bool
    @ViewBuilder let row: (Item) -> Row

    var body: some View {
        let items = result.items.filter(matches)
        if !items.isEmpty || result.failure != nil {
            Section(result.name) {
                if let error = result.failure { Label(error, systemImage: "exclamationmark.circle").foregroundStyle(.secondary) }
                if let date = result.reportedAt { Text("Last reported \(date.formatted())").font(.caption).foregroundStyle(.secondary) }
                ForEach(items) { item in row(item) }
            }
        }
    }
}

struct AgentsView: View {
    @State private var showSessions = false
    @State private var search = ""

    var body: some View {
        VStack(spacing: 0) {
            Picker("View", selection: $showSessions) {
                Text("Agents").tag(false)
                Text("Sessions").tag(true)
            }
            .pickerStyle(.segmented)
            .padding(.horizontal)
            if showSessions {
                HubList { try await $0.agentSessions() } rows: { groups in
                    let match: (AgentSession) -> Bool = { filter([$0.shownTitle, $0.agentName, $0.providerId]) }
                    ForEach(groups) { group in
                        MachineSection(result: group, matches: match) { session in
                            NavigationLink {
                                TranscriptView(machine: group.id, session: session)
                            } label: {
                                VStack(alignment: .leading) {
                                    Text(session.shownTitle)
                                    Text([session.agentName, session.providerId, session.runStatus].compactMap { $0 }.joined(separator: " · "))
                                        .font(.caption).foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                    if groups.allSatisfy({ $0.failure == nil && !$0.items.contains(where: match) }) { Text("No sessions").foregroundStyle(.secondary) }
                }
            } else {
                HubList { try await $0.agents() } rows: { groups in
                    let match: (FleetAgent) -> Bool = { filter([$0.name, $0.runtimeId, $0.workDir]) }
                    ForEach(groups) { group in
                        MachineSection(result: group, matches: match) { agent in
                            NavigationLink {
                                List {
                                    LabeledContent("Machine", value: group.name)
                                    if let runtime = agent.runtimeId { LabeledContent("Runtime", value: runtime) }
                                    if let model = agent.defaultModel { LabeledContent("Model", value: model) }
                                    if let dir = agent.workDir { LabeledContent("Directory", value: dir) }
                                    LabeledContent("Status") { Text(agent.enabled ? "Enabled" : "Disabled") }
                                }
                                .navigationTitle(agent.name)
                            } label: {
                                VStack(alignment: .leading) {
                                    Text(agent.name)
                                    if let runtime = agent.runtimeId { Text(runtime).font(.caption).foregroundStyle(.secondary) }
                                }
                            }
                        }
                    }
                    if groups.allSatisfy({ $0.failure == nil && !$0.items.contains(where: match) }) { Text("No agents").foregroundStyle(.secondary) }
                }
            }
        }
        .searchable(text: $search)
        .navigationTitle("Agents")
    }

    private func filter(_ fields: [String?]) -> Bool {
        search.isEmpty || fields.compactMap { $0 }.contains { $0.localizedCaseInsensitiveContains(search) }
    }
}

private struct TranscriptView: View {
    let machine: String
    let session: AgentSession

    var body: some View {
        HubList(interval: .seconds(6)) { try await $0.transcript(machine: machine, session: session) } rows: { messages in
            if messages.isEmpty { Text("No messages").foregroundStyle(.secondary) }
            ForEach(Array(messages.enumerated()), id: \.offset) { _, message in
                VStack(alignment: .leading, spacing: 6) {
                    Text([message.role, message.toolName].compactMap { $0 }.joined(separator: " · "))
                        .font(.caption.bold()).foregroundStyle(.secondary)
                    if let text = message.content, !text.isEmpty { Text(text).textSelection(.enabled) }
                    if let input = message.toolInput, !input.isEmpty { Text(input).font(.body.monospaced()).textSelection(.enabled) }
                    if let output = message.toolOutput, !output.isEmpty { Text(output).font(.body.monospaced()).textSelection(.enabled) }
                }
            }
        }
        .navigationTitle(session.shownTitle)
        .navigationBarTitleDisplayMode(.inline)
    }
}

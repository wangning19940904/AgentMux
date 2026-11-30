import Foundation

public struct Machine: Decodable, Identifiable, Sendable {
    public let id: String
    public let name: String?
    public let hostname: String?
    public let version: String?
    public let hubRole: String?
    public let online: Bool
    public var shownName: String { [name, hostname, id].compactMap { $0 }.first { !$0.isEmpty } ?? id }
}

public struct Phone: Decodable, Identifiable, Sendable {
    public let id: String
    public let platform: String
    public let name: String?
    public let os: String?
    public let accountName: String?
    public let active: Bool
    public let current: Bool?
}

public struct FleetAgent: Decodable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let runtimeId: String?
    public let workDir: String?
    public let defaultModel: String?
    public let enabled: Bool
}

public struct AgentSession: Decodable, Identifiable, Sendable {
    public let providerId: String
    public let surface: String
    public let sessionId: String
    public let title: String?
    public let summary: String?
    public let projectDir: String?
    public let sourcePath: String?
    public let conversationId: String?
    public let agentName: String?
    public let runStatus: String?

    public var id: [String] { [providerId, surface, sessionId, sourcePath ?? "", projectDir ?? "", conversationId ?? ""] }
    public var shownTitle: String { [title, summary, sessionId].compactMap { $0 }.first { !$0.isEmpty } ?? sessionId }
}

public struct TranscriptMessage: Decodable, Sendable {
    public let role: String
    public let content: String?
    public let toolName: String?
    public let toolInput: String?
    public let toolOutput: String?
    public let timestamp: String?
}

public struct Interaction: Decodable, Identifiable, Sendable {
    public let id: String
    public let taskId: String?
    public let nonce: String
    public let request: InteractionRequest
    public let expiresAt: Date?
}

public struct InteractionRequest: Decodable, Sendable {
    public var supportsApproval: Bool {
        ["command_approval", "file_change_approval", "permission_approval"].contains(kind)
    }
    public let kind: String
    public let title: String?
    public let description: String?
    public let command: String?
    public let cwd: String?
    public let reason: String?
    public let highRisk: Bool?
    public let questions: [Question]?
}

public struct Question: Decodable, Identifiable, Sendable {
    public let id: String
    public let header: String?
    public let question: String
    public let secret: Bool?
    public let other: Bool?
    public let options: [Option]?

    public struct Option: Decodable, Sendable {
        public let label: String
        public let description: String?
    }
}

struct MachineList: Decodable { let machines: [Machine]? }
struct PairedList: Decodable { let devices: [Machine]? }
struct PhoneList: Decodable { let phones: [Phone]? }

public struct MachineItems<Item: Decodable & Sendable>: Decodable, Identifiable, Sendable {
    public var id: String { target.id }
    public var name: String { target.name }
    public var items: [Item] { reply?.items ?? [] }
    public var failure: String? { reply?.error ?? (reply == nil ? "Missing response" : nil) }
    public var reportedAt: Date? { reply?.reportedAt }

    private struct Target: Decodable, Sendable { let id: String; let name: String }
    private let target: Target
    private let responses: [Reply]
    private var reply: Reply? { responses.first { $0.key == "data" } }

    private struct Reply: Decodable, Sendable {
        let key: String
        let items: [Item]
        let error: String?
        let reportedAt: Date?

        private enum CodingKeys: String, CodingKey { case key, ok, status, data, error, reportedAt }

        init(from decoder: Decoder) throws {
            let fields = try decoder.container(keyedBy: CodingKeys.self)
            key = try fields.decode(String.self, forKey: .key)
            reportedAt = try fields.decodeIfPresent(Date.self, forKey: .reportedAt)
            if try fields.decode(Bool.self, forKey: .ok) {
                items = try fields.decodeIfPresent([Item].self, forKey: .data) ?? []
                error = nil
            } else {
                let status = try fields.decode(Int.self, forKey: .status)
                error = try fields.decodeIfPresent(String.self, forKey: .error) ?? "HTTP \(status)"
                items = []
            }
        }
    }
}

private struct FleetBatch<Item: Decodable & Sendable>: Decodable {
    let targets: [MachineItems<Item>]
}

private struct FleetCall<Body: Encodable>: Encodable {
    let target_ids: [String]
    let requests: [Operation]
    struct Operation: Encodable {
        let key = "data"
        let path: String
        let method: String
        let body: Body?
    }
}

private struct Decision: Encodable {
    let interaction_id: String
    let task_id: String?
    let nonce: String
    let decision: String
    let answers: [String: [String]]
}

private struct ActionBatch: Decodable {
    struct Target: Decodable {
        struct Reply: Decodable { let ok: Bool; let status: Int; let error: String? }
        let responses: [Reply]
    }
    let targets: [Target]
}

extension HubClient {
    public func machines(admin: Bool) async throws -> [Machine] {
        if admin {
            let result: MachineList = try await send(request("/api/v1/fleet"))
            return result.machines ?? []
        }
        let result: PairedList = try await send(request("/api/v1/devices"))
        return result.devices ?? []
    }

    public func phones() async throws -> [Phone] {
        let result: PhoneList = try await send(request("/api/v1/devices/phones"))
        return result.phones ?? []
    }

    public func agents() async throws -> [MachineItems<FleetAgent>] {
        try await fleetQuery("/api/v1/agent-instances")
    }

    public func agentSessions() async throws -> [MachineItems<AgentSession>] {
        try await fleetQuery("/api/v1/sessions")
    }

    public func transcript(machine: String, session: AgentSession) async throws -> [TranscriptMessage] {
        var query = URLComponents()
        query.queryItems = [
            URLQueryItem(name: "provider", value: session.providerId),
            URLQueryItem(name: "surface", value: session.surface),
            URLQueryItem(name: "session_id", value: session.sessionId),
            URLQueryItem(name: "source_path", value: session.sourcePath ?? ""),
            URLQueryItem(name: "project_dir", value: session.projectDir ?? ""),
            URLQueryItem(name: "conversation_id", value: session.conversationId ?? "")
        ]
        let encoded = query.percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B") ?? ""
        let targets: [MachineItems<TranscriptMessage>] = try await fleetQuery("/api/v1/sessions/messages?" + encoded, target: machine)
        guard let result = targets.first(where: { $0.id == machine }) else { throw HubError.http(502, "Missing machine response") }
        if let error = result.failure { throw HubError.http(502, error) }
        return result.items
    }

    public func approvals() async throws -> [MachineItems<Interaction>] {
        try await fleetQuery("/api/v1/channel-interactions?pending=true")
    }

    public func respond(machine: String, interaction: Interaction, decision: String, answers: [String: [String]] = [:]) async throws {
        let action = Decision(interaction_id: interaction.id, task_id: interaction.taskId, nonce: interaction.nonce, decision: decision, answers: answers)
        let result: ActionBatch = try await post("/api/v1/remote/fleet/execute", FleetCall(target_ids: [machine], requests: [
            .init(path: "/api/v1/channel-interactions/respond", method: "POST", body: action)
        ]))
        guard let response = result.targets.first?.responses.first else { throw HubError.http(502, "Missing machine response") }
        guard response.ok else { throw HubError.http(response.status, response.error ?? "HTTP \(response.status)") }
    }

    private func fleetQuery<Item>(_ path: String, target: String = "all") async throws -> [MachineItems<Item>] {
        let call = FleetCall<String>(target_ids: [target], requests: [.init(path: path, method: "GET", body: nil)])
        let response: FleetBatch<Item> = try await post("/api/v1/remote/fleet/query", call)
        return response.targets
    }
}

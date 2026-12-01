import Foundation

public struct FinishedTask: Decodable, Identifiable, Sendable {
    public let key: String
    public let title: String
    public let superAgentName: String
    public let endedAt: Date
    public let tally: Tally
    public var id: String { key }
    public struct Tally: Decodable, Sendable { public let total: Int; public let failed: Int }
}

public struct WorkTicket: Decodable, Identifiable, Sendable {
    public let id: String
    public let superAgentName: String?
    public let status: String
    public let instructions: String?
    public let output: String?
    public let error: String?
}

private struct TaskPage: Decodable { let tasks: [FinishedTask]? }
private struct TicketWork: Decodable { let tickets: [WorkTicket]? }

extension HubClient {
    public func recentFinishedTasks() async throws -> [FinishedTask] {
        let page: TaskPage = try await send(request("/api/v1/super-agents/work/tasks", query: [.init(name: "limit", value: "50")]))
        return page.tasks ?? []
    }

    public func workTickets(id: String) async throws -> [WorkTicket] {
        let query = [URLQueryItem(name: "id", value: id)]
        let work: TicketWork = try await send(request("/api/v1/super-agents/work/task", query: query))
        return work.tickets ?? []
    }
}

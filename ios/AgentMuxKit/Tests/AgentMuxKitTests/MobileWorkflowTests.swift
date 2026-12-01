#if canImport(Testing)
import AgentMuxKit
import Foundation
import Testing

@Suite(.serialized)
struct MobileWorkflowTests {
    private let hub = HubClient(link: HubLink(url: URL(string: "https://hub.example.org:8766")!, fingerprint: nil),
                                sessions: MemorySessionStore("phone-session"), protocolClasses: [StubHub.self],
                                userAgent: "AgentMux-iOS/0.1.0 (iPhone; iOS 17.0)")

    init() {
        StubHub.replies = []
        StubHub.requests = []
    }

    @Test func devicesUseAccountScopeAndIdentifyThePhone() async throws {
        StubHub.replies = [
            .init(body: #"{"machines":[{"id":"hub","name":"Laptop","online":true,"hub_role":"hub"}]}"#),
            .init(body: #"{"devices":[{"id":"owned","name":"Lab","online":false}]}"#),
            .init(body: #"{"phones":[{"id":"iphone","platform":"ios","active":true,"current":true}]}"#)
        ]
        let admin = try await hub.machines(admin: true)
        let member = try await hub.machines(admin: false)
        let phones = try await hub.phones()
        #expect(admin.first?.hubRole == "hub")
        #expect(member.map(\.id) == ["owned"])
        #expect(phones.first?.current == true)
        #expect(StubHub.requests.compactMap { $0.url?.path } == ["/api/v1/fleet", "/api/v1/devices", "/api/v1/devices/phones"])
        #expect(StubHub.requests.allSatisfy {
            $0.value(forHTTPHeaderField: "User-Agent") == "AgentMux-iOS/0.1.0 (iPhone; iOS 17.0)" &&
            $0.value(forHTTPHeaderField: "Cookie") == "agentmux_console=phone-session"
        })
    }

    @Test func fleetKeepsPartialFailuresAndReadsOneTranscript() async throws {
        StubHub.replies = [
            .init(body: #"{"targets":[{"target":{"id":"desk","name":"Desk"},"responses":[{"key":"data","ok":true,"data":[{"id":"a","name":"Helper","enabled":true}]}]},{"target":{"id":"other","name":"Other"},"responses":[{"key":"data","status":503,"ok":false,"error":"offline","data":{"error":"offline"}}]}]}"#),
            .init(body: #"{"targets":[{"target":{"id":"desk","name":"Desk"},"responses":[{"key":"data","ok":true,"data":[{"provider_id":"codex","surface":"cli","session_id":"s+1","project_dir":"/a & b"}]}]}]}"#),
            .init(body: #"{"targets":[{"target":{"id":"desk","name":"Desk"},"responses":[{"key":"data","ok":true,"data":[{"role":"assistant","content":"hello"}]}]}]}"#)
        ]
        let agents = try await hub.agents()
        #expect(agents.first?.items.first?.name == "Helper")
        #expect(agents.last?.failure == "offline")
        let sessions = try await hub.agentSessions()
        let session = try #require(sessions.first?.items.first)
        let messages = try await hub.transcript(machine: "desk", session: session)
        #expect(messages.first?.content == "hello")
        let data = try body(at: 2)
        #expect(data["target_ids"] as? [String] == ["desk"])
        let op = try #require((data["requests"] as? [[String: Any]])?.first)
        let path = try #require(op["path"] as? String)
        #expect(path.contains("session_id=s%2B1"))
        #expect(path.contains("project_dir=/a%20%26%20b"))
    }

    @Test func approvalsSendExactNonceAndDetectRejectedNestedResult() async throws {
        StubHub.replies = [
            .init(body: #"{"targets":[{"target":{"id":"remote","name":"Remote"},"responses":[{"key":"data","ok":true,"data":[{"id":"r1","nonce":"one-time","task_id":"t","request":{"kind":"user_input","questions":[{"id":"q","question":"Pick","options":[{"label":"A"}]}]}}]}]}]}"#),
            .init(body: #"{"targets":[{"responses":[{"ok":true,"status":200,"data":{"ok":true}}]}]}"#),
            .init(body: #"{"targets":[{"responses":[{"ok":false,"status":409,"error":"already resolved"}]}]}"#)
        ]
        let approvals = try await hub.approvals()
        let item = try #require(approvals.first?.items.first)
        try await hub.respond(machine: "remote", interaction: item, decision: "", answers: ["q": ["A"]])
        let data = try body(at: 1)
        #expect(data["target_ids"] as? [String] == ["remote"])
        let action = try #require((data["requests"] as? [[String: Any]])?.first?["body"] as? [String: Any])
        #expect(action["interaction_id"] as? String == "r1")
        #expect(action["nonce"] as? String == "one-time")
        #expect(action["answers"] as? [String: [String]] == ["q": ["A"]])
        do {
            try await hub.respond(machine: "remote", interaction: item, decision: "decline")
            Issue.record("Duplicate decision unexpectedly succeeded")
        } catch let error as HubError {
            #expect(error == .http(409, "already resolved"))
        }
    }

    @Test func pushUsesEnvironmentRoleAndSubscriptionScopedTestAndRemoval() async throws {
        StubHub.replies = [
            .init(body: #"{"id":"sub"}"#), .init(body: #"{"id":"sub"}"#),
            .init(body: #"{"results":[{"delivered":true}]}"#), .init(body: #"{"ok":true}"#)
        ]
        let id = try await hub.registerPush(token: "aabb", environment: "sandbox", label: "iPad", lang: "zh", admin: true)
        _ = try await hub.registerPush(token: "ccdd", environment: "production", label: "iPad", lang: "en", admin: false)
        try await hub.testPush(id: id)
        try await hub.removePush(id: id)
        let admin = try body(at: 0)
        let member = try body(at: 1)
        #expect(admin["provider"] as? String == "apns")
        #expect(admin["environment"] as? String == "sandbox")
        #expect(admin["kinds"] as? [String] == ["waiting", "tickets", "machines", "messages"])
        #expect(member["environment"] as? String == "production")
        #expect(member["kinds"] as? [String] == ["messages"])
        #expect(try body(at: 2)["id"] as? String == id)
        #expect(StubHub.requests.last?.httpMethod == "DELETE")
        #expect(StubHub.requests.last?.url?.query == "id=sub")
    }

    @Test func unknownRequestsCannotBeApprovedAndTicketsLoadTheirOriginatingTask() async throws {
        let unknown = try JSONDecoder().decode(InteractionRequest.self, from: Data(#"{"kind":"future_action"}"#.utf8))
        let command = try JSONDecoder().decode(InteractionRequest.self, from: Data(#"{"kind":"command_approval"}"#.utf8))
        #expect(!unknown.supportsApproval)
        #expect(command.supportsApproval)
        StubHub.replies = [
            .init(body: #"{"tasks":[{"key":"t+1&4","title":"Review","super_agent_name":"Builder","ended_at":"2026-11-30T10:00:00Z","tally":{"total":1,"failed":1}}],"total":1}"#),
            .init(body: #"{"tickets":[{"id":"t+1&4","super_agent_name":"Builder","status":"failed","error":"timeout"}]}"#)
        ]
        let tasks = try await hub.recentFinishedTasks()
        let task = try #require(tasks.first)
        #expect(task.tally.failed == 1)
        let tickets = try await hub.workTickets(id: task.key)
        #expect(tickets.first?.error == "timeout")
        #expect(StubHub.requests.last?.url?.absoluteString.hasSuffix("/api/v1/super-agents/work/task?id=t%2B1%264") == true)
    }

    private func body(at index: Int) throws -> [String: Any] {
        let data = try #require(StubHub.requests[index].httpBody)
        return try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
    }
}
#endif

import Foundation

private struct APNsSubscription: Encodable {
    let provider = "apns"
    let token: String
    let environment: String
    let label: String
    let lang: String
    let kinds: [String]
}

private struct Subscription: Decodable { let id: String }
private struct Acknowledgment: Decodable { let ok: Bool }
private struct TestResponse: Decodable {
    struct Result: Decodable { let delivered: Bool; let error: String?; let status: Int? }
    let results: [Result]
}

extension HubClient {
    public func registerPush(token: String, environment: String, label: String, lang: String, admin: Bool) async throws -> String {
        let subscription = APNsSubscription(token: token, environment: environment, label: label, lang: lang,
                                            kinds: admin ? ["waiting", "tickets", "machines", "messages"] : ["messages"])
        let result: Subscription = try await post("/api/v1/push/subscriptions", subscription)
        return result.id
    }

    public func removePush(id: String) async throws {
        let _: Acknowledgment = try await send(request("/api/v1/push/subscriptions", method: "DELETE", query: [.init(name: "id", value: id)]))
    }

    public func testPush(id: String) async throws {
        let response: TestResponse = try await post("/api/v1/push/test", ["id": id])
        guard let delivery = response.results.first else { throw HubError.http(404, "This notification subscription has expired.") }
        if !delivery.delivered { throw HubError.http(delivery.status ?? 503, delivery.error ?? "The provider could not deliver the test notification.") }
    }
}

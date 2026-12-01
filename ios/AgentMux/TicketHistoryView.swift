import AgentMuxKit
import SwiftUI

struct TicketHistoryView: View {
    @State private var path: [String]

    init(notificationTicketID: String?) {
        _path = State(initialValue: notificationTicketID.map { [$0] } ?? [])
    }

    var body: some View {
        NavigationStack(path: $path) {
            HubList { try await $0.recentFinishedTasks() } rows: { tasks in
                if tasks.isEmpty { Text("No finished tasks").foregroundStyle(.secondary) }
                ForEach(tasks) { task in
                    NavigationLink(value: task.id) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text(task.title)
                            Text(task.superAgentName).font(.caption).foregroundStyle(.secondary)
                            if task.tally.failed > 0 { Label("Includes failed tickets", systemImage: "exclamationmark.circle").font(.caption) }
                            Text(task.endedAt, format: .dateTime.month().day().hour().minute()).font(.caption).foregroundStyle(.secondary)
                        }
                    }
                }
            }
            .navigationTitle("Recent finished tasks")
            .navigationDestination(for: String.self) { id in
                HubList { try await $0.workTickets(id: id) } rows: { tickets in
                    let selected = tickets.filter { $0.id == id }
                    let remaining = tickets.filter { $0.id != id }
                    ForEach(selected + remaining) { ticket in
                        Section(ticket.superAgentName ?? ticket.id) {
                            LabeledContent("Status", value: ticket.status)
                            if let instructions = ticket.instructions, !instructions.isEmpty { Text(instructions) }
                            if let error = ticket.error, !error.isEmpty { Label(error, systemImage: "exclamationmark.circle") }
                            if let output = ticket.output, !output.isEmpty { Text(output).textSelection(.enabled) }
                        }
                    }
                    if tickets.isEmpty { Text("No tickets").foregroundStyle(.secondary) }
                }
                .navigationTitle("Tickets")
            }
        }
    }
}

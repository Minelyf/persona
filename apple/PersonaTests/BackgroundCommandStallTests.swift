import Foundation
import PersonaWire
import Testing
@testable import Persona

struct BackgroundCommandStallTests {
    private let since = Date(timeIntervalSince1970: 1_794_531_600)

    private func session(_ fields: String) throws -> Session {
        try JSON.decoder.decode(Session.self, from: Data(#"{"session_id":"s1"\#(fields)}"#.utf8))
    }

    @Test func decodesTheSessionStallWithAndWithoutTaskDetails() throws {
        let summary = try session(#", "waiting":false, "background_stalled_since":"2026-11-13T01:00:00Z""#)
        let detail = try session(#", "background_stalled_since":"2026-11-13T01:00:00Z", "background":[{"id":"b1","kind":"shell","started_at":"2026-11-13T00:50:00Z"}]"#)
        #expect(summary.backgroundStalledSince == since)
        #expect(summary.background == nil)
        #expect(detail.backgroundStalledSince == since)
        let command = try #require(detail.background?.first)
        #expect(command.startedAt == since.addingTimeInterval(-600))
        #expect(command.isStalled(since: detail.backgroundCommandStallSince))
    }

    @Test(arguments: ["", #", "background_stalled_since":null"#, #", "background_stalled_since":"0001-01-01T00:00:00Z""#,
                      #", "background_stalled_since":"invalid""#, #", "background_stalled_since":7"#])
    func missingAndUnusableTimestampsKeepTheActiveClock(fields: String) throws {
        let row = try session(fields + #", "background":[{"id":"b1","kind":"shell","started_at":"2026-11-13T00:50:00Z"}]"#)
        #expect(row.backgroundStalledSince == nil)
        let command = try #require(row.background?.first)
        #expect(!command.isStalled(since: row.backgroundCommandStallSince))
        #expect(command.startedAt == since.addingTimeInterval(-600))
    }

    @Test func clearingTheStallOnASummaryRefreshKeepsTheCommand() throws {
        let previous = try session(#", "background_stalled_since":"2026-11-13T01:00:00Z", "background":[{"id":"b1","kind":"shell","started_at":"2026-11-13T00:50:00Z"}]"#)
        let summary = try session(#", "waiting":false"#).preservingDetails(from: previous)
        #expect(summary.background == previous.background)
        #expect(summary.backgroundCommandStallSince == nil)
        var recovered = previous
        recovered.backgroundStalledSince = nil
        #expect(!Session.sameForItsPage(previous, recovered))
    }

    /// A summary row that reports no blocking background work drops the ended blocking entries a kept full row still
    /// lists, so no stale background wait stays pinned; services and anything the counts still cover stay (#33727).
    @Test func aSummaryReportingNoBlockingTasksPrunesTheEndedOnes() throws {
        let full = try session(#", "state":"working", "background_working":true, "background":["#
            + #"{"id":"b1","kind":"shell","started_at":"2026-11-13T00:50:00Z"},"#
            + #"{"id":"m1","kind":"monitor"},"#
            + #"{"id":"a1","kind":"agent"},"#
            + #"{"id":"w1","kind":"workflow","run_id":"wf-1"},"#
            + #"{"id":"dev","kind":"shell","daemon":true}]"#)
        #expect(full.background?.first(where: { $0.id == "dev" })?.isBlocking == false)
        #expect(full.background?.first?.isBlocking == true)
        let ids = { (fields: String) throws -> [String]? in
            try session(#", "waiting":false"# + fields).preservingDetails(from: full).background?.map(\.id)
        }
        // Nothing blocking runs: only the service stays.
        #expect(try ids(#", "state":"idle", "background_tasks_count":0"#) == ["dev"])
        #expect(try ids(#", "state":"idle", "background_count":0"#) == ["dev"])
        // No command or monitor runs, but delegated work still does: the agent and the workflow stay.
        #expect(try ids(#", "state":"working", "background_working":true, "background_count":2, "background_tasks_count":0"#)
                == ["a1", "w1", "dev"])
        // Commands still run, or the row carries no counts: the list stays as it was.
        #expect(try ids(#", "state":"working", "background_working":true, "background_count":5, "background_tasks_count":2"#)
                == ["b1", "m1", "a1", "w1", "dev"])
        #expect(try ids("") == ["b1", "m1", "a1", "w1", "dev"])
        // Only blocking entries ended: the row keeps none.
        var blockingOnly = full
        blockingOnly.background = full.background?.filter(\.isBlocking)
        #expect(try session(#", "waiting":false, "state":"idle", "background_tasks_count":0"#)
            .preservingDetails(from: blockingOnly).background == nil)
        // A complete row is the row: nothing kept to prune.
        #expect(try session(#", "background":[{"id":"b2","kind":"shell"}]"#).preservingDetails(from: full).background?.map(\.id) == ["b2"])
    }

    @Test func aStallAnnotatesOnlyWorkingBackgroundRows() throws {
        var row = try session(#", "state":"working", "background_working":true, "background_stalled_since":"2026-11-13T01:00:00Z""#)
        #expect(row.workingRowStalledSince == since)
        #expect(row.countedState == .working)

        row.backgroundWaiting = true
        #expect(row.workingRowStalledSince == nil)
        #expect(row.backgroundCommandStallSince == nil)

        row.backgroundWaiting = false
        row.backgroundWorking = false
        #expect(row.workingRowStalledSince == nil)

        row.backgroundWorking = true
        row.view = AgentView(phase: .done)
        #expect(row.workingRowStalledSince == nil)

        row.backgroundWorking = false
        #expect(row.backgroundCommandStallSince == since)
    }

    @Test(arguments: ["shell", "monitor", "agent", "workflow"])
    func onlyCommandsAreCoveredByTheSessionStall(kind: String) throws {
        let task = try JSON.decoder.decode(BackgroundTask.self, from: Data(#"{"id":"b1","kind":"\#(kind)"}"#.utf8))
        #expect(task.isStalled(since: since) == ["shell", "monitor"].contains(kind))
        #expect(!task.isStalled(since: nil))
    }

    @Test func activeElapsedFormattingUsesTheCommandStart() {
        #expect(BackgroundCommandTiming.elapsed(from: since, to: since.addingTimeInterval(-1)) == String(localized: "\(0) s"))
        #expect(BackgroundCommandTiming.elapsed(from: since, to: since.addingTimeInterval(59)) == String(localized: "\(59) s"))
        #expect(BackgroundCommandTiming.elapsed(from: since, to: since.addingTimeInterval(61)) == String(localized: "\(1)m \(1)s"))
        #expect(BackgroundCommandTiming.elapsed(from: since, to: since.addingTimeInterval(3661)) == String(localized: "\(1)h \(1)m [Session Panes c667a6]"))
    }

    @Test func quietFormattingUsesWebUnitsAndRounding() {
        #expect(BackgroundCommandTiming.quiet(since: since, now: since.addingTimeInterval(-1)) == String(localized: "Background commands quiet for \(1) min"))
        #expect(BackgroundCommandTiming.quiet(since: since, now: since.addingTimeInterval(3599)) == String(localized: "Background commands quiet for \(59) min"))
        #expect(BackgroundCommandTiming.quiet(since: since, now: since.addingTimeInterval(3600)) == String(localized: "Background commands quiet for \(1) hr"))
        #expect(BackgroundCommandTiming.quiet(since: since, now: since.addingTimeInterval(172_799)) == String(localized: "Background commands quiet for \(47) hr"))
        #expect(BackgroundCommandTiming.quiet(since: since, now: since.addingTimeInterval(172_800)) == String(localized: "Background commands quiet for \(2) days"))
    }
}

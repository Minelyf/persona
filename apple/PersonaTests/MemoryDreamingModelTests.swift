import Foundation
import Testing
@testable import Persona
import PersonaWire

private actor MemoryDreamPUTGate {
    enum Failure: Error { case requestDidNotStart, noPendingRequest }
    private var count = 0
    private var pending: [CheckedContinuation<Void, Never>] = []

    func hold() async {
        count += 1
        await withCheckedContinuation { pending.append($0) }
    }

    func waitForRequest() async throws {
        for _ in 0..<200 {
            if count > 0 && !pending.isEmpty { return }
            try await Task.sleep(for: .milliseconds(10))
        }
        throw Failure.requestDidNotStart
    }

    func release() throws {
        guard !pending.isEmpty else { throw Failure.noPendingRequest }
        pending.removeFirst().resume()
    }
}

/// Settings › Assistant › Memory › Consolidate Preferences Into Memory (#18472): optional wire support,
/// explicit manager header, echoed confirmation, rollback, and older-hub hiding. All hubs/IDs are synthetic.
@MainActor struct MemoryDreamingModelTests {
    private static func state(dreaming: Bool? = nil, manager: String = "assistant") -> String {
        let field = dreaming.map { #","memory_dreaming":"# + ($0 ? "true" : "false") } ?? ""
        return #"{"manager":"\#(manager)","machine_id":"box","launcher":"claude","cwd":"/assistant","conversations":[]\#(field)}"#
    }

    private func model(api: @escaping () -> APIClient?, report: @escaping (Error) -> Void = { _ in }) -> MemoryDreamingModel {
        MemoryDreamingModel(deps: AssistantDeps(api: api, report: report, toast: { _ in }, open: { _ in }))
    }

    @Test func wireDistinguishesOnOffAndOlderHub() throws {
        #expect(try JSON.decoder.decode(APIClient.AssistantState.self, from: Data(Self.state(dreaming: true).utf8)).memoryDreaming == true)
        #expect(try JSON.decoder.decode(APIClient.AssistantState.self, from: Data(Self.state(dreaming: false).utf8)).memoryDreaming == false)
        #expect(try JSON.decoder.decode(APIClient.AssistantState.self, from: Data(Self.state().utf8)).memoryDreaming == nil)
        #expect(try JSON.decoder.decode(APIClient.AssistantState.self, from: Data(#"{"manager":"assistant","machine_id":"box","launcher":"claude","cwd":"/assistant","conversations":[],"memory_dreaming":null}"#.utf8)).memoryDreaming == nil)

        for on in [true, false] {
            let body = try #require(try JSONSerialization.jsonObject(with: JSONEncoder().encode(APIClient.AssistantConfigBody(memoryDreaming: on))) as? [String: Any])
            #expect(body["memory_dreaming"] as? Bool == on && body.count == 1)
        }
        let unrelated = try #require(try JSONSerialization.jsonObject(with: JSONEncoder().encode(APIClient.AssistantConfigBody(mainTasksQuiet: true))) as? [String: Any])
        #expect(unrelated["memory_dreaming"] == nil)
    }

    @Test func loadShowsOffAndOlderHubKeepsSwitchHidden() async {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/assistant", json: Self.state(dreaming: false))
        let page = model(api: { hub.client })
        await page.load()
        #expect(page.value == false && page.loaded && !page.saving)
        #expect(hub.sent("GET", "/api/v1/assistant").count == 1)

        let old = FakeHub(url: "https://old.fake.invalid")
        old.on("GET", "/api/v1/assistant", json: Self.state())
        let oldPage = model(api: { old.client })
        await oldPage.load()
        #expect(oldPage.value == nil && oldPage.loaded)
        await oldPage.set(true)
        #expect(old.sent("PUT", "/api/v1/assistant").isEmpty, "older hubs cannot write memory_dreaming")
    }

    @Test func aFailedLoadIsNotMarkedAsLoaded() async {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/assistant") { _ in throw APIError(status: 500, message: "synthetic offline") }
        let page = model(api: { hub.client })
        await page.load()
        #expect(page.value == nil && !page.loaded && !page.saving)
    }

    @Test func saveSendsManagerHeaderIsOptimisticAndConfirmed() async throws {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/assistant", json: Self.state(dreaming: false, manager: "work"))
        var during: Bool?
        var busy = false
        let page = model(api: { hub.client })
        hub.on("PUT", "/api/v1/assistant") { request in
            during = page.value
            busy = page.saving
            #expect(request.headers[APIClient.managerHeader] == "work")
            let body = try #require(request.body)
            let object = try #require(try JSONSerialization.jsonObject(with: body) as? [String: Any])
            #expect(object["memory_dreaming"] as? Bool == true && object.count == 1)
            return Data(Self.state(dreaming: true, manager: "work").utf8)
        }
        await page.load()
        await page.set(true)
        #expect(during == true && busy)
        #expect(page.value == true && !page.saving)
    }

    @Test func unconfirmedOrMismatchedEchoRollsBackAndReports() async {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/assistant", json: Self.state(dreaming: false, manager: "assistant"))
        hub.on("PUT", "/api/v1/assistant", json: Self.state(dreaming: false, manager: "assistant"))
        var reports: [String] = []
        let page = model(api: { hub.client }, report: { reports.append(String(describing: $0)) })
        await page.load()
        await page.set(true)
        #expect(page.value == false && !page.saving)
        #expect(reports.count == 1)

        hub.on("PUT", "/api/v1/assistant", json: Self.state(dreaming: true, manager: "other"))
        await page.set(true)
        #expect(page.value == false && !page.saving)
        #expect(reports.count == 2)
    }

    @Test func aFailedSaveRollsBackAndReportsOnceAndSameValueIsNoOp() async {
        let hub = FakeHub()
        hub.on("GET", "/api/v1/assistant", json: Self.state(dreaming: false))
        hub.on("PUT", "/api/v1/assistant") { _ in throw APIError(status: 403, message: "synthetic refusal") }
        var reports: [String] = []
        let page = model(api: { hub.client }, report: { reports.append(String(describing: $0)) })
        await page.load()
        await page.set(false)
        #expect(hub.sent("PUT", "/api/v1/assistant").isEmpty)

        await page.set(true)
        #expect(page.value == false && !page.saving)
        #expect(reports.count == 1)

        // Failed refresh after a prior successful load preserves loaded == true and prior value.
        hub.on("GET", "/api/v1/assistant") { _ in throw APIError(status: 500, message: "transient offline") }
        await page.load()
        #expect(page.loaded && page.value == false)
    }

    @Test func assistantMemoryModelRestartClearsOldEntriesAndLoadsNewScope() async {
        let old = FakeHub(url: "https://old-mem.fake.invalid")
        old.on("GET", "/api/v1/assistant/memory", json: #"{"files":[{"name":"MEMORY.md","content":"- [Old](old.md)"},{"name":"old.md","content":"Old rule"}]}"#)
        let next = FakeHub(url: "https://new-mem.fake.invalid")
        next.on("GET", "/api/v1/assistant/memory", json: #"{"files":[{"name":"MEMORY.md","content":"- [New](new.md)"},{"name":"new.md","content":"New rule"}]}"#)
        var current: APIClient? = old.client
        let memory = AssistantMemoryModel(deps: AssistantDeps(api: { current }, report: { _ in }, toast: { _ in }, open: { _ in }))
        await memory.load()
        #expect(memory.entries.map(\.id) == ["old.md"])

        current = next.client
        await memory.restart()
        #expect(memory.loaded && memory.entries.map(\.id) == ["new.md"])
    }

    @Test func restartUsesNewAssistantAndFencesOldWrite() async throws {
        let old = FakeHub(url: "https://old.fake.invalid")
        old.on("GET", "/api/v1/assistant", json: Self.state(dreaming: false, manager: "personal"))
        old.on("PUT", "/api/v1/assistant") { _ in throw APIError(status: 500, message: "old assistant failed") }
        let new = FakeHub(url: "https://new.fake.invalid")
        new.on("GET", "/api/v1/assistant", json: Self.state(dreaming: true, manager: "work"))
        new.on("PUT", "/api/v1/assistant", json: Self.state(dreaming: false, manager: "work"))

        let gate = MemoryDreamPUTGate()
        var oldClient = old.client
        let oldTransport = try #require(oldClient.transport)
        oldClient.transport = { request in
            if request.method == "PUT" { await gate.hold() }
            return try await oldTransport(request)
        }
        var current: APIClient? = oldClient
        var reports: [String] = []
        let page = model(api: { current }, report: { reports.append(String(describing: $0)) })
        await page.load()
        #expect(page.value == false)

        let oldSave = Task { await page.set(true) }
        try await gate.waitForRequest()
        current = new.client
        await page.restart()
        #expect(page.value == true && !page.saving)

        try await gate.release()
        await oldSave.value
        #expect(page.value == true)
        #expect(reports.isEmpty)

        await page.set(false)
        #expect(page.value == false && !page.saving)
        #expect(new.sent("PUT", "/api/v1/assistant").first?.headers[APIClient.managerHeader] == "work")
    }
}

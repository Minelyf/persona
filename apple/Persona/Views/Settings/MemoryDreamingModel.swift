import SwiftUI

/// Assistant Memory's automatic preference-consolidation switch (`memory_dreaming`). Reads through the current
/// assistant-scoped client, captures its manager identity, shows changes optimistically while confirming the echoed
/// manager and value, and rolls back with a report on failure or unconfirmed echo.
@Observable @MainActor final class MemoryDreamingModel {
    typealias Deps = AssistantDeps

    /// nil means the hub has not answered or does not expose `memory_dreaming`.
    private(set) var value: Bool?
    private(set) var loaded = false
    private(set) var saving = false

    @ObservationIgnored private let deps: Deps
    @ObservationIgnored private var client: APIClient?
    @ObservationIgnored private var manager: String?
    @ObservationIgnored private var revision = 0

    private var api: APIClient? { client ?? deps.api() }

    init(deps: Deps = .live) { self.deps = deps }

    func load() async {
        guard let api, !saving else { return }
        if client == nil { client = api }
        revision += 1
        let read = revision
        if value == nil { loaded = false }
        do {
            let state = try await api.assistant()
            guard read == revision else { return }
            value = state.memoryDreaming
            manager = state.manager
            loaded = true
        } catch {
            guard read == revision else { return }
        }
    }

    /// Another assistant is current while the view stays open: clear and reload from the new assistant.
    func restart() async {
        revision += 1
        client = nil
        manager = nil
        value = nil
        loaded = false
        saving = false
        await load()
    }

    func set(_ on: Bool) async {
        guard let api, let was = value, was != on, !saving else { return }
        revision += 1
        let write = revision
        value = on
        saving = true
        defer { if write == revision { saving = false } }
        let writer = manager.flatMap { $0.isEmpty ? nil : api.manager($0) } ?? api
        do {
            let state = try await writer.setAssistant(APIClient.AssistantConfigBody(memoryDreaming: on))
            guard write == revision else { return }
            let ownerMatches = (manager ?? "").isEmpty || state.manager == manager
            guard ownerMatches, let confirmed = state.memoryDreaming, confirmed == on else {
                value = was
                deps.report(APIError(status: 0, message: String(localized: "The hub did not confirm the memory consolidation setting. Reload before trying again.")))
                return
            }
            value = confirmed
        } catch {
            guard write == revision else { return }
            value = was
            deps.report(error)
        }
    }
}

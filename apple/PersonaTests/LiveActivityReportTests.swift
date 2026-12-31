import Foundation
import Testing
@testable import Persona

/// Live Activity token/end reporting retry, backoff, and recovery (#7641).
@MainActor
struct LiveActivityReportTests {
    private struct SentReport: Equatable {
        var group: String
        var destination: String
        var activityID: String?
        var pushToken: String?
        var pushToStartToken: String?
        var ended: Bool?
    }

    private struct DecodedBody: Decodable {
        var activityID: String?
        var pushToken: String?
        var pushToStartToken: String?
        var ended: Bool?
        enum CodingKeys: String, CodingKey {
            case ended
            case activityID = "activity_id", pushToken = "push_token", pushToStartToken = "push_to_start_token"
        }
    }

    @MainActor
    private final class FakeReportSystem {
        var target: LiveActivityController.ReportTarget?
        var pushToStartToken: String?
        var runningActivity: LiveActivityController.RunningActivity?
        var refusing = false
        var now = Date(timeIntervalSince1970: 1_800_000_000)
        var sleep: @MainActor (Duration) async -> Bool = { _ in false }
        var onSend: (@MainActor (_ target: LiveActivityController.ReportTarget, _ body: DecodedBody) async throws -> Void)?

        private(set) var sent: [SentReport] = []
        private(set) var inFlight = 0
        private(set) var maxInFlight = 0
        var waits: [Duration] = []

        var system: LiveActivityController.ReportSystem {
            LiveActivityController.ReportSystem(
                target: { self.target },
                pushToStartToken: { self.pushToStartToken },
                runningActivity: { self.runningActivity },
                send: { target, body in
                    let data = try JSONEncoder().encode(body)
                    let decoded = try JSONDecoder().decode(DecodedBody.self, from: data)
                    self.inFlight += 1
                    self.maxInFlight = max(self.maxInFlight, self.inFlight)
                    defer { self.inFlight -= 1 }
                    self.sent.append(SentReport(
                        group: target.group,
                        destination: target.destination,
                        activityID: decoded.activityID,
                        pushToken: decoded.pushToken,
                        pushToStartToken: decoded.pushToStartToken,
                        ended: decoded.ended
                    ))
                    if let onSend = self.onSend {
                        try await onSend(target, decoded)
                        return
                    }
                    if self.refusing {
                        throw URLError(.notConnectedToInternet)
                    }
                },
                now: { self.now },
                sleep: { duration in
                    self.waits.append(duration)
                    return await self.sleep(duration)
                }
            )
        }
    }

    private func makeController(_ fake: FakeReportSystem) -> LiveActivityController {
        LiveActivityController(reportSystem: fake.system)
    }

    @Test func stagesReportsWithoutHubAPIAndFlushesOnPairingRecovery() async {
        let fake = FakeReportSystem()
        let controller = makeController(fake)

        // Before pairing or keychain unlock, target is nil: stage everything without sending or spinning timers.
        #expect(controller.reportPushToStartToken("start-1") == nil)
        #expect(controller.reportActivityEnded(activityID: "act-old") == nil)
        #expect(controller.reportActivityPushToken(activityID: "act-1", token: "tok-1") == nil)
        #expect(fake.sent.isEmpty)
        #expect(fake.waits.isEmpty)

        // Once the first group's hub becomes available, pairingRecovered flushes ended + coalesced active tokens.
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)
        await controller.pairingRecovered()?.value

        #expect(fake.sent == [
            SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-old", ended: true),
            SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-1", pushToken: "tok-1", pushToStartToken: "start-1"),
        ])

        // Already delivered: foreground and reconnect are idempotent no-ops.
        await controller.foreground()?.value
        await controller.reconnected(group: "g1")?.value
        #expect(fake.sent.count == 2)
    }

    @Test func failedReportRetriesWithExponentialBackoffWhileOpen() async {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)
        fake.refusing = true
        fake.sleep = { duration in
            fake.now += TimeInterval(duration.components.seconds)
            if fake.waits.count == 2 {
                fake.refusing = false
            }
            return fake.waits.count <= 3
        }

        let controller = makeController(fake)
        await controller.reportActivityPushToken(activityID: "act-1", token: "tok-1")?.value

        for _ in 0..<200 where fake.sent.count < 3 {
            await Task.yield()
        }

        #expect(fake.sent.count == 3)
        #expect(fake.waits == [
            .seconds(LiveActivityController.reportBackoff(1)),
            .seconds(LiveActivityController.reportBackoff(2)),
        ])
        #expect(LiveActivityController.reportBackoff(1) == 5)
        #expect(LiveActivityController.reportBackoff(2) == 10)
        #expect(LiveActivityController.reportBackoff(3) == 20)
        #expect(LiveActivityController.reportBackoff(20) == 300)
    }

    @Test func foregroundRespectsBackoffAndRetriesOnceDue() async {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)
        fake.refusing = true

        let controller = makeController(fake)
        await controller.reportActivityPushToken(activityID: "act-1", token: "tok-1")?.value
        #expect(fake.sent.count == 1)

        // Immediate return before backoff elapses does not hammer the hub.
        fake.now += 2
        await controller.foreground()?.value
        #expect(fake.sent.count == 1)

        // Once the first backoff elapses, foreground retries and doubles the wait on failure.
        fake.now += LiveActivityController.reportBackoff(1) - 2
        await controller.foreground()?.value
        #expect(fake.sent.count == 2)

        fake.now += LiveActivityController.reportBackoff(1)
        await controller.foreground()?.value
        #expect(fake.sent.count == 2)

        // After the second backoff elapses and the hub recovers, foreground delivers the token.
        fake.refusing = false
        fake.now += LiveActivityController.reportBackoff(2) - LiveActivityController.reportBackoff(1)
        await controller.foreground()?.value
        #expect(fake.sent.count == 3)
        #expect(fake.sent.last?.pushToken == "tok-1")
    }

    @Test func reconnectBypassesBackoffAndReportsLiveSnapshotTokens() async {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)
        fake.refusing = true

        let controller = makeController(fake)
        await controller.reportPushToStartToken("start-1")?.value
        #expect(fake.sent.count == 1)

        // A push-started activity appeared while suspended and was not yet delivered via stream callback.
        fake.runningActivity = .init(id: "act-push", pushToken: "tok-push")
        fake.refusing = false

        // Another group reconnecting does not trigger a report to g1.
        #expect(controller.reconnected(group: "g2") == nil)
        #expect(fake.sent.count == 1)

        // First group reconnecting clears backoff immediately and sends both tokens together.
        await controller.reconnected(group: "g1")?.value
        #expect(fake.sent.count == 2)
        #expect(fake.sent.last == SentReport(
            group: "g1",
            destination: "g1|https://hub-a.example",
            activityID: "act-push",
            pushToken: "tok-push",
            pushToStartToken: "start-1"
        ))

        // Already up to date on subsequent reconnect.
        await controller.reconnected(group: "g1")?.value
        #expect(fake.sent.count == 2)
    }

    @Test func undeliveredEndedStateFlushesOnReconnectAndSupersedesFailedToken() async {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)

        let controller = makeController(fake)
        await controller.reportActivityPushToken(activityID: "act-1", token: "tok-1")?.value
        #expect(fake.sent.count == 1)

        // Activity ends while offline: ended report fails and stays pending.
        fake.refusing = true
        await controller.reportActivityEnded(activityID: "act-1")?.value
        #expect(fake.sent.count == 2)
        #expect(fake.sent.last == SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-1", ended: true))

        // Reconnect flushes the undelivered ended report.
        fake.refusing = false
        await controller.reconnected(group: "g1")?.value
        #expect(fake.sent.count == 3)
        #expect(fake.sent.last == SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-1", ended: true))

        // Next activity starts while offline and ends before recovery: only `ended` goes out (no stale pushToken).
        fake.refusing = true
        await controller.reportActivityPushToken(activityID: "act-2", token: "tok-2")?.value
        await controller.reportActivityEnded(activityID: "act-2")?.value
        let beforeRecovery = fake.sent.count

        fake.refusing = false
        await controller.reconnected(group: "g1")?.value
        #expect(fake.sent.count == beforeRecovery + 1)
        #expect(fake.sent.last == SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-2", ended: true))
    }

    @Test func concurrentTriggersAndMidFlightRotationStaySerialized() async throws {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)

        var firstSendContinuation: CheckedContinuation<Void, any Error>?
        var attempts = 0
        fake.onSend = { _, _ in
            attempts += 1
            if attempts == 1 {
                try await withCheckedThrowingContinuation { firstSendContinuation = $0 }
            }
        }

        let controller = makeController(fake)
        let firstTask = controller.reportActivityPushToken(activityID: "act-1", token: "tok-1")
        for _ in 0..<100 where firstSendContinuation == nil {
            await Task.yield()
        }
        try #require(firstSendContinuation != nil)

        // While the first POST is in flight, token rotates and multiple recovery triggers fire.
        _ = controller.reportActivityPushToken(activityID: "act-1", token: "tok-2")
        _ = controller.foreground()
        _ = controller.reconnected(group: "g1")
        #expect(fake.inFlight == 1)

        firstSendContinuation?.resume()
        await firstTask?.value

        #expect(fake.maxInFlight == 1)
        #expect(fake.sent == [
            SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-1", pushToken: "tok-1"),
            SentReport(group: "g1", destination: "g1|https://hub-a.example", activityID: "act-1", pushToken: "tok-2"),
        ])
    }

    @Test func pushRegistrationRecoveryForceReReportsAfterHubRetirement() async {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)

        let controller = makeController(fake)
        await controller.reportPushToStartToken("start-1")?.value
        await controller.reportActivityPushToken(activityID: "act-1", token: "tok-1")?.value
        #expect(fake.sent.count == 2)

        // Non-forced registration notice does not duplicate already-delivered tokens.
        await controller.pushRegistrationRecovered(groups: ["g1"], force: false)?.value
        #expect(fake.sent.count == 2)

        // Forced recovery (e.g. after 409 retirement or missing-route re-registration) re-sends current tokens.
        await controller.pushRegistrationRecovered(groups: ["g1"], force: true)?.value
        #expect(fake.sent.count == 3)
        #expect(fake.sent.last == SentReport(
            group: "g1",
            destination: "g1|https://hub-a.example",
            activityID: "act-1",
            pushToken: "tok-1",
            pushToStartToken: "start-1"
        ))
    }

    @Test func forgetHubReportsAndHubSwitchKeepStartTokenAndDropOldEnded() async {
        let fake = FakeReportSystem()
        fake.target = .init(group: "g1", destination: "g1|https://hub-a.example", api: nil)

        let controller = makeController(fake)
        await controller.reportPushToStartToken("start-1")?.value
        await controller.reportActivityPushToken(activityID: "act-a", token: "tok-a")?.value
        fake.refusing = true
        await controller.reportActivityEnded(activityID: "act-a")?.value

        // Sign out / unpair clears hub-scoped delivery and old ended state, while keeping the device's push-to-start token.
        controller.forgetHubReports()
        fake.target = nil
        // Late `.ended` from `endAll()` during unpair must not leak to the next paired hub.
        #expect(controller.reportActivityEnded(activityID: "act-a") == nil)

        fake.target = .init(group: "g2", destination: "g2|https://hub-b.example", api: nil)
        fake.refusing = false

        let countBeforeNewHub = fake.sent.count
        await controller.pairingRecovered()?.value
        #expect(fake.sent.count == countBeforeNewHub + 1)
        #expect(fake.sent.last == SentReport(
            group: "g2",
            destination: "g2|https://hub-b.example",
            pushToStartToken: "start-1"
        ))
    }

    /// Hub-side `live_activities` row semantics mirrored from `server/internal/hub/push/liveactivity_routes.go:63-88`.
    private struct HubReferenceState: Equatable {
        var pushToStartToken: String?
        var activityID: String?
        var pushToken: String?

        mutating func apply(_ body: DecodedBody) {
            if let start = body.pushToStartToken, !start.isEmpty {
                pushToStartToken = start
            }
            if body.ended == true {
                if body.activityID == nil || body.activityID == "" || body.activityID == activityID {
                    activityID = nil
                    pushToken = nil
                }
            } else if let token = body.pushToken, !token.isEmpty {
                activityID = body.activityID
                pushToken = token
            }
        }
    }

    @Test func overflowEndedQueuePreservesHubDeliveredActivity() async {
        let fake = FakeReportSystem()
        let dest = "g1|https://hub-a.example"
        fake.target = .init(group: "g1", destination: dest, api: nil)
        var hub = HubReferenceState()
        fake.onSend = { _, body in
            if fake.refusing { throw URLError(.notConnectedToInternet) }
            hub.apply(body)
        }

        let controller = makeController(fake)
        await controller.reportActivityPushToken(activityID: "act-hub", token: "tok-hub")?.value
        #expect(hub == HubReferenceState(activityID: "act-hub", pushToken: "tok-hub"))

        // While offline, the hub's activity ends and more than `maxPendingEnded` newer activities also end.
        fake.refusing = true
        await controller.reportActivityEnded(activityID: "act-hub")?.value
        for i in 1...(LiveActivityController.maxPendingEnded + 4) {
            let id = "act-offline-\(i)"
            await controller.reportActivityPushToken(activityID: id, token: "tok-offline-\(i)")?.value
            await controller.reportActivityEnded(activityID: id)?.value
        }
        #expect(hub == HubReferenceState(activityID: "act-hub", pushToken: "tok-hub"))

        // On recovery, `act-hub`'s end report must not have been evicted and must be delivered first to clear hub state.
        let sentBeforeRecovery = fake.sent.count
        fake.refusing = false
        await controller.reconnected(group: "g1")?.value

        let recoveredReports = Array(fake.sent.dropFirst(sentBeforeRecovery))
        #expect(recoveredReports.first == SentReport(group: "g1", destination: dest, activityID: "act-hub", ended: true))
        #expect(hub == HubReferenceState(pushToStartToken: nil, activityID: nil, pushToken: nil))

        // Converged: subsequent triggers are idempotent no-ops.
        let sentAfterRecovery = fake.sent.count
        await controller.foreground()?.value
        await controller.reconnected(group: "g1")?.value
        #expect(fake.sent.count == sentAfterRecovery)
    }

    @Test func overflowEndedQueuePreservesInFlightActivityEndedMidFlight() async throws {
        let fake = FakeReportSystem()
        let dest = "g1|https://hub-a.example"
        fake.target = .init(group: "g1", destination: dest, api: nil)
        var hub = HubReferenceState()
        var firstContinuation: CheckedContinuation<Void, any Error>?
        var attempts = 0
        fake.onSend = { _, body in
            attempts += 1
            if attempts == 1 {
                try await withCheckedThrowingContinuation { firstContinuation = $0 }
                hub.apply(body)
                return
            }
            if fake.refusing { throw URLError(.notConnectedToInternet) }
            hub.apply(body)
        }

        let controller = makeController(fake)
        let firstTask = controller.reportActivityPushToken(activityID: "act-inflight", token: "tok-inflight")
        for _ in 0..<100 where firstContinuation == nil {
            await Task.yield()
        }
        try #require(firstContinuation != nil)

        // While `act-inflight` is still in flight, it ends and 20 more activities end before the POST returns.
        _ = controller.reportActivityEnded(activityID: "act-inflight")
        for i in 1...(LiveActivityController.maxPendingEnded + 4) {
            _ = controller.reportActivityEnded(activityID: "act-burst-\(i)")
        }

        // The in-flight POST now succeeds on the hub; the drain loop must still send `ended` for `act-inflight`.
        firstContinuation?.resume()
        await firstTask?.value

        #expect(hub == HubReferenceState(pushToStartToken: nil, activityID: nil, pushToken: nil))
        #expect(fake.sent.contains(SentReport(group: "g1", destination: dest, activityID: "act-inflight", ended: true)))
    }

    @Test func staleCancelledFlushAfterForgetDoesNotClobberNewHubFlush() async throws {
        let fake = FakeReportSystem()
        let destA = "g1|https://hub-a.example"
        let destB = "g2|https://hub-b.example"
        fake.target = .init(group: "g1", destination: destA, api: nil)

        var hubAContinuation: CheckedContinuation<Void, any Error>?
        var hubBContinuation: CheckedContinuation<Void, any Error>?
        var hubBInFlight = 0
        var hubBMaxInFlight = 0
        var hubB = HubReferenceState()

        fake.onSend = { target, body in
            if target.destination == destA {
                try await withCheckedThrowingContinuation { hubAContinuation = $0 }
                return
            }
            hubBInFlight += 1
            hubBMaxInFlight = max(hubBMaxInFlight, hubBInFlight)
            defer { hubBInFlight -= 1 }
            if hubBContinuation == nil {
                try await withCheckedThrowingContinuation { hubBContinuation = $0 }
            }
            hubB.apply(body)
        }

        let controller = makeController(fake)
        _ = controller.reportPushToStartToken("start-1")
        for _ in 0..<100 where hubAContinuation == nil {
            await Task.yield()
        }
        try #require(hubAContinuation != nil)

        // Unpair Hub A and immediately pair Hub B before Hub A's cancelled request unwinds.
        controller.forgetHubReports()
        fake.target = .init(group: "g2", destination: destB, api: nil)
        let hubBTask = controller.pairingRecovered()
        for _ in 0..<100 where hubBContinuation == nil {
            await Task.yield()
        }
        try #require(hubBContinuation != nil)

        // Hub A's stale cancelled task unwinds now; it must not clear `reportFlushTask` owned by Hub B.
        hubAContinuation?.resume(throwing: CancellationError())
        for _ in 0..<20 { await Task.yield() }

        // Additional triggers while Hub B is still in flight must stay serialized on the existing Hub B task.
        _ = controller.foreground()
        _ = controller.reconnected(group: "g2")
        for _ in 0..<10 { await Task.yield() }
        #expect(hubBInFlight == 1)

        hubBContinuation?.resume()
        await hubBTask?.value

        #expect(hubBMaxInFlight == 1)
        #expect(hubB == HubReferenceState(pushToStartToken: "start-1", activityID: nil, pushToken: nil))
    }

    private struct SplitMix64 {
        private var state: UInt64

        init(seed: UInt64) {
            self.state = seed
        }

        mutating func next() -> UInt64 {
            state &+= 0x9e37_79b9_7f4a_7c15
            var z = state
            z = (z ^ (z >> 30)) &* 0xbf58_476d_1ce4_e5b9
            z = (z ^ (z >> 27)) &* 0x94d0_49bb_1331_11eb
            return z ^ (z >> 31)
        }

        mutating func int(in range: Range<Int>) -> Int {
            let span = UInt64(range.upperBound - range.lowerBound)
            return range.lowerBound + Int(next() % span)
        }

        mutating func bool() -> Bool { (next() & 1) == 1 }
    }

    /// Bounded seeded model-based verification of the Live Activity report retry/recovery FSM (`REVIEW.md:56-61`).
    /// Exercises interleaved in-flight sends, cancellations, backoff sleeps, destination switches, sign-out/unpair,
    /// push-registration retirement, live snapshot discovery, and `pendingEnded` overflow across 32 deterministic seeds.
    @Test func seededModelBasedProtocolPreservesHubConvergenceAndSafety() async {
        struct PendingSend {
            let target: LiveActivityController.ReportTarget
            let body: DecodedBody
            let generation: Int
            let continuation: CheckedContinuation<Void, any Error>
        }

        struct PendingSleep {
            let duration: Duration
            let due: Date
            let continuation: CheckedContinuation<Bool, Never>
        }

        @MainActor
        final class SeedModel {
            let seed: UInt64
            var now = Date(timeIntervalSince1970: 1_800_000_000)
            var target: LiveActivityController.ReportTarget?
            var livePushToStartToken: String?
            var liveRunningActivity: LiveActivityController.RunningActivity?
            var refusing = false

            var hubs: [String: HubReferenceState] = [:]
            var pendingSends: [PendingSend] = []
            var pendingSleeps: [PendingSleep] = []
            var currentGeneration = 0
            var inFlightByGeneration: [Int: Int] = [:]
            var maxInFlightWithinGeneration = 0
            var crossDestinationLeaks: [String] = []
            var exclusiveEndedOwner: [String: String] = [:]
            var knownDestinationSet = false
            var totalSentCount = 0

            var nextHubNum = 0
            var nextStartTokenNum = 0
            var nextActivityNum = 0
            var nextPushTokenNum = 0
            var activeHubDest: String?
            var activeHubGroup: String?

            init(seed: UInt64) {
                self.seed = seed
            }

            func allocateHub() -> LiveActivityController.ReportTarget {
                nextHubNum += 1
                let group = "g\(nextHubNum)"
                let dest = "\(group)|https://hub-\(nextHubNum).example"
                hubs[dest] = HubReferenceState()
                return LiveActivityController.ReportTarget(group: group, destination: dest, api: nil)
            }

            var system: LiveActivityController.ReportSystem {
                LiveActivityController.ReportSystem(
                    target: { self.target },
                    pushToStartToken: { self.livePushToStartToken },
                    runningActivity: { self.liveRunningActivity },
                    send: { sendTarget, body in
                        let data = try JSONEncoder().encode(body)
                        let decoded = try JSONDecoder().decode(DecodedBody.self, from: data)
                        let gen = self.currentGeneration
                        self.inFlightByGeneration[gen, default: 0] += 1
                        self.maxInFlightWithinGeneration = max(self.maxInFlightWithinGeneration, self.inFlightByGeneration[gen] ?? 0)
                        self.totalSentCount += 1
                        defer { self.inFlightByGeneration[gen, default: 1] -= 1 }

                        if decoded.ended == true, let id = decoded.activityID,
                           let owner = self.exclusiveEndedOwner[id], owner != sendTarget.destination {
                            self.crossDestinationLeaks.append("seed=\(self.seed) ended(\(id)) owned by \(owner) sent to \(sendTarget.destination)")
                        }

                        try await withCheckedThrowingContinuation { continuation in
                            self.pendingSends.append(PendingSend(
                                target: sendTarget,
                                body: decoded,
                                generation: gen,
                                continuation: continuation
                            ))
                        }
                    },
                    now: { self.now },
                    sleep: { duration in
                        let due = self.now.addingTimeInterval(TimeInterval(duration.components.seconds))
                        return await withCheckedContinuation { continuation in
                            self.pendingSleeps.append(PendingSleep(duration: duration, due: due, continuation: continuation))
                        }
                    }
                )
            }
        }

        for seed in UInt64(1)...UInt64(32) {
            var rng = SplitMix64(seed: seed)
            let state = SeedModel(seed: seed)
            let controller = LiveActivityController(reportSystem: state.system)

            func pumpYields(_ count: Int = 8) async {
                for _ in 0..<count { await Task.yield() }
            }

            func resolvePendingSend(at index: Int, succeed: Bool, cancelled: Bool = false) async {
                let item = state.pendingSends.remove(at: index)
                if cancelled {
                    item.continuation.resume(throwing: CancellationError())
                } else if succeed {
                    state.hubs[item.target.destination, default: HubReferenceState()].apply(item.body)
                    item.continuation.resume()
                } else {
                    item.continuation.resume(throwing: URLError(.notConnectedToInternet))
                }
                await pumpYields()
            }

            func drainDueSleeps() async {
                var i = 0
                while i < state.pendingSleeps.count {
                    if state.now >= state.pendingSleeps[i].due {
                        let entry = state.pendingSleeps.remove(at: i)
                        entry.continuation.resume(returning: true)
                        await pumpYields()
                    } else {
                        i += 1
                    }
                }
            }

            func cancelAllSleeps() async {
                while !state.pendingSleeps.isEmpty {
                    let entry = state.pendingSleeps.removeFirst()
                    entry.continuation.resume(returning: false)
                }
                await pumpYields()
            }

            func verifyConvergence(stepLabel: String) async {
                // First flush/cancel any stale in-flight sends from prior generations.
                while let staleIdx = state.pendingSends.firstIndex(where: { $0.generation != state.currentGeneration }) {
                    await resolvePendingSend(at: staleIdx, succeed: false, cancelled: true)
                }

                // If currently unpaired, check no retry timer keeps firing once settled, then attach a hub.
                if state.target == nil {
                    await cancelAllSleeps()
                    _ = controller.foreground()
                    await pumpYields()
                    #expect(state.pendingSleeps.isEmpty, "seed=\(seed) \(stepLabel): retry timer armed while unpaired")
                    let next = state.allocateHub()
                    state.target = next
                    state.activeHubDest = next.destination
                    state.activeHubGroup = next.group
                    state.knownDestinationSet = true
                }

                state.refusing = false
                if let group = state.activeHubGroup {
                    _ = controller.reconnected(group: group)
                }
                await pumpYields()

                var guardSteps = 0
                while (!state.pendingSends.isEmpty || !state.pendingSleeps.isEmpty) && guardSteps < 200 {
                    guardSteps += 1
                    if !state.pendingSends.isEmpty {
                        let item = state.pendingSends.first!
                        let ok = item.generation == state.currentGeneration
                        await resolvePendingSend(at: 0, succeed: ok, cancelled: !ok)
                    } else if !state.pendingSleeps.isEmpty {
                        let nextDue = state.pendingSleeps.map(\.due).min() ?? state.now
                        if nextDue > state.now { state.now = nextDue }
                        await drainDueSleeps()
                    }
                }

                #expect(state.pendingSends.isEmpty, "seed=\(seed) \(stepLabel): pending sends did not drain")
                #expect(state.pendingSleeps.isEmpty, "seed=\(seed) \(stepLabel): pending retry sleeps did not drain")

                guard let dest = state.activeHubDest, let group = state.activeHubGroup else { return }
                let hubState = state.hubs[dest] ?? HubReferenceState()
                #expect(
                    hubState.pushToStartToken == state.livePushToStartToken,
                    "seed=\(seed) \(stepLabel): pushToStartToken mismatch hub=\(String(describing: hubState.pushToStartToken)) expected=\(String(describing: state.livePushToStartToken))"
                )
                #expect(
                    hubState.activityID == state.liveRunningActivity?.id,
                    "seed=\(seed) \(stepLabel): activityID mismatch hub=\(String(describing: hubState.activityID)) expected=\(String(describing: state.liveRunningActivity?.id))"
                )
                #expect(
                    hubState.pushToken == state.liveRunningActivity?.pushToken,
                    "seed=\(seed) \(stepLabel): pushToken mismatch hub=\(String(describing: hubState.pushToken)) expected=\(String(describing: state.liveRunningActivity?.pushToken))"
                )

                // Post-convergence idempotency: recovery hooks must send zero extra reports.
                let sentBeforeIdle = state.totalSentCount
                _ = controller.foreground()
                _ = controller.reconnected(group: group)
                _ = controller.pairingRecovered()
                _ = controller.pushRegistrationRecovered(groups: [group], force: false)
                await pumpYields()
                #expect(
                    state.totalSentCount == sentBeforeIdle && state.pendingSends.isEmpty,
                    "seed=\(seed) \(stepLabel): redundant sends emitted after convergence"
                )
            }

            // Start half the seeds unpaired and half paired.
            if rng.bool() {
                let first = state.allocateHub()
                state.target = first
                state.activeHubDest = first.destination
                state.activeHubGroup = first.group
                state.knownDestinationSet = true
            }

            for step in 0..<48 {
                let op = rng.int(in: 0..<12)
                switch op {
                case 0:
                    // Rotate push-to-start token.
                    state.nextStartTokenNum += 1
                    let tok = "start-\(seed)-\(state.nextStartTokenNum)"
                    state.livePushToStartToken = tok
                    _ = controller.reportPushToStartToken(tok)
                case 1:
                    // Start a new activity (ending the previous one as ActivityKit does) or rotate current token.
                    state.nextPushTokenNum += 1
                    if let running = state.liveRunningActivity, rng.bool() {
                        let rotated = LiveActivityController.RunningActivity(id: running.id, pushToken: "tok-\(seed)-\(state.nextPushTokenNum)")
                        state.liveRunningActivity = rotated
                        _ = controller.reportActivityPushToken(activityID: rotated.id, token: rotated.pushToken)
                    } else {
                        if let prev = state.liveRunningActivity {
                            state.liveRunningActivity = nil
                            if state.knownDestinationSet, let dest = state.activeHubDest {
                                state.exclusiveEndedOwner[prev.id] = dest
                            }
                            _ = controller.reportActivityEnded(activityID: prev.id)
                        }
                        state.nextActivityNum += 1
                        let created = LiveActivityController.RunningActivity(
                            id: "act-\(seed)-\(state.nextActivityNum)",
                            pushToken: "tok-\(seed)-\(state.nextPushTokenNum)"
                        )
                        state.liveRunningActivity = created
                        _ = controller.reportActivityPushToken(activityID: created.id, token: created.pushToken)
                    }
                case 2:
                    // Background push-started activity discovered only via live snapshot on recovery.
                    if state.liveRunningActivity == nil {
                        state.nextActivityNum += 1
                        state.nextPushTokenNum += 1
                        state.liveRunningActivity = LiveActivityController.RunningActivity(
                            id: "act-push-\(seed)-\(state.nextActivityNum)",
                            pushToken: "tok-push-\(seed)-\(state.nextPushTokenNum)"
                        )
                    }
                case 3:
                    // End current running activity.
                    if let running = state.liveRunningActivity {
                        state.liveRunningActivity = nil
                        if state.knownDestinationSet, let dest = state.activeHubDest {
                            state.exclusiveEndedOwner[running.id] = dest
                        }
                        _ = controller.reportActivityEnded(activityID: running.id)
                    }
                case 4:
                    // Overflow burst of > maxPendingEnded ended activities while offline or mid-flight.
                    state.refusing = true
                    if let running = state.liveRunningActivity {
                        state.liveRunningActivity = nil
                        if state.knownDestinationSet, let dest = state.activeHubDest {
                            state.exclusiveEndedOwner[running.id] = dest
                        }
                        _ = controller.reportActivityEnded(activityID: running.id)
                    }
                    for _ in 0..<(LiveActivityController.maxPendingEnded + 3) {
                        state.nextActivityNum += 1
                        let id = "act-burst-\(seed)-\(state.nextActivityNum)"
                        if state.knownDestinationSet, let dest = state.activeHubDest {
                            state.exclusiveEndedOwner[id] = dest
                        }
                        _ = controller.reportActivityEnded(activityID: id)
                    }
                case 5:
                    // Toggle network refusal.
                    state.refusing.toggle()
                case 6:
                    // Resolve one pending in-flight send (success, failure, or cancellation).
                    if !state.pendingSends.isEmpty {
                        let idx = rng.int(in: 0..<state.pendingSends.count)
                        let roll = rng.int(in: 0..<5)
                        if roll == 0 {
                            await resolvePendingSend(at: idx, succeed: false, cancelled: true)
                        } else if state.refusing || roll == 1 {
                            await resolvePendingSend(at: idx, succeed: false)
                        } else {
                            await resolvePendingSend(at: idx, succeed: true)
                        }
                    }
                case 7:
                    // Advance fake clock and wake any due retry timer.
                    let delta = TimeInterval(rng.int(in: 1..<320))
                    state.now = state.now.addingTimeInterval(delta)
                    await drainDueSleeps()
                case 8:
                    // App foreground or reconnect (primary or unrelated group).
                    if rng.bool() {
                        _ = controller.foreground()
                    } else if let group = state.activeHubGroup {
                        _ = controller.reconnected(group: rng.bool() ? group : "unrelated-group")
                    }
                case 9:
                    // Switch primary hub without `forgetHubReports()` (simulates removing primary group while another exists).
                    let next = state.allocateHub()
                    state.target = next
                    state.activeHubDest = next.destination
                    state.activeHubGroup = next.group
                    state.knownDestinationSet = true
                    if rng.bool() {
                        _ = controller.pairingRecovered()
                    } else {
                        _ = controller.foreground()
                    }
                case 10:
                    // Unpair / sign-out (`forgetHubReports()`), optionally leaving stale send to unwind later
                    // and delivering a late `.ended` for the old activity.
                    let oldRunningID = state.liveRunningActivity?.id
                    state.currentGeneration += 1
                    controller.forgetHubReports()
                    state.liveRunningActivity = nil
                    state.target = nil
                    state.activeHubDest = nil
                    state.activeHubGroup = nil
                    state.knownDestinationSet = false
                    if let oldRunningID, rng.bool() {
                        _ = controller.reportActivityEnded(activityID: oldRunningID)
                    }
                    // Immediately pair a fresh hub half the time before any old cancelled send unwinds.
                    if rng.bool() {
                        let fresh = state.allocateHub()
                        state.target = fresh
                        state.activeHubDest = fresh.destination
                        state.activeHubGroup = fresh.group
                        state.knownDestinationSet = true
                        _ = controller.pairingRecovered()
                    }
                default:
                    // Hub retired push registration (409) and PushRegistrar re-registered: wipe hub row + force recovery.
                    if let dest = state.activeHubDest, let group = state.activeHubGroup {
                        state.hubs[dest] = HubReferenceState()
                        _ = controller.pushRegistrationRecovered(groups: [group], force: true)
                    }
                }

                await pumpYields(4)

                // Mid-run convergence checkpoints verify invariants repeatedly across lifecycle phases.
                if step == 23 {
                    await verifyConvergence(stepLabel: "mid-run")
                }
            }

            await verifyConvergence(stepLabel: "final")
            #expect(
                state.maxInFlightWithinGeneration <= 1,
                "seed=\(seed): concurrent sends within same generation (\(state.maxInFlightWithinGeneration))"
            )
            #expect(
                state.crossDestinationLeaks.isEmpty,
                "seed=\(seed): cross-destination ended leaks: \(state.crossDestinationLeaks)"
            )
        }
    }
}

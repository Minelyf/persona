import Foundation
import PersonaWire
import SwiftUI
import Testing
import UIKit
@testable import Persona

/// One count rule and one row state mark (#4538, #51731, docs/design/proposals/marks-and-badges.md): a count shows
/// nothing at zero and "99+" past 99 wherever it is drawn, a dense row's Unread is green, never the Needs You blue,
/// and foreground replies are visually distinct from background-only work and background waiting.
@MainActor
struct RowMarksTests {
    private static let apple = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()

    private func rgb(_ color: Color, dark: Bool) -> [Double] {
        let c = UIColor(color).resolvedColor(with: UITraitCollection(userInterfaceStyle: dark ? .dark : .light))
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        c.getRed(&r, green: &g, blue: &b, alpha: &a)
        return [Double(r), Double(g), Double(b)]
    }

    private func makeSession(
        state: String,
        backgroundWorking: Bool = false,
        backgroundWaiting: Bool = false,
        updatedAt: String? = "2026-12-31T10:00:00Z"
    ) throws -> Session {
        var parts = [
            #""machine_id":"mac""#,
            #""session_id":"s1""#,
            #""title":"Chat""#,
            #""cwd":"/""#,
            #""status":"idle""#,
            #""state":"\#(state)""#,
            #""background_working":\#(backgroundWorking ? "true" : "false")"#,
            #""background_waiting":\#(backgroundWaiting ? "true" : "false")"#,
        ]
        if let updatedAt {
            parts.append(#""updated_at":"\#(updatedAt)""#)
        }
        return try JSON.decoder.decode(Session.self, from: Data(("{" + parts.joined(separator: ",") + "}").utf8))
    }

    @Test func countTextHidesZeroAndCapsPast99() {
        #expect(CountBadge.text(0) == nil)
        #expect(CountBadge.text(-3) == nil)
        #expect(CountBadge.text(1) == "1")
        #expect(CountBadge.text(99) == "99")
        #expect(CountBadge.text(100) == "99+")
        #expect(CountBadge.text(12_345) == "99+")
    }

    @Test func rowMarkColorsFollowTheStatusPalette() {
        #expect(RowStateMark.dot(.needsYou) == StatusPalette.needsYou.dot)
        #expect(RowStateMark.dot(.unread) == StatusPalette.unread.dot)
        for state in [AgentState.working, .idle, .offline, .unknown] {
            #expect(RowStateMark.dot(state) == nil, "\(state)")
        }
    }

    /// Scheme A classification (#51731): Needs You and Unread always win; foreground working spins amber; background-only
    /// work (own background tasks/workflows or subordinate Agents under an idle row) shows the neutral background-working
    /// waveform; pure background waiting shows the waiting clock; everything else draws nothing.
    @Test func rowStateMarkDistinguishesForegroundBackgroundWorkingAndWaiting() {
        // Needs You and Unread take priority over every background or subordinate activity flag.
        for working in [false, true] {
            for bgWork in [false, true] {
                for bgWait in [false, true] {
                    #expect(RowStateMark.resolve(state: .needsYou, working: working,
                                                 backgroundWorking: bgWork, backgroundWaiting: bgWait) == .needsYou)
                    #expect(RowStateMark.resolve(state: .unread, working: working,
                                                 backgroundWorking: bgWork, backgroundWaiting: bgWait) == .unread)
                }
            }
        }

        // Foreground reply: own turn running (neither background-working nor background-waiting).
        #expect(RowStateMark.resolve(state: .working) == .foregroundWorking)
        #expect(RowStateMark.resolve(state: .working, working: true) == .foregroundWorking)
        #expect(RowStateMark(state: .working, working: false).spins)
        #expect(RowStateMark(state: .working, working: true).spins)

        // Background-only working: own turn ended while background work continues, or subordinate Agents run under an
        // idle/offline/unknown row.
        #expect(RowStateMark.resolve(state: .working, backgroundWorking: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(state: .working, working: true, backgroundWorking: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(state: .idle, working: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(state: .offline, working: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(state: .unknown, working: true) == .backgroundWorking)
        // Own row only waits in the background, but subordinate Agents are actively working -> backgroundWorking.
        #expect(RowStateMark.resolve(state: .working, working: true, backgroundWaiting: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(state: .working, working: true, backgroundWorking: true, backgroundWaiting: true) == .backgroundWorking)
        #expect(!RowStateMark(state: .idle, working: true).spins)
        #expect(!RowStateMark(state: .offline, working: true).spins)
        #expect(!RowStateMark(state: .working, backgroundWorking: true).spins)

        // Pure background waiting: own turn waits in the background with no active subordinate work.
        #expect(RowStateMark.resolve(state: .working, backgroundWaiting: true) == .backgroundWaiting)
        #expect(RowStateMark.resolve(state: .working, backgroundWorking: true, backgroundWaiting: true) == .backgroundWaiting)
        #expect(!RowStateMark(state: .working, backgroundWaiting: true).spins)

        // Attention dots never spin and quiet idle rows show no mark.
        #expect(!RowStateMark(state: .needsYou, working: true).spins)
        #expect(!RowStateMark(state: .unread, working: true).spins)
        #expect(RowStateMark.resolve(state: .idle) == .none)
        #expect(RowStateMark.resolve(state: .offline) == .none)
        #expect(RowStateMark.resolve(state: .unknown) == .none)
        #expect(!RowStateMark(state: .idle, working: false).spins)
    }

    @Test func backgroundPulseRespectsVisibilityAndReduceMotion() {
        #expect(RowStateMark.pulsesBackground(eligible: true, reduceMotion: false))
        #expect(!RowStateMark.pulsesBackground(eligible: false, reduceMotion: false))
        #expect(!RowStateMark.pulsesBackground(eligible: true, reduceMotion: true))
        #expect(!RowStateMark.pulsesBackground(eligible: false, reduceMotion: true))
    }

    @Test func sessionResolveAndVoiceOverStateWordDistinguishForegroundAndBackground() throws {
        let fg = try makeSession(state: "working")
        let bgWork = try makeSession(state: "working", backgroundWorking: true)
        // Waiting in the background on the wire carries `background_working: true` alongside `background_waiting: true`
        // (hub `agentview` rule: waiting in the background is background work that only waits).
        let bgWait = try makeSession(state: "working", backgroundWorking: true, backgroundWaiting: true)
        let idle = try makeSession(state: "idle")
        let needs = try makeSession(state: "needs_you")
        let unread = try makeSession(state: "unread")

        #expect(RowStateMark.resolve(fg) == .foregroundWorking)
        #expect(RowStateMark.resolve(bgWork) == .backgroundWorking)
        #expect(RowStateMark.resolve(bgWait) == .backgroundWaiting)
        #expect(RowStateMark.resolve(bgWait, working: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(idle, working: true) == .backgroundWorking)
        #expect(RowStateMark.resolve(idle, working: false) == .none)
        #expect(RowStateMark.resolve(needs, working: true) == .needsYou)
        #expect(RowStateMark.resolve(unread, working: true) == .unread)

        // VoiceOver labels distinguish foreground Working from Working (Background) and Waiting in the background.
        #expect(AssistantSidebar.stateWord(for: fg) == AgentState.working.label)
        #expect(AssistantSidebar.stateWord(for: bgWork) == AgentViewWords.backgroundWorking)
        #expect(AssistantSidebar.stateWord(for: bgWait) == AgentViewWords.backgroundWaiting)
        #expect(AssistantSidebar.stateWord(for: bgWait, under: true) == AgentViewWords.backgroundWorking)
        #expect(AssistantSidebar.stateWord(for: idle, under: true) == AgentViewWords.backgroundWorking)
        #expect(AssistantSidebar.stateWord(for: needs, under: true) == AgentState.needsYou.label)
        #expect(AssistantSidebar.stateWord(for: unread, under: true) == AgentState.unread.label)
        #expect(AssistantSidebar.stateWord(for: fg) != AssistantSidebar.stateWord(for: bgWork))
        #expect(AssistantSidebar.stateWord(for: bgWork) != AssistantSidebar.stateWord(for: bgWait))
    }

    @Test func workingArcAndDuoDirectionDotKeepForegroundAmberAndBackgroundNeutral() {
        #expect(WorkingArc().color == StatusPalette.working.dot)
        #expect(WorkingArc(color: Color.secondary).color == Color.secondary)

        #expect(AssistantSidebar.duoDirectionDotColor(for: .needsYou) == StatusPalette.needsYou.dot)
        #expect(AssistantSidebar.duoDirectionDotColor(for: .unread) == StatusPalette.unread.dot)
        #expect(AssistantSidebar.duoDirectionDotColor(for: .foregroundWorking) == StatusPalette.working.dot)
        #expect(AssistantSidebar.duoDirectionDotColor(for: .backgroundWaiting) == StatusPalette.backgroundWaiting.dot)
        #expect(AssistantSidebar.duoDirectionDotColor(for: .backgroundWorking) != StatusPalette.working.dot)
        #expect(AssistantSidebar.duoDirectionDotColor(for: .none) != StatusPalette.working.dot)
    }

    /// MB-03: the sidebar drew Unread in the accent, which in the default style is the Needs You blue.
    @Test func unreadIsGreenNotTheNeedsYouBlue() throws {
        let unread = try #require(RowStateMark.dot(.unread))
        let needs = try #require(RowStateMark.dot(.needsYou))
        for dark in [false, true] {
            let u = rgb(unread, dark: dark), n = rgb(needs, dark: dark)
            #expect(u[1] > u[2], "unread is not green, dark: \(dark)")
            #expect(n[2] > n[1], "needs you is not blue, dark: \(dark)")
        }
    }

    /// The rows that drew their own state with private `mark()` copies now go through `RowStateMark`.
    @Test func sidebarRowsUseTheSharedMark() throws {
        for file in ["Persona/Views/Assistant/AssistantSidebar.swift", "Persona/Views/Assistant/AutoConversationsView.swift"] {
            let source = try String(contentsOf: Self.apple.appending(path: file), encoding: .utf8)
            #expect(source.contains("RowStateMark("), "\(file)")
            #expect(!source.contains("private func mark("), "\(file) draws its own state mark again")
            #expect(!source.contains("Circle().fill(Theme.accent)"), "\(file) marks a state in the accent")
            #expect(!source.contains(".solid(Theme.needsYou)"), "\(file) draws a needs-you count solid; use .needs")
        }
    }

    @Test func sidebarUsesThePassiveBadgeForStarredInBothStyles() throws {
        let sidebar = try String(contentsOf: Self.apple.appending(path: "Persona/Views/Assistant/AssistantSidebarRowBuilders.swift"), encoding: .utf8)
        let places = try String(contentsOf: Self.apple.appending(path: "Persona/Views/Assistant/AssistantSidebarPlaces.swift"), encoding: .utf8)
        #expect(places.range(of: #"id: "sidebar-starred", count: count,\s+badgeLook: \.neutral"#,
                             options: .regularExpression) != nil)
        #expect(places.range(of: #"id: "sidebar-inbox", count: InboxStore.shared.unreadCount,\s+badgeLook: \.needs"#,
                             options: .regularExpression) != nil)
        // Both styles draw the one badge `action` builds from its look via the unified `sidebarActionRow` (#21739).
        #expect(sidebar.contains("sidebarActionRow(title, symbol: symbol, selected: selected, iconTint: iconTint, tintOnDuoRegular: true, run: run, badge: badge)"))
        #expect(sidebar.components(separatedBy: "CountBadge(count: count, look: badgeLook)").count == 2)
    }
}

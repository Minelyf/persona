import Foundation
import SwiftUI
import Testing
@testable import Persona

/// `ExtensionViewModel.opens(_:item:owner:)` belongs to the `Persona` target (`MainActor` default isolation).
@MainActor
struct ExtensionConversationLinkTests {
    @Test func onlyASpaceConversationOpens() throws {
        let url = try #require(URL(string: "persona://tracks/computer-example/reading/session-example"))
        #expect(ExtensionConversationLink.session(url) == SessionKey(machineID: "computer-example", sessionID: "session-example"))
        #expect(ExtensionViewModel.opens(url, item: nil, owner: "space-conversations"))
        #expect(!ExtensionViewModel.opens(url, item: nil, owner: "other"))
        #expect(ExtensionConversationLink.session(URL(string: "persona://tracks/computer-example/health/session-example")!) == nil)
        #expect(ExtensionConversationLink.session(URL(string: "persona://settings/extensions/space-conversations")!) == nil)
        #expect(ExtensionConversationLink.session(URL(string: "https://example.com/tracks/computer-example/reading/session-example")!) == nil)
    }
    @Test func everyOutcomeClosesTheExtensionBeforeOpeningAConversation() throws {
        let folder = FileManager.default.temporaryDirectory.appending(path: "space-outcome-" + UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: folder) }
        let app = AppModel(stateFolder: folder)
        app.extensionOpen = ExtensionSystemOpen(link: .init(owner: "space-conversations", ui: "home", group: ""))
        let url = try #require(URL(string: "persona://tracks/computer-example/reading/session-example"))
        var target: LinkTarget?
        ExtensionOutcome.show(.init(url: url), app: app, link: Binding(get: { target }, set: { target = $0 }))
        #expect(app.extensionOpen == nil && target == nil)
        #expect(app.assistantCurrent == SessionKey(machineID: "computer-example", sessionID: "session-example"))
    }

}

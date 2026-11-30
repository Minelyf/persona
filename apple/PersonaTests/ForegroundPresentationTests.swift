import Testing
import UserNotifications
@testable import Persona

/// A notification while Persona is in front (#18008): another chat's is a light banner in the app, not the system's
/// banner and sound; an urgent one and one that names no chat stay the system's; the chat on screen shows nothing.
struct ForegroundPresentationTests {
    private let here = SessionKey(group: "g", machineID: "m", sessionID: "here")
    private let other = SessionKey(group: "g", machineID: "m", sessionID: "other")

    @Test func anotherChatsRoutineNotificationIsALightBanner() {
        let p = ForegroundPresentation.of(key: other, visible: here, quiet: false, urgent: false)
        #expect(p == .inApp)
        #expect(p.options == [.list]) // in Notification Center, no banner, no sound
        #expect(!p.options.contains(.banner) && !p.options.contains(.sound))
        // Nothing on screen (the chat list, Settings): still not the system's banner.
        #expect(ForegroundPresentation.of(key: other, visible: nil, quiet: false, urgent: false) == .inApp)
    }

    @Test func anUrgentOneStaysTheSystems() {
        let p = ForegroundPresentation.of(key: other, visible: here, quiet: false, urgent: true)
        #expect(p == .system && p.options == [.banner, .sound, .list])
    }

    @Test func theChatOnScreenAndQuietTasksShowNothing() {
        #expect(ForegroundPresentation.of(key: here, visible: here, quiet: false, urgent: true).options.isEmpty)
        #expect(ForegroundPresentation.of(key: other, visible: here, quiet: true, urgent: false).options.isEmpty)
    }

    @Test func oneThatNamesNoChatIsTheSystemsAsBefore() {
        #expect(ForegroundPresentation.of(key: nil, visible: here, quiet: false, urgent: false) == .system)
    }

    @Test func theBannersWords() {
        #expect(ForegroundPresentation.words(title: "Claude asks", body: " Which branch? ") == "Claude asks\nWhich branch?")
        #expect(ForegroundPresentation.words(title: "", body: "Done") == "Done")
        #expect(ForegroundPresentation.words(title: " ", body: "").isEmpty)
    }

    /// The light banner never cuts short a toast with a button or a pending step (an Undo counting down).
    @Test @MainActor func itNeverReplacesAnUndo() {
        #expect(ForegroundPresentation.mayReplace(nil))
        #expect(ForegroundPresentation.mayReplace(Toast("Copied", style: .success)))
        #expect(!ForegroundPresentation.mayReplace(.messageDeleted {}))
        #expect(!ForegroundPresentation.mayReplace(Toast("Archived", onDismiss: {})))
        #expect(ForegroundPresentation.mayReplace(.foreground("Claude asks") {}) == false) // it has Open
    }
}

/// Persona's own ask for notifications (HIG-069, #18008): only when never asked, on a paired device, not closed, and
/// at the moment they start to matter.
struct PushPermissionAskTests {
    @Test func theMoment() {
        #expect(!PushPermissionAsk.moment(onChecklist: false, needsYou: 0, going: 0)) // a cold launch: not yet
        #expect(PushPermissionAsk.moment(onChecklist: true, needsYou: 0, going: 0))  // the readiness step
        #expect(PushPermissionAsk.moment(onChecklist: false, needsYou: 1, going: 0)) // the first Needs you card
        #expect(PushPermissionAsk.moment(onChecklist: false, needsYou: 0, going: 1)) // the first agent at work
    }

    @Test func whenItShows() {
        #expect(PushPermissionAsk.shows(paired: true, allowed: nil, dismissed: false, moment: true))
        #expect(!PushPermissionAsk.shows(paired: true, allowed: nil, dismissed: false, moment: false))
        #expect(!PushPermissionAsk.shows(paired: true, allowed: true, dismissed: false, moment: true))  // allowed: silent
        #expect(!PushPermissionAsk.shows(paired: true, allowed: false, dismissed: false, moment: true)) // denied: the Settings notice
        #expect(!PushPermissionAsk.shows(paired: true, allowed: nil, dismissed: true, moment: true))
        #expect(!PushPermissionAsk.shows(paired: false, allowed: nil, dismissed: false, moment: true))
    }
}

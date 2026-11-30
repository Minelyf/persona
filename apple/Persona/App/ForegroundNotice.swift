import UserNotifications

/// How a notification shows while Persona is in front (#18008). One about the chat on screen, or about a quiet task's
/// agent (#1731, the main conversation's to tell), shows nothing. One about another chat is a light banner inside the
/// app (`Toast.foreground`) and stays in Notification Center, without the system's banner or sound, so a background
/// task does not chime over the conversation the user is in. An urgent one (time-sensitive: the hub keeps that level
/// for an approval an agent is blocked on, server/internal/hub/push_interruption.go) and one that names no chat (a
/// reminder, an extension's, a pairing receipt, a call) the system shows as before. Pushes while Persona is in the
/// background never come here: the system shows them as the hub sent them.
nonisolated enum ForegroundPresentation: Equatable, Sendable {
    case hidden
    case system
    case inApp

    static func of(key: SessionKey?, visible: SessionKey?, quiet: Bool, urgent: Bool) -> Self {
        guard let key else { return .system }
        if key == visible || quiet { return .hidden }
        return urgent ? .system : .inApp
    }

    /// What `userNotificationCenter(_:willPresent:)` hands the system.
    var options: UNNotificationPresentationOptions {
        switch self {
        case .hidden: []
        case .system: [.banner, .sound, .list]
        case .inApp: [.list]
        }
    }

    /// The light banner's words: the notification's title and body, the empty ones left out.
    static func words(title: String, body: String) -> String {
        [title, body].map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }.joined(separator: "\n")
    }

    /// Whether the light banner may take the toast's place: never over one with a button or a pending step (an Undo
    /// still counting down), which a notification would cut short. The notification is in Notification Center anyway.
    @MainActor static func mayReplace(_ toast: Toast?) -> Bool {
        guard let toast else { return true }
        return toast.action == nil && toast.secondary == nil && toast.onDismiss == nil
    }
}

extension Toast {
    /// The light banner of a notification about another chat (`ForegroundPresentation.inApp`): its words, and Open,
    /// which opens that chat as tapping the notification would.
    static func foreground(_ words: String, open: @escaping @MainActor () -> Void) -> Toast {
        Toast(words, style: .info, action: Action(title: String(localized: "Open"), run: open))
    }
}

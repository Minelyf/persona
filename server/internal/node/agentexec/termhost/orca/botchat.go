package orca

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orcahost"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/orcahost/orcawire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionhistory/historywire"
	"github.com/nwverse/persona/server/internal/wireids"
)

// BlockedFolders are the computer's blocked Agent folders.
type BlockedFolders interface {
	BlocksAgents() bool // any
	AgentPathBlocked(folder string) bool
}

// RefuseBlockedBot refuses method when it is about a chat of a bot in a blocked folder, which is handled in Orca alone (#51007,
// proto.RefusedForBlockedBot). path, homes and cwd are BlockedBotChat's. While no folder is blocked it looks at nothing.
func RefuseBlockedBot(ctx context.Context, method string, raw json.RawMessage, path func() string, homes *orcahost.BotHomes, cwd func(session string) string,
	dirs BlockedFolders) error {
	if !proto.RefusedForBlockedBot(method) || !dirs.BlocksAgents() {
		return nil
	}
	for _, session := range proto.SessionsOfCall(raw) {
		if BlockedBotChat(path(), homes, session, cwd, dirs.AgentPathBlocked) {
			return proto.BotBlockedRefusal(i18n.T(i18n.From(ctx), "rpc-errors.bot_blocked"))
		}
	}
	return nil
}

// AboutChats has a first look at a call to the node: it answers proto.MethodSessionsBots, and refuses what RefuseBlockedBot does. done is
// false for a call that goes on as any other.
func AboutChats(ctx context.Context, method string, raw json.RawMessage, path func() string, homes *orcahost.BotHomes, cwd func(session string) string,
	dirs BlockedFolders) (answer any, err error, done bool) {
	if method == proto.MethodSessionsBots {
		var req proto.SessionsBotsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		return chatsOfBots(path(), req.Sessions), nil, true
	}
	err = RefuseBlockedBot(ctx, method, raw, path, homes, cwd, dirs)
	return nil, err, err != nil
}

// blockedChats are the chats that the book at path has as a bot's which is blocked, or which work in a blocked folder, by the ids
// they can be listed by, and whose they are. The agent's own is what a chat is listed by from its transcript when Orca does not list it, as
// while Orca does not run. The bot is marked as blocked when its own folder is, since the manager may not know that folder.
func blockedChats(path string, blocks func(folder string) bool) map[string]proto.BotRef {
	book, living, blocked := OpenBook(path).byOrca, map[string]string{}, map[string]proto.BotRef{}
	for _, e := range book {
		if e.Home {
			living[firstOf(string(e.BotID), e.Bot)] = e.Cwd
		}
	}
	for _, e := range book {
		bot := firstOf(string(e.BotID), e.Bot)
		if bot == "" {
			continue
		}
		whole := living[bot] != "" && blocks(living[bot])
		if !whole && (e.Cwd == "" || !blocks(e.Cwd)) {
			continue
		}
		for _, session := range sessionsOf(e) {
			blocked[session] = proto.BotRef{ID: proto.BotID(e.BotID), Name: e.Bot, Blocked: whole}
		}
	}
	return blocked
}

// sessionsOf are the ids that the chat e can be listed by: its Persona session, and its agent's own session where that is another.
func sessionsOf(e *Entry) []string {
	if e.Provider == "" || e.Provider == e.Persona {
		return []string{e.Persona}
	}
	return []string{e.Persona, e.Provider}
}

// ofBlockedBot is whose chat s is, as blocked has it: by the id that it is listed by, or by its Codex thread, since one in a Codex home of
// its own is listed by an id made of both.
func ofBlockedBot(blocked map[string]proto.BotRef, s *proto.Session) (proto.BotRef, bool) {
	bot, ok := blocked[s.SessionID]
	if !ok && s.SourceThreadID != "" {
		bot, ok = blocked[s.SourceThreadID]
	}
	return bot, ok
}

// MarkBots puts on list, the sessions of the computer, whose chats they are. Of a blocked bot's the book tells it by the session's id, with
// or without Orca: the manager keeps their words back by it, and the state of a task that has one goes on. The rest is
// orcahost.LinkBotRuns'.
func MarkBots(list []proto.Session, path func() string, homes *orcahost.BotHomes, dirs BlockedFolders) {
	if dirs.BlocksAgents() {
		blocked := blockedChats(path(), dirs.AgentPathBlocked)
		for i := range list {
			s := &list[i]
			if bot, ok := ofBlockedBot(blocked, s); ok && !s.Assistant && !s.IsBot() {
				s.SetBot(&bot)
				s.Asks, s.AsksRead = "", true // as any chat of a bot's
			}
		}
	}
	orcahost.LinkBotRuns(list, homes)
}

// Told is answer, what the computer says to a call, without the chats that the book at path has as a blocked bot's when it is about many
// sessions: their history, or a search through what they say. While no folder is blocked it looks at nothing.
func Told(answer any, path func() string, dirs BlockedFolders) any {
	switch told := answer.(type) {
	case historywire.Answer:
		if dirs.BlocksAgents() {
			blocked := blockedChats(path(), dirs.AgentPathBlocked)
			told.Rows = slices.DeleteFunc(slices.Clone(told.Rows), func(row historywire.Row) bool { _, is := ofBlockedBot(blocked, &row.Session); return is })
		}
		return told
	case devicewire.SessionsSearchReply:
		if dirs.BlocksAgents() {
			blocked := blockedChats(path(), dirs.AgentPathBlocked)
			told.Sessions = slices.DeleteFunc(slices.Clone(told.Sessions), func(s devicewire.SearchSession) bool { _, is := blocked[s.SessionID.String()]; return is })
		}
		return told
	}
	return answer
}

// chatsOfBots says of sessions what the book at path has: which are a bot's chat, closed ones and earlier Home Chats too, and which were
// seen to be nobody's (Entry.Nobodys). It goes by the session's id and the bot's. Any other is not known: one that the book does not
// have, one whose bot it has by its name alone, and one that it has without a word on whose it is, or in a bot's own folder.
func chatsOfBots(path string, sessions []wireids.SessionID) proto.SessionsBots {
	asked := map[string]bool{}
	for _, id := range sessions {
		asked[id.String()] = true
	}
	book, living, got := OpenBook(path).byOrca, map[orcawire.BotID]string{}, proto.SessionsBots{Chats: []proto.SessionOfBot{}}
	for _, e := range book {
		if e.Home {
			living[e.BotID] = e.Cwd
		}
	}
	atHome := func(e *Entry) bool {
		return slices.ContainsFunc(slices.Collect(maps.Values(living)), func(home string) bool { return orcahost.UnderBot(e.Cwd, home) })
	}
	for _, e := range book {
		for _, session := range sessionsOf(e) {
			switch id := wireids.SessionID(session); {
			case !asked[session]:
			case e.BotID != "":
				got.Chats = append(got.Chats, proto.SessionOfBot{SessionID: id, Bot: proto.BotRef{ID: proto.BotID(e.BotID), Name: e.Bot}, Folder: e.Cwd, Home: living[e.BotID]})
			case e.Nobodys && e.Bot == "" && !atHome(e):
				got.Nobodys = append(got.Nobodys, id)
			default:
				got.Unknown = append(got.Unknown, id)
			}
		}
	}
	return got
}

// BlockedBotChat: the Persona session is a chat of a bot whose folder blocks says is blocked. A chat is a bot's when the bridge
// lists it as one now (homes) or the book at path has it as one, closed chats and earlier Home Chats among them, and when it works
// in a bot's home folder, as the runs do that a bot starts by itself (orcahost.LinkBotRuns). cwd is where a session works, "" when
// nobody knows. The book answers while Orca is away and after a restart of the node too.
func BlockedBotChat(path string, homes *orcahost.BotHomes, session string, cwd func(session string) string, blocks func(folder string) bool) bool {
	blocked := func(folder string) bool { return folder != "" && blocks(folder) }
	living := map[string]string{} // where each bot lives, by its id or, before that is known, its name
	of := map[string]bool{}       // the bots whose chat it is
	for _, e := range OpenBook(path).byOrca {
		bot := firstOf(string(e.BotID), e.Bot)
		if bot == "" {
			continue
		}
		if e.Home {
			living[bot] = e.Cwd
		}
		if e.Persona == session || e.Provider == session {
			if of[bot] = true; blocked(e.Cwd) {
				return true
			}
		}
	}
	for bot := range of { // a chat may work elsewhere: the bot's own folder counts
		if blocked(living[bot]) {
			return true
		}
	}
	at := slices.AppendSeq(homes.Folders(), maps.Values(living))
	if len(at) == 0 {
		return false // no bot is known here
	}
	works := cwd(session)
	return slices.ContainsFunc(at, func(home string) bool {
		return (homes.Lists(session, home) || orcahost.UnderBot(works, home)) && (blocked(home) || blocked(works))
	})
}

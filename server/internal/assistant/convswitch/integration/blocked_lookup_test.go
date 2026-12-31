package integration_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// ruledDevices are devices with one folder rule on the computer box, which know the chats known as the bot's from the lists before.
type ruledDevices struct {
	*lookupTestDevices
	// homeless: the computer has not said where its home is, so what the rule is for is known only by blocks.
	homeless bool
	oneList  bool // the hub takes the archived rows in one list with the others, as an older one does
	rule     atomic.Pointer[proto.HiddenAgentDir]
	known    []string
	// proven are sessions that the computer has said to be nobody's.
	proven atomic.Pointer[[]string]
	// asked is called whenever the rules are read, as the decoration of every row does.
	asked atomic.Pointer[func()]
	asks  atomic.Pointer[func() []string] // what LearnBotChats was given
	// orcas are the sessions that the archive has from the computer's Orca, whatever a row says of them. unread: it has not been read, and
	// any may be one.
	orcas  []string
	unread atomic.Bool
}

// Withholds is devices.Withholds: by what is known of a row's session.
func (d *ruledDevices) Withholds(machine string) func(*proto.Session) bool {
	unknown := d.UnknownOwners(machine)
	if unknown == nil {
		return nil
	}
	return func(row *proto.Session) bool {
		return slices.Contains(d.known, row.SessionID) || (d.unread.Load() || slices.Contains(d.orcas, row.SessionID)) && unknown(row.SessionID, row.Cwd)
	}
}

func (d *ruledDevices) LearnBotChats(machine string, _ any, kept func() []string) {
	if machine == "box" {
		d.asks.Store(&kept)
	}
}

func (d *ruledDevices) UnknownOwners(machine string) func(session, folder string) bool {
	if !d.blocks(machine, "") {
		return nil
	}
	return func(session, folder string) bool {
		proven := d.proven.Load()
		return d.blocks(machine, folder) && !slices.Contains(d.known, session) && (proven == nil || !slices.Contains(*proven, session))
	}
}

// nobodys has the computer say that these sessions are nobody's.
func (d *ruledDevices) nobodys(sessions ...string) { d.proven.Store(&sessions) }

func (d *ruledDevices) blocks(machine, folder string) bool {
	rule := d.rule.Load()
	return machine == "box" && rule != nil && rule.Action == proto.AgentDirBlock && (folder == "" || folder == rule.Pattern)
}

func (d *ruledDevices) HiddenAgentDirs(_ context.Context, machine string) ([]proto.HiddenAgentDir, string, error) {
	if rule := d.rule.Load(); d.homeless && rule != nil && machine == "box" {
		return []proto.HiddenAgentDir{{Pattern: "~/helper", Enabled: true, Action: rule.Action}}, "", nil
	}
	if asked := d.asked.Swap(nil); asked != nil {
		defer (*asked)() // what is said of the row by this read is from before
	}
	if rule := d.rule.Load(); rule != nil && machine == "box" {
		return []proto.HiddenAgentDir{*rule}, "/home/user", nil
	}
	return nil, "/home/user", nil
}

func (d *ruledDevices) BlocksAgentFolder(machine, folder string) bool {
	return d.blocks(machine, folder)
}

func (d *ruledDevices) BlockedBotChat(machine, session, folder string) (proto.BotRef, bool) {
	return proto.BotRef{}, d.blocks(machine, cmp.Or(folder, "/nowhere")) || d.blocks(machine, "") && slices.Contains(d.known, session)
}

func (d *ruledDevices) BlockedBotChats(machine string) []string {
	if !d.blocks(machine, "") {
		return nil
	}
	return d.known
}

func (d *ruledDevices) set(action string) {
	if action == "" {
		d.rule.Store(nil)
		return
	}
	d.rule.Store(&proto.HiddenAgentDir{Pattern: "/bots/helper", Enabled: true, Action: action})
}

func ruledLookup(t *testing.T, notKept ...string) (*ruledDevices, fleetLookupBus) {
	t.Helper()
	return ruledLookupOn(t, false, notKept...)
}

func ruledLookupOn(t *testing.T, oneList bool, notKept ...string) (*ruledDevices, fleetLookupBus) {
	t.Helper()
	row := func(machine, id, folder, bot string) proto.Session {
		s := proto.Session{MachineID: machine, SessionID: id, SourceKind: proto.SourceRuntime, SourceInstanceID: proto.EngineOrca, Title: "SECRET " + id, Cwd: folder, Status: proto.StatusIdle, UpdatedAt: time.Now().Add(-time.Hour).UTC()}
		if bot != "" {
			s.SetBot(&proto.BotRef{ID: proto.BotID(bot), Name: "Helper"})
		}
		return s
	}
	archived := func(s proto.Session, is bool) proto.Session { s.Archived = is; return s }
	working := func(s proto.Session) proto.Session { // as the highlights have it
		s.Status, s.State, s.UpdatedAt = proto.StatusWorking, proto.StateWorking, time.Now().UTC()
		return s
	}
	store := newHandoffTestStore()
	other := archived(row("box", "other-tool", "/bots/helper", ""), true)
	other.SourceInstanceID = "another"
	// What the archive keeps of chats that the computer lists no more: a bot's, one that was put back, one from before records said whose
	// it is, two that nobody has said it of, one of them put back, one in another folder, and one of another tool's.
	kept := []proto.Session{archived(row("box", "old", "/bots/helper", "b1"), true), archived(row("box", "put-back", "/bots/helper", "b1"), false),
		archived(row("box", "from-before", "/bots/helper", ""), true), archived(row("box", "old-plain", "/bots/helper", ""), true), archived(row("box", "back-plain", "/bots/helper", ""), false),
		archived(row("box", "old-site", "/work/site", ""), true), other, archived(row("remote", "elsewhere-old", "/bots/helper", ""), true)}
	seedLookupArchives(t, store, slices.DeleteFunc(kept, func(s proto.Session) bool { return slices.Contains(notKept, s.SessionID) })...)
	devs := &ruledDevices{oneList: oneList, known: []string{"from-before", "elsewhere"}, lookupTestDevices: &lookupTestDevices{Devices: devices.New(devices.Options{}), rows: map[string][]proto.Session{
		"box": {row("box", "home", "/bots/helper", "b1"), row("box", "plain", "/bots/helper", ""), working(row("box", "second", "/bots/second", "b2")),
			working(row("box", "elsewhere", "/work/site", "b1"))},
		"remote": {row("remote", "home", "/bots/helper", "b1")},
	}}}
	return devs, fleetLookupPeer(t, store, devs)
}

// A chat of a blocked bot has no row by its id either, listed by a computer that is away or older, or made of what the archive keeps.
// Nor has one that the archive has from Orca in that folder as long as nobody has said whose it is. It has one as soon as its computer says
// that it is nobody's, while the rule stands. Another tool's session and one that the computer lists there, a record in another folder,
// another bot's chat and the same chat on another computer are read as before, and so are all when the rule only hides and once it is lifted.
func TestFleetSessionLookupOfABlockedBot(t *testing.T) {
	devs, b := ruledLookup(t)
	want := func(what string, hidden bool, gone ...string) {
		t.Helper()
		for _, id := range []string{"home", "old", "put-back", "from-before", "elsewhere", "plain", "old-plain", "back-plain", "old-site", "other-tool", "second"} {
			got := b.lookup(t, "box", wireids.SessionID(id))
			if (got == nil) != slices.Contains(gone, id) {
				t.Errorf("%s: %s: %+v", what, id, got)
			} else if got != nil && got.HiddenByDirectory() != (hidden && !slices.Contains([]string{"second", "elsewhere", "old-site"}, id)) {
				t.Errorf("%s: %s is hidden: %t", what, id, got.HiddenByDirectory())
			}
		}
		for _, id := range []wireids.SessionID{"home", "elsewhere-old"} {
			if got := b.lookup(t, "remote", id); got == nil || got.HiddenByDirectory() {
				t.Errorf("%s: %s on another computer: %+v", what, id, got)
			}
		}
		for path, ids := range map[string][]string{"/api/v1/sessions/archived": {"old", "from-before", "old-plain", "old-site", "other-tool"}, "/api/v1/agents/highlights": {"elsewhere", "second"}} {
			reply, err := buswire.Call(b.ctx, b.peer, assistantwire.HTTPMethod, assistantwire.HTTPRequest{Method: http.MethodGet, Path: path, Query: "include_hidden=1"})
			if err != nil || reply.Status != http.StatusOK {
				t.Fatalf("%s: %s: %d, %v", what, path, reply.Status, err)
			}
			for _, id := range ids {
				if listed := strings.Contains(string(reply.Body), "SECRET "+id+`"`); listed == slices.Contains(gone, id) {
					t.Errorf("%s: %s is in %s: %t", what, id, path, listed)
				}
			}
		}
	}
	want("no rule", false)
	devs.set(proto.AgentDirBlock)
	want("blocked", true, "home", "old", "put-back", "from-before", "elsewhere", "old-plain", "back-plain")
	devs.nobodys("old-plain")
	want("one is seen to be nobody's", true, "home", "old", "put-back", "from-before", "elsewhere", "back-plain")
	devs.nobodys("old-plain", "back-plain", "old", "from-before") // what is known of a bot's stands
	want("both are", true, "home", "old", "put-back", "from-before", "elsewhere")
	devs.nobodys()
	devs.set(proto.AgentDirHide)
	want("only hidden", true)
	devs.set("")
	want("lifted", false)
}

// The rule is looked at after the row: one set while a read is being answered holds for it.
func TestFleetSessionLookupWhileItsBotIsBlocked(t *testing.T) {
	devs, b := ruledLookup(t)
	for _, id := range []wireids.SessionID{"home", "old", "put-back", "from-before", "old-plain", "back-plain"} {
		var set atomic.Bool
		rule := func() { devs.set(proto.AgentDirBlock); set.Store(true) }
		devs.asked.Store(&rule)
		if got := b.lookup(t, "box", id); got != nil || !set.Load() {
			t.Errorf("%s: the rule was set meanwhile: %t, and the answer is %+v", id, set.Load(), got)
		}
		devs.asked.Store(nil)
		devs.set("")
		if b.lookup(t, "box", id) == nil {
			t.Errorf("%s is not back after the lift", id)
		}
	}
}

// wantTold waits until the ids of the rows and of the archived ones that the hub was told last of box are these.
func (b fleetLookupBus) wantTold(t *testing.T, what, listed, archived string) {
	t.Helper()
	for want := [2]string{listed, archived}; b.told.of("box") != want; {
		if err := b.peer.Notify(assistantwire.EventFleetSessionsResync, assistantwire.FleetSessionsResync{MachineID: "box"}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-b.told.changed:
		case <-b.ctx.Done():
			t.Fatalf("%s: told %q, want %q", what, b.told.of("box"), want)
		}
	}
}

// The lists of the computer, the archived one too, are told without the chats as soon as the rule is set, and with those that turn out to be
// nobody's as soon as the computer has said so.
func TestFleetListsOfABlockedBot(t *testing.T) {
	devs, b := ruledLookup(t)
	b.wantTold(t, "no rule", "back-plain elsewhere home plain put-back second", "from-before old old-plain old-site other-tool")
	devs.set(proto.AgentDirBlock)
	b.wantTold(t, "blocked", "plain second", "old-site other-tool")
	devs.nobodys("back-plain", "old-plain")
	b.wantTold(t, "seen to be nobody's", "back-plain plain second", "old-plain old-site other-tool")
	devs.nobodys()
	devs.set("")
	b.wantTold(t, "lifted", "back-plain elsewhere home plain put-back second", "from-before old old-plain old-site other-tool")
}

var _ assistant.AgentDirs = (*ruledDevices)(nil)

// fleetTold keeps the lists a manager told, by computer: the ids of the rows apps see, and of the archived ones.
type fleetTold struct {
	lists   atomic.Pointer[map[string][2]string]
	changed chan struct{} // holds one while something was told since it was read last
}

func (f *fleetTold) take(event string, params json.RawMessage) {
	var list assistantwire.FleetSessions
	at := slices.Index([]string{assistantwire.EventFleetSessions, assistantwire.EventFleetArchived}, event)
	if at < 0 || json.Unmarshal(params, &list) != nil {
		return
	}
	var ids []string
	for _, row := range list.Sessions {
		ids = append(ids, row.SessionID)
	}
	slices.Sort(ids)
	next := map[string][2]string{}
	if was := f.lists.Load(); was != nil {
		for machine, lists := range *was {
			next[machine] = lists
		}
	}
	lists := next[string(list.MachineID)]
	lists[at] = strings.Join(ids, " ")
	next[string(list.MachineID)] = lists
	f.lists.Store(&next)
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

func (f *fleetTold) of(machine string) [2]string {
	if lists := f.lists.Load(); lists != nil {
		return (*lists)[machine]
	}
	return [2]string{}
}

// The chats known as a bot's are left out also when no row is there to look at that says whose it is: the archive has the last of them, in a
// record from before records did.
func TestFleetArchiveOfABlockedBotAlone(t *testing.T) {
	devs, b := ruledLookup(t, "old", "put-back", "back-plain", "old-site", "other-tool")
	devs.nobodys("old-plain")
	devs.mu.Lock()
	devs.rows["box"] = nil
	devs.mu.Unlock()
	b.wantTold(t, "no rule", "", "from-before old-plain")
	devs.set(proto.AgentDirBlock)
	b.wantTold(t, "blocked", "", "old-plain")
	if row := b.lookup(t, "box", "from-before"); row != nil {
		t.Errorf("read by its id: %+v", row)
	}
	devs.set(proto.AgentDirHide)
	b.wantTold(t, "only hidden", "", "from-before old-plain")
}

// While a folder is blocked the computer is asked whose chats the archive's sessions from its Orca are, and of no other session.
func TestFleetAsksWhoseChatsTheArchiveHas(t *testing.T) {
	devs, b := ruledLookup(t)
	b.wantTold(t, "no rule", "back-plain elsewhere home plain put-back second", "from-before old old-plain old-site other-tool")
	devs.set(proto.AgentDirBlock)
	b.wantTold(t, "blocked", "plain second", "old-site other-tool")
	want := []string{"back-plain", "from-before", "old", "old-plain", "old-site", "put-back"}
	if kept := devs.asks.Load(); kept == nil || !slices.Equal(slices.Sorted(slices.Values((*kept)())), want) {
		t.Errorf("asked about %v, want %v", kept, want)
	}
}

// So it is for a hub that takes the archived rows in one list with the others.
func TestFleetAsksForAnOlderHubToo(t *testing.T) {
	devs, b := ruledLookupOn(t, true)
	b.wantTold(t, "no rule", "back-plain elsewhere from-before home old old-plain old-site other-tool plain put-back second", "")
	devs.set(proto.AgentDirBlock)
	b.wantTold(t, "blocked", "old-site other-tool plain second", "")
	want := []string{"back-plain", "from-before", "old", "old-plain", "old-site", "put-back"}
	if kept := devs.asks.Load(); kept == nil || !slices.Equal(slices.Sorted(slices.Values((*kept)())), want) {
		t.Errorf("asked about %v, want %v", kept, want)
	}
	devs.nobodys("old-plain", "back-plain")
	b.wantTold(t, "seen to be nobody's", "back-plain old-plain old-site other-tool plain second", "")
}

// What a computer lists from a transcript says neither whose chat it is nor that it was Orca's. It is out of its lists and has no row by its
// id by what is known of the session. An ordinary session there stays.
func TestFleetOfChatsListedFromTheirTranscripts(t *testing.T) {
	devs, b := ruledLookup(t)
	row := func(id string) proto.Session {
		return proto.Session{MachineID: "box", SessionID: id, Agent: "claude", Title: "SECRET " + id, Cwd: "/bots/helper", Status: proto.StatusOffline, UpdatedAt: time.Now().Add(-2 * time.Hour).UTC()}
	}
	devs.orcas = []string{"old-plain", "back-plain"}
	devs.mu.Lock()
	devs.rows["box"] = []proto.Session{row("from-before"), row("old-plain"), row("back-plain"), row("ordinary")}
	devs.mu.Unlock()
	rowless := func(what string, want ...string) {
		t.Helper()
		for _, id := range []string{"from-before", "old-plain", "back-plain", "ordinary"} {
			if got := b.lookup(t, "box", wireids.SessionID(id)); (got == nil) != slices.Contains(want, id) {
				t.Errorf("%s: %s: %+v", what, id, got)
			}
		}
	}
	b.wantTold(t, "no rule", "back-plain ordinary put-back", "from-before old old-plain old-site other-tool")
	rowless("no rule")
	devs.set(proto.AgentDirBlock)
	b.wantTold(t, "blocked", "ordinary", "old-site other-tool")
	rowless("blocked", "from-before", "old-plain", "back-plain")
	devs.nobodys("old-plain")
	b.wantTold(t, "seen to be nobody's", "ordinary", "old-plain old-site other-tool")
	rowless("seen to be nobody's", "from-before", "back-plain")
	devs.set("")
	b.wantTold(t, "lifted", "back-plain ordinary put-back", "from-before old old-plain old-site other-tool")
}

// lateArchive is a store whose archive cannot be read at first.
type lateArchive struct {
	*handoffTestStore
	devs *ruledDevices
}

func (s *lateArchive) Setting(ctx context.Context, key string, out any) (bool, error) {
	if key == "sessions.archived" && s.devs.unread.Load() {
		return false, errors.New("not read")
	}
	return s.handoffTestStore.Setting(ctx, key, out)
}

// While the archive cannot be read any session in a blocked folder may be one that it has from Orca. As soon as it is read the others are
// told again, by themselves.
func TestFleetWhileTheArchiveCannotBeRead(t *testing.T) {
	store := newHandoffTestStore()
	kept := proto.Session{MachineID: "box", SessionID: "old", SourceKind: proto.SourceRuntime, SourceInstanceID: proto.EngineOrca, Cwd: "/bots/helper", UpdatedAt: time.Now().UTC()}
	seedLookupArchives(t, store, kept)
	row := func(id, folder string) proto.Session {
		return proto.Session{MachineID: "box", SessionID: id, Cwd: folder, Status: proto.StatusIdle, UpdatedAt: time.Now().Add(-time.Hour).UTC()}
	}
	devs := &ruledDevices{orcas: []string{"old"}, lookupTestDevices: &lookupTestDevices{Devices: devices.New(devices.Options{}), rows: map[string][]proto.Session{
		"box": {row("old", "/bots/helper"), row("ordinary", "/bots/helper"), row("site", "/work/site")}, "remote": nil}}}
	devs.set(proto.AgentDirBlock)
	devs.unread.Store(true)
	b := fleetLookupPeer(t, &lateArchive{store, devs}, devs)
	b.wantTold(t, "not read", "site", "")
	devs.unread.Store(false)
	b.lookup(t, "box", "site") // which reads it, as anything does
	for b.told.of("box") != [2]string{"ordinary site", ""} {
		select {
		case <-b.told.changed:
		case <-b.ctx.Done():
			t.Fatalf("read by now, and told %q", b.told.of("box"))
		}
	}
}

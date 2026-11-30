package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/cliport"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/extmgr/githubport"
	"github.com/nwverse/persona/server/internal/githubwire"
	"github.com/nwverse/persona/server/internal/imessagewire"
	"github.com/nwverse/persona/server/internal/mailwire"
	"github.com/nwverse/persona/server/internal/netproxy"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Connectors: each source of the user's information plugs in as a connector, and the hub's pipes pick up what it
// implements — the assistant's tools (writes behind the gate), Settings › Connectors' status, realtime kicks
// (internal/connector, docs/plans/plan-connectors.md).

// addConnector registers c, refusing one that offers a tool the hub has itself ("kb_search", "phone_…"): calls go
// to the connector first. A connector may share a prefix with the hub's tools ("lark") as long as it does not offer
// them; the hub's own then move to it (docs/plans/plan-connectors.md M4).
func (h *Manager) addConnector(c connector.Connector) error {
	for _, t := range connector.ToolNames(c) {
		for _, b := range h.builtinTools() {
			if t == b || strings.HasSuffix(b, "_") && strings.HasPrefix(t, b) {
				return fmt.Errorf("connector %q: %s would shadow the hub's own", c.ID(), t)
			}
		}
	}
	return h.connectors.Add(c)
}

// builtinTools are the names of every tool the hub offers besides connectors', whether or not it is set up to offer
// them now (the phone's by their prefix: they come and go with the app), the assistant's as it last listed them (none
// while it has not connected yet: connectors register as the hub starts, and do not wait for it).
func (h *Manager) builtinTools() []string {
	names := []string{"phone_"}
	for _, t := range h.assistantToolsNow() {
		names = append(names, t.Name)
	}
	return names
}

// connectorChanged is a connector's realtime event: collect the inbox or archive soon, and run the subscriptions that
// read it (#6247), in the background: the event's caller never waits on their store.
func (h *Manager) connectorChanged(id string, scope connector.Scope) {
	switch scope {
	case connector.ScopeInbox:
		h.kickInbox()
	case connector.ScopeChats, connector.ScopeItems:
		h.kbKick(id, scope)
	}
	if subs := h.subsLive.Load(); subs != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), subscriptionKickWait)
			defer cancel()
			subs.ConnectorChanged(ctx, id)
		}()
	}
}

// subscriptionKickWait bounds how long a changed event's look at the subscriptions may take.
const subscriptionKickWait = 10 * time.Second

// callConnector runs a connector's tool for an agent or assistant conversation (by: none when the user acts in a
// connector's thread); a write the gate leaves to the user is asked on the phone like mail_send, in that conversation.
func (h *Manager) callConnector(ctx context.Context, by asker, name string, args json.RawMessage) proto.ToolResult {
	h.requestLarkCLIRecovery(ctx)
	if by.machine == "" || by.session == "" {
		ctx = connector.WithoutOwnerCaller(ctx)
	}
	if inSpace(h.askerCwd(by)) { // a space conversation's writes: on the phone each time (hubglue.go inSpace)
		ctx = connector.ConfirmEach(ctx)
	}
	// The ledger of what went out (sent_ledger.go) is told of the write with this ctx: who asked, and the card the user answered.
	trace := &sentTrace{by: by}
	ctx = context.WithValue(ctx, sentTraceKey{}, trace)
	if name == mailwire.ToolMove {
		ctx = context.WithValue(ctx, mailMoveKey{}, &mailMoveCall{})
	}
	return h.connectors.Call(ctx, name, args, func(ctx context.Context, summary string, input json.RawMessage) bool {
		class := connectorApprovalDecisionClass(name, input)
		r, id := h.approveCardWithClass(ctx, by, name, summary, input, class)
		trace.card, trace.answeredBy = id, r.AnsweredBy
		connector.TellAskOutcome(ctx, r.Outcome()) // a card nobody answered is no decline
		return r.Allow != nil && *r.Allow
	})
}

// connectorApprovalDecisionClass stamps genuine external connector writes with their owner decision class
// while leaving explicit local maintenance operations (InternalMaintenanceApproval) untagged for supervisor routing.
func connectorApprovalDecisionClass(name string, input json.RawMessage) proto.DecisionClass {
	if proto.InternalMaintenanceApproval(proto.Interaction{Kind: proto.IxPermission, ToolName: name, ToolInput: input}) {
		return ""
	}
	if class := proto.ConnectorVerbDecisionClass(connector.WriteVerb(name)); class.Valid() {
		return class
	}
	return proto.DecisionOutward
}

func (h *Manager) connectorRoutes(api *http.ServeMux) {
	h.githubAuthRoutes(api)
	h.connectorThreadRoutes(api)
	h.sentRoutes(api)
	h.sentRecallRoutes(api)
	h.chatRuleRoutes(api)
	api.HandleFunc("GET /api/v1/connectors", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"connectors": h.listedConnectors(r.Context(), r.URL.Query().Get("all") == "1")})
	})
	// Signing in, a step at a time (connector.Login): the app shows each Prompt's fields and sends them back. The
	// values (a phone number, a code, a password) go to the connector only: never into a log or a response.
	api.HandleFunc("POST /api/v1/connectors/{id}/login", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		l, ok := h.connectorLogin(w, id)
		if !ok {
			return
		}
		var body struct {
			Step   string            `json:"step"`
			Values map[string]string `json:"values"`
		}
		if err := decodeJSONBody(w, r, &body, 16<<10); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		p, err := h.connectorLoginStep(r.Context(), id, l, body.Step, body.Values)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if err := withQR(&p); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, p)
	})
	api.HandleFunc("POST /api/v1/connectors/{id}/logout", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		l, ok := h.connectorLogin(w, id)
		if !ok {
			return
		}
		if err := h.connectorLogout(r.Context(), id, l); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	// Settings › Connectors' switch: off, the connector stops and brings nothing in (Registry.SetEnabled); kept in
	// settings. An extension's connector restarts the extension (setConnectorEnabled).
	api.HandleFunc("PUT /api/v1/connectors/{id}/settings", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if h.connectors.Get(id) == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no connector %q", id))
			return
		}
		var patch connectorPatch
		if err := decodeJSONBody(w, r, &patch, 64<<10); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		if err := h.changeConnectorSettings(r.Context(), id, patch); err != nil {
			writeConnectorChangeErr(w, http.StatusBadRequest, err)
			return
		}
		for _, info := range h.listedConnectors(r.Context(), true) {
			if info.ID == id {
				writeJSON(w, info)
				return
			}
		}
	})
	// "Delete saved data" for any connector: switched off first (and kept off: on, the next sync would bring it back),
	// then what the hub kept of it goes (forgetSource, as for iMessage). Signing out is apart (/logout).
	api.HandleFunc("DELETE /api/v1/connectors/{id}/data", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == imessagewire.ID {
			h.deleteIMessage(w, r, false)
			return
		}
		if h.connectors.Get(id) == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no connector %q", id))
			return
		}
		finish, err := h.startConnectorCleanup(r.Context(), id, false)
		if err != nil {
			writeConnectorChangeErr(w, http.StatusInternalServerError, err)
			return
		}
		defer finish()
		res, err := h.forgetSource(r.Context(), id)
		if err != nil {
			h.logf("connector %s: delete: %v", id, err)
			writeForgetErr(w, err)
			return
		}
		h.logf("connector %s: deleted %d chat(s), %d person(s), %d post(s), %d knowledge item(s), %d inbox item(s)", id, res.Chats, res.People, res.Posts, res.Items, res.Inbox)
		writeJSON(w, res)
	})
	// "Delete saved knowledge base content": "Add to knowledge base" turned off first (and kept off: on, the next round
	// would bring it back), then its knowledge-base content goes. The connector keeps running: the inbox
	// and the tools are untouched.
	api.HandleFunc("DELETE /api/v1/connectors/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == imessagewire.ID {
			h.deleteIMessage(w, r, true)
			return
		}
		if h.connectors.Get(id) == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no connector %q", id))
			return
		}
		finish, err := h.startConnectorCleanup(r.Context(), id, true)
		if err != nil {
			writeConnectorChangeErr(w, http.StatusConflict, err)
			return
		}
		defer finish()
		h.deleteConnectorArchive(w, r.Context(), id)
	})
	h.imessageRoutes(api)
}

type connectorCleanup struct{ archiveOnly bool }

func (c *connectorCleanup) blocks(patch connectorPatch) bool {
	if c == nil {
		return false
	}
	if c.archiveOnly {
		return patch.Archive != nil && *patch.Archive
	}
	return patch.Enabled != nil && *patch.Enabled
}

// startConnectorCleanup reserves the transition and waits for the switch to be
// committed and applied. A failed cleanup leaves the switch off for a retry.
func (h *Manager) startConnectorCleanup(ctx context.Context, id string, archiveOnly bool) (func(), error) {
	ch := h.connectorChange(id)
	ch.mu.Lock()
	if ch.cleanup != nil {
		ch.mu.Unlock()
		return nil, errConnectorCleanupRunning
	}
	ch.cleanup = &connectorCleanup{archiveOnly: archiveOnly}
	ch.mu.Unlock()
	finish := func() {
		ch.mu.Lock()
		ch.cleanup = nil
		ch.mu.Unlock()
	}
	off := false
	patch := connectorPatch{Enabled: &off}
	if archiveOnly {
		patch = connectorPatch{Archive: &off}
	}
	if err := h.changeConnectorSettings(ctx, id, patch); err != nil {
		finish()
		return nil, err
	}
	return finish, nil
}

func (h *Manager) deleteConnectorArchive(w http.ResponseWriter, ctx context.Context, id string) {
	out, err := h.forgetArchive(ctx, id)
	h.auditConnector(ctx, id, auditConnectorArchiveDeleted, forgotten(map[string]any{"chats": out.Chats, "people": out.People, "posts": out.Posts, "items": out.Items}, err))
	if err != nil {
		h.logf("connector %s: delete the archive: %v", id, err)
		writeForgetErr(w, err)
		return
	}
	h.logf("connector %s: deleted %d chat(s), %d person(s), %d post(s), %d item(s) from the knowledge base", id, out.Chats, out.People, out.Posts, out.Items)
	writeJSON(w, sourceForgotten{KBForgotten: out})
}

// sourceForgotten is what deleting a source's data removed (DELETE /api/v1/connectors/{id}/data,
// DELETE /api/v1/imessage/data).
type sourceForgotten struct {
	assistantwire.KBForgotten
	Inbox int `json:"inbox"`
}

// forgetSource removes what the hub kept of a source (a connector's id): its knowledge-base content (and
// its index rows, project associations and cursors), and has the manager remove the inbox's items. The caller
// stops the source first. The inbox's items go whatever the knowledge base answers, and either part fails while the
// assistant (the manager) is away: asked again, the deletion finishes what is left.
func (h *Manager) forgetSource(ctx context.Context, source string) (sourceForgotten, error) {
	var out sourceForgotten
	var kerr, ierr error
	out.KBForgotten, kerr = h.forgetArchive(ctx, source)
	out.Inbox, ierr = h.forgetConnectorInbox(ctx, source)
	h.avatars.Drop(source) // the pictures its rows and pages showed
	err := errors.Join(kerr, ierr)
	h.auditConnector(ctx, source, auditConnectorDataDeleted, forgotten(map[string]any{"chats": out.Chats, "people": out.People, "posts": out.Posts, "items": out.Items, "inbox": out.Inbox}, err))
	return out, err
}

// Drain an admitted Inbox round and discard any undelivered rows of the
// stopped connector before asking the assistant to delete what it kept.
func (h *Manager) forgetConnectorInbox(ctx context.Context, source string) (int, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxRoundWait)
	defer cancel()
	h.inbox.init()
	if err := h.inbox.lock(ctx); err != nil {
		return 0, err
	}
	defer h.inbox.unlock()
	if held := h.inbox.held.Load(); held != nil {
		retained := *held
		retained.Sources = slices.DeleteFunc(slices.Clone(held.Sources), func(s assistantwire.InboxSource) bool {
			return s.ID == source
		})
		if source == "mail" {
			retained.Mail = nil
		}
		h.inbox.held.Store(&retained)
	}
	return h.forgetInbox(ctx, source)
}

// forgetArchive removes a connector's knowledge-base content, including its declared archive sources.
func (h *Manager) forgetArchive(ctx context.Context, source string) (assistantwire.KBForgotten, error) {
	if h.kbOff() {
		return assistantwire.KBForgotten{}, nil
	}
	// A big source takes a while (every chat's directory, the projects' timelines): longer than a call's default, and
	// not cut short when the app gives up waiting.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kbForgetWait)
	defer cancel()
	p := assistantwire.KBForget{Source: source}
	if c := h.connectorByID(source); c != nil {
		p.ArchiveSources = h.forgetArchiveSources(c)
	}
	f, err := buswire.Call(ctx, h.kbCaller(), assistantwire.KBForgetMethod, p)
	if err != nil {
		return assistantwire.KBForgotten{}, err
	}
	return f, nil
}

// kbForgetWait is how long deleting a source's data waits for the knowledge base.
const kbForgetWait = 10 * time.Minute

// writeForgetErr answers a deletion that failed: 503 assistant_offline while the knowledge base (the assistant's)
// is not there (its part was not deleted: the user tries again), else 500.
func writeForgetErr(w http.ResponseWriter, err error) {
	var re *rpc.Error
	switch {
	case errors.As(err, &re) && re.Code == assistantwire.CodeKBUnavailable: // connected, its knowledge base not open yet
		writeErrCode(w, http.StatusServiceUnavailable, re.Code, errors.New(re.Message))
	case kbOffline(err):
		writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, errAssistantOffline)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// withQR draws a QR step's code for the app (whatever the connector sent as QR is replaced: the code is always URL's).
// A device-code step whose URL already carries its code (`user_code=` in the query, as Lark's does) gets one too, so
// the phone can scan it instead of the code being typed (#5818); one whose page asks for the code (GitHub's) does not.
func withQR(p *connector.Prompt) error {
	p.QR = nil
	if p.Kind == connector.PromptDeviceCode {
		if !urlCarriesCode(p.URL, p.UserCode) {
			return nil
		}
	} else if p.Kind != connector.PromptQRCode {
		return nil
	}
	if p.URL == "" {
		return errors.New("a QR sign-in step without a URL")
	}
	rows, size, err := qrRows(p.URL)
	if err != nil {
		return err
	}
	p.QR = &connector.QRCode{Size: size, Rows: rows}
	return nil
}

// urlCarriesCode: raw is an https URL whose query's user_code is code, so opening it needs nothing typed.
func urlCarriesCode(raw, code string) bool {
	if code == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Query().Get("user_code") == code
}

// connectorLogin is connector id's sign-in, or writes why there is none.
func (h *Manager) connectorLogin(w http.ResponseWriter, id string) (connector.Login, bool) {
	c := h.connectors.Get(id)
	if c == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no connector %q", id))
		return nil, false
	}
	l, ok := connector.As[connector.Login](c)
	if !ok {
		writeErr(w, http.StatusConflict, fmt.Errorf("%s has no sign-in", c.Name()))
		return nil, false
	}
	return l, true
}

// restoreConnectorSwitches applies the user's switches before the connectors start. One the user never switched is
// on, unless it was added to start off (addConnectorOff: a built-in plugin's waits for the user to turn it on).
func (h *Manager) restoreConnectorSwitches(ctx context.Context) {
	cs, err := h.readConnectorSettings(ctx)
	if err != nil {
		h.logf("connectors: settings: %v", err)
	}
	for _, c := range h.connectors.All() {
		if c.ID() == "larkcli" {
			h.larkCLIRecovery.preferencesUnread.Store(err != nil)
			if err != nil {
				h.deferLarkCLIRecovery()
				_ = h.connectors.SetEnabled(c.ID(), false)
				_ = h.connectors.SetFeed(c.ID(), connector.FeedInbox, false)
				continue
			}
		}
		ch := h.connectorChange(c.ID())
		ch.mu.Lock()
		h.restoreConnectorPreferences(c, cs, err, ch)
		ch.mu.Unlock()
	}
}

// readConnectorSettings distinguishes missing/default preferences from an unread
// record. Decode only into a temporary value and bound database I/O.
func (h *Manager) readConnectorSettings(ctx context.Context) (connectorSettings, error) {
	var cs connectorSettings
	if h.store != nil {
		readCtx, cancel := context.WithTimeout(ctx, botSettingsReadTimeout)
		defer cancel()
		if _, err := h.store.Setting(readCtx, connectorSettingsKey, &cs); err != nil {
			return connectorSettings{}, err
		}
	}
	return cs, nil
}

// connectorOn says whether the user wants connector id on (their switch, or its default).
func (h *Manager) connectorOn(cs connectorSettings, id string) bool {
	on, chosen := cs.Switch[id]
	if !chosen {
		_, off := h.connectorsOff.Load(id)
		on = !off
	}
	return on
}

func (h *Manager) restoreSwitchesOf(c connector.Connector, cs connectorSettings) {
	if raw, ok := cs.Options[c.ID()]; ok {
		if o, ok := connector.As[connector.Options](c); ok {
			if err := o.SetOptions(raw); err != nil {
				h.logf("connectors: %s settings: %v", c.ID(), err)
			}
		}
	}
	for _, f := range []connector.Feed{connector.FeedArchive, connector.FeedInbox} {
		on, chosen := (*cs.feeds(f))[c.ID()]
		on = !chosen || on
		if h.connectors.Feeds(c.ID(), f) != on {
			if err := h.connectors.SetFeed(c.ID(), f, on); err != nil {
				h.logf("connectors: %s %s: %v", c.ID(), f, err)
			}
		}
	}
	if on := h.connectorOn(cs, c.ID()); h.connectors.Enabled(c.ID()) != on {
		_ = h.connectors.SetEnabled(c.ID(), on)
	}
}

// addConnectorOff registers a connector that starts switched off until the user turns it on.
func (h *Manager) addConnectorOff(c connector.Connector) error {
	if err := h.addConnector(c); err != nil {
		return err
	}
	h.connectorsOff.Store(c.ID(), true)
	return nil
}

// connectorSecrets is where connector id keeps its secret (connector.Secrets): one row of connector_secrets, sealed
// with secret.key like launchers' keys and mail passwords. Each connector is handed its own; the plain text is only
// ever in memory.
type connectorSecrets struct {
	h  *Manager
	id string
}

func (h *Manager) secretsFor(id string) connector.Secrets { return connectorSecrets{h: h, id: id} }

var errNoDatabase = errors.New("no database: nothing can be kept")

func (s connectorSecrets) Load(ctx context.Context) ([]byte, error) {
	st, _ := s.h.store.(secretStore)
	if st == nil {
		return nil, errNoDatabase
	}
	sealed, ok, err := st.ConnectorSecret(ctx, s.id)
	if err != nil || !ok {
		return nil, err
	}
	plain, err := s.h.openKey(sealed)
	if err != nil {
		return nil, fmt.Errorf("%s: the stored secret does not open (secret.key replaced?)", s.id)
	}
	return []byte(plain), nil
}

func (s connectorSecrets) Save(ctx context.Context, data []byte) error {
	st, _ := s.h.store.(secretStore)
	if st == nil {
		return errNoDatabase
	}
	sealed, err := s.h.sealKey(string(data))
	if err != nil {
		return err
	}
	if err := st.PutConnectorSecret(ctx, s.id, sealed); err != nil {
		return err
	}
	if s.id == "wechat" {
		return s.h.reportWeChatIdentity(ctx, data)
	}
	return nil
}

func (s connectorSecrets) Delete(ctx context.Context) error {
	st, _ := s.h.store.(secretStore)
	if st == nil {
		return nil
	}
	if err := st.DeleteConnectorSecret(ctx, s.id); err != nil {
		return err
	}
	if s.id == "wechat" {
		return s.h.reportWeChatIdentity(ctx, nil)
	}
	return nil
}

// startConnectors registers the connectors, applies the user's switches and runs them.
func (h *Manager) startConnectors(ctx context.Context) {
	// Recovery cannot replace the placeholder until options and switches have
	// been restored, before Registry.Start can launch its watchers.
	h.larkCLIRefreshMu.Lock()
	defer func() { h.larkCLIRefreshMu.Unlock(); h.requestLarkCLIRecovery(ctx) }()
	if h.cfg.Lark.CLI != nil {
		h.larkCLIRecovery.preferencesUnread.Store(true)
	}
	h.registerConnectors()
	h.attachExtensions(ctx) // the plugins' connectors, after the hub's own: those ids are taken
	h.migrateIMessage(ctx)  // manager.json's imessage.machine into Settings › Extensions › Messages, once (imessage_extension.go)
	h.applyIMessage()       // Messages on the Mac picked there, else manager.json's
	h.restoreConnectorSwitches(ctx)
	h.restoreGitHubSource(ctx)
	h.connectors.Start(ctx, h.connectorChanged, h.logf) // GitHub's old muted repositories move when the manager connects
}

// registerConnectors registers the connectors hub.json sets up.
func (h *Manager) registerConnectors() {
	if h.mail != nil {
		if err := h.addConnector(mailConnector{h}); err != nil {
			h.logf("mail connector: %v", err)
		}
	}
	// GitHub on every hub that has its module (githubport): hub.json's github.auth.from_machine reads that computer's
	// gh login; without it (or before it) the user signs in from the app with the device flow.
	if newGitHub := githubport.Factory(h.modules()); newGitHub != nil {
		gh := githubwire.Config{}
		if h.cfg.GitHub != nil {
			gh = *h.cfg.GitHub
		}
		if _, err := netproxy.Parse(gh.Proxy); err != nil {
			h.logf("github: %v (every GitHub request fails until it is fixed)", err)
		}
		var ghc githubwire.Connector
		if gh.Configured() {
			name := gh.Auth.FromMachine
			if m := h.localMachine(name); m != nil {
				name = m.name()
			}
			ghc = newGitHub(gh, name, h.ghToken(gh.Auth.FromMachine))
		} else {
			ghc = newGitHub(gh, "", nil)
		}
		ghc.UseSecrets(h.secretsFor("github"))
		if err := h.addConnector(ghc); err != nil {
			h.logf("github connector: %v", err)
		}
	}
	// lark-cli is a separate source from the optional Lark gateway extension. It
	// is deliberately absent when lark.cli is unset, preserving existing hubs.
	if h.cfg.Lark.CLI != nil && cliport.Available(h.modules()) {
		if err := h.syncLarkCLIProfile(context.Background()); err != nil {
			if !errors.Is(err, errBotSettingsUnread) {
				h.deferLarkCLIRecovery()
			}
			h.logf("larkcli profile sync: %v", err)
		}
		lc := h.newLarkCLIConnector(h.effectiveLarkCLIProfile(context.Background()))
		if err := h.addConnector(lc); err != nil {
			h.logf("larkcli connector: %v", err)
		}
	}
	// The Lark user sync's reads reach the knowledge base through its own connector (internal/modules/lark/larksync):
	// on every hub with the lark module; it hands over nothing until a binding has run.
	if c := h.larkSyncConnector(); c != nil {
		if err := h.addConnector(c); err != nil {
			h.logf("larksync connector: %v", err)
		}
	}
	// Messages (imessage) is registered once the extensions are there: its Mac is the extension's, else manager.json's
	// (applyIMessage, startConnectors).
}

// ghToken reads the token of machine's gh login (credential.gh_token); it never goes to a log.
func (h *Manager) ghToken(machine string) githubwire.TokenSource {
	return func(ctx context.Context, host string) (string, error) {
		m := h.localMachine(machine)
		if m == nil {
			return "", githubwire.ErrNoMachine
		}
		var out struct {
			Token string `json:"token"`
		}
		err := m.call(ctx, "credential.gh_token", map[string]any{"host": host}, &out)
		var re *rpc.Error
		switch {
		case errors.Is(err, errOffline):
			return "", githubwire.ErrOffline
		case errors.As(err, &re) && strings.HasPrefix(re.Message, "unknown method"):
			return "", githubwire.ErrNodeTooOld
		case errors.As(err, &re) && re.Code == proto.CodeNoGh:
			return "", githubwire.ErrNoGh
		case errors.As(err, &re) && re.Code == proto.CodeNotSignedIn:
			return "", githubwire.ErrNotSignedIn
		case err != nil:
			return "", fmt.Errorf("%s: %s", m.name(), githubwire.Scrub(err.Error()))
		case out.Token == "":
			return "", githubwire.ErrNotSignedIn
		}
		return out.Token, nil
	}
}

package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/fleetcount/fleetcountadapt"
	"github.com/nwverse/persona/server/internal/assistant/fleetinventory"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// protectionFacts is the root-owned snapshot adapter for fleetinventory's protection decision. Its fields are read
// under the report lock; the protected judgment itself lives in fleetinventory.
type protectionFacts struct {
	main, supervisor, mainTitle string
	pins                        []assistantwire.ConversationPin
	profile                     *assistantwire.Profile
	reportReady, settingsOK     bool
	inbox                       map[string]bool
	originWork                  map[string]proto.WorkState
	sessions                    map[string]assistantwire.SessionView
}

func (f protectionFacts) ProtectionMain() string                          { return f.main }
func (f protectionFacts) ProtectionSupervisor() string                    { return f.supervisor }
func (f protectionFacts) ProtectionMainTitle() string                     { return f.mainTitle }
func (f protectionFacts) ProtectionPins() []assistantwire.ConversationPin { return f.pins }
func (f protectionFacts) ProtectionProfile() *assistantwire.Profile       { return f.profile }
func (f protectionFacts) ProtectionReportReady() bool                     { return f.reportReady }
func (f protectionFacts) ProtectionSettingsKnown() bool                   { return f.settingsOK }
func (f protectionFacts) ProtectionInbox() map[string]bool                { return f.inbox }
func (f protectionFacts) ProtectionOriginWork() map[string]proto.WorkState {
	return f.originWork
}
func (f protectionFacts) ProtectionSessions() map[string]assistantwire.SessionView {
	return f.sessions
}

// Only full publications reuse the view caches under sentMu. Live rows may need a timed republish.
func (s *Service) attachViews(views *fleetcountadapt.Views, machine string, list []proto.Session, archived bool) time.Time {
	cards, _ := s.visiblePendingCards()
	mutes := s.loadMutes(context.Background())
	cfg, cfgOK := s.cachedSettingsRead()

	facts := protectionFacts{
		main:       cfg.Main,
		supervisor: cfg.BackgroundSupervisor,
		mainTitle:  mainTitle,
		pins:       cfg.Lists.Pins(),
		settingsOK: cfgOK,
	}
	s.fleet.rep.mu.RLock()
	facts.profile = s.fleet.rep.profile
	facts.reportReady = s.fleet.rep.got && !s.fleet.rep.stalePartial
	facts.inbox = s.fleet.rep.inbox
	facts.originWork = s.fleet.rep.originWork
	facts.sessions = s.fleet.rep.sessions
	s.fleet.rep.mu.RUnlock()

	return fleetinventory.AttachViews(
		views, machine, list, archived, time.Now(), cards,
		mutes.Sessions, mutes.Spaces, mutes.Allowed,
		s.agentPrefs(),
		func(id string) (time.Time, bool) { return s.fleet.list.LastUserMessage(machine, id) },
		facts,
	)
}

func (s *Service) attachArchivedViews(machine string, rows []proto.Session) {
	s.attachViews(&s.fleet.archViews, machine, rows, true)
}

func (s *Service) projectSupervision(list []proto.Session) {
	s.fleet.rep.mu.RLock()
	defer s.fleet.rep.mu.RUnlock()
	fleetinventory.ProjectSupervision(list, s.fleet.rep.originWork, s.fleet.rep.sessions)
}

package assistant

import (
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// TestMutedAsConcurrentSettings keeps the root lock wiring between the hub's mute snapshot and the decision
// (fleetinventory.MutedAs): settings updates under mutesMu must never be read half-written by list decoration.
func TestMutedAsConcurrentSettings(t *testing.T) {
	s := withKnowledge(&Service{})
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-start
		for range 1000 {
			s.setMutes(assistantwire.Mutes{})
			s.setMutes(assistantwire.Mutes{Allowed: []string{"mac/s1"}})
			s.setMutes(assistantwire.Mutes{Sessions: []string{"mac/other"}, Spaces: []string{"mac/app"}, Allowed: []string{"mac/s1"}})
		}
	})
	for range 4 {
		wg.Go(func() {
			<-start
			for range 3000 {
				if s.mutedAs("mac", "s1", "app") {
					t.Error("an allowed session became muted during settings updates")
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
}

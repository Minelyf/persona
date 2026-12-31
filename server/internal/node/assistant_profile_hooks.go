package node

import (
	"path/filepath"

	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
)

// prepareAssistantProfile creates the selected profile and serializes the
// first-start seed for all conversations using the same launcher. The seeding
// rules and serialization live in internal/node/assistant (PrepareProfile).
func (n *Node) prepareAssistantProfile(configPath string) error {
	return nodeassistant.PrepareProfile(
		&n.assistantState.profileSeedMu,
		configPath,
		n.claudeDirsOwner().DefaultDir(),
		filepath.Join(n.home, ".claude"),
		n.claudeDirsOwner().ConfigDirs(),
		func(dir string) (map[string]any, string, error) {
			path := claude.ResolveSettingsFile(dir)
			settings, err := launchers.ReadSettingsFile(path)
			return settings, path, err
		},
		nil,
		n.logger.Printf,
	)
}

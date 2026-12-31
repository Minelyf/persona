//go:build !persona_without_volc && !persona_core_only

package all

import "github.com/nwverse/persona/server/internal/modapi"

// volcMetadata preserves the module.volc feature flag and Settings integration
// target after retiring the bundled server/extensions/volc program (#51770).
// Live Volcengine speech runs through the standalone official extensions/volc
// package (modapi.ExtensionModules).
type volcMetadata struct{}

func (volcMetadata) Info() modapi.Info {
	return modapi.Info{
		ID: "volc", API: modapi.API, Origin: modapi.OriginBuiltin, Feature: "module.volc",
		Title: "Volcengine speech", Categories: []string{"voice_media"}, Tier: modapi.TierAdvanced,
		HostTarget: &modapi.HostTarget{Kind: modapi.HostTargetExtension, ID: "volc"},
	}
}

func (volcMetadata) Register(modapi.Host) error { return nil }

func init() { modules = append(modules, volcMetadata{}) }

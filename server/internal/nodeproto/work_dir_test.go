package nodeproto_test

import (
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/nodeproto"
)

func TestWorkDirSettingCapabilityAnnouncedAndOptional(t *testing.T) {
	if nodeproto.WorkDirSetting != "work_dir_v1" {
		t.Fatalf("WorkDirSetting = %q, want work_dir_v1", nodeproto.WorkDirSetting)
	}
	if !slices.Contains(nodeproto.Announced, nodeproto.WorkDirSetting) {
		t.Fatalf("Announced lacks %q", nodeproto.WorkDirSetting)
	}
	if slices.Contains(nodeproto.Required, nodeproto.WorkDirSetting) {
		t.Fatalf("%q must be optional, never in Required", nodeproto.WorkDirSetting)
	}
}

//go:build !persona_without_volc && !persona_core_only

package all

import (
	"testing"

	"github.com/nwverse/persona/server/internal/builtinext"
	"github.com/nwverse/persona/server/internal/moduleswitch"
)

func init() { wantModules = append(wantModules, "volc") }

func TestVolcMetadataRegistration(test *testing.T) {
	for _, program := range builtinext.StandardExtensions(moduleswitch.Set{}) {
		if program.Module == "volc" {
			test.Fatal("volc bundled standard producer should be retired")
		}
	}
	for _, module := range Builtin() {
		if info := module.Info(); info.ID == "volc" && !info.DefaultOff() && info.HostTarget != nil && info.HostTarget.ID == "volc" {
			return
		}
	}
	test.Fatal("the default-on module switch lost its extension target")
}

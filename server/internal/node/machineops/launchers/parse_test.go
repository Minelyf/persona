package launchers

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/shellcmd"
)

func TestParseLaunchersSimple(t *testing.T) {
	// `_claude_launchers` pads the name to 26 columns and the base URL to 40.
	out := "claude                     " + strings.Repeat(" ", 40) + "默认\n" +
		"cc_ds                      " + strings.Repeat(" ", 40) + "deepseek\n"
	got := parseLaunchers(out)
	// An older helper's display placeholder reads as no model on the wire, not as a model ID.
	want := []proto.Launcher{
		{Name: "claude"},
		{Name: "cc_ds", Model: "deepseek"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseLaunchersWithBaseURL(t *testing.T) {
	line := "cc_kimi"
	if len(line) < 26 {
		line += strings.Repeat(" ", 26-len(line))
	}
	base := "https://example.com/anthropic/api"
	line += base + strings.Repeat(" ", 40-len(base)) + "kimi-latest"

	got := parseLaunchers(line + "\n")
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Name != "cc_kimi" || got[0].BaseURL != base || got[0].Model != "kimi-latest" {
		t.Fatalf("unexpected launcher %+v", got[0])
	}
}

// When the base URL overflows its 40-column field the two values run together; the parser keeps them as one string
// rather than losing the line, and the name is still usable.
func TestParseLaunchersBaseURLTooLong(t *testing.T) {
	name := "cc_long" + strings.Repeat(" ", 26-len("cc_long"))
	line := name + strings.Repeat("u", 50) + " model-x"
	got := parseLaunchers(line + "\n")
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Name != "cc_long" {
		t.Fatalf("name = %q", got[0].Name)
	}
	if !strings.HasPrefix(got[0].BaseURL, "uuuu") {
		t.Fatalf("base url = %q", got[0].BaseURL)
	}
	// Everything after column 66 is the model, including the tail of the overflowed URL.
	if got[0].Model != "uuuuuuuuuu model-x" {
		t.Fatalf("model = %q", got[0].Model)
	}
}

func TestParseLaunchersDashMeansNoURL(t *testing.T) {
	line := "claude"
	if len(line) < 26 {
		line += strings.Repeat(" ", 26-len(line))
	}
	line += "-" + strings.Repeat(" ", 39) + "sonnet"
	got := parseLaunchers(line)
	if len(got) != 1 || got[0].BaseURL != "" || got[0].Model != "sonnet" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseLaunchersSkipsJunk(t *testing.T) {
	out := "\n  \n_loading…\n123bad model\nok_1 \n"
	got := parseLaunchers(out)
	for _, l := range got {
		if l.Name != "ok_1" && !shellcmd.NameRe.MatchString(l.Name) {
			t.Fatalf("junk line accepted: %+v", l)
		}
	}
	if len(got) != 1 || got[0].Name != "ok_1" {
		t.Fatalf("got %+v", got)
	}
}

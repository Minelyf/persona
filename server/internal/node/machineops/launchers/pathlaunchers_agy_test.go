package launchers

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
)

func TestAgyPathLaunchers(t *testing.T) {
	skipPOSIXOnWindows(t, "agy wrapper scripts on PATH (#! and the executable bit)")
	bin := t.TempDir()
	a := filepath.Join(bin, "agy-a")
	b := filepath.Join(bin, "agy-b")
	writeScript(t, a, `#!/bin/sh
AGY_ACCOUNT=a exec "$HOME/.local/bin/agy" --dangerously-skip-permissions "$@"
`, 0o755)
	writeScript(t, b, `#!/bin/sh
export AGY_ACCOUNT=b ANTHROPIC_BASE_URL=https://example.com ANTHROPIC_MODEL=claude-model CLAUDE_CONFIG_DIR=/tmp/claude-profile
exec /usr/bin/env /usr/local/bin/agy --model example-high --mode=auto --effort low \
  --settings '{"modelProvider":"example"}' "$@";
`, 0o755)
	writeScript(t, filepath.Join(bin, "agy-c"), `#!/bin/sh
export ANTHROPIC_MODEL=claude-model
export AGY_ACCOUNT=c; exec agy "$@"
`, 0o755)
	for _, tc := range []struct{ name, body string }{
		{"acp", `exec agy acp "$@"`},
		{"models", `exec agy models "$@"`},
		{"print", `exec agy -p 'prompt' "$@"`},
		{"prompt", `exec agy --dangerously-skip-permissions 'prompt' "$@"`},
		{"sandbox-value", `exec agy --sandbox=read-only "$@"`},
		{"sandbox-operand", `exec agy --sandbox read-only "$@"`},
		{"sandbox-print", `exec agy --sandbox -p "$@"`},
		{"missing-value", `exec agy --model "$@"`},
		{"end-of-options", `exec agy -- "$@"`},
		{"missing-forward", `export AGY_ACCOUNT=b; exec agy`},
		{"literal-forward", `exec agy '$@'`},
		{"pipeline-in", "printf test |\n agy \"$@\""},
		{"pipeline-out", `agy "$@" | cat`},
		{"pipeline-next-line", "agy \"$@\" |\n cat"},
		{"not-final", "agy \"$@\"\nprintf done"},
	} {
		writeScript(t, filepath.Join(bin, tc.name), "#!/bin/sh\n"+tc.body+"\n", 0o755)
	}
	scan := scanPath(bin, nil)
	if got := launcherNames(scan.list); !slices.Equal(got, []string{"agy-a:path", "agy-b:path", "agy-c:path"}) {
		t.Fatalf("PATH launchers = %v", got)
	}
	for _, l := range scan.list {
		if l.Agent != agy.AgentName || !l.RunHere || l.RuntimeFallback || l.BaseURL != "" || l.ConfigDir != "" {
			t.Errorf("Antigravity launcher = %+v", l)
		}
	}
	if scan.list[0].Model != "" || scan.list[1].Model != "example-high" || scan.list[2].Model != "" {
		t.Errorf("PATH models = %q, %q, %q", scan.list[0].Model, scan.list[1].Model, scan.list[2].Model)
	}
	if len(scan.settings) != 0 || scan.files["agy-a"] != a || scan.files["agy-b"] != b {
		t.Errorf("settings = %v, scripts = %v", scan.settings, scan.files)
	}
	p, err := ScriptProbe(a, []string{"--model", "selected"})
	if err != nil || p.Agent != agy.AgentName || p.Env["AGY_ACCOUNT"] != "a" ||
		!slices.Equal(p.Args, []string{"--dangerously-skip-permissions", "--model", "selected"}) {
		t.Fatalf("script probe = %+v, %v", p, err)
	}
}

func TestAgyAliasLaunchers(t *testing.T) {
	const defs = `
_claude_launchers() { printf '%-26s%-40s%s\n' taken https://example.com helper-model; }
alias agy-a='AGY_ACCOUNT=a agy --dangerously-skip-permissions'
alias agy-b='export AGY_ACCOUNT=b; command "$HOME/.local/bin/agy" --sandbox --model=example-b --settings "{}"'
alias agy-c='noglob exec env AGY_ACCOUNT=c /usr/local/bin/agy --mode auto --model "example c"'
alias agy-d='export AGY_ACCOUNT=d; exec /usr/bin/env /usr/local/bin/agy'
alias agy='agy --model local-override'
alias taken='agy --model other'
alias codex-alt='codex --model codex-model'
alias agy-invalid='agy --sandbox=false'
alias agy-acp='agy acp'
alias agy-models='agy models'
alias agy-print='agy -p "prompt"'
alias agy-pipe='agy | cat'
alias agy-trailing='agy; echo something'
alias agy-prefix='export AGY_ACCOUNT=a && agy'
`
	for shell, run := range map[string]func(*testing.T, string, string) string{"bash": asBash, "zsh": asNode} {
		t.Run(shell, func(t *testing.T) {
			list, codex, settings, _ := testShell.Merge(run(t, defs, ListScript))
			rows := byName(list)
			for name, model := range map[string]string{"agy-a": "", "agy-b": "example-b", "agy-c": "example c", "agy-d": ""} {
				l := rows[name]
				if l.Agent != agy.AgentName || !l.RunHere || l.Source != "zshrc" || l.RuntimeFallback || l.Model != model {
					t.Errorf("%s = %+v, want agy alias with model %q", name, l, model)
				}
			}
			for _, name := range []string{"agy-invalid", "agy-acp", "agy-models", "agy-print", "agy-pipe", "agy-trailing", "agy-prefix"} {
				if _, ok := rows[name]; ok {
					t.Errorf("non-launcher %q was listed", name)
				}
			}
			if rows["agy"].Model != "" || rows["taken"].Model != "helper-model" || rows["taken"].Agent != "" ||
				rows["codex-alt"].Agent != "codex" || !slices.Equal(codex["codex-alt"], []string{"codex", "--model", "codex-model"}) ||
				len(settings) != 0 {
				t.Fatalf("merged launchers = %+v, codex = %v, settings = %v", list, codex, settings)
			}
			if len(rows) != len(list) {
				t.Fatalf("duplicate launchers: %+v", list)
			}
		})
	}
}

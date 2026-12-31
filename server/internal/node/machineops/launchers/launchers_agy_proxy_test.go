package launchers

import (
	"path/filepath"
	"testing"
)

func TestAgyProxyShellFunctionDiscoveryInBashAndZsh(t *testing.T) {
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "agy"), "#!/bin/sh\nexit 0\n", 0o755)
	defs := `
export PATH="` + bin + `:$PATH"
agy() {
  HTTPS_PROXY=http://127.0.0.1:7890 HTTP_PROXY=http://127.0.0.1:7890 \
  ALL_PROXY=socks5://127.0.0.1:7890 NO_PROXY=localhost,127.0.0.1 \
  command agy "$@"
}
`
	for shell, run := range map[string]func(*testing.T, string, string) string{"bash": asBash, "zsh": asNode} {
		t.Run(shell, func(t *testing.T) {
			list, _, _, _, agyEnvs := testShell.MergeWithAgyEnv(run(t, defs, ListScript))
			rows := byName(list)
			l, ok := rows["agy"]
			if !ok {
				t.Fatalf("agy launcher missing from %+v", list)
			}
			if l.Source != "zshrc" || l.RuntimeFallback {
				t.Fatalf("agy launcher = %+v, want Source=zshrc RuntimeFallback=false", l)
			}
			env, ok := agyEnvs["agy"]
			if !ok {
				t.Fatalf("agy proxy env missing from agyEnvs=%+v", agyEnvs)
			}
			if env["HTTPS_PROXY"] != "http://127.0.0.1:7890" || env["ALL_PROXY"] != "socks5://127.0.0.1:7890" ||
				env["NO_PROXY"] != "localhost,127.0.0.1,::1" {
				t.Fatalf("agy proxy env = %+v", env)
			}
		})
	}
}

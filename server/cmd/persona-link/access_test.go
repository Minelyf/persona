package main

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/link"
)

func TestAccessCommand(t *testing.T) {
	f := newFakeEnv(t)
	const origin = "https://gateway.example"
	set := []string{"set", origin, "CF-Access"}
	run := func(input string, args ...string) string {
		t.Helper()
		f.out.Reset()
		f.stdin = strings.NewReader(input)
		if err := accessCmd(f.env, args); err != nil {
			t.Fatal(err)
		}
		return f.out.String()
	}
	unset := run("")
	if got := run("fixture-id\r\nfixture-secret\r\n", set...); !strings.Contains(got, origin) || got != run("") {
		t.Fatal("status did not identify the saved origin")
	}
	info, err := os.Stat(f.configPath())
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal("expected private link configuration")
	}
	for _, args := range [][]string{nil, {"--json"}} {
		_ = status(f.env, args)
	}
	if strings.Contains(f.out.String(), "fixture-id") || strings.Contains(f.out.String(), "fixture-secret") {
		t.Fatal("status exposed gateway credentials")
	}
	if err := accessCmd(f.env, append(set, "fixture-id", "fixture-secret")); !errors.Is(err, errUsage) {
		t.Fatal("accepted credentials in arguments")
	}
	for _, in := range []string{"fixture-id", "fixture-id\n", "\nfixture-secret", "fixture-id\nfixture-secret\nextra", "fixture-id\nfixture-secret\rheader", "fixture-id\n" + strings.Repeat("x", 8193)} {
		f.stdin = strings.NewReader(in)
		if err := accessCmd(f.env, set); err == nil || strings.Contains(err.Error(), "fixture") {
			t.Fatal("invalid input was accepted or echoed")
		}
	}
	for _, args := range [][]string{{"set", "https://fixture-id:fixture-secret@gateway.example", "CF-Access"}, {"set", origin, "Bad:Header"}} {
		f.stdin = strings.NewReader("fixture-id\nfixture-secret")
		if err := accessCmd(f.env, args); err == nil || strings.Contains(err.Error(), "fixture") {
			t.Fatal("invalid setting was accepted or echoed")
		}
	}
	if !strings.Contains(run(""), origin) {
		t.Fatal("invalid input replaced the saved token")
	}
	if run("", "clear") != unset {
		t.Fatal("token still configured")
	}
	data, err := os.ReadFile(f.configPath())
	if err != nil || strings.Contains(string(data), "fixture") || strings.Contains(string(data), `"access"`) {
		t.Fatal("clear left token data on disk")
	}
}

func TestAccessCommandLanguages(t *testing.T) {
	for _, tc := range terminalLanguages {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeEnv(t)
			setTerminalLanguage(t, tc.env)
			f.terminal = true
			f.stdin = strings.NewReader("fixture-id\nfixture-secret")
			err := accessCmd(f.env, []string{"set", "https://gateway.example", "CF-Access"})
			if err == nil || !strings.Contains(link.ErrorText(tc.want, err), "8192") || !strings.Contains(subcommandHelp("access"), "persona-link access [set") {
				t.Fatal("missing localized help or terminal input warning")
			}
		})
	}
}

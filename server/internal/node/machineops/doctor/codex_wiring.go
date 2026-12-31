package doctor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhome"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhooks"
	"github.com/nwverse/persona/server/internal/nodeclient"
)

// HomeRemote is one remote Codex app-server whose hooks trust state the check reads.
type HomeRemote interface {
	Home() string
	Trust(ctx context.Context) ([]codexhooks.HooksListEntry, error)
}

// HomeSource supplies the Codex homes and bounded hook-index probe owned by
// the Codex registry and home-index cache.
type HomeSource interface {
	Homes() []string
	Remotes() []HomeRemote
	DefaultHome() string
	Probe(home string, deadline time.Time, read func() []string) ([]string, bool)
}

// Check inspects Codex hooks.json files and remote app-server trust entries.
func CodexHooksCheck(ctx context.Context, lang i18n.Lang, source HomeSource) (Check, bool) {
	homes := source.Homes()
	remotes := source.Remotes()
	check := Check{Name: CodexHooksCheckName, Status: DoctorOK, Items: []string{}}
	localOnly := len(homes) == 0
	if localOnly {
		homes = []string{source.DefaultHome()}
	}
	installed := map[string]bool{}
	slices.Sort(homes)
	for _, home := range homes {
		present, hasHooks := true, false
		issues, ok := source.Probe(home, time.Now().Add(codexhome.DefaultScanWait), func() []string {
			if localOnly {
				if st, err := os.Stat(home); os.IsNotExist(err) || err == nil && !st.IsDir() {
					present = false
					return nil
				}
			}
			return CodexHooksFileIssues(home, lang, &hasHooks)
		})
		if !ok {
			issues = []string{i18n.T(lang, "node-doctor.codex_hooks_missing", i18n.Args{"path": filepath.Join(home, "hooks.json")})}
		} else if !present {
			return check, false
		} else {
			installed[home] = hasHooks
		}
		check.Items = append(check.Items, issues...)
	}
	ctx, cancel := context.WithTimeout(ctx, DoctorDialTimeout)
	defer cancel()
	for _, remote := range remotes {
		entries, err := remote.Trust(ctx)
		if err != nil {
			check.Items = append(check.Items, i18n.T(lang, "node-doctor.codex_hooks_unanswered", i18n.Args{"path": filepath.Join(remote.Home(), "hooks.json")}))
		} else if entries != nil {
			issues, _ := source.Probe(remote.Home(), time.Now().Add(codexhome.DefaultScanWait), func() []string {
				return codexhooks.TrustIssues(entries, remote.Home(), lang, installed[remote.Home()])
			})
			check.Items = append(check.Items, issues...)
		}
	}
	check.Detail = i18n.T(lang, "node-doctor.codex_hooks_ok")
	if len(check.Items) > 0 {
		check.Status = DoctorWarn
		check.Detail = i18n.T(lang, "node-doctor.codex_hooks_warn")
		check.Hint = i18n.T(lang, "node-doctor.codex_hooks_hint")
	}
	slices.Sort(check.Items)
	check.Items = slices.Compact(check.Items)
	return check, true
}

// CheckFromNode uses the resident node when its socket exists, then falls back
// to a local home source.
func CodexHooksCheckFromNode(sock, home string, source HomeSource) func(context.Context, i18n.Lang) (Check, bool) {
	return func(ctx context.Context, lang i18n.Lang) (Check, bool) {
		if _, err := os.Stat(sock); err == nil {
			dctx, cancel := context.WithTimeout(ctx, DoctorDialTimeout)
			defer cancel()
			if line, err := nodeclient.DialAt(dctx, sock, struct {
				Kind   string `json:"kind"`
				Locale string `json:"locale"`
			}{Kind: "codex_hooks", Locale: string(lang)}); err == nil {
				var check Check
				if json.Unmarshal(line, &check) == nil && check.Name == CodexHooksCheckName {
					return check, true
				}
			}
		}
		return CodexHooksCheck(ctx, lang, source)
	}
}

// FixHooks installs the observed Persona hooks in every discovered home.
func FixHooks(homes []string, home, dir, bin string, probe func(string, time.Time, func() []string) ([]string, bool)) (bool, error) {
	if dir == "" || bin == "" || !codexhooks.Binary(bin) {
		return false, nil
	}
	command, err := codexhooks.StableCommand(home, dir, bin)
	if err != nil || command == "" {
		return false, err
	}
	fixedAny := false
	for _, home := range homes {
		res, ok := probe(home, time.Now().Add(codexhome.DefaultScanWait), func() []string {
			path := filepath.Join(home, "hooks.json")
			if real, err := filepath.EvalSymlinks(path); err == nil {
				path = real
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil
			}
			changed, err := codexhooks.InstallHooks(path, command)
			if err == nil && changed {
				return []string{"changed"}
			}
			return nil
		})
		if ok && len(res) > 0 {
			fixedAny = true
		}
	}
	return fixedAny, nil
}

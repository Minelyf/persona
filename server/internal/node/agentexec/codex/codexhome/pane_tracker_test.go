package codexhome_test

import (
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/host"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhome"
	"pgregory.net/rapid"
)

func TestPaneTrackerNewPaneRolloutGuardQuickRestartAndAtomicPlan(t *testing.T) {
	var tracker codexhome.PaneTracker
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	prePane := host.Agent{
		Agent: "codex", PaneID: "orca:t1:p1", ForegroundPID: 1001,
		AgentSession: &host.AgentSession{Kind: "id", Value: "old-pre"},
	}
	// First scan at node startup: prePane gets zero appearedAt; idlePane has a stale binding.
	restarted, left := tracker.Observe(
		[]host.Agent{prePane},
		map[string]string{"orca:t1:p1": "old-pre", "orca:t2:p1": "stale-closed"},
		func(string) bool { return false },
		func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "mark-1001", time.Time{} },
		nil,
		t0,
	)
	if len(restarted) != 0 || len(left) != 0 {
		t.Fatalf("first scan reported restart/left: %v %v", restarted, left)
	}
	if !tracker.AllowRolloutGuess("orca:t1:p1", "old-pre", t0.Add(-time.Hour)) {
		t.Fatal("pre-existing pane must allow older rollouts")
	}

	// Same confirmed PID + same startMark with transiently missing agent_session is NOT a restart.
	missingSessPane := host.Agent{Agent: "codex", PaneID: "orca:t1:p1", ForegroundPID: 1001}
	restarted, _ = tracker.Observe(
		[]host.Agent{missingSessPane},
		map[string]string{"orca:t1:p1": "old-pre", "orca:t2:p1": "stale-closed"},
		func(string) bool { return false },
		func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "mark-1001", time.Time{} },
		nil,
		t0.Add(time.Second),
	)
	if len(restarted) != 0 {
		t.Fatalf("same PID/startMark with transiently missing agent_session falsely triggered restart: %v", restarted)
	}

	// Discarded PlanObserve must NOT mutate committed tracker state.
	tStale := t0.Add(2 * time.Second)
	_, staleRestarted, _ := tracker.PlanObserve(
		[]host.Agent{{Agent: "codex", PaneID: "orca:t1:p1", ForegroundPID: 9999}},
		map[string]string{"orca:t1:p1": "old-pre"},
		func(string) bool { return false },
		func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "mark-9999", time.Time{} },
		nil,
		tStale,
	)
	if _, ok := staleRestarted["orca:t1:p1"]; !ok {
		t.Fatal("expected PlanObserve to detect restart in planned diff")
	}
	if !tracker.AppearedAt("orca:t1:p1").IsZero() {
		t.Fatal("uncommitted PlanObserve mutated PaneTracker state")
	}

	// Transient empty startMark on the same PID must preserve the last valid startMark,
	// so a later PID reuse with a different startMark still detects quick restart.
	tMarkMiss := t0.Add(3 * time.Second)
	restarted, _ = tracker.Observe(
		[]host.Agent{prePane},
		map[string]string{"orca:t1:p1": "old-pre", "orca:t2:p1": "stale-closed"},
		func(string) bool { return false },
		func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "", time.Time{} }, // transient miss
		nil,
		tMarkMiss,
	)
	if len(restarted) != 0 {
		t.Fatalf("transient empty startMark falsely triggered restart: %v", restarted)
	}
	tMarkReused := t0.Add(4 * time.Second)
	restarted, _ = tracker.Observe(
		[]host.Agent{prePane},
		map[string]string{"orca:t1:p1": "old-pre", "orca:t2:p1": "stale-closed"},
		func(string) bool { return false },
		func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "mark-reused", time.Time{} },
		nil,
		tMarkReused,
	)
	if replaced, ok := restarted["orca:t1:p1"]; !ok || replaced != "old-pre" {
		t.Fatalf("transient empty startMark wiped prior startMark or wrong replacedID: %v", restarted)
	}

	// Scan with a brand-new pane orca:t3:p1 (with real process start time tightening appearedAt)
	// and reopened orca:t2:p1.
	t1 := t0.Add(10 * time.Second)
	procStarted := t0.Add(8 * time.Second)
	newPane := host.Agent{Agent: "codex", PaneID: "orca:t3:p1", ForegroundPID: 2001}
	reopenedPane := host.Agent{Agent: "codex", PaneID: "orca:t2:p1", ForegroundPID: 2002}
	restarted, left = tracker.Observe(
		[]host.Agent{prePane, newPane, reopenedPane},
		map[string]string{"orca:t1:p1": "old-pre", "orca:t2:p1": "stale-closed"},
		func(string) bool { return false },
		func(a host.Agent) (int, string, time.Time) {
			if a.PaneID == "orca:t1:p1" {
				return a.ForegroundPID, "mark-reused", time.Time{}
			}
			if a.PaneID == "orca:t3:p1" {
				return a.ForegroundPID, "mark-new", procStarted
			}
			return a.ForegroundPID, "mark-new", time.Time{}
		},
		nil,
		t1,
	)
	if _, ok := restarted["orca:t2:p1"]; len(left) != 0 || !ok {
		t.Fatalf("unexpected restart/left: restarted=%v left=%v", restarted, left)
	}
	if _, ok := restarted["orca:t3:p1"]; ok {
		t.Fatalf("brand-new pane flagged as restart: %v", restarted)
	}
	// Rollout created between prior scan (tMarkReused=t0+4s) and real procStarted (t0+8s)
	// must be rejected because procStartTime tightened appearedAt.
	if tracker.AllowRolloutGuess("orca:t3:p1", "peer-before-start", t0.Add(6*time.Second)) {
		t.Fatal("new Codex pane allowed guessing peer rollout created before its process started")
	}
	if tracker.AllowRolloutGuess("orca:t3:p1", "unknown-ts", time.Time{}) {
		t.Fatal("new Codex pane allowed guessing rollout with unknown creation timestamp")
	}
	if tracker.AllowRolloutGuess("orca:t2:p1", "stale-closed", t1.Add(time.Second)) {
		t.Fatal("reopened pane allowed re-claiming its excluded previous session")
	}
	if !tracker.AllowRolloutGuess("orca:t3:p1", "fresh-thread", procStarted) {
		t.Fatal("new Codex pane rejected its own fresh rollout at procStarted")
	}

	// Atomic Commit stores both guessed rows and unknown-identity sessions, exposed atomically via Provenance(),
	// and preserves the replaced excludedID across subsequent scans of the restarted process generation.
	upd, _, _ := tracker.PlanObserve([]host.Agent{newPane, reopenedPane}, nil, nil, func(a host.Agent) (int, string, time.Time) {
		return a.ForegroundPID, "mark-new", time.Time{}
	}, nil, t1.Add(time.Second))
	if got := tracker.ExcludedIDFrom(upd, "orca:t2:p1"); got != "stale-closed" {
		t.Fatalf("ExcludedIDFrom on scan #2 after restart = %q, want stale-closed", got)
	}
	id, named, titled := codexhome.FilterExcludedIdentity("stale-closed", "stale-closed", "stale-closed", "stale-closed")
	if id != "" || named != "" || titled != "" {
		t.Fatalf("FilterExcludedIdentity failed to clear excluded ID: %q %q %q", id, named, titled)
	}
	tracker.Commit(upd, map[string]string{"orca:t3:p1": "fresh-thread"}, map[string]string{"w1:p9": "live-unknown"})
	if !tracker.IsGuessed("orca:t3:p1", "fresh-thread") || tracker.IsGuessed("orca:t3:p1", "other") {
		t.Fatal("IsGuessed returned unexpected result after Commit")
	}
	if got := tracker.UnknownIdentitySessions(); !slices.Equal(got, []string{"live-unknown"}) {
		t.Fatalf("UnknownIdentitySessions = %v, want [live-unknown]", got)
	}
	guessedSnap, unknownSnap := tracker.Provenance()
	if guessedSnap["orca:t3:p1"] != "fresh-thread" || unknownSnap["w1:p9"] != "live-unknown" {
		t.Fatalf("Provenance = (%v, %v)", guessedSnap, unknownSnap)
	}
}

func TestPaneTrackerWaitingRowReportIsNotARestartedThread(t *testing.T) {
	var tracker codexhome.PaneTracker
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	const pane, waitID, stale, own = "w1:p3", "c0de0000-1320-48c1-8f0f-540d781b243f", "thread-a", "thread-b"
	agent := func(reported string) host.Agent {
		a := host.Agent{Agent: "codex", PaneID: pane}
		if reported != "" {
			a.AgentSession = &host.AgentSession{Kind: "id", Value: reported}
		}
		return a
	}
	bound := func(id string) map[string]string { return map[string]string{pane: id} }

	// The unattached row first hears a stale thread, then its own real thread.
	for i, reported := range []string{stale, stale, own} {
		restarted, _ := tracker.Observe([]host.Agent{agent(reported)}, bound(waitID), nil, nil, nil, t0.Add(time.Duration(i+1)*time.Second))
		if len(restarted) != 0 {
			t.Fatalf("scan %d on a waiting row reported restart: %v", i+1, restarted)
		}
	}
	// Attaching the row to own is the first real generation, not a restart of stale.
	restarted, _ := tracker.Observe([]host.Agent{agent(own)}, bound(own), nil, nil, nil, t0.Add(4*time.Second))
	if len(restarted) != 0 {
		t.Fatalf("waiting-row attachment was treated as a restart: %v", restarted)
	}

	// Once own is the real binding, a no-PID switch to another thread and a
	// later cleared report still isolate the replaced thread as before.
	restarted, _ = tracker.Observe([]host.Agent{agent("thread-c")}, bound(own), nil, nil, nil, t0.Add(5*time.Second))
	if replaced := restarted[pane]; replaced != own {
		t.Fatalf("real no-PID thread switch restart=%v, want replaced %q", restarted, own)
	}
	var cleared codexhome.PaneTracker
	cleared.Observe([]host.Agent{agent(own)}, bound(own), nil, nil, nil, t0)
	restarted, _ = cleared.Observe([]host.Agent{agent("")}, bound(own), nil, nil, nil, t0.Add(time.Second))
	if replaced := restarted[pane]; replaced != own {
		t.Fatalf("real no-PID report clear restart=%v, want replaced %q", restarted, own)
	}

	// A PID seen while the pane was still on a waiting row must not look like a
	// restart when the first real thread attaches with a different PID.
	var withPID codexhome.PaneTracker
	pidOf := func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "mark", time.Time{} }
	waitAgent := agent(stale)
	waitAgent.ForegroundPID = 1001
	withPID.Observe([]host.Agent{waitAgent}, bound(waitID), nil, pidOf, nil, t0)
	realAgent := agent(own)
	realAgent.ForegroundPID = 2002
	restarted, _ = withPID.Observe([]host.Agent{realAgent}, bound(own), nil, pidOf, nil, t0.Add(time.Second))
	if len(restarted) != 0 {
		t.Fatalf("waiting-row first-scan PID caused restart on real attachment: %v", restarted)
	}
}

func TestPaneTrackerEmptySnapshotDoesNotArmIdleRestart(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	const pane, thread = "orca:tab1:leaf1", "01a19756-bcef-7f23-91dd-a562c8d078e4"
	bound := map[string]string{pane: thread}
	agent := host.Agent{Agent: "codex", PaneID: pane, ForegroundPID: 5152,
		AgentSession: &host.AgentSession{Kind: "id", Value: thread}}

	t.Run("unconfirmed first empty snapshot keeps the live binding", func(t *testing.T) {
		var tracker codexhome.PaneTracker
		idle := func(string) bool { return false }
		if restarted, left := tracker.Observe(nil, bound, nil, nil, nil, t0, idle); len(restarted) != 0 || len(left) != 0 {
			t.Fatalf("empty snapshot restart/left: %v %v", restarted, left)
		}
		restarted, _ := tracker.Observe([]host.Agent{agent}, bound, nil, nil, nil, t0.Add(time.Second), idle)
		if len(restarted) != 0 {
			t.Fatalf("the pane's own returning thread was excluded: restart=%v", restarted)
		}
	})

	t.Run("confirmed idle absence still arms the next appearance", func(t *testing.T) {
		var tracker codexhome.PaneTracker
		idle := func(string) bool { return true }
		tracker.Observe(nil, bound, nil, nil, nil, t0, idle)
		restarted, _ := tracker.Observe([]host.Agent{agent}, bound, nil, nil, nil, t0.Add(time.Second), idle)
		if replaced := restarted[pane]; replaced != thread {
			t.Fatalf("confirmed idle restart=%v, want replaced %q", restarted, thread)
		}
	})

	t.Run("ambiguous absence preserves the prior PID generation", func(t *testing.T) {
		var tracker codexhome.PaneTracker
		idle := func(string) bool { return false }
		pidOf := func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, "mark", time.Time{} }
		tracker.Observe([]host.Agent{agent}, bound, nil, pidOf, nil, t0, idle)
		if _, left := tracker.Observe(nil, bound, nil, pidOf, nil, t0.Add(time.Second), idle); len(left) != 0 {
			t.Fatalf("ambiguous absence reported left: %v", left)
		}
		next := agent
		next.ForegroundPID = 6262
		restarted, _ := tracker.Observe([]host.Agent{next}, bound, nil, pidOf, nil, t0.Add(2*time.Second), idle)
		if replaced := restarted[pane]; replaced != thread {
			t.Fatalf("real PID change after an ambiguous snapshot restart=%v, want %q", restarted, thread)
		}
	})
}

func TestPaneTrackerRapidInvariants(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		var tracker codexhome.PaneTracker
		now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
		panes := []string{"w1:p1", "w1:p2", "orca:t1:p1"}
		const waitID = "c0de0000-1320-48c1-8f0f-540d781b243f"
		boundChoices := []string{"", waitID, "t1", "t2"}
		reportChoices := []string{"", "t1", "t2"}
		markChoices := []string{"", "m1", "m2"}

		type modelPane struct {
			appearedAt time.Time
			pid        int
			pidStart   string
			reported   string
			excluded   string
		}
		modelPanes := map[string]modelPane{}
		modelIdle := map[string]string{}
		wasWaiting := map[string]bool{}
		confirmedIdle := map[string]string{}
		lastScan := time.Time{}

		drawBindings := func(prefix string) map[string]string {
			allBound := make(map[string]string, len(panes))
			for _, p := range panes {
				b := boundChoices[rapid.IntRange(0, len(boundChoices)-1).Draw(rt, prefix+"_bound_"+p)]
				if b != "" {
					allBound[p] = b
				}
			}
			return allBound
		}
		drawAgents := func(prefix string) ([]host.Agent, map[string]string) {
			var agents []host.Agent
			marks := map[string]string{}
			for _, p := range panes {
				if !rapid.Bool().Draw(rt, prefix+"_present_"+p) {
					continue
				}
				pid := rapid.IntRange(0, 3).Draw(rt, prefix+"_pid_"+p)
				if pid > 0 {
					pid += 99 // 100..102; 0 means unknown PID
				}
				marks[p] = markChoices[rapid.IntRange(0, len(markChoices)-1).Draw(rt, prefix+"_mark_"+p)]
				rep := reportChoices[rapid.IntRange(0, len(reportChoices)-1).Draw(rt, prefix+"_rep_"+p)]
				a := host.Agent{Agent: "codex", PaneID: p, ForegroundPID: pid}
				if rep != "" {
					a.AgentSession = &host.AgentSession{Kind: "id", Value: rep}
				}
				agents = append(agents, a)
			}
			return agents, marks
		}
		drawIdle := func(prefix string) ([]func(string) bool, map[string]bool) {
			if rapid.Bool().Draw(rt, prefix+"_omit_idle") {
				return nil, nil
			}
			allow := make(map[string]bool, len(panes))
			for _, p := range panes {
				allow[p] = rapid.Bool().Draw(rt, prefix+"_idle_"+p)
			}
			return []func(string) bool{func(p string) bool { return allow[p] }}, allow
		}

		// First scan initializes startup panes (including waiting rows and bindings).
		initBound := drawBindings("init")
		initAgents, initMarks := drawAgents("init")
		initIdleArg, initIdleMap := drawIdle("init")
		upd, _, _ := tracker.PlanObserve(
			initAgents,
			initBound,
			nil,
			func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, initMarks[a.PaneID], time.Time{} },
			nil,
			now,
			initIdleArg...,
		)
		tracker.Commit(upd, nil, nil)
		lastScan = now
		presentInit := map[string]bool{}
		for _, a := range initAgents {
			presentInit[a.PaneID] = true
			if !tracker.AppearedAt(a.PaneID).IsZero() {
				rt.Fatalf("startup pane %s got non-zero appearedAt", a.PaneID)
			}
			mp := modelPane{pid: a.ForegroundPID, pidStart: initMarks[a.PaneID], reported: a.SessionID()}
			if initBound[a.PaneID] == waitID {
				mp.pid, mp.pidStart, mp.reported = 0, "", ""
				wasWaiting[a.PaneID] = true
			}
			modelPanes[a.PaneID] = mp
		}
		for p, b := range initBound {
			if b == "" || b == waitID || presentInit[p] {
				continue
			}
			if initIdleMap != nil && !initIdleMap[p] {
				continue
			}
			modelIdle[p] = b
			confirmedIdle[p] = b
		}

		steps := rapid.IntRange(10, 40).Draw(rt, "steps")
		for range steps {
			now = now.Add(time.Duration(rapid.IntRange(1, 5).Draw(rt, "dt")) * time.Second)
			allBound := drawBindings("step")
			agents, marks := drawAgents("step")
			startingSet := map[string]bool{}
			for _, p := range panes {
				startingSet[p] = rapid.Bool().Draw(rt, "starting_"+p)
			}
			var heard map[string]bool
			if rapid.Bool().Draw(rt, "use_heard") {
				heard = map[string]bool{
					host.Herdr: rapid.Bool().Draw(rt, "heard_herdr"),
					host.Orca:  rapid.Bool().Draw(rt, "heard_orca"),
				}
			}
			idleArg, idleMap := drawIdle("step")
			allowIdle := func(p string) bool { return idleMap == nil || idleMap[p] }

			beforeApp := map[string]time.Time{}
			for _, p := range panes {
				beforeApp[p] = tracker.AppearedAt(p)
			}
			pidOf := func(a host.Agent) (int, string, time.Time) { return a.ForegroundPID, marks[a.PaneID], time.Time{} }
			startingFn := func(p string) bool { return startingSet[p] }
			u, restarted, left := tracker.PlanObserve(agents, allBound, startingFn, pidOf, heard, now, idleArg...)

			// Compute exact expected next model state from committed modelPanes/modelIdle.
			nextPanes := map[string]modelPane{}
			for k, v := range modelPanes {
				nextPanes[k] = v
			}
			nextIdle := map[string]string{}
			for k, v := range modelIdle {
				nextIdle[k] = v
			}
			current := map[string]bool{}
			for _, a := range agents {
				current[a.PaneID] = true
			}
			var wantLeft []string
			for p := range nextPanes {
				if current[p] {
					continue
				}
				if heard != nil && !heard[host.ParsePane(p).Kind] {
					continue
				}
				if !allowIdle(p) {
					continue
				}
				delete(nextPanes, p)
				wantLeft = append(wantLeft, p)
			}
			slices.Sort(wantLeft)
			if !slices.Equal(left, wantLeft) {
				rt.Fatalf("left=%v, want %v (idleMap=%v heard=%v)", left, wantLeft, idleMap, heard)
			}

			wantRestarted := map[string]string{}
			for _, a := range agents {
				p := a.PaneID
				bound := allBound[p]
				waiting := bound == waitID
				pid, mark, rep := a.ForegroundPID, marks[p], a.SessionID()
				if waiting {
					pid, mark, rep = 0, "", ""
				}
				prev, existed := nextPanes[p]
				if !existed {
					excl := ""
					if !startingSet[p] && !waiting && bound != "" && nextIdle[p] == bound {
						wantRestarted[p] = bound
						excl = bound
					}
					nextPanes[p] = modelPane{
						appearedAt: lastScan,
						pid:        pid,
						pidStart:   mark,
						reported:   rep,
						excluded:   excl,
					}
					delete(nextIdle, p)
					continue
				}
				pidChanged := prev.pid > 0 && pid > 0 &&
					(pid != prev.pid || (prev.pidStart != "" && mark != "" && mark != prev.pidStart))
				sameConfirmed := prev.pid > 0 && pid > 0 && !pidChanged
				repChanged := !waiting && prev.reported != "" && rep != prev.reported && (!sameConfirmed || rep != "")
				if !waiting && (pidChanged || repChanged) && !startingSet[p] {
					excl := prev.reported
					if excl == "" {
						excl = bound
					}
					wantRestarted[p] = excl
					nextPanes[p] = modelPane{
						appearedAt: lastScan,
						pid:        pid,
						pidStart:   mark,
						reported:   rep,
						excluded:   excl,
					}
					continue
				}
				if pid > 0 {
					if !(pid == prev.pid && mark == "") {
						prev.pid, prev.pidStart = pid, mark
					}
				}
				if waiting {
					prev.reported, prev.pid, prev.pidStart = "", 0, ""
				} else if rep != "" {
					prev.reported = rep
				}
				nextPanes[p] = prev
			}
			for p := range nextIdle {
				if current[p] || (startingSet[p] && !current[p]) || allBound[p] == "" {
					delete(nextIdle, p)
				}
			}
			for p, b := range allBound {
				if b == "" || b == waitID || current[p] || startingSet[p] {
					continue
				}
				if heard != nil && !heard[host.ParsePane(p).Kind] {
					continue
				}
				if !allowIdle(p) {
					continue
				}
				nextIdle[p] = b
			}

			// Verify restart / waiting / exclusion invariants on the planned update.
			if len(restarted) != len(wantRestarted) {
				rt.Fatalf("restarted=%v, want %v", restarted, wantRestarted)
			}
			for p, want := range wantRestarted {
				if got, ok := restarted[p]; !ok || got != want {
					rt.Fatalf("restarted[%s]=%q (ok=%v), want %q", p, got, ok, want)
				}
			}
			for _, a := range agents {
				p := a.PaneID
				if allBound[p] == waitID {
					if _, bad := restarted[p]; bad {
						rt.Fatalf("waiting pane %s reported restart: %v", p, restarted)
					}
				} else if allBound[p] != "" && wasWaiting[p] {
					if _, bad := restarted[p]; bad {
						rt.Fatalf("wait-to-real promotion on %s reported false restart: %v", p, restarted)
					}
				}
				if prevIdle := confirmedIdle[p]; prevIdle != "" && allBound[p] == prevIdle && !startingSet[p] {
					if _, hadTracked := modelPanes[p]; !hadTracked && restarted[p] != prevIdle {
						rt.Fatalf("confirmed idle pane %s returning as %s did not isolate restart: %v", p, prevIdle, restarted)
					}
				}
				if gotExcl := tracker.ExcludedIDFrom(u, p); gotExcl != nextPanes[p].excluded {
					rt.Fatalf("ExcludedIDFrom(%s)=%q, want %q", p, gotExcl, nextPanes[p].excluded)
				}
				if gotApp := tracker.AppearedAtFrom(u, p); !gotApp.Equal(nextPanes[p].appearedAt) {
					rt.Fatalf("AppearedAtFrom(%s)=%v, want %v", p, gotApp, nextPanes[p].appearedAt)
				}
			}
			for _, p := range panes {
				if !current[p] && !allowIdle(p) {
					if slices.Contains(left, p) {
						rt.Fatalf("ambiguous absence for %s reported in left=%v", p, left)
					}
					if _, existed := modelPanes[p]; existed && !tracker.AppearedAtFrom(u, p).Equal(beforeApp[p]) {
						rt.Fatalf("ambiguous absence for %s mutated planned appearedAt", p)
					}
				}
			}

			commit := rapid.Bool().Draw(rt, "commit")
			if !commit {
				// Discarded plan MUST leave every tracked appearedAt and replay result unchanged.
				for _, p := range panes {
					if !tracker.AppearedAt(p).Equal(beforeApp[p]) {
						rt.Fatalf("uncommitted PlanObserve mutated appearedAt for %s", p)
					}
				}
				_, r2, l2 := tracker.PlanObserve(agents, allBound, startingFn, pidOf, heard, now, idleArg...)
				if len(r2) != len(restarted) || !slices.Equal(l2, left) {
					rt.Fatalf("uncommitted PlanObserve changed subsequent plan: r=%v/%v l=%v/%v", r2, restarted, l2, left)
				}
				continue
			}

			tracker.Commit(u, nil, nil)
			modelPanes, modelIdle, lastScan = nextPanes, nextIdle, now
			confirmedIdle = map[string]string{}
			for k, v := range modelIdle {
				confirmedIdle[k] = v
			}
			for _, p := range panes {
				if current[p] {
					wasWaiting[p] = allBound[p] == waitID
				} else if slices.Contains(left, p) {
					delete(wasWaiting, p)
				}
			}
			for _, p := range panes {
				app := tracker.AppearedAt(p)
				if !app.Equal(modelPanes[p].appearedAt) {
					rt.Fatalf("committed AppearedAt(%s)=%v, want %v", p, app, modelPanes[p].appearedAt)
				}
				if !app.IsZero() {
					if tracker.AllowRolloutGuess(p, "any", time.Time{}) {
						rt.Fatalf("post-startup pane %s allowed zero createdAt", p)
					}
					if tracker.AllowRolloutGuess(p, "any", app.Add(-time.Nanosecond)) {
						rt.Fatalf("post-startup pane %s allowed createdAt before appearedAt", p)
					}
				}
				if excl := modelPanes[p].excluded; excl != "" {
					if tracker.AllowRolloutGuess(p, excl, now.Add(time.Hour)) {
						rt.Fatalf("excluded thread %s was allowed by AllowRolloutGuess for %s", excl, p)
					}
				}
			}
		}
	})
}

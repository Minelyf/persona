package taskapp

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"pgregory.net/rapid"
)

// Only a live explicit execute grant recorded after the read-only dispatch authorizes writable work. Scoped grants
// stay usable through the matching continuation check and are accepted for a closed read-only successor only when
// the caller explicitly allows scoped grants.
func TestRapidOwnerReadonlyApprovalGate(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		base := time.Unix(1_700_000_000, 0).UTC()
		readonlyAt := base
		if rapid.Bool().Draw(t, "zero_readonly_at") {
			readonlyAt = time.Time{}
		}
		n := rapid.IntRange(0, 4).Draw(t, "rows")
		rows := make([]db.TodoDecisionRow, n)
		for i := range rows {
			created := base.Add(time.Duration(rapid.IntRange(-120, 120).Draw(t, "offset")) * time.Second)
			rows[i] = db.TodoDecisionRow{
				ID:            rapid.SampledFrom([]string{"dec_a", "dec_b"}).Draw(t, "id"),
				Source:        rapid.SampledFrom([]string{db.DecisionCard, db.DecisionManual, db.DecisionAgent, db.DecisionOutcome}).Draw(t, "source"),
				Choice:        rapid.SampledFrom([]string{"Approve", "Keep reading"}).Draw(t, "choice"),
				GrantsExecute: rapid.Bool().Draw(t, "grants"),
				ExecutionMode: rapid.SampledFrom([]string{"", "", "default", "bypassPermissions"}).Draw(t, "mode"),
				SupersededBy:  rapid.SampledFrom([]string{"", "", "dec_next"}).Draw(t, "superseded"),
				CreatedAt:     created,
			}
		}
		includeScoped := rapid.Bool().Draw(t, "include_scoped")

		got, ok := OwnerReadonlyApproval(rows, readonlyAt, includeScoped)
		wantTime, wantOK := time.Time{}, false
		if !readonlyAt.IsZero() {
			for _, row := range rows {
				if !row.GrantsExecute || !includeScoped && row.ExecutionMode != "" || row.SupersededBy != "" || !row.CreatedAt.UTC().After(readonlyAt) {
					continue
				}
				wantTime, wantOK = row.CreatedAt, true
				break
			}
		}
		if ok != wantOK || ok && !got.Equal(wantTime) {
			t.Fatalf("OwnerReadonlyApproval(rows=%+v, readonlyAt=%v, includeScoped=%v) = (%v, %v), want (%v, %v)",
				rows, readonlyAt, includeScoped, got, ok, wantTime, wantOK)
		}
		// A scoped grant never authorizes a continuation unless the caller explicitly asks for closed-successor reuse.
		unscoped, unscopedOK := OwnerReadonlyApproval(rows, readonlyAt, false)
		wantUnscoped, wantUnscopedOK := time.Time{}, false
		if !readonlyAt.IsZero() {
			for _, row := range rows {
				if !row.GrantsExecute || row.ExecutionMode != "" || row.SupersededBy != "" || !row.CreatedAt.UTC().After(readonlyAt) {
					continue
				}
				wantUnscoped, wantUnscopedOK = row.CreatedAt, true
				break
			}
		}
		if unscopedOK != wantUnscopedOK || unscopedOK && !unscoped.Equal(wantUnscoped) {
			t.Fatalf("OwnerReadonlyApproval(includeScoped=false) = (%v, %v), want (%v, %v)", unscoped, unscopedOK, wantUnscoped, wantUnscopedOK)
		}
		if includeScoped && !unscopedOK && ok {
			// Every row accepted only with includeScoped must carry an execution mode.
			found := false
			for _, row := range rows {
				if row.GrantsExecute && row.ExecutionMode != "" && row.SupersededBy == "" && row.CreatedAt.UTC().After(readonlyAt) {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("includeScoped approved without a live scoped grant")
			}
		}
	})
}

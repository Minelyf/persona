package book

import "testing"

func TestMergeProofURLMatches(t *testing.T) {
	const canonical = "https://github.com/owner/repo/pull/1"
	tests := []struct {
		name      string
		statusURL string
		proofURL  string
		want      bool
	}{
		{"exact match", canonical, canonical, true},
		{"different pull number", "https://github.com/owner/repo/pull/2", canonical, false},
		{"CI trailing slash normalized", canonical + "/", canonical, true},
		{"pull subpath canonicalizes to the pull", canonical + "/files", canonical, true},
		{"different repository", "https://github.com/other/repo/pull/1", canonical, false},
		{"empty status", "", canonical, false},
		{"empty proof", canonical, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MergeProofURLMatches(tc.statusURL, tc.proofURL); got != tc.want {
				t.Fatalf("MergeProofURLMatches(%q, %q) = %v, want %v", tc.statusURL, tc.proofURL, got, tc.want)
			}
		})
	}
}

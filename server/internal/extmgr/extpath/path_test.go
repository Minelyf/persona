package extpath

import "testing"

func TestUnder(t *testing.T) {
	cases := map[string]bool{
		"/transcription/tx/info": true, "//transcription/x": true, "/a/../transcription/x": true,
		"/transcription": true, "/Transcription/": true, "/transcriptions/x": false,
		"/echo/transcription/x": false, "/": false, "": false,
	}
	for rest, want := range cases {
		if got := Under(rest, "transcription"); got != want {
			t.Errorf("Under(%q, transcription) = %v, want %v", rest, got, want)
		}
	}
	meeting := map[string]bool{
		"/meeting-audio/lark/ws":       true,
		"/MEETING-AUDIO/lark/ws":       true,
		"//meeting-audio/lark/ws":      true,
		"/a/../meeting-audio/lark/ws":  true,
		"/meeting-audio":               true,
		"/meeting-audio-other/lark/ws": false,
		"/health":                      false,
		"/api/v1/status":               false,
		"/transcription/gpt-live/ws":   false,
		"/sub/meeting-audio/lark/ws":   false,
	}
	for rest, want := range meeting {
		if got := Under(rest, "meeting-audio"); got != want {
			t.Errorf("Under(%q, meeting-audio) = %v, want %v", rest, got, want)
		}
	}
}

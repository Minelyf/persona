package ai

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A failed HTTP answer is logged as its status and the gateway's error code, never its body or message: an upstream's
// error body can echo the request, and model_usage lines are shared by purposes whose logs promise never to show the
// provider's words (#18514). A code that is not a short identifier is left out, so free text cannot ride in on it.
func TestLogReasonKeepsTheResponseBodyOut(t *testing.T) {
	answer := func(status int, body string) error {
		return newHTTPError(&http.Response{StatusCode: status, Header: http.Header{}}, []byte(body))
	}
	long := strings.Repeat("x", 65)
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"plain body", answer(502, "private-provider-token private-instruction"), "ai: HTTP 502"},
		{"envelope code", answer(429, `{"error":{"type":"rate_limit_error","code":"account_quota_exhausted","message":"private-instruction"}}`), "ai: HTTP 429 account_quota_exhausted"},
		{"type without a code", answer(400, `{"type":"error","error":{"type":"invalid_request_error","message":"private-instruction"}}`), "ai: HTTP 400 invalid_request_error"},
		{"code with spaces, no type", answer(500, `{"error":{"code":"private-instruction echoed back","message":"x"}}`), "ai: HTTP 500"},
		{"code with spaces falls back to the type", answer(500, `{"error":{"type":"api_error","code":"private-instruction echoed back"}}`), "ai: HTTP 500 api_error"},
		{"code too long", answer(500, `{"error":{"code":"`+long+`"}}`), "ai: HTTP 500"},
		{"numeric code", answer(503, `{"error":{"code":503,"message":"private-instruction"}}`), "ai: HTTP 503 503"},
		{"wrapped", fmt.Errorf("naming: %w", answer(502, "private-provider-token")), "ai: HTTP 502"},
		{"redacted", &redactedError{error: answer(502, "private-provider-token"), text: "ai: HTTP 502: private-provider-token"}, "ai: HTTP 502"},
		{"refusal keeps its words", &RefusalError{}, ErrRefused.Error()},
		{"other error keeps its words", errors.New("ai: read response: unexpected EOF"), "ai: read response: unexpected EOF"},
		{"no error", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LogReason(tc.err); got != tc.want {
				t.Fatalf("LogReason = %q, want %q", got, tc.want)
			}
		})
	}
}

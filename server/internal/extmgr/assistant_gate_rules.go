package extmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

const (
	assistantGateRulesMost    = 256
	assistantGateRulesTimeout = 3 * time.Second
)

// assistantGateRules asks one running assistant contribution for its current rules. Dynamic rules are optional; every
// failure returns none, leaving the static gate file as the complete fallback. No response text is logged: it could
// contain settings or request-body values.
func (ps *extensions) assistantGateRules(ctx context.Context, id, contribution string) []proto.LarkRule {
	if ctx.Err() != nil {
		return nil
	}
	hp := ps.get(id)
	if hp == nil || hp.proc == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, assistantGateRulesTimeout)
	defer cancel()
	var raw json.RawMessage
	err := hp.proc.Call(cctx, extwire.MethodAssistantGateRules, wire.AssistantGateRulesParams{Contribution: contribution}, &raw)
	if err != nil {
		var re *rpc.Error
		if errors.As(err, &re) && (re.Code == extension.CodeUnknownMethod || re.Code == extension.CodeNoContribution) {
			return nil
		}
		ps.logf("plugin %s: assistant.gate_rules %s: call failed", id, contribution)
		return nil
	}
	rules, err := decodeAssistantGateRules(raw)
	if err != nil {
		ps.logf("plugin %s: assistant.gate_rules %s: invalid response", id, contribution)
		return nil
	}
	return rules
}

func decodeAssistantGateRules(raw json.RawMessage) ([]proto.LarkRule, error) {
	if err := wire.ValidateJSON("AssistantGateRulesResult", raw); err != nil {
		return nil, err
	}
	var envelope struct {
		Rules json.RawMessage `json:"rules"`
	}
	if err := decodeGateRulesStrict(raw, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Rules) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Rules), []byte("null")) {
		return nil, errors.New("assistant.gate_rules: rules must be an array")
	}
	var dynamic []wire.AssistantGateRule
	if err := decodeGateRulesStrict(envelope.Rules, &dynamic); err != nil {
		return nil, err
	}
	if len(dynamic) > assistantGateRulesMost {
		return nil, errors.New("assistant.gate_rules: too many rules")
	}
	out := make([]proto.LarkRule, 0, len(dynamic))
	for _, rule := range dynamic {
		converted := proto.LarkRule{Method: rule.Method, Path: rule.Path, Action: rule.Action}
		if len(rule.Body) > 0 {
			converted.Body = make(map[string]any, len(rule.Body))
			for name, rawValue := range rule.Body {
				var value any
				if err := json.Unmarshal(rawValue, &value); err != nil {
					return nil, err
				}
				converted.Body[name] = value
			}
		}
		out = append(out, converted)
	}
	if err := extension.ValidateGateRules(out); err != nil {
		return nil, err
	}
	return out, nil
}

func decodeGateRulesStrict(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("assistant.gate_rules: data after the response")
	}
	return nil
}

package runnerproto_test

import (
	"github.com/nwverse/persona/server/internal/archguard/domainrules"
	"testing"
)

func TestDomainRules(t *testing.T) { domainrules.Check(t) }

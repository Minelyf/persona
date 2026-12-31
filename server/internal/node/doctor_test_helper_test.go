package node

import (
	"context"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/localext/program"

	"github.com/nwverse/persona/server/internal/node/machineops/doctor"
)

func runDoctorTest(ctx context.Context, opts doctor.Options) doctor.Report {
	ensureDoctorPorts(&opts)
	return doctor.Run(ctx, opts)
}

func checkGlobalPermissionHooksIn(configDir, dataDir string, lang i18n.Lang) doctor.Check {
	return doctor.CheckGlobalPermissionHooksIn(configDir, dataDir, lang, func(dataDir, programPath string) string {
		return doctor.ExtensionHookOwner(dataDir, programPath, program.Owns)
	})
}

func (n *Node) codexHooksCheckIn(ctx context.Context, lang i18n.Lang) (doctor.Check, bool) {
	return doctor.CodexHooksCheck(ctx, lang, codexHookSource{n: n})
}

func checkGeneratedTest(opts doctor.Options) []doctor.Check {
	ensureDoctorPorts(&opts)
	return doctor.CheckGenerated(opts)
}

package agentactivity

import (
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/usage"
)

const (
	engineCLI      = "cli"
	engineAPI      = "api"
	engineOther    = "other"
	scopePersonal  = "personal"
	scopeWorkspace = "workspace"
)

func engineLabel(source, engine string, funding usage.Funding) string {
	kind := engineKind(source, engine)
	switch funding {
	case usage.FundingWorkspaceKey, usage.FundingWorkspaceCLIAccount:
		return kind + ":" + scopeWorkspace
	case usage.FundingPersonalProvider, usage.FundingPersonalCLILogin, usage.FundingPairedComputer:
		return kind + ":" + scopePersonal
	}
	return kind
}

func engineKind(source, engine string) string {
	switch source {
	case usage.SourceCLI:
		if cliworker.CLI(engine).Valid() {
			return engine
		}
		return engineCLI
	case usage.SourceAgent, usage.SourceEmbeddings:
		return providers.KindOpenAICompatible
	case usage.SourceDictation, usage.SourceSpeech:
		if engine == engineAPI {
			return engineAPI
		}
	}
	return engineOther
}

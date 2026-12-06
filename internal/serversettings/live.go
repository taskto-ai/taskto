package serversettings

import (
	"context"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/localmodel"
	"taskto.ai/taskto/internal/quota"
)

type Consumers struct {
	Knowledge     interface{ SetLimits(knowledge.Options) }
	Quota         interface{ SetLimits(quota.Limits) }
	Notifications interface{ SetContact(string) }
	Accounts      interface{ SetWorkspaceCreation(string) }
	Dictation     localmodel.Selector
	Speech        localmodel.Selector
}

func (s *Service) BindLive(c Consumers) {
	s.mu.Lock()
	s.selectors = map[string]localmodel.Selector{}
	if c.Dictation != nil {
		s.selectors["dictation_local"] = c.Dictation
	}
	if c.Speech != nil {
		s.selectors["speech_local"] = c.Speech
	}
	s.mu.Unlock()
	s.subscribe(func(cfg config.Config, saved map[string]bool) {
		if c.Knowledge != nil {
			c.Knowledge.SetLimits(knowledge.Options{
				MaxFileSize: cfg.KBMaxFileSize, LargeFileSize: cfg.KBLargeFileSize,
				MaxRepoSize: cfg.KBMaxRepoSize, MaxUnversionedSize: cfg.KBMaxUnversionedSize,
			})
		}
		if c.Quota != nil {
			c.Quota.SetLimits(quota.Limits{Workspace: cfg.StorageQuotaWorkspace, User: cfg.StorageQuotaUser})
		}
		if c.Notifications != nil {
			c.Notifications.SetContact(cfg.PushContact)
		}
		if c.Accounts != nil {
			c.Accounts.SetWorkspaceCreation(cfg.WorkspaceCreationMode())
		}
		if c.Dictation != nil {
			c.Dictation.SetLocal(cfg.LocalDictation())
			if saved["dictation_local"] {
				c.Dictation.WarmLocal()
			}
		}
		if c.Speech != nil {
			c.Speech.SetLocal(cfg.LocalSpeech())
			if saved["speech_local"] {
				c.Speech.WarmLocal()
			}
		}
	})
}

func (s *Service) ResumeSaved(ctx context.Context, c Consumers) {
	for name, sel := range map[string]localmodel.Selector{"dictation_local": c.Dictation, "speech_local": c.Speech} {
		if sel != nil && s.chosenOnScreen(ctx, name) {
			sel.WarmLocal()
		}
	}
}

func (s *Service) chosenOnScreen(ctx context.Context, name string) bool {
	list, err := s.Settings(ctx)
	if err != nil {
		return false
	}
	for _, item := range list.Settings {
		if item.Name == name {
			return item.Source == SourceScreen
		}
	}
	return false
}

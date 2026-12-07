package serversettings

import (
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/retention"
)

type Consumers struct {
	Knowledge     interface{ SetLimits(knowledge.Options) }
	Quota         interface{ SetLimits(quota.Limits) }
	Notifications interface{ SetContact(string) }
	Accounts      interface{ SetWorkspaceCreation(string) }
	Grace         interface {
		SetAccountDeletionGrace(time.Duration)
		SetAccountDeletionGraceReader(retention.GraceReader)
	}
}

func (s *Service) BindLive(c Consumers) {
	if c.Grace != nil {
		c.Grace.SetAccountDeletionGraceReader(s.GraceReader())
	}
	s.Subscribe(func(cfg config.Config) {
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
		if c.Grace != nil {
			c.Grace.SetAccountDeletionGrace(retentionRules[2].keep(cfg))
		}
	})
}

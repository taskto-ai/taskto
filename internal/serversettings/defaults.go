package serversettings

import (
	"cmp"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/search"
)

var consumerDefaults = map[string]string{
	"kb_max_file_size":          config.FormatSize(knowledge.DefaultMaxFileSize),
	"kb_large_file_size":        config.FormatSize(knowledge.DefaultLargeFileSize),
	"kb_max_repo_size":          config.FormatSize(knowledge.DefaultMaxRepoSize),
	"kb_max_unversioned_size":   config.FormatSize(knowledge.DefaultMaxUnversionedSize),
	"search_vector_cache":       config.FormatSize(search.DefaultVectorCache),
	"push_contact":              notifications.DefaultContact,
	"provider_egress_workspace": "any",
	"provider_egress_personal":  "any",
	"smtp_egress":               "any",
	"integration_egress":        "public",
	"app_gallery_egress":        "public",
}

func effective(d Descriptor, cfg config.Config) string {
	value, _ := cfg.Value(d.Flag)
	return cmp.Or(value, consumerDefaults[d.Name])
}

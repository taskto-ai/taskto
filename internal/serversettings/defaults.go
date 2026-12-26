package serversettings

import (
	"cmp"
	"slices"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/search"
)

var consumerDefaults = map[string]string{
	"kb_max_file_size":          config.FormatSize(knowledge.DefaultMaxFileSize),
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

var consumerValues = map[string]func(config.Config) string{
	"dictation_cache":    config.Config.DictationCacheDir,
	"speech_cache":       config.Config.SpeechCacheDir,
	"addons_dir":         config.Config.AddonsDirectory,
	"kb_large_file_size": func(c config.Config) string { return config.FormatSize(largeFileThreshold(c)) },
}

func largeFileThreshold(c config.Config) int64 {
	return min(cmp.Or(c.KBLargeFileSize, knowledge.DefaultLargeFileSize), cmp.Or(c.KBMaxFileSize, knowledge.DefaultMaxFileSize), knowledge.MaxLimit)
}

func sizeSetting(c config.Config, name string) int64 {
	switch name {
	case "kb_max_file_size":
		return c.KBMaxFileSize
	case "kb_large_file_size":
		return c.KBLargeFileSize
	case "kb_max_repo_size":
		return c.KBMaxRepoSize
	case "kb_max_unversioned_size":
		return c.KBMaxUnversionedSize
	case "storage_quota_workspace":
		return c.StorageQuotaWorkspace
	case "storage_quota_user":
		return c.StorageQuotaUser
	case "search_vector_cache":
		return c.SearchVectorCache
	case "cli_files_max_bytes":
		return c.CLIFilesBytes
	case "cli_files_max_file":
		return c.CLIFilesFile
	}
	return 0
}

func effective(d Descriptor, cfg config.Config) string {
	if value, ok := consumerValues[d.Name]; ok {
		return value(cfg)
	}
	if slices.Contains(knowledgeSizeSettings, d.Name) && sizeSetting(cfg, d.Name) > knowledge.MaxLimit {
		return config.FormatSize(knowledge.MaxLimit)
	}
	value, _ := cfg.Value(d.Flag)
	return cmp.Or(value, consumerDefaults[d.Name])
}

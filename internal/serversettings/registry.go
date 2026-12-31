package serversettings

import (
	"fmt"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
)

type Group string

const (
	GroupEmail     Group = "email"
	GroupSignIn    Group = "signin"
	GroupRetention Group = "retention"
	GroupNetwork   Group = "network"
	GroupAgents    Group = "agents"
	GroupSpeech    Group = "speech"
	GroupSetup     Group = "setup"
)

const maxScreenBytes = knowledge.MaxLimit

var liveSettings = strings.Fields(`workspace_creation push_contact kb_max_file_size kb_large_file_size kb_max_repo_size
	kb_max_unversioned_size storage_quota_workspace storage_quota_user dictation_local speech_local smtp_host smtp_port smtp_security
	smtp_from smtp_username smtp_egress smtp_password account_deletion_days audit_retention app_deleted_retention
	session_lifetime session_idle_timeout access_token_max_days max_concurrent_turns max_open_streams search_max_documents sign_in_host_check`)

var screenSettings = append(slices.Clone(liveSettings), strings.Fields(`search_vector_cache public_url record_max_kib record_page_size
	space_deletion_days cli_files_max_files cli_files_max_bytes cli_files_max_file cli_files_per_person cli_files_seconds`)...)

var knowledgeSizeSettings = strings.Fields(`kb_max_file_size kb_large_file_size kb_max_repo_size kb_max_unversioned_size`)

var sizeSettings = append(slices.Clone(knowledgeSizeSettings), strings.Fields(`storage_quota_workspace storage_quota_user
	search_vector_cache cli_files_max_bytes cli_files_max_file`)...)

type Descriptor struct {
	Name            string
	Flag            string
	Env             string
	Group           Group
	Secret          bool
	Closed          bool
	Bootstrap       bool
	Editable        bool
	Guarded         bool
	Standalone      bool
	RestartRequired bool
	ScreenOnly      bool
	PinnedWith      string
}

var layout = []struct {
	group Group
	names string
}{
	{GroupEmail, "public_url push_contact smtp_host smtp_port smtp_security smtp_from smtp_username smtp_password smtp_password_file"},
	{GroupSignIn, "sso_providers disable_password_login sign_in_hosts sign_in_host_check workspace_creation account_deletion_days session_lifetime session_idle_timeout access_token_max_days"},
	{GroupRetention, `kb_max_file_size kb_large_file_size kb_max_repo_size kb_max_unversioned_size storage_quota_workspace
		storage_quota_user record_max_kib record_page_size space_deletion_days search_vector_cache search_max_documents audit_retention
		audit_log_stdout app_deleted_retention`},
	{GroupNetwork, `trusted_proxies provider_egress_workspace provider_egress_personal smtp_egress integration_egress
		managed_oauth_url app_gallery_url app_gallery_key app_gallery_egress`},
	{GroupAgents, `agent cli_workers terminals browser paired_computers computer_terminals max_concurrent_turns max_open_streams
		cli_files_max_files cli_files_max_bytes cli_files_max_file cli_files_per_person cli_files_seconds`},
	{GroupSpeech, "dictation_local speech_local"},
	{GroupSetup, `addr data_dir config insecure_cookies unsafe_privileged_agents local_terminals local_terminal_folders agent_node agent_entry
		agent_providers cli_worker_socket cli_proxy_listen cli_proxy_url browser_chromium dictation_cache speech_cache addons_dir
		update_status_dir update_request_dir capacity_report_dir restore_drill_dir removals_log_dir`},
}

var closedValues = strings.Fields(`smtp_port smtp_security workspace_creation disable_password_login kb_max_file_size kb_large_file_size
	kb_max_repo_size kb_max_unversioned_size storage_quota_workspace storage_quota_user account_deletion_days search_vector_cache
	audit_retention app_deleted_retention paired_computers dictation_local speech_local session_lifetime session_idle_timeout access_token_max_days max_concurrent_turns max_open_streams search_max_documents
	browser computer_terminals record_max_kib record_page_size space_deletion_days cli_files_max_files cli_files_max_bytes cli_files_max_file
	cli_files_per_person cli_files_seconds agent cli_workers terminals audit_log_stdout sign_in_host_check`)

var standaloneValues = strings.Fields(`audit_retention app_deleted_retention account_deletion_days session_lifetime session_idle_timeout access_token_max_days`)

var guardedValues = strings.Fields(`trusted_proxies provider_egress_workspace provider_egress_personal integration_egress disable_password_login
	app_gallery_url app_gallery_key app_gallery_egress paired_computers computer_terminals browser
	agent cli_workers terminals audit_log_stdout managed_oauth_url sign_in_hosts sign_in_host_check`)

func isBootstrap(flag string) bool {
	switch flag {
	case "agent", "cli-workers":
		return false
	case "local-terminals", "local-terminal-folders", "addr", "data-dir", "insecure-cookies", "unsafe-privileged-agents", "addons-dir", "config", "dictation-cache", "speech-cache", "capacity-report-dir", "restore-drill-dir", "removals-log-dir", "browser-chromium":
		return true
	}
	for _, prefix := range []string{"agent", "cli-worker", "cli-proxy-"} {
		if strings.HasPrefix(flag, prefix) {
			return true
		}
	}
	return strings.HasPrefix(flag, "update-") && strings.HasSuffix(flag, "-dir")
}

func groupOf(groups map[string]Group, name string) Group {
	if group, ok := groups[name]; ok {
		return group
	}
	return GroupSetup
}

func Registry() []Descriptor {
	groups := map[string]Group{}
	for _, l := range layout {
		for _, name := range strings.Fields(l.names) {
			groups[name] = l.group
		}
	}
	var out []Descriptor
	for _, c := range config.Descriptors() {
		name := c.Key
		if c.Flag == "config" {
			name = "config"
		}
		d := Descriptor{Name: name, Flag: c.Flag, Env: c.Env, Group: groupOf(groups, name), Bootstrap: isBootstrap(c.Flag),
			Closed: slices.Contains(closedValues, name), Editable: slices.Contains(screenSettings, name), RestartRequired: !slices.Contains(liveSettings, name)}
		d.Standalone = slices.Contains(standaloneValues, name)
		if slices.Contains(guardedValues, name) {
			d.Editable, d.Guarded = true, true
		}
		out = append(out, d)
	}
	return append(out, Descriptor{
		Name: smtpPassword, Group: groupOf(groups, smtpPassword), Secret: true, ScreenOnly: true, PinnedWith: "smtp-password-file",
		Editable: true, RestartRequired: false,
	})
}

func checkDescriptors(descs []Descriptor) error {
	known := map[string]bool{}
	for _, c := range config.Descriptors() {
		known[c.Flag] = true
	}
	seen := map[string]bool{}
	for _, d := range descs {
		switch {
		case d.Name == "" || seen[d.Name]:
			return fmt.Errorf("serversettings: %q is empty or listed twice", d.Name)
		case (d.Bootstrap || isBootstrap(d.Flag)) && d.Editable:
			return fmt.Errorf("serversettings: %s is a bootstrap setting and can't be editable", d.Name)
		case d.ScreenOnly && d.PinnedWith != "" && !known[d.PinnedWith]:
			return fmt.Errorf("serversettings: %s is pinned with %q, which isn't a setting", d.Name, d.PinnedWith)
		case !d.ScreenOnly && !known[d.Flag]:
			return fmt.Errorf("serversettings: %s names %q, which isn't a setting", d.Name, d.Flag)
		case d.Secret && !d.ScreenOnly:
			return fmt.Errorf("serversettings: %s is a secret, which the host's settings can't be", d.Name)
		}
		seen[d.Name] = true
	}
	return nil
}

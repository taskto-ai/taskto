package serversettings

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
)

func TestTheRegistryHasEverySettingOfTheHostAndOnlyTheSwitchedOnOnesAreEditable(t *testing.T) {
	emailAndAddress := strings.Fields(`public_url smtp_host smtp_port smtp_security smtp_from smtp_username smtp_egress smtp_password`)
	live := strings.Fields(`smtp_host smtp_port smtp_security smtp_from smtp_username smtp_egress smtp_password`)
	var names []string
	for _, d := range Registry() {
		names = append(names, d.Name)
		if d.Group == "" {
			t.Errorf("%s has no group", d.Name)
		}
		guarded := slices.Contains(guardedValues, d.Name)
		if d.Editable != (slices.Contains(screenSettings, d.Name) || guarded) {
			t.Errorf("%s is editable = %v, but the lists of switched-on settings say otherwise", d.Name, d.Editable)
		}
		if d.Guarded != guarded {
			t.Errorf("%s: guarded %v, but the list of guarded settings says %v", d.Name, d.Guarded, guarded)
		}
		if d.Editable && d.RestartRequired == slices.Contains(liveSettings, d.Name) {
			t.Errorf("%s: restart_required %v disagrees with the list of live settings", d.Name, d.RestartRequired)
		}
		if slices.Contains(emailAndAddress, d.Name) && (!d.Editable || d.Guarded || d.RestartRequired == slices.Contains(live, d.Name)) {
			t.Errorf("%s: editable %v, guarded %v, restart_required %v, the live email settings are %v", d.Name, d.Editable, d.Guarded, d.RestartRequired, live)
		}
	}
	var want []string
	for _, c := range config.Descriptors() {
		want = append(want, cmpName(c))
	}
	want = append(want, "smtp_password")
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("the registry lists %v, the host's settings are %v", names, want)
	}
}

func cmpName(c config.Descriptor) string {
	if c.Flag == "config" {
		return "config"
	}
	return c.Key
}

func TestTheBootstrapSettingsAreTheCardsList(t *testing.T) {
	bootstrap := map[string]bool{}
	for _, d := range Registry() {
		bootstrap[d.Name] = d.Bootstrap
	}
	for _, name := range strings.Fields(`addr data_dir insecure_cookies agent_node agent_entry agent_providers local_terminals local_terminal_folders cli_worker_socket
		cli_proxy_listen cli_proxy_url browser_chromium unsafe_privileged_agents update_status_dir update_request_dir capacity_report_dir restore_drill_dir
		dictation_cache speech_cache addons_dir config`) {
		if !bootstrap[name] {
			t.Errorf("%s must be a bootstrap setting: the screen never changes how the process starts", name)
		}
	}
	for _, name := range strings.Fields(`public_url smtp_host smtp_password smtp_password_file sso_providers kb_max_file_size trusted_proxies
		audit_retention audit_log_stdout agent cli_workers terminals managed_oauth_url paired_computers computer_terminals browser dictation_local speech_local search_vector_cache`) {
		if bootstrap[name] {
			t.Errorf("%s is not a bootstrap setting", name)
		}
	}
}

func TestNewRefusesAnEditableBootstrapSettingAndANameConfigDoesNotHave(t *testing.T) {
	w := newWorld(t)
	for name, mutate := range map[string]func([]Descriptor){
		"bootstrap and editable": func(ds []Descriptor) {
			for i := range ds {
				if ds[i].Name == "data_dir" {
					ds[i].Editable = true
				}
			}
		},
		"unknown flag": func(ds []Descriptor) { ds[0].Flag = "no-such-flag" },
		"duplicate":    func(ds []Descriptor) { ds[1].Name = ds[0].Name },
		"secret of the host": func(ds []Descriptor) {
			ds[0].Secret = true
		},
		"a bootstrap flag whose descriptor says otherwise": func(ds []Descriptor) {
			for i := range ds {
				if ds[i].Name == "data_dir" {
					ds[i].Bootstrap, ds[i].Editable = false, true
				}
			}
		},
		"no name":                    func(ds []Descriptor) { ds[0].Name = "" },
		"a pin that isn't a setting": func(ds []Descriptor) { ds[len(ds)-1].PinnedWith = "no-such-flag" },
	} {
		descs := Registry()
		mutate(descs)
		if _, err := New(w.db, w.key, config.Default(), Options{Descriptors: descs}); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
}

func TestConfigurationReferenceSaysWhichSettingsTheScreenCanChange(t *testing.T) {
	raw, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	header := regexp.MustCompile(`(?m)^\| Flag \|.*\| From the screen \|$`)
	if !header.Match(raw) {
		t.Fatal("the settings table of docs/configuration.md has no From the screen column")
	}
	say := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 8 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`-") {
			continue
		}
		flag := strings.Trim(strings.TrimSpace(cells[1]), "`-")
		say[flag] = strings.TrimSpace(cells[len(cells)-2])
	}
	for _, d := range Registry() {
		if d.ScreenOnly {
			continue
		}
		want := "not yet"
		switch {
		case d.Bootstrap:
			want = "never"
		case d.Editable:
			want = "yes"
		}
		if got := say[d.Flag]; got != want {
			t.Errorf("docs/configuration.md says %q of -%s from the screen, the registry says %q", got, d.Flag, want)
		}
	}
	if _, ok := say["version"]; !ok {
		t.Error("the table lost its -version row")
	}
}

func TestNoAgentOrMCPToolReadsOrChangesServerSettings(t *testing.T) {
	raw, err := os.ReadFile("../agenttools/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "server_setting") || strings.Contains(strings.ToLower(string(raw)), "server-setting") {
		t.Fatal("an agent tool names the server's settings: they are the operator's, on the screen only")
	}
}

func TestAServiceKeepsItsOwnCopyOfTheDescriptors(t *testing.T) {
	w := newWorld(t)
	descs := Registry()
	s, err := New(w.db, w.key, host(t, nil, nil), Options{Descriptors: descs})
	if err != nil {
		t.Fatal(err)
	}
	for i := range descs {
		if descs[i].Name == "data_dir" {
			descs[i].Bootstrap, descs[i].Editable = false, true
		}
	}
	if got := find(t, s, "data_dir"); got.Editable {
		t.Fatalf("a descriptor the caller changed after New made a bootstrap setting editable: %+v", got)
	}
	wantKind(t, s.Update(context.Background(), w.op, []Change{Set("data_dir", "/elsewhere")}), KindNotEditable)
	if w.rows() != 0 {
		t.Fatal("a refused write left a row")
	}
}

func TestEverySettingIsPlacedByTheLayoutAndNoEditableOneIsInServerSetup(t *testing.T) {
	known := map[string]bool{"smtp_password": true}
	for _, c := range config.Descriptors() {
		known[cmpName(c)] = true
	}
	placed := map[string]Group{}
	for _, l := range layout {
		for _, name := range strings.Fields(l.names) {
			if !known[name] {
				t.Errorf("the layout places %q in %s, which is not a setting", name, l.group)
			}
			if again, ok := placed[name]; ok {
				t.Errorf("%s is placed in %s and in %s", name, again, l.group)
			}
			placed[name] = l.group
		}
	}
	for _, d := range Registry() {
		want, ok := placed[d.Name]
		if !ok {
			t.Errorf("%s is not placed by the layout, so it would fall into %s", d.Name, GroupSetup)
		}
		if d.Group != want {
			t.Errorf("%s is in %s, the layout places it in %s", d.Name, d.Group, want)
		}
		if d.Editable && d.Group == GroupSetup {
			t.Errorf("%s is editable and sits in %s, the read-only tab", d.Name, GroupSetup)
		}
	}
	wantGroups := []Group{GroupEmail, GroupSignIn, GroupRetention, GroupNetwork, GroupAgents, GroupSpeech, GroupSetup}
	var gotGroups []Group
	for _, l := range layout {
		gotGroups = append(gotGroups, l.group)
	}
	if !slices.Equal(gotGroups, wantGroups) {
		t.Errorf("the layout's groups are %v, the tabs are %v", gotGroups, wantGroups)
	}
}

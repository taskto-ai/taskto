package apps

import (
	"sort"
	"strings"
	"testing"
)

func TestEveryRuleOfTheCatalogIsReachableThroughAppCatalog(t *testing.T) {
	where := map[string]string{
		"An app is {":                    "",
		"components: the screen":         "",
		"screens: an app with several":   "",
		"Moving between screens":         "",
		"Dynamic values are":             "",
		"The data model:":                "",
		"collection.fields:":             "",
		"Rules are tiny":                 "",
		"actions: {":                     "",
		"summaries: {":                   "",
		"series (up to 10)":              "series",
		"Chart draws a declared series":  "series",
		"effects: an insert or update":   "effects",
		"reminders (optional":            "effects",
		"contributions (optional":        "contributions",
		"Saving a definition":            "",
		"Publishing checks the draft":    "",
		"Records: list_app_actions":      "",
		"Table lists the rows":           "",
		"Topics: the rules of features":  "",
		"Image, Video, AudioPlayer":      "",
		"MarkdownInput {":                "",
		"Markdown {\"text\"}":            "",
		"Icons: an Icon's name":          "icons",
		"Photos: a collection field":     "capture",
		"Capture fields: a \"location\"": "capture",
	}
	ref, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	reached := map[string][]string{"": ref.Rules}
	for _, name := range TopicNames() {
		topic, ok := ReferenceTopic(name)
		if !ok || topic.Topic != name {
			t.Fatalf("topic %q: %v, %v", name, topic.Topic, ok)
		}
		reached[name] = topic.Rules
	}
	total := 0
	for topic, list := range reached {
		for _, rule := range list {
			total++
			matched := ""
			for prefix, want := range where {
				if strings.HasPrefix(rule, prefix) {
					matched = prefix
					if want != topic {
						t.Errorf("%q is reached through topic %q, the table says %q", prefix, topic, want)
					}
				}
			}
			if matched == "" {
				t.Errorf("a rule the table doesn't list is reached through topic %q: %.60s", topic, rule)
			}
		}
	}
	if total != len(where) {
		t.Errorf("the catalog has %d rules and the table lists %d", total, len(where))
	}
}

func TestEveryTopicIsListedInTheCatalogAndNoListedTopicIsMissing(t *testing.T) {
	ref, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	var listed, held []string
	for name, summary := range ref.Topics {
		listed = append(listed, name)
		if strings.TrimSpace(summary) == "" {
			t.Errorf("topic %q has no summary", name)
		}
	}
	held = TopicNames()
	sort.Strings(listed)
	if strings.Join(listed, ",") != strings.Join(held, ",") {
		t.Fatalf("the catalog lists topics %v and holds %v", listed, held)
	}
	if _, ok := ReferenceTopic("nothing"); ok {
		t.Fatal("an unknown topic has rules")
	}
	if _, ok := ReferenceTopic(""); ok {
		t.Fatal("the empty topic is the catalog itself, not a topic")
	}
}

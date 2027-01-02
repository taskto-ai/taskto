package apps

import (
	"sort"
	"strings"
	"testing"
)

func TestEveryRuleOfTheCatalogIsReachableThroughAppCatalog(t *testing.T) {
	where := map[string]string{
		"An app is {":                     "",
		"components: the screen":          "",
		"screens: an app with several":    "",
		"Moving between screens":          "",
		"Dynamic values are":              "",
		"The data model:":                 "",
		"collection.fields:":              "",
		"Rules are tiny":                  "",
		"actions: {":                      "",
		"summaries: {":                    "",
		"A series is at /<name>":          "series",
		"A summary can name a date field": "series",
		"series (up to 10)":               "series",
		"Chart draws a declared series":   "series",
		"effects: an insert or update":    "effects",
		"reminders (optional":             "effects",
		"contributions (optional":         "contributions",
		"Saving a definition":             "",
		"Publishing checks the draft":     "",
		"Records: list_app_actions":       "",
		"Table lists the rows":            "",
		"Calendar places the rows":        "",
		"Kanban shows the rows":           "kanban",
		"Topics: the rules of features":   "",
		"Image, Video, AudioPlayer":       "",
		"MarkdownInput {":                 "",
		"Markdown {\"text\"}":             "",
		"Icons: an Icon's name":           "icons",
		"Photos: a collection field":      "capture",
		"Capture fields: a \"location\"":  "capture",
		"A calculated field is a number":  "calculations",
		"The server alone works it out":   "calculations",
		"Show it in a form with a Text":   "calculations",
		"Publishing a new or changed":     "calculations",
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
	found := map[string]int{}
	texts := map[string]string{}
	for topic, list := range reached {
		for _, rule := range list {
			if other, ok := texts[rule]; ok {
				t.Errorf("a rule is given twice, through topics %q and %q: %.60s", other, topic, rule)
			}
			texts[rule] = topic
			var matched []string
			for prefix, want := range where {
				if strings.HasPrefix(rule, prefix) {
					matched = append(matched, prefix)
					found[prefix]++
					if want != topic {
						t.Errorf("%q is reached through topic %q, the table says %q", prefix, topic, want)
					}
				}
			}
			if len(matched) != 1 {
				t.Errorf("a rule matches %d entries of the table (%v), through topic %q: %.60s", len(matched), matched, topic, rule)
			}
		}
	}
	for prefix := range where {
		if found[prefix] != 1 {
			t.Errorf("%q is found %d times across the core and the topics, not once", prefix, found[prefix])
		}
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

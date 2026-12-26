package main

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

const (
	english    = "en"
	portuguese = "pt-BR"
)

//go:embed tray/words.json
var wordsFile []byte

type words map[string]string

func wordTable() (map[string]words, error) {
	var table map[string]words
	err := json.Unmarshal(wordsFile, &table)
	return table, err
}

func wordsIn(language string) words {
	table, err := wordTable()
	if err != nil {
		return words{}
	}
	return table[language]
}

var systemWords = sync.OnceValue(func() words { return wordsIn(chooseLanguage(systemLanguages())) })

func (w words) say(key string, fill ...string) string {
	text, found := w[key]
	if !found {
		return key
	}
	return strings.NewReplacer(fill...).Replace(text)
}

func chooseLanguage(wanted []string) string {
	for _, tag := range wanted {
		base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(tag, "_", "-")), "-")
		base, _, _ = strings.Cut(base, ".")
		switch base {
		case "pt":
			return portuguese
		case "en":
			return english
		}
	}
	return english
}

func localeLanguages(env func(string) string) []string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		locale := env(name)
		if locale == "" {
			continue
		}
		if base, _, _ := strings.Cut(locale, "."); base == "C" || base == "POSIX" {
			return nil
		}
		var listed []string
		if list := env("LANGUAGE"); list != "" {
			listed = strings.Split(list, ":")
		}
		return append(listed, locale)
	}
	return nil
}

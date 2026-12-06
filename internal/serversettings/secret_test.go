package serversettings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
)

func TestASecretNeverPrintsItselfInAnyFormat(t *testing.T) {
	canary := "canary-" + "secret-value-1"
	secret := Secret(canary)
	resolved := Resolved{Config: config.Config{}, Secrets: map[string]Secret{"smtp_password": secret}}
	var shown []string
	for _, v := range []any{secret, &secret, resolved, &resolved, resolved.Secrets, []Secret{secret}, struct{ S Secret }{secret}} {
		for _, verb := range "vsqxXdtefgcUbo" {
			for _, flags := range []string{"", "+", "#", "-", "0", " "} {
				shown = append(shown, fmt.Sprintf("%"+flags+string(verb), v))
			}
		}
		shown = append(shown, fmt.Sprint(v), fmt.Sprintln(v))
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, string(raw))
		indented, err := json.MarshalIndent(v, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, string(indented))
		for name, handler := range map[string]func(*bytes.Buffer) slog.Handler{
			"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
			"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
		} {
			var out bytes.Buffer
			slog.New(handler(&out)).Info("a value", "value", v, slog.Any("again", v), slog.Group("group", "inner", v))
			shown = append(shown, name+": "+out.String())
		}
	}
	for i, got := range shown {
		if strings.Contains(got, canary) {
			t.Fatalf("output %d printed the secret: %.200s", i, got)
		}
	}
	if secret.Reveal() != canary {
		t.Fatal("the value is lost")
	}
	if raw, _ := json.Marshal(secret); string(raw) != `"[redacted]"` {
		t.Fatalf("JSON %s", raw)
	}
}

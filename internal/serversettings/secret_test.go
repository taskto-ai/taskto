package serversettings

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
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
	encodings := map[string]string{
		"plain": canary, "hex": hex.EncodeToString([]byte(canary)), "upper hex": strings.ToUpper(hex.EncodeToString([]byte(canary))),
		"base64": base64.StdEncoding.EncodeToString([]byte(canary)), "url base64": base64.URLEncoding.EncodeToString([]byte(canary)),
		"raw base64": base64.RawStdEncoding.EncodeToString([]byte(canary)),
	}
	for i, got := range shown {
		for form, needle := range encodings {
			if strings.Contains(got, needle) {
				t.Fatalf("output %d printed the secret (%s): %.200s", i, form, got)
			}
		}
	}
	if secret.Reveal() != canary {
		t.Fatal("the value is lost")
	}
	if raw, _ := json.Marshal(secret); string(raw) != `"[redacted]"` {
		t.Fatalf("JSON %s", raw)
	}
}

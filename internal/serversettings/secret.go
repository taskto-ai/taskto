package serversettings

import (
	"fmt"
	"log/slog"

	"taskto.ai/taskto/internal/config"
)

type Secret string

const redacted = "[redacted]"

func (s Secret) Reveal() string { return string(s) }

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return redacted }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }
func (Secret) Format(f fmt.State, _ rune)   { _, _ = f.Write([]byte(redacted)) }

type Resolved struct {
	Config  config.Config
	Secrets map[string]Secret
}

type Prepare func(Resolved) (install func(), err error)

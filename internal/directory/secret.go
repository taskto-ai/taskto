package directory

import (
	"fmt"
	"regexp"
	"unicode"
)

type Secret string

func (Secret) String() string               { return "[redacted]" }
func (Secret) GoString() string             { return "[redacted]" }
func (Secret) Format(f fmt.State, _ rune)   { _, _ = f.Write([]byte("[redacted]")) }
func (Secret) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }
func (s Secret) Reveal() string             { return string(s) }

var googleClientID = regexp.MustCompile(`^[0-9]{1,32}-[a-z0-9]{1,64}\.apps\.googleusercontent\.com$`)

type Credentials struct {
	ClientID     string
	ClientSecret Secret
	RefreshToken Secret
}

func printable(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func (c Credentials) valid() bool {
	secret, refresh := c.ClientSecret.Reveal(), c.RefreshToken.Reveal()
	return googleClientID.MatchString(c.ClientID) &&
		len(secret) >= 8 && len(secret) <= 250 && printable(secret) &&
		len(refresh) >= 8 && len(refresh) <= 2048 && printable(refresh)
}

package brokercred

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	MaxIDLength     = 40
	MinSecretLength = 32
	MaxSecretLength = 128
	MaxLength       = MaxIDLength + 1 + MaxSecretLength
	DigestHexLength = 2 * sha256.Size
)

func ValidID(id string) bool {
	if id == "" || len(id) > MaxIDLength || id[0] == '-' {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func validSecret(secret string) bool {
	if len(secret) < MinSecretLength || len(secret) > MaxSecretLength {
		return false
	}
	for i := 0; i < len(secret); i++ {
		c := secret[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func Parse(credential string) (id, secret string, ok bool) {
	id, secret, found := strings.Cut(credential, ".")
	if !found || !ValidID(id) || !validSecret(secret) {
		return "", "", false
	}
	return id, secret, true
}

func Digest(secret string) [sha256.Size]byte { return sha256.Sum256([]byte(secret)) }

func DigestHex(secret string) string {
	d := Digest(secret)
	return hex.EncodeToString(d[:])
}

func ParseDigestHex(s string) ([sha256.Size]byte, bool) {
	var out [sha256.Size]byte
	if len(s) != DigestHexLength || strings.ToLower(s) != s {
		return out, false
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return out, false
	}
	copy(out[:], b)
	return out, true
}

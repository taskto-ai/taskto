package oauthbroker

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/brokercred"
)

const MaxInstances = 1000

const unknownInstanceSecret = "no-instance-holds-this-secret-0000000"

var unknownInstanceDigest = brokercred.Digest(unknownInstanceSecret)

type Instances struct {
	digests map[string][sha256.Size]byte
}

func (i *Instances) Len() int {
	if i == nil {
		return 0
	}
	return len(i.digests)
}

func ParseInstances(data []byte) (*Instances, error) {
	digests := map[string][sha256.Size]byte{}
	seen := map[[sha256.Size]byte]bool{}
	for n, line := range strings.Split(string(data), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		id, hexDigest, ok := strings.Cut(line, " ")
		digest, validDigest := brokercred.ParseDigestHex(hexDigest)
		if !ok || !brokercred.ValidID(id) || !validDigest {
			return nil, fmt.Errorf("line %d of the instance tokens file isn't \"<instance id> <sha256 of the secret, in lowercase hex>\"", n+1)
		}
		if _, dup := digests[id]; dup || seen[digest] {
			return nil, fmt.Errorf("line %d of the instance tokens file repeats an instance id or a digest", n+1)
		}
		if len(digests) == MaxInstances {
			return nil, fmt.Errorf("the instance tokens file lists more than %d instances", MaxInstances)
		}
		digests[id] = digest
		seen[digest] = true
	}
	if len(digests) == 0 {
		return nil, fmt.Errorf("the instance tokens file lists no instance")
	}
	return &Instances{digests: digests}, nil
}

func (i *Instances) authorize(r *http.Request) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	scheme, value, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	id, secret, ok := brokercred.Parse(value)
	if !ok {
		return false
	}
	want, found := unknownInstanceDigest, false
	if i != nil {
		if d, listed := i.digests[id]; listed {
			want, found = d, true
		}
	}
	got := brokercred.Digest(secret)
	equal := subtle.ConstantTimeCompare(got[:], want[:]) == 1
	return found && equal
}

func (h *Handler) authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.instances.authorize(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

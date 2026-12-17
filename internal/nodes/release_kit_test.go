package nodes

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

type releaseKit struct {
	source update.Source
	priv   ed25519.PrivateKey
	files  map[string][]byte
	hits   atomic.Int64
}

func newReleaseKit(t *testing.T, version, program string, signed bool) *releaseKit {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	target := update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	archive, err := update.Pack(target, []byte(program))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	file := update.File{Name: update.ArchiveName(version, target), OS: target.OS, Arch: target.Arch, Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:])}
	manifest, _ := json.Marshal(update.Manifest{
		Version: version, Protocol: update.Protocol,
		PublishedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		ExpiresAt:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		Files:       []update.File{file},
	})
	kit := &releaseKit{priv: priv, files: map[string][]byte{
		update.ManifestName:  manifest,
		update.SignatureName: update.Sign(priv, manifest),
		update.SumsName:      update.FormatSums([]update.File{file}),
		file.Name:            archive,
	}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kit.hits.Add(1)
		if _, ok := strings.CutPrefix(r.URL.Path, "/releases/latest/download/"); ok {
			w.Header().Set("Location", "/releases/download/"+version+"/"+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
			w.WriteHeader(http.StatusFound)
			return
		}
		body, ok := kit.files[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	kit.source = update.Source{Base: server.URL + "/releases", Client: server.Client(), Target: target, Now: time.Now}
	if signed {
		kit.source.Keys = []ed25519.PublicKey{pub}
	}
	return kit
}

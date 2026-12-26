package update

import (
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
)

func buildApp(args []string, stdout io.Writer, getenv func(string) string, now func() time.Time, pinned []ed25519.PublicKey) error {
	const usage = "usage: nodepack app -version vX.Y.Z -packages dir -key-env NAME"
	flags := flag.NewFlagSet("app", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	version := flags.String("version", "", "the release version")
	dir := flags.String("packages", "", "the directory with exactly the seven packages, which the signed manifest is written to")
	keyEnv := flags.String("key-env", "", "the environment variable holding the signing key")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *dir == "" || *keyEnv == "" {
		return errors.New(usage)
	}
	if _, ok := ParseVersion(*version); !ok {
		return errors.New("the version is not vMAJOR.MINOR.PATCH")
	}
	if len(pinned) == 0 || strings.TrimSpace(getenv(*keyEnv)) == "" {
		return errors.New("the app's packages are never released unsigned: a pinned key and its private key are needed")
	}
	key, err := pinnedKey(getenv(*keyEnv), pinned)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	found, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	if len(found) != len(AppPackages) {
		return fmt.Errorf("the directory holds %d entries, want the %d packages and nothing else", len(found), len(AppPackages))
	}
	raw, signature, sums, err := PackApp(key, *version, root, AppPackages, now())
	if err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{{AppSumsName, sums}, {AppSignatureName, signature}, {AppManifestName, raw}} {
		if err := root.WriteFile(file.name, file.data, 0o644); err != nil {
			return err
		}
	}
	for _, pkg := range AppPackages {
		if _, err := fmt.Fprintln(stdout, pkg.Name(*version)); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(stdout, "%s\n%s\n%s\n", AppSumsName, AppSignatureName, AppManifestName)
	return err
}

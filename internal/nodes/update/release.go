package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const manifestLifetime = 400 * 24 * time.Hour

func RunPack(args []string, stdout, stderr io.Writer, getenv func(string) string, now func() time.Time) error {
	return runPack(args, stdout, stderr, getenv, now, PinnedKeys())
}

func runPack(args []string, stdout, stderr io.Writer, getenv func(string) string, now func() time.Time, pinned []ed25519.PublicKey) error {
	if len(args) == 0 {
		return errors.New("usage: nodepack keygen | build -version vX.Y.Z -bin dir -scripts dir -out dir [-key-env NAME] [-targets os/arch,...]")
	}
	switch args[0] {
	case "keygen":
		return keygen(stdout)
	case "build":
		return build(args[1:], stdout, stderr, getenv, now, pinned)
	case "app":
		return buildApp(args[1:], stdout, getenv, now, pinned)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func keygen(out io.Writer) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "private (a secret: keep it only in the node-release environment): %s\npublic (pin it in internal/nodes/update/source.go): %s\n",
		base64.StdEncoding.EncodeToString(priv), base64.StdEncoding.EncodeToString(pub))
	return err
}

func parseTargets(text string) ([]Target, error) {
	if text == "" {
		return Targets, nil
	}
	var targets []Target
	for part := range strings.SplitSeq(text, ",") {
		goos, arch, ok := strings.Cut(part, "/")
		target := Target{OS: goos, Arch: arch}
		if !ok || !target.Supported() {
			return nil, fmt.Errorf("%q is not a supported target", part)
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func privateKey(text string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, errors.New("the signing key is not base64")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	}
	return nil, errors.New("the signing key is not an Ed25519 key")
}

func build(args []string, stdout, stderr io.Writer, getenv func(string) string, now func() time.Time, pinned []ed25519.PublicKey) error {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	version := flags.String("version", "", "the release version")
	bin := flags.String("bin", "", "the directory of <os>_<arch>/taskto builds")
	scripts := flags.String("scripts", "", "the directory of the installer scripts")
	out := flags.String("out", "", "the directory to write the assets to")
	keyEnv := flags.String("key-env", "", "the environment variable holding the signing key")
	targetsText := flags.String("targets", "", "the targets to pack, all five by default")
	unsigned := flags.Bool("unsigned", false, "write SHA256SUMS only, for a dry run")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: nodepack build -version vX.Y.Z -bin dir -scripts dir -out dir [-key-env NAME] [-targets os/arch,...]")
	}
	if _, ok := ParseVersion(*version); !ok || *bin == "" || *scripts == "" || *out == "" {
		return errors.New("build needs a vMAJOR.MINOR.PATCH version, -bin, -scripts and -out")
	}
	targets, err := parseTargets(*targetsText)
	if err != nil {
		return err
	}
	binRoot, err := os.OpenRoot(*bin)
	if err != nil {
		return err
	}
	defer func() { _ = binRoot.Close() }()
	scriptRoot, err := os.OpenRoot(*scripts)
	if err != nil {
		return err
	}
	defer func() { _ = scriptRoot.Close() }()
	if err := os.MkdirAll(*out, 0o750); err != nil {
		return err
	}
	outRoot, err := os.OpenRoot(*out)
	if err != nil {
		return err
	}
	defer func() { _ = outRoot.Close() }()
	var files []File
	add := func(name string, data []byte, target Target) error {
		if err := outRoot.WriteFile(name, data, 0o644); err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files = append(files, File{Name: name, OS: target.OS, Arch: target.Arch, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
		return nil
	}
	for _, target := range targets {
		program := "taskto"
		if target.OS == "windows" {
			program = "taskto.exe"
		}
		data, err := binRoot.ReadFile(filepath.Join(target.OS+"_"+target.Arch, program))
		if err != nil {
			return fmt.Errorf("the %s/%s build is missing: %w", target.OS, target.Arch, err)
		}
		archive, err := Pack(target, data)
		if err != nil {
			return err
		}
		if err := add(ArchiveName(*version, target), archive, target); err != nil {
			return err
		}
	}
	for _, name := range []string{InstallerShell, InstallerPowerShl} {
		data, err := scriptRoot.ReadFile(name)
		if err != nil {
			return err
		}
		if err := add(name, data, Target{}); err != nil {
			return err
		}
	}
	names := []string{}
	if err := outRoot.WriteFile(SumsName, FormatSums(files), 0o644); err != nil {
		return err
	}
	signed := false
	if !*unsigned {
		signed, err = writeManifest(outRoot, *version, files, targets, *keyEnv, getenv, stderr, now, pinned)
	}
	if err != nil {
		return err
	}
	for _, f := range files {
		names = append(names, f.Name)
	}
	names = append(names, SumsName)
	if signed {
		names = append(names, ManifestName, SignatureName)
	}
	slices.Sort(names)
	for _, name := range names {
		if _, err := fmt.Fprintln(stdout, name); err != nil {
			return err
		}
	}
	return nil
}

func pinnedKey(text string, pinned []ed25519.PublicKey) (ed25519.PrivateKey, error) {
	key, err := privateKey(text)
	if err != nil {
		return nil, err
	}
	public, _ := key.Public().(ed25519.PublicKey)
	if len(pinned) > 0 && !slices.ContainsFunc(pinned, func(k ed25519.PublicKey) bool { return k.Equal(public) }) {
		return nil, errors.New("the signing key is none of the keys pinned in the program: nodes would refuse this release")
	}
	return key, nil
}

func writeManifest(out *os.Root, version string, files []File, targets []Target, keyEnv string, getenv func(string) string, stderr io.Writer, now func() time.Time, pinned []ed25519.PublicKey) (bool, error) {
	keyText := ""
	if keyEnv != "" {
		keyText = getenv(keyEnv)
	}
	if strings.TrimSpace(keyText) == "" {
		if len(pinned) > 0 {
			return false, errors.New("the program pins signing keys but no signing key was given: an unsigned release would be refused by every node that checks signatures")
		}
		_, err := fmt.Fprintln(stderr, "::warning::no signing key: the release has SHA256SUMS only, and nodes check it as unsigned")
		return false, err
	}
	key, err := pinnedKey(keyText, pinned)
	if err != nil {
		return false, err
	}
	at := now().UTC()
	manifest := Manifest{
		Version:     version,
		Protocol:    Protocol,
		PublishedAt: at.Format(time.RFC3339),
		ExpiresAt:   at.Add(manifestLifetime).Format(time.RFC3339),
		Files:       files,
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return false, err
	}
	if _, err := ParseManifest(raw, at); err != nil {
		return false, err
	}
	if len(targets) == len(Targets) {
		if err := manifest.Complete(); err != nil {
			return false, err
		}
	}
	if err := out.WriteFile(ManifestName, raw, 0o644); err != nil {
		return false, err
	}
	if err := out.WriteFile(SignatureName, Sign(key, raw), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

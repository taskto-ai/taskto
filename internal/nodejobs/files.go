package nodejobs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFile(path, raw)
}

func writeFile(path string, raw []byte) error {
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	temp := path + ".tmp-" + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = replaceFile(temp, path)
	}
	if err != nil {
		_ = os.Remove(temp)
	}
	return err
}

func readJSON(path string, v any) error {
	var raw []byte
	var err error
	for range 5 {
		if raw, err = readSmall(path); err == nil || errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return ErrInvalid
	}
	return nil
}

func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFile {
		return nil, ErrInvalid
	}
	return raw, nil
}

func readSpec(dir string) (Spec, error) {
	var s Spec
	if err := readJSON(filepath.Join(dir, specName), &s); err != nil {
		return Spec{}, err
	}
	return s, nil
}

func readState(dir string) (State, error) {
	var s State
	if err := readJSON(filepath.Join(dir, stateName), &s); err != nil {
		return State{}, err
	}
	if !s.Status.Valid() || s.Status.Over() != (s.Ended > 0) {
		return State{}, ErrInvalid
	}
	return s, nil
}

func writeState(dir string, s State) error { return writeJSON(filepath.Join(dir, stateName), s) }

func readTail(dir string, limit int) (string, int64, error) {
	f, err := os.Open(filepath.Join(dir, outName))
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	size := info.Size()
	if limit <= 0 {
		return "", size, nil
	}
	from := max(size-int64(limit)-utfSlack, 0)
	raw := make([]byte, size-from)
	n, err := f.ReadAt(raw, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", 0, err
	}
	return CleanTail(raw[:n], limit), size, nil
}

const utfSlack = 8

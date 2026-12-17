//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const accountWitnessLimit = 1024

var (
	accountWitnessPath = filepath.Join(filepath.Dir(supervisorMetadataPath), "accounts.json")
	errAccountReplaced = errors.New("an installed account is no longer the one that was installed: run taskto node uninstall, then install and pair again")
	errNoBirthTime     = errors.New("this filesystem does not report when the person's home directory was made, so the account cannot be told from a replacement")
)

type accountWitness struct {
	NodeLogin     string `json:"node_login"`
	HomeSubvolume uint64 `json:"home_subvolume"`
	HomeIno       uint64 `json:"home_ino"`
	BirthSec      int64  `json:"birth_sec"`
	BirthNsec     uint32 `json:"birth_nsec"`

	NodeGeneratedUID string `json:"node_generated_uid,omitempty"`
	GateGeneratedUID string `json:"gate_generated_uid,omitempty"`
	NodeUID          uint32 `json:"node_uid,omitempty"`
	NodeHome         string `json:"node_home,omitempty"`
}

func validGeneratedUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case (c < '0' || c > '9') && (c < 'A' || c > 'F'):
			return false
		}
	}
	return true
}

func (w accountWitness) valid() bool {
	generated := func(s string) bool { return s == "" || validGeneratedUID(s) }
	return validWitnessLogin(w.NodeLogin) && w.HomeIno != 0 && w.BirthSec > 0 && generated(w.NodeGeneratedUID) && generated(w.GateGeneratedUID)
}

func decodeAccountWitness(data []byte) (accountWitness, error) {
	var w accountWitness
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&w) != nil || !w.valid() {
		return accountWitness{}, errors.New("invalid account witness")
	}
	canonical, err := json.Marshal(w)
	if err != nil || !bytes.Equal(canonical, data) {
		return accountWitness{}, errors.New("invalid account witness form")
	}
	return w, nil
}

func captureAccountWitness(login, home string, uid uint32) (accountWitness, error) {
	fd, err := openGateHome(home, uid)
	if err != nil {
		return accountWitness{}, err
	}
	defer func() { _ = unix.Close(fd) }()
	return captureAccountWitnessFD(login, fd)
}

func provisionAccountWitnessAt(path string, w accountWitness) error {
	data, err := json.Marshal(w)
	if err != nil || len(data) > accountWitnessLimit || !w.valid() {
		return errors.New("invalid account witness")
	}
	return provisionRootFileAt(path, data, func(existing []byte) error {
		got, err := decodeAccountWitness(existing)
		if err != nil || got != w {
			return errors.New("existing account witness differs or is invalid")
		}
		return nil
	})
}

func checkLaunch(verify func() (supervisorMetadata, error), gateUID, gateGID, nodeUID, nodeGID uint32, home string) error {
	metadata, err := verify()
	if err != nil {
		return err
	}
	if !metadata.launches(gateUID, gateGID, nodeUID, nodeGID, home) {
		return errAccountReplaced
	}
	return nil
}

func verifiedLifecycle(verify func() (supervisorMetadata, error), gateUID, gateGID, nodeUID, nodeGID uint32, home string, run func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := checkLaunch(verify, gateUID, gateGID, nodeUID, nodeGID, home); err != nil {
			return err
		}
		return run(ctx)
	}
}

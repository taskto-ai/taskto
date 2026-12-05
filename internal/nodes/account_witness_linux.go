package nodes

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const accountWitnessLimit = 1024

var (
	accountWitnessPath = filepath.Join(filepath.Dir(supervisorMetadataPath), "accounts.json")
	errAccountReplaced = errors.New("an installed account is no longer the one that was installed: run taskto node uninstall, then install and pair again")
	errNoBirthTime     = errors.New("this filesystem does not report when the person's home directory was made, so the account cannot be told from a replacement")
	statxHome          = unix.Statx
	subvolumeOfHome    = btrfsSubvolumeOf
)

const btrfsSuperMagic = 0x9123683e

func btrfsSubvolumeOf(fd int) (uint64, error) {
	var fs unix.Statfs_t
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return 0, fmt.Errorf("inspect the person's home filesystem: %w", err)
	}
	kind, err := bigEndianBytes(fs.Type)
	if err != nil {
		return 0, err
	}
	if binary.BigEndian.Uint32(kind[len(kind)-4:]) != btrfsSuperMagic {
		return 0, nil
	}
	id, err := bigEndianBytes(fs.Fsid.Val)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(id), nil
}

func bigEndianBytes(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := binary.Write(&b, binary.BigEndian, v); err != nil {
		return nil, fmt.Errorf("inspect the person's home filesystem: %w", err)
	}
	return b.Bytes(), nil
}

type accountWitness struct {
	NodeLogin     string `json:"node_login"`
	HomeSubvolume uint64 `json:"home_subvolume"`
	HomeIno       uint64 `json:"home_ino"`
	BirthSec      int64  `json:"birth_sec"`
	BirthNsec     uint32 `json:"birth_nsec"`
}

func (w accountWitness) valid() bool {
	return validInstallerName(w.NodeLogin) && w.NodeLogin != installerGateAccount && w.HomeIno != 0 && w.BirthSec > 0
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

func captureAccountWitnessFD(login string, fd int) (accountWitness, error) {
	var st unix.Statx_t
	if err := statxHome(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BTIME|unix.STATX_INO, &st); err != nil {
		return accountWitness{}, fmt.Errorf("inspect the person's home: %w", err)
	}
	if st.Mask&unix.STATX_BTIME == 0 || st.Mask&unix.STATX_INO == 0 {
		return accountWitness{}, errNoBirthTime
	}
	subvolume, err := subvolumeOfHome(fd)
	if err != nil {
		return accountWitness{}, err
	}
	w := accountWitness{NodeLogin: login, HomeSubvolume: subvolume, HomeIno: st.Ino, BirthSec: st.Btime.Sec, BirthNsec: st.Btime.Nsec}
	if !w.valid() {
		return accountWitness{}, errNoBirthTime
	}
	return w, nil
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

func verifyInstalledAccountsAt(metadataPath, witnessPath, passwdPath string) (supervisorMetadata, error) {
	metadata, err := readSupervisorMetadataAt(metadataPath)
	if err != nil {
		return supervisorMetadata{}, fmt.Errorf("%w: %w", errAccountReplaced, err)
	}
	fd, err := openGateHome(metadata.NodeHome, metadata.NodeUID)
	if err != nil {
		return supervisorMetadata{}, errAccountReplaced
	}
	defer func() { _ = unix.Close(fd) }()
	if err := verifyAccountsOnHome(metadata, witnessPath, passwdPath, fd); err != nil {
		return supervisorMetadata{}, err
	}
	return metadata, nil
}

func verifyAccountsOnHome(metadata supervisorMetadata, witnessPath, passwdPath string, homeFD int) error {
	data, err := readRootFileAt(witnessPath, accountWitnessLimit)
	if err != nil {
		return fmt.Errorf("%w: %w", errAccountReplaced, err)
	}
	witness, err := decodeAccountWitness(data)
	if err != nil {
		return fmt.Errorf("%w: %w", errAccountReplaced, err)
	}
	accounts, err := readInstallerAccounts(passwdPath)
	if err != nil {
		return fmt.Errorf("%w: %w", errAccountReplaced, err)
	}
	node, gate := accounts[witness.NodeLogin], accounts[installerGateAccount]
	if node.uid != metadata.NodeUID || node.gid != metadata.NodeGID || node.home != metadata.NodeHome || gate.uid != metadata.GateUID || gate.gid != metadata.GateGID {
		return errAccountReplaced
	}
	current, err := captureAccountWitnessFD(witness.NodeLogin, homeFD)
	if err != nil || current != witness {
		return errAccountReplaced
	}
	return nil
}

func verifyInstalledAccounts() (supervisorMetadata, error) {
	return verifyInstalledAccountsAt(supervisorMetadataPath, accountWitnessPath, gatePasswdPath)
}

func (m supervisorMetadata) launches(gateUID, gateGID, nodeUID, nodeGID uint32, home string) bool {
	return m.GateUID == gateUID && m.GateGID == gateGID && m.NodeUID == nodeUID && m.NodeGID == nodeGID && m.NodeHome == home
}

func verifiedLifecycle(verify func() (supervisorMetadata, error), gateUID, gateGID, nodeUID, nodeGID uint32, home string, run func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		metadata, err := verify()
		if err != nil {
			return err
		}
		if !metadata.launches(gateUID, gateGID, nodeUID, nodeGID, home) {
			return errAccountReplaced
		}
		return run(ctx)
	}
}

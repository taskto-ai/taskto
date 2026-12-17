package nodes

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func verifyInstalledAccounts() (supervisorMetadata, error) {
	return verifyInstalledAccountsAt(supervisorMetadataPath, accountWitnessPath, directoryAccounts{run: runDscl, account: witnessGateAccount})
}

func replaced(err error) error { return fmt.Errorf("%w: %w", errAccountReplaced, err) }

func verifyInstalledAccountsAt(metadataPath, witnessPath string, accounts directoryAccounts) (supervisorMetadata, error) {
	metadata, err := readSupervisorMetadataAt(metadataPath)
	if err != nil {
		return supervisorMetadata{}, replaced(err)
	}
	data, err := readRootFileAt(witnessPath, accountWitnessLimit)
	if err != nil {
		return supervisorMetadata{}, replaced(err)
	}
	witness, err := decodeAccountWitness(data)
	if err != nil || witness.NodeGeneratedUID == "" || witness.GateGeneratedUID == "" || witness.NodeUID != metadata.NodeUID || witness.NodeHome != metadata.NodeHome {
		return supervisorMetadata{}, errAccountReplaced
	}
	person, err := accounts.lookupPerson(witness.NodeLogin)
	if err != nil {
		return supervisorMetadata{}, replaced(err)
	}
	if person.GeneratedUID != witness.NodeGeneratedUID || person.UID != metadata.NodeUID || person.GID != metadata.NodeGID || person.Home != metadata.NodeHome {
		return supervisorMetadata{}, errAccountReplaced
	}
	gate, err := accounts.readRecord("/Users/"+accounts.account, "GeneratedUID", attrUniqueID, attrPrimaryGroupID)
	if err != nil {
		return supervisorMetadata{}, replaced(err)
	}
	uid, uidOK := parseDirectoryID(gate[attrUniqueID])
	gid, gidOK := parseDirectoryID(gate[attrPrimaryGroupID])
	if gate["GeneratedUID"] != witness.GateGeneratedUID || !uidOK || !gidOK || uid != metadata.GateUID || gid != metadata.GateGID {
		return supervisorMetadata{}, errAccountReplaced
	}
	fd, err := openGateHome(metadata.NodeHome, metadata.NodeUID)
	if err != nil {
		return supervisorMetadata{}, errAccountReplaced
	}
	defer func() { _ = unix.Close(fd) }()
	current, err := captureAccountWitnessFD(witness.NodeLogin, fd)
	current.NodeGeneratedUID, current.GateGeneratedUID, current.NodeUID, current.NodeHome = witness.NodeGeneratedUID, witness.GateGeneratedUID, witness.NodeUID, witness.NodeHome
	if err != nil || current != witness {
		return supervisorMetadata{}, errAccountReplaced
	}
	return metadata, nil
}

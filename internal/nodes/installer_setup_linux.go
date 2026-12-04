package nodes

import "path/filepath"

func SetupInstaller(name string) error {
	return setupInstallerAt(name, "/etc/passwd", supervisorMetadataPath, GateStatePath)
}

func setupInstallerAt(name, accountsPath, metadataPath, gatePath string) error {
	selected, err := resolveInstallerAccounts(name, accountsPath)
	if err != nil {
		return err
	}
	if _, err = installerMetadataBytes(selected); err != nil {
		return err
	}
	witness, err := captureAccountWitness(name, selected.NodeHome, selected.NodeUID)
	if err != nil {
		return err
	}
	if err = prepareInstallerMetadataDirectoriesAt(filepath.Dir(metadataPath)); err != nil {
		return err
	}
	if err = provisionSupervisorMetadataAt(metadataPath, selected); err != nil {
		return err
	}
	if err = provisionAccountWitnessAt(filepath.Join(filepath.Dir(metadataPath), filepath.Base(accountWitnessPath)), witness); err != nil {
		return err
	}
	return provisionInstallerGateStateAt(metadataPath, gatePath)
}

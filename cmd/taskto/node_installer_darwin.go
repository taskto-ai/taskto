package main

import "errors"

var errInstallerLinuxOnly = errors.New("this command is for Linux packages: on a Mac, run sudo taskto node install")

func runNodeInstaller([]string) error {
	return errInstallerLinuxOnly
}

func runNodeSetup([]string) error {
	return errInstallerLinuxOnly
}

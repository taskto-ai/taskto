package main

import (
	"errors"
	"io"
	"syscall"

	"taskto.ai/taskto/internal/nodes/update"
)

type updateReason string

func (r updateReason) Error() string { return string(r) }

const (
	reasonUnreachable  updateReason = "unreachable"
	reasonSignature    updateReason = "signature"
	reasonManifest     updateReason = "manifest"
	reasonExpired      updateReason = "expired"
	reasonMajor        updateReason = "major_version"
	reasonProtocol     updateReason = "protocol"
	reasonDownload     updateReason = "download"
	reasonDisk         updateReason = "disk"
	reasonPackage      updateReason = "package_invalid"
	reasonTranslocated updateReason = "translocated"
	reasonDiskImage    updateReason = "disk_image"
	reasonNotWritable  updateReason = "not_writable"
	reasonDeb          updateReason = "deb"
	reasonTool         updateReason = "tool_failed"
	reasonWork         updateReason = "work"
	reasonTransfer     updateReason = "transfer"
	reasonJobs         updateReason = "jobs"
	reasonWindow       updateReason = "window"
	reasonRefuses      updateReason = "refuses_work"
	reasonInstall      updateReason = "install_failed"
	reasonFilesBusy    updateReason = "files_busy"
	reasonNotHealthy   updateReason = "not_healthy"
	reasonInterrupted  updateReason = "interrupted"
	reasonCutOff       updateReason = "cut_off"
	reasonRestore      updateReason = "restore_failed"
)

var updateReasons = []updateReason{
	reasonUnreachable, reasonSignature, reasonManifest, reasonExpired, reasonMajor, reasonProtocol, reasonDownload, reasonDisk, reasonPackage,
	reasonTranslocated, reasonDiskImage, reasonNotWritable, reasonDeb, reasonTool, reasonWork, reasonTransfer, reasonJobs, reasonWindow, reasonRefuses, reasonInstall, reasonFilesBusy,
	reasonNotHealthy, reasonInterrupted, reasonCutOff, reasonRestore,
}

func reasonOf(err error, other updateReason) updateReason {
	if reason, ok := errors.AsType[updateReason](err); ok {
		return reason
	}
	if diskIsFull(err) {
		return reasonDisk
	}
	switch update.CodeOf(err) {
	case update.CodeUnreachable, update.CodeRedirect:
		return reasonUnreachable
	case update.CodeSignatureInvalid:
		return reasonSignature
	case update.CodeManifestInvalid, update.CodeProduct, update.CodeMissingFile, update.CodeTooLarge:
		return reasonManifest
	case update.CodeExpired:
		return reasonExpired
	case update.CodeMajorChange:
		return reasonMajor
	case update.CodeProtocol:
		return reasonProtocol
	case update.CodeHashMismatch, update.CodeSizeMismatch, update.CodeNotStaged:
		return reasonDownload
	}
	return other
}

func diskIsFull(err error) bool {
	return isAny(err, append(fullDisk, syscall.ENOSPC, io.ErrShortWrite))
}

func (r updateReason) badPackage() bool {
	return r == reasonDownload || r == reasonPackage || r == reasonInstall
}

func (r updateReason) endsVersion() bool {
	return r == reasonNotHealthy || r == reasonInterrupted || r == reasonRestore
}

type updateState string

const (
	updateUnsupported updateState = "unsupported"
	updateUnchecked   updateState = "unchecked"
	updateNone        updateState = "none"
	updateCurrent     updateState = "current"
	updateChecking    updateState = "checking"
	updateDownloading updateState = "downloading"
	updateWaiting     updateState = "waiting"
	updateReady       updateState = "ready"
	updateInstalling  updateState = "installing"
	updateManual      updateState = "manual"
	updateFailed      updateState = "failed"
)

type Update struct {
	Version   string       `json:"version"`
	Available string       `json:"available"`
	State     updateState  `json:"state"`
	Reason    updateReason `json:"reason"`
	Auto      bool         `json:"auto"`
	Command   string       `json:"command"`
	Unread    bool         `json:"unread"`
	Restarted bool         `json:"restarted"`
}

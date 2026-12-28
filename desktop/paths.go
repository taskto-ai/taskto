package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

type tunnelStatus struct {
	Server  string    `json:"server"`
	Tunnel  string    `json:"tunnel"`
	Written time.Time `json:"written"`
	Node    int64     `json:"node"`
}

func clientStateDir() (string, error) {
	if runtime.GOOS == "windows" {
		local, err := os.UserCacheDir()
		return filepath.Join(local, "taskto", "node"), err
	}
	home, err := accountHome()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "taskto", "node"), err
	}
	return filepath.Join(home, ".local", "state", "taskto", "node"), err
}

func accountHome() (string, error) {
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	return account.HomeDir, nil
}

const (
	tunnelStale = 15 * time.Minute
	tunnelSkew  = 5 * time.Minute
)

func readTunnel(dir string, now time.Time) tunnelStatus {
	data, err := os.ReadFile(filepath.Join(dir, "status.json"))
	var status tunnelStatus
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &status) != nil {
		return tunnelStatus{}
	}
	if age := now.Sub(status.Written); age > tunnelStale || age < -tunnelSkew {
		status.Tunnel = ""
	}
	return status
}

func paired(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, "credential"))
	return err == nil && info.Mode().IsRegular()
}

type settings struct {
	Server        string `json:"server"`
	ManualUpdates bool   `json:"manual_updates,omitempty"`

	unread bool
}

type settingsFile struct{ path string }

func (f settingsFile) load() settings {
	var s settings
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return settings{}
	}
	if err != nil || json.Unmarshal(data, &s) != nil {
		return settings{ManualUpdates: true, unread: true}
	}
	if s.Server, err = serverOrigin(s.Server); err != nil {
		s.Server = ""
	}
	return s
}

func (f settingsFile) save(s settings) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	return replaceFile(f.path, data)
}

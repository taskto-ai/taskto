//go:build linux && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <stdlib.h>
#include "drop_linux.h"
*/
import "C"

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
	"unsafe"
)

//go:embed drop_linux.js
var dropScript string

//go:embed drop_page_linux.js
var dropPageScript string

const maxDropped = 1001

type droppedEntry struct {
	Name  string          `json:"name"`
	Dir   bool            `json:"dir"`
	File  int             `json:"file"`
	Items []*droppedEntry `json:"items"`
}

type droppedList struct {
	seen  int
	files []string
}

//export tasktoDropped
func tasktoDropped(given **C.char, count, x, y C.int) { go giveToPage(0, pathsOf(given, count), x, y) }

//export tasktoPasted
func tasktoPasted(given **C.char, count C.int) { go giveToPage(1, pathsOf(given, count), 0, 0) }

func pathsOf(given **C.char, count C.int) []string {
	paths := make([]string, 0, count)
	for _, path := range unsafe.Slice(given, count) {
		paths = append(paths, C.GoString(path))
	}
	return paths
}

func giveToPage(pasted C.int, paths []string, x, y C.int) {
	tree, files := listDropped(paths)
	said, err := json.Marshal(tree)
	if err != nil {
		return
	}
	names := strings.Join(files, "\x00")
	if names != "" {
		names += "\x00"
	}
	treeText, fileText := C.CString(string(said)), C.CString(names)
	defer C.free(unsafe.Pointer(treeText))
	defer C.free(unsafe.Pointer(fileText))
	C.taskto_hand_over(pasted, treeText, fileText, C.size_t(len(names)), x, y)
}

func listDropped(paths []string) (tree []*droppedEntry, files []string) {
	list := &droppedList{}
	for _, path := range paths {
		if list.full() {
			break
		}
		info, err := os.Stat(path)
		tree = append(tree, list.add(path, info, err))
	}
	return tree, list.files
}

func (l *droppedList) full() bool { return l.seen >= maxDropped }

func (l *droppedList) add(path string, info os.FileInfo, failure error) *droppedEntry {
	l.seen++
	entry := &droppedEntry{Name: strings.ToValidUTF8(filepath.Base(path), "\uFFFD"), File: -1}
	switch {
	case failure != nil || !utf8.ValidString(path):
	case info.IsDir():
		entry.Dir = true
		if !neverOpened(entry.Name) {
			l.open(path, entry)
		}
	case info.Mode().IsRegular() && readable(path):
		entry.File = len(l.files)
		l.files = append(l.files, path)
	}
	return entry
}

func (l *droppedList) open(path string, entry *droppedEntry) {
	dir, err := os.Open(path)
	if err != nil {
		entry.Dir = false
		return
	}
	found, _ := dir.ReadDir(maxDropped - l.seen)
	_ = dir.Close()
	slices.SortFunc(found, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, one := range found {
		if l.full() {
			return
		}
		info, err := one.Info()
		entry.Items = append(entry.Items, l.add(filepath.Join(path, one.Name()), info, err))
	}
}

func neverOpened(name string) bool {
	return strings.HasPrefix(name, ".") || slices.Contains([]string{"node_modules", "vendor", "venv", "__pycache__"}, strings.ToLower(name))
}

func readable(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	return file.Close() == nil
}

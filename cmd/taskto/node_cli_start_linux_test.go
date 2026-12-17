package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func processStartText(t *testing.T, pid int) string {
	t.Helper()
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(stat)[strings.LastIndexByte(string(stat), ')')+1:])[19]
}

//go:build real && !windows

package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// killJava ends only the Java inside the test's own folder.
func killJava(r *realTool) error {
	return exec.Command("pkill", "-9", "-f", filepath.Join(r.data, "java")).Run()
}

func realConsole(*testing.T, *realTool) {}

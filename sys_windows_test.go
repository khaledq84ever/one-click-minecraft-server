package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArabicUserName(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\خالد`)
	t.Setenv("SystemDrive", "C:")
	if home, err := dataHome(); err != nil || home != `C:\` {
		t.Fatal(home, err)
	}
	t.Setenv("USERPROFILE", `C:\Users\John Smith`)
	if home, err := dataHome(); err != nil || home != `C:\Users\John Smith` {
		t.Fatal(home, err)
	}
	dir := filepath.Join(t.TempDir(), "سيرفر")
	err := cmdStart(t.Context(), options{dir: dir})
	if err == nil || !strings.Contains(err.Error(), "non-English") {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("created a folder that cannot be used")
	}
}

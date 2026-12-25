//go:build real

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func toolPIDs() map[int]bool {
	out, _ := exec.Command("tasklist", "/fi", "imagename eq OneClickTest.exe", "/fo", "csv", "/nh").Output()
	pids := map[int]bool{}
	for _, m := range regexp.MustCompile(`"OneClickTest.exe","(\d+)"`).FindAllStringSubmatch(string(out), -1) {
		n, _ := strconv.Atoi(m[1])
		pids[n] = true
	}
	return pids
}

// doubleClick opens the program in its own new window, as Explorer does.
func (r *realTool) doubleClick() int {
	r.t.Helper()
	before := toolPIDs()
	out, err := exec.Command("cmd", "/c", "start", "One Click", r.bin, "start", "--dir", r.data, "--port", r.port, "--ram", "1024", "--no-external-test").CombinedOutput()
	if err != nil {
		r.t.Fatalf("%v: %s", err, out)
	}
	pid := 0
	waitFor(r.t, 10*time.Second, "the program opens", func() bool {
		for p := range toolPIDs() {
			// The lowest new one: the guard starts later but may get any number.
			if !before[p] && pid == 0 {
				pid = p
			}
		}
		return pid != 0
	})
	return pid
}

func consoleAction(t *testing.T, action string, pid int) {
	t.Helper()
	self, _ := os.Executable()
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), "CONSOLE_ACTION="+action, "CONSOLE_PID="+strconv.Itoa(pid))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", action, err, out)
	}
}

func realConsole(t *testing.T, r *realTool) {
	latest := filepath.Join(r.data, "server", "logs", "latest.log")
	running := func() bool { return strings.HasPrefix(r.command("status"), "RUNNING") }
	stopped := func() bool { return strings.HasPrefix(r.command("status"), "STOPPED") }

	pid := r.doubleClick()
	waitFor(t, 2*time.Minute, "double-clicked server runs", running)

	second := r.doubleClick() // fails with "already running"; the window must stay
	time.Sleep(4 * time.Second)
	if !toolPIDs()[second] {
		t.Fatal("the error window closed by itself")
	}
	consoleAction(t, "close", second)
	waitFor(t, 15*time.Second, "error window closes", func() bool { return !toolPIDs()[second] })
	t.Log("ok: an error stays on screen until the window is closed")

	consoleAction(t, "ctrlc", pid)
	waitFor(t, time.Minute, "Ctrl+C stops the server", stopped)
	if !fileHas(latest, "Saving worlds") {
		t.Fatal("Ctrl+C: not saved")
	}
	time.Sleep(2 * time.Second)
	if !toolPIDs()[pid] {
		t.Fatal("the window closed by itself after Ctrl+C")
	}
	consoleAction(t, "close", pid)
	waitFor(t, 15*time.Second, "window closes", func() bool { return len(toolPIDs()) == 0 })
	t.Log("ok: Ctrl+C saves, and the window waits for the user")

	pid = r.doubleClick()
	waitFor(t, 2*time.Minute, "server runs again", running)
	consoleAction(t, "close", pid)
	waitFor(t, 30*time.Second, "everything ends after X", func() bool { return len(toolPIDs()) == 0 })
	waitFor(t, 30*time.Second, "X saves the world", func() bool { return fileHas(latest, "Saving worlds") })
	n, _ := strconv.Atoi(r.port)
	waitFor(t, 30*time.Second, "no Minecraft left on the port", func() bool { return portFree(n) })
	t.Log("ok: closing the window with X saves the world")
}

//go:build real

// Real test with the official server: go test -tags real -run Real -v .
// REAL_DIR   keeps the downloads between runs
// REAL_BIN   tests this program instead of building one
// REAL_PORT  default 25570
// EXPECT_PUBLIC=1 sends this PC's address to the status services and needs "OK"
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

type realTool struct {
	t         *testing.T
	bin, data string
	port      string
	logs      int
}

type realRun struct {
	*realTool
	cmd  *exec.Cmd
	in   io.WriteCloser
	log  string
	done chan error
}

func newRealTool(t *testing.T) *realTool {
	work := os.Getenv("REAL_DIR")
	if work == "" {
		work = t.TempDir()
	}
	r := &realTool{t: t, bin: filepath.Join(work, "OneClickTest.exe"), port: os.Getenv("REAL_PORT"),
		data: filepath.Join(work, "سيرفر my server")} // a space and Arabic letters
	if runtime.GOOS == "windows" { // Java cannot run from such a folder there
		r.data = filepath.Join(work, "my server")
	}
	if r.port == "" {
		r.port = "25570"
	}
	if ready := os.Getenv("REAL_BIN"); ready != "" { // test this exact file
		b, err := os.ReadFile(ready)
		if err == nil {
			err = os.WriteFile(r.bin, b, 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Log("testing", ready)
		return r
	}
	cmd := exec.Command("go", "build", "-trimpath", "-o", r.bin, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return r
}

func waitFor(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timeout: " + what)
}

func fileHas(path string, parts ...string) bool {
	b, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(b), "\n") {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(line, p)
		}
		if all {
			return true
		}
	}
	return false
}

func (r *realTool) boot(extra ...string) *realRun {
	r.t.Helper()
	r.logs++
	run := &realRun{realTool: r, log: filepath.Join(filepath.Dir(r.data), fmt.Sprintf("%d.log", r.logs)), done: make(chan error, 1)}
	f, err := os.Create(run.log)
	if err != nil {
		r.t.Fatal(err)
	}
	args := append([]string{"start", "--dir", r.data, "--port", r.port}, extra...)
	if r.logs > 1 || runtime.GOOS != "windows" { // one start on Windows chooses the memory itself
		args = append(args, "--ram", "1024")
	}
	run.cmd = exec.Command(r.bin, args...)
	run.cmd.Stdout, run.cmd.Stderr = f, f
	run.in, _ = run.cmd.StdinPipe()
	began := time.Now()
	if err := run.cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	f.Close()
	if r.logs == 1 {
		fmt.Fprintln(run.in, "y")    // the EULA question; later starts must not ask
		fmt.Fprintln(run.in, "y")    // "may this tool open the port?", or a refused player name
		fmt.Fprintln(run.in, "jeb_") // the player name
	}
	go func() { run.done <- run.cmd.Wait() }()
	r.t.Cleanup(func() { run.cmd.Process.Kill() })
	waitFor(r.t, 4*time.Minute, "boot", func() bool {
		select {
		case err := <-run.done:
			run.dump()
			r.t.Fatal("exited early: ", err)
		default:
		}
		return fileHas(run.log, "SERVER IS RUNNING")
	})
	r.t.Logf("boot %d: %s", r.logs, time.Since(began).Round(time.Second))
	return run
}

func (run *realRun) dump() {
	b, _ := os.ReadFile(run.log)
	run.t.Logf("%s", b[max(0, len(b)-4000):])
}

func (run *realRun) send(cmd string) { fmt.Fprintln(run.in, cmd) }

func (run *realRun) ended() {
	run.t.Helper()
	select {
	case err := <-run.done:
		if err != nil || !fileHas(run.log, "world is saved") {
			run.dump()
			run.t.Fatal("not a clean stop: ", err)
		}
	case <-time.After(time.Minute):
		run.dump()
		run.t.Fatal("does not stop")
	}
}

func (r *realTool) command(name string, more ...string) string {
	out, _ := exec.Command(r.bin, append([]string{name, "--dir", r.data}, more...)...).CombinedOutput()
	return string(out)
}

func (run *realRun) mark(name string) {
	run.t.Helper()
	run.send("scoreboard objectives add " + name + " dummy")
	waitFor(run.t, 20*time.Second, "mark the world", func() bool { return fileHas(run.log, "Created new objective", name) })
}

func (run *realRun) needMark(name string) {
	run.t.Helper()
	run.send("scoreboard objectives list")
	waitFor(run.t, 20*time.Second, "find "+name+" in the world", func() bool { return fileHas(run.log, "objective(s)", name) })
}

func TestRealServer(t *testing.T) {
	r := newRealTool(t)
	m := fmt.Sprintf("m%d", time.Now().Unix())

	a := r.boot("--no-external-test")
	if out := r.command("status"); !strings.HasPrefix(out, "RUNNING") {
		t.Fatal(out)
	}
	if out := r.command("start"); !strings.Contains(out, "already running") {
		t.Fatal("second copy: ", out)
	}
	doctor := r.command("doctor", "--hide-ip", "--no-external-test")
	t.Log(doctor)
	if runtime.GOOS == "windows" && isAdmin() && !strings.Contains(doctor, "Windows Firewall allows this port") {
		t.Fatal("the firewall rule is missing")
	}
	defer func() {
		if t.Failed() {
			a.dump()
		}
	}()
	waitFor(t, 90*time.Second, "the owner is on the whitelist", func() bool { return fileHas(a.log, "Added jeb_ to the whitelist") })
	a.mark(m)
	if out := r.command("backup"); !strings.Contains(out, "Saved:") {
		t.Fatal(out)
	}
	waitFor(t, 10*time.Second, "saving is on again", func() bool { return fileHas(a.log, "Automatic saving is now enabled") })
	a.mark(m + "x") // not in the backup
	if out := r.command("stop"); !strings.Contains(out, "Stopped.") {
		t.Fatal(out)
	}
	a.ended()
	t.Log("ok: stop command saves")
	restore := exec.Command(r.bin, "restore", "--dir", r.data)
	restore.Stdin = strings.NewReader("y\n")
	if out, err := restore.CombinedOutput(); err != nil || !strings.Contains(string(out), "Restored.") {
		t.Fatal(string(out), err)
	}

	b := r.boot("--no-external-test")
	if fileHas(b.log, "Downloading") {
		t.Fatal("downloaded again")
	}
	b.needMark(m)
	if fileHas(b.log, "objective(s)", m+"x") {
		t.Fatal("the restore kept the newer world")
	}
	t.Log("ok: a backup made while running can be restored")
	t.Log("ok: the world survives a restart")
	b.mark(m + "k")
	b.cmd.Process.Kill() // no chance to save: the guard must do it
	<-b.done
	latest := filepath.Join(r.data, "server", "logs", "latest.log")
	waitFor(t, 30*time.Second, "Minecraft saves after the tool was killed", func() bool { return fileHas(latest, "Saving chunks", "the_nether") && fileHas(latest, "Saving worlds") })
	waitFor(t, 30*time.Second, "free port", func() bool { n, _ := strconv.Atoi(r.port); return portFree(n) })
	time.Sleep(2 * time.Second)

	var c *realRun
	if os.Getenv("EXPECT_PUBLIC") == "1" {
		c = r.boot()
		waitFor(t, 80*time.Second, "OK from the internet", func() bool { return fileHas(c.log, "Friends join:", "tested from the internet: OK") })
		t.Log("ok: reachable from the internet")
	} else {
		c = r.boot("--no-external-test")
	}
	c.needMark(m + "k")
	t.Log("ok: the world survives a killed tool")
	if err := killJava(r); err != nil {
		t.Fatal("cannot end Java: ", err)
	}
	defer func() {
		if t.Failed() {
			c.dump()
		}
	}()
	waitFor(t, 2*time.Minute, "Minecraft runs again after a crash", func() bool {
		b, _ := os.ReadFile(c.log)
		return strings.Count(string(b), "SERVER IS RUNNING") >= 2 && strings.Contains(string(b), "CRASH:")
	})
	c.needMark(m + "k")
	t.Log("ok: starts again after a crash")
	if runtime.GOOS == "windows" {
		c.send("stop")
	} else {
		c.cmd.Process.Signal(os.Interrupt)
	}
	c.ended()
	if out := r.command("status"); !strings.HasPrefix(out, "STOPPED") {
		t.Fatal(out)
	}
	realConsole(t, r)
}

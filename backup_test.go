package main

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, text string, parts ...string) {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(parts ...string) string {
	b, _ := os.ReadFile(filepath.Join(parts...))
	return string(b)
}

func fakeWorld(t *testing.T) (data, server string) {
	data = t.TempDir()
	server = filepath.Join(data, "server")
	write(t, "level-name=my world\n", server, "server.properties")
	write(t, "old", server, "my world", "level.dat")
	write(t, "region", server, "my world", "region", "r.0.0.mca")
	write(t, "lock", server, "my world", "session.lock")
	if err := writeState(data, state{"1", 25, "u", "s", 9}); err != nil {
		t.Fatal(err)
	}
	return
}

func never() error { return nil }

func TestBackupAndRestore(t *testing.T) {
	data, server := fakeWorld(t)
	file, err := writeBackup(data, server, "manual", never)
	if err != nil {
		t.Fatal(err)
	}
	write(t, "new", server, "my world", "level.dat")
	writeState(data, state{"2", 25, "u", "s2", 9})
	st, size, err := inspectBackup(file)
	if err != nil || st.Minecraft != "1" {
		t.Fatal(st, err)
	}
	old, err := restoreBackup(data, server, file, st, size)
	if err != nil {
		t.Fatal(err)
	}
	if read(server, "my world", "level.dat") != "old" || read(server, "my world", "region", "r.0.0.mca") != "region" {
		t.Fatal("the world was not restored")
	}
	if read(server, "my world", "session.lock") != "" {
		t.Fatal("session.lock must not be copied")
	}
	if read(old, "level.dat") != "new" {
		t.Fatal("the replaced world was lost")
	}
	if st, _ := readState(data); st.Minecraft != "1" {
		t.Fatal("the world got the wrong Minecraft version", st)
	}
}

func TestDamagedBackupChangesNothing(t *testing.T) {
	data, server := fakeWorld(t)
	write(t, strings.Repeat("0123456789", 5000), server, "my world", "big")
	file, err := writeBackup(data, server, "manual", never)
	if err != nil {
		t.Fatal(err)
	}
	st, size, _ := inspectBackup(file)
	if _, err := restoreBackup(data, server, file, st, size-1); err == nil {
		t.Fatal("unpacked more than announced")
	}
	b, _ := os.ReadFile(file)
	i := strings.Index(string(b), "world/region/r.0.0.mca") + len("world/region/r.0.0.mca") + 12
	b[i] ^= 0xff
	os.WriteFile(file, b, 0o644)
	if _, err := restoreBackup(data, server, file, st, size); err == nil {
		t.Fatal("accepted a damaged backup")
	}
	if read(server, "my world", "level.dat") != "old" {
		t.Fatal("the world was touched")
	}
	write(t, "not a zip", data, "backups", "x.zip")
	if _, _, err := inspectBackup(filepath.Join(data, "backups", "x.zip")); err == nil {
		t.Fatal("accepted a file that is no backup")
	}
}

func TestBackupRefuses(t *testing.T) {
	data, server := fakeWorld(t)
	stop := errors.New("stop")
	if _, err := writeBackup(data, server, "auto", func() error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(backupsDir(data)); len(left) != 0 {
		t.Fatal("a cancelled backup left", left)
	}
	write(t, "level-name=../other\n", server, "server.properties")
	if _, err := writeBackup(data, server, "auto", never); err == nil {
		t.Fatal("left the server folder")
	}
}

func TestTidyBackups(t *testing.T) {
	data := t.TempDir()
	for d := 1; d <= 9; d++ {
		write(t, "", data, "backups", fmt.Sprintf("2026-01-%02d_00-00-00_auto.zip", d))
	}
	write(t, "", data, "backups", "2025-01-01_00-00-00_manual.zip")
	write(t, "", data, "backups", "2026-01-01_00-00-00_auto.zip.part")
	tidyBackups(data)
	all := listBackups(data)
	if len(all) != keepAuto+1 || !strings.Contains(all[0], "manual") || !strings.Contains(all[1], "2026-01-03") {
		t.Fatal(all)
	}
	if left, _ := os.ReadDir(backupsDir(data)); len(left) != keepAuto+1 {
		t.Fatal("the unfinished file is still there")
	}
}

func TestBackupWhileRunning(t *testing.T) {
	cfg := fakeConfig(t, "ok")
	cfg.dataDir, cfg.serverDir = fakeWorld(t)
	lock, err := acquireLock(filepath.Join(cfg.dataDir, "instance.lock")) // as cmdStart does
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	input := make(chan string)
	cfg.input = input
	done := make(chan error, 1)
	go func() { done <- superviseServer(t.Context(), cfg) }()
	waitStatus(t, cfg.dataDir, "RUNNING")
	out, err := callControl(cfg.dataDir, "backup")
	if path, ok := strings.CutPrefix(out, "ok "); err != nil || !ok {
		t.Fatal(out, err)
	} else if _, _, err := inspectBackup(path); err != nil {
		t.Fatal(err)
	}
	if err := cmdRestore(t.Context(), options{dir: cfg.dataDir}); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatal("restore under a running server:", err)
	}
	input <- "stop"
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRestartAfterCrash(t *testing.T) {
	defer func(d []time.Duration) { restartDelays = d }(restartDelays)
	restartDelays = []time.Duration{time.Millisecond, time.Millisecond}
	run := func(mode string) (chan string, runConfig, chan error) {
		cfg := fakeConfig(t, mode)
		input := make(chan string)
		cfg.input = input
		done := make(chan error, 1)
		go func() { done <- superviseServer(t.Context(), cfg) }()
		waitStatus(t, cfg.dataDir, "RUNNING")
		return input, cfg, done
	}
	t.Run("again, then gives up", func(t *testing.T) {
		input, cfg, done := run("ok")
		for i := range 3 {
			before := read(controlPath(cfg.dataDir))
			input <- "boom"
			for i < 2 && (read(controlPath(cfg.dataDir)) == before || read(controlPath(cfg.dataDir)) == "") {
				time.Sleep(10 * time.Millisecond) // until the next server has its own token
			}
			if i < 2 {
				waitStatus(t, cfg.dataDir, "RUNNING")
			}
		}
		if err := <-done; err == nil || !strings.Contains(err.Error(), "crashed 3 times") || !strings.Contains(err.Error(), "memory") {
			t.Fatal(err)
		}
	})
	t.Run("not after a stop in the game", func(t *testing.T) {
		input, _, done := run("ok")
		input <- "op-stop"
		if err := <-done; err == nil || strings.Contains(err.Error(), "times") {
			t.Fatal(err)
		}
	})
	t.Run("not when it never started", func(t *testing.T) {
		if err := superviseServer(t.Context(), fakeConfig(t, "crash")); err == nil || strings.Contains(err.Error(), "times") {
			t.Fatal(err)
		}
	})
	t.Run("stop while waiting", func(t *testing.T) {
		in := make(chan string, 1)
		in <- "stop"
		if waitUnlessStopped(t.Context(), in, time.Minute) {
			t.Fatal("went on")
		}
	})
}

func TestOfferUpdate(t *testing.T) {
	jar := "new jar"
	sum := sha1.Sum([]byte(jar))
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/m":
			fmt.Fprintf(w, `{"latest":{"release":"2"},"versions":[{"id":"2","url":"%s/v"}]}`, srv.URL)
		case "/v":
			fmt.Fprintf(w, `{"javaVersion":{"majorVersion":25},"downloads":{"server":{"url":"%s/jar","sha1":"%s","size":%d}}}`, srv.URL, hex.EncodeToString(sum[:]), len(jar))
		default:
			io.WriteString(w, jar)
		}
	}))
	defer srv.Close()
	defer func(u string) { manifestURL = u }(manifestURL)
	manifestURL = srv.URL + "/m"
	data, server := fakeWorld(t)
	answer := make(chan string, 1)
	try := func(want string, backups int) {
		t.Helper()
		if err := offerUpdate(t.Context(), data, server, answer, 50*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if st, _ := readState(data); st.Minecraft != want || len(listBackups(data)) != backups {
			t.Fatal(st, listBackups(data))
		}
	}
	try("1", 0) // nobody answers
	answer <- "n"
	try("1", 0)
	answer <- "y"
	try("2", 1)
	if read(server, "server.jar") != jar {
		t.Fatal("no new jar")
	}
	try("2", 1) // up to date: no question
	manifestURL = "http://127.0.0.1:1/"
	try("2", 1) // offline: goes on
}

func TestAskPlayerName(t *testing.T) {
	in := make(chan string, 2)
	in <- "x; op me"
	in <- "Khaled_1"
	if n, err := askPlayerName(t.Context(), in, time.Second); n != "khaled_1" || err != nil {
		t.Fatal(n, err)
	}
	if n, err := askPlayerName(t.Context(), in, time.Millisecond); n != "" || err != nil {
		t.Fatal(n, err)
	}
}

func TestInternetComesBack(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	detect := func(context.Context) netReport {
		return netReport{kind: kindNAT, public: netip.MustParseAddr("8.8.8.8")}
	}
	go watchNetwork(ctx, w, netReport{kind: kindOffline}, 25565, time.Millisecond, detect, nil)
	buf := make([]byte, 1000)
	if n, _ := r.Read(buf); !strings.Contains(string(buf[:n]), "works now") || !strings.Contains(string(buf[:n]), "8.8.8.8") {
		t.Fatal(string(buf[:n]))
	}
}

func TestDailyBackup(t *testing.T) {
	data, server := fakeWorld(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	s := &liveServer{cfg: runConfig{dataDir: data, serverDir: server}, stdin: w,
		exited: make(chan struct{}), stopReq: make(chan struct{}), flushed: make(chan bool, 1)}
	s.ready.Store(true)
	go func() { // a Minecraft that always saves
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			if sc.Text() == "save-all flush" {
				s.flushed <- true
			}
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan struct{})
	go func() { defer close(ended); s.autoBackup(ctx, 10*time.Millisecond) }()
	count := func(want int) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); len(listBackups(data)) < want && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond) // more would be wrong
		if got := listBackups(data); len(got) != want {
			t.Fatal(got)
		}
	}
	count(1)
	yesterday := time.Now().Add(-25 * time.Hour)
	first := listBackups(data)[0]
	old := filepath.Join(backupsDir(data), "2026-01-01_00-00-00_auto.zip")
	os.Rename(first, old)
	os.Chtimes(old, yesterday, yesterday)
	count(2)
	cancel()
	<-ended
}

func TestOwnerIsFoundLater(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	s := &liveServer{cfg: runConfig{owner: "late"}, stdin: w, exited: make(chan struct{}), stopReq: make(chan struct{}), listed: make(chan bool, 1)}
	done := make(chan struct{})
	go func() { defer close(done); s.letOwnerIn(time.Millisecond) }()
	sc := bufio.NewScanner(r)
	for _, found := range []bool{false, true} {
		if !sc.Scan() || sc.Text() != "whitelist add late" {
			t.Fatal(sc.Text())
		}
		s.listed <- found
	}
	<-done
}

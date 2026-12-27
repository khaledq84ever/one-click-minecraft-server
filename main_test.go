package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The test binary doubles as a fake Java when FAKE_JAVA is set.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == guardArg {
		runGuard()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == firewallArg {
		os.Exit(report(firewallHelper(os.Args[2:])))
	}
	testHelper()
	if mode := os.Getenv("FAKE_JAVA"); mode != "" {
		fakeJava(mode, os.Getenv("FAKE_PORT"))
		return
	}
	requireHTTPS = false
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	os.Exit(m.Run())
}

func fakeJava(mode, port string) {
	if mode == "crash" {
		fmt.Println("[main/ERROR]: boom")
		os.Exit(3)
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		panic(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			io.ReadFull(c, make([]byte, 8))
			js := `{"version":{"name":"fake"},"players":{"online":1,"max":20}}`
			body := binary.AppendUvarint([]byte{0}, uint64(len(js)))
			body = append(body, js...)
			c.Write(append(binary.AppendUvarint(nil, uint64(len(body))), body...))
			c.Close()
		}
	}()
	fmt.Println("[Server thread/INFO]: Done (0.1s)! For help, type \"help\"")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		switch sc.Text() {
		case "save-all flush":
			fmt.Println("[00:00:00] [Server thread/INFO]: System chat: Saved the game")
		case "boom": // as Minecraft does: it saves and ends normally
			fmt.Println("[00:00:00] [Server thread/ERROR]: Encountered an unexpected exception")
			fmt.Println("java.lang.OutOfMemoryError: Java heap space")
			fmt.Println("[00:00:00] [Server thread/INFO]: Saving worlds")
			os.Exit(0)
		case "op-stop":
			fmt.Println("[00:00:00] [Server thread/INFO]: System chat: [Khaled: Stopping the server]")
			os.Exit(1)
		}
		if sc.Text() == "stop" && mode != "hang" {
			if mode != "nosave" {
				fmt.Println("[00:00:00] [Server thread/INFO]: Saving worlds")
			} else {
				fmt.Println("[00:00:00] [Server thread/INFO]: <player> ]: Saving worlds")
			}
			if mode == "savefail" {
				fmt.Println("[00:00:00] [IO-Worker-1/ERROR]: Failed to store chunk [0, 0]")
			}
			os.Exit(0)
		}
	}
	time.Sleep(time.Hour)
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func fakeConfig(t *testing.T, mode string) runConfig {
	port := freePort(t)
	return runConfig{dataDir: t.TempDir(), serverDir: t.TempDir(), version: "fake", port: port, bin: os.Args[0],
		env:         []string{"FAKE_JAVA=" + mode, fmt.Sprintf("FAKE_PORT=%d", port)},
		stopTimeout: 10 * time.Second, pingTimeout: 5 * time.Second}
}

func waitStatus(t *testing.T, dir, want string) {
	t.Helper()
	var out string
	var err error
	for i := 0; i < 100; i++ {
		if out, err = callControl(dir, "status"); err == nil && strings.HasPrefix(out, want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("status never became %s: %q %v", want, out, err)
}

func TestRunStopsCleanly(t *testing.T) {
	for _, how := range []string{"signal", "control", "console"} {
		t.Run(how, func(t *testing.T) {
			cfg := fakeConfig(t, "ok")
			input := make(chan string, 1)
			cfg.input = input
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- runServer(ctx, cfg) }()
			waitStatus(t, cfg.dataDir, "RUNNING")
			switch how {
			case "signal":
				cancel()
			case "control":
				if out, err := callControl(cfg.dataDir, "stop"); out != "ok" || err != nil {
					t.Fatal(out, err)
				}
			case "console":
				input <- "stop"
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(controlPath(cfg.dataDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("control file left behind")
			}
		})
	}
}

func TestRunReportsFailures(t *testing.T) {
	for mode, want := range map[string]string{"crash": "unexpectedly", "hang": "by force", "nosave": "without saving", "savefail": "error while saving"} {
		t.Run(mode, func(t *testing.T) {
			cfg := fakeConfig(t, mode)
			cfg.stopTimeout = 300 * time.Millisecond
			if mode != "hang" {
				cfg.stopTimeout = 10 * time.Second
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- runServer(ctx, cfg) }()
			if mode != "crash" {
				waitStatus(t, cfg.dataDir, "RUNNING")
				cancel()
			}
			if err := <-done; err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
}

func TestControlRejectsWrongToken(t *testing.T) {
	s := &liveServer{stopReq: make(chan struct{})}
	a, b := net.Pipe()
	go func() { io.WriteString(a, "wrong stop\n") }()
	s.handleControl(b, "right")
	select {
	case <-s.stopReq:
		t.Fatal("stopped with a wrong token")
	default:
	}
}

func TestDownload(t *testing.T) {
	good := []byte("server jar bytes")
	sum := sha1.Sum(good)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		switch r.URL.Path {
		case "/flaky":
			if n < 3 {
				w.WriteHeader(503)
				return
			}
		case "/missing":
			w.WriteHeader(404)
			return
		case "/short":
			w.Write(good[:5])
			return
		case "/bad":
			w.Write(bytes.Repeat([]byte("x"), len(good)))
			return
		case "/long":
			w.Write(append(good, 'x'))
			return
		case "/stall":
			w.Write(good[:5])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		w.Write(good)
	}))
	defer srv.Close()
	defer func(d time.Duration) { stallTimeout = d }(stallTimeout)
	stallTimeout = 300 * time.Millisecond
	for _, c := range []struct {
		path, wantErr string
		hits          int32
	}{{"/ok", "", 1}, {"/flaky", "", 3}, {"/missing", "404", 1}, {"/short", "wrong file size", 3},
		{"/bad", "checksum", 3}, {"/long", "wrong file size", 3}, {"/stall", "stalled", 3}} {
		t.Run(c.path, func(t *testing.T) {
			hits.Store(0)
			dest := filepath.Join(t.TempDir(), "f")
			err := download(context.Background(), "test", srv.URL+c.path, dest, int64(len(good)), "sha1", hex.EncodeToString(sum[:]))
			if (c.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			if _, serr := os.Stat(dest); (serr == nil) != (err == nil) {
				t.Fatal("destination must exist only after success")
			}
			if _, serr := os.Stat(dest + ".part"); serr == nil {
				t.Fatal(".part left behind")
			}
			if hits.Load() != c.hits {
				t.Fatalf("%d requests, want %d", hits.Load(), c.hits)
			}
		})
	}
	requireHTTPS = true
	defer func() { requireHTTPS = false }()
	if _, err := openURL(context.Background(), srv.URL+"/ok"); err == nil {
		t.Fatal("plain HTTP must be refused")
	}
}

func TestLatestRelease(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/m" {
			fmt.Fprintf(w, `{"latest":{"release":"2","snapshot":"3"},"versions":[{"id":"3","url":"x"},{"id":"2","url":"%s/v"}]}`, srv.URL)
			return
		}
		io.WriteString(w, `{"javaVersion":{"majorVersion":25},"downloads":{"server":{"url":"u","sha1":"s","size":9}}}`)
	}))
	defer srv.Close()
	defer func(u string) { manifestURL = u }(manifestURL)
	manifestURL = srv.URL + "/m"
	st, err := latestRelease(context.Background(), fetchJSON)
	if want := (state{"2", 25, "u", "s", 9}); err != nil || st != want {
		t.Fatalf("%+v %v", st, err)
	}
}

func tarGz(t *testing.T, hs ...tar.Header) string {
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	f, _ := os.Create(p)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, h := range hs {
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		h.Mode = 0o755
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	gz.Close()
	f.Close()
	return p
}

func TestExtract(t *testing.T) {
	reg := func(n string) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeReg} }
	link := func(n, to string) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeSymlink, Linkname: to} }
	dir := t.TempDir()
	if err := extract(tarGz(t, reg("j/bin/java"), reg("j/legal/a/L"), link("j/legal/b/L", "../a/L")), dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "j/legal/b/L")); err != nil || string(b) != "x" {
		t.Fatal(string(b), err)
	}
	for name, a := range map[string]string{
		"dotdot":    tarGz(t, reg("../evil")),
		"absolute":  tarGz(t, reg("/evil")),
		"backslash": tarGz(t, reg(`..\evil`)),
		"link out":  tarGz(t, link("l", "../../etc")),
		"link abs":  tarGz(t, link("l", "/etc")),
		"hardlink":  tarGz(t, tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "x"}),
	} {
		if extract(a, t.TempDir(), 1<<20) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, ok := range map[string]bool{"j/bin/java.exe": true, "../evil": false, "C:/evil": os.PathSeparator == '/'} {
		p := filepath.Join(t.TempDir(), "a.zip")
		f, _ := os.Create(p)
		z := zip.NewWriter(f)
		w, _ := z.Create(name)
		w.Write([]byte("x"))
		z.Close()
		f.Close()
		if err := extract(p, t.TempDir(), 1<<20); (err == nil) != ok {
			t.Errorf("zip %q: %v", name, err)
		}
	}
}

func TestProps(t *testing.T) {
	p := filepath.Join(t.TempDir(), "p")
	os.WriteFile(p, []byte("#server-port=1\r\nmotd=a=b\r\nserver-port=2\r\n"), 0o644)
	f, err := readProps(p)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.get("motd"); v != "a=b" {
		t.Fatal(v)
	}
	f.set("server-port", "3")
	f.set("new", "x")
	if got := string(f.bytes()); got != "#server-port=1\nmotd=a=b\nserver-port=3\nnew=x\n" {
		t.Fatalf("%q", got)
	}
}

func TestChooseRAM(t *testing.T) {
	for _, c := range []struct{ total, avail, want int }{{32000, 20000, 4096}, {8000, 3000, 1976}, {4000, 3500, 2000}, {8000, 1500, 0}, {1900, 1800, 0}} {
		if got, err := chooseRAM(c.total, c.avail); got != c.want || (err == nil) != (c.want > 0) {
			t.Errorf("%+v: got %d %v", c, got, err)
		}
	}
}

func TestEULA(t *testing.T) {
	answer := func(s ...string) <-chan string {
		c := make(chan string, 1)
		for _, x := range s {
			c <- x
		}
		close(c)
		return c
	}
	ctx := context.Background()
	for _, a := range []<-chan string{answer(), answer(""), answer("n")} {
		dir := t.TempDir()
		if ensureEULA(ctx, dir, false, a) == nil {
			t.Fatal("accepted without a yes")
		}
		if _, err := os.Stat(filepath.Join(dir, "eula.txt")); err == nil {
			t.Fatal("eula.txt written without a yes")
		}
	}
	dir := t.TempDir()
	if err := ensureEULA(ctx, dir, false, answer("Y")); err != nil {
		t.Fatal(err)
	}
	if err := ensureEULA(ctx, dir, false, answer()); err != nil {
		t.Fatal("asked again:", err)
	}
}

func TestChoosePort(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	busy := l.Addr().(*net.TCPAddr).Port
	ctx, dir := context.Background(), t.TempDir()
	closed := make(chan string)
	close(closed)
	if _, err := choosePort(ctx, dir, busy, closed); err == nil {
		t.Fatal("changed the port without asking")
	}
	yes := make(chan string, 1)
	yes <- ""
	p, err := choosePort(ctx, dir, busy, yes)
	if err != nil || p == busy {
		t.Fatal(p, err)
	}
	if again, err := choosePort(ctx, dir, 0, closed); again != p || err != nil {
		t.Fatal("port not remembered", again, err)
	}
}

func TestStateGuardsWorldVersion(t *testing.T) {
	data := t.TempDir()
	server := filepath.Join(data, "server")
	os.MkdirAll(filepath.Join(server, "world"), 0o755)
	if _, err := ensureServerJar(context.Background(), data, server); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatal("a world without state must not get a new version:", err)
	}
	os.WriteFile(filepath.Join(data, "state.json"), []byte("{"), 0o644)
	if _, err := ensureServerJar(context.Background(), data, server); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatal(err)
	}
}

func TestLock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l")
	a, err := acquireLock(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireLock(p); !errors.Is(err, errLocked) {
		t.Fatal(err)
	}
	a.Close()
	b, err := acquireLock(p)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
}

func TestClean(t *testing.T) {
	if got := clean("a\x1b[31mb\x07\u009b مرحبا\n\xff"); got != "a[31mb مرحبا\n?" {
		t.Fatalf("%q", got)
	}
}

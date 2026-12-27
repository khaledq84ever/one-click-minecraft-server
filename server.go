package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type runConfig struct {
	dataDir, serverDir, version string
	port                        int
	bin                         string
	args, env                   []string
	input                       <-chan string
	stopTimeout, pingTimeout    time.Duration
	detect                      func(context.Context) netReport // may be nil
	outsideTest                 bool
	autoBackup                  bool
	owner                       string // put on the whitelist when the server is ready
}

type liveServer struct {
	cfg         runConfig
	cmd         *exec.Cmd
	stdinMu     sync.Mutex
	stdin       io.WriteCloser
	exited      chan struct{} // closed after waitErr is set
	waitErr     error
	online      atomic.Bool
	saved       atomic.Bool
	saveErr     atomic.Bool
	ready       atomic.Bool  // Minecraft finished loading
	asked       atomic.Bool  // somebody asked for the stop
	saving      atomic.Bool  // the final save has begun
	crashed     atomic.Bool  // Minecraft logged a fatal error
	hint        atomic.Value // string: the likely cause of a crash
	flushed     chan bool    // result of "save-all"
	listed      chan bool    // result of "whitelist add"
	backupMu    sync.Mutex
	stopReq     chan struct{}
	once        sync.Once
	onlineSince time.Time // used only by announce
}

func (s *liveServer) send(line string) error {
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	_, err := io.WriteString(s.stdin, line+"\n")
	return err
}

func (s *liveServer) requestStop() { s.once.Do(func() { close(s.stopReq) }) }

// runServer runs Minecraft until it exits. It returns nil after a clean stop.
func runServer(ctx context.Context, cfg runConfig) error {
	cmd := exec.Command(cfg.bin, cfg.args...)
	cmd.Dir = cfg.serverDir
	cmd.Env = append(os.Environ(), cfg.env...)
	setProcAttrs(cmd)
	inR, inW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer inW.Close()
	pr, pw, err := os.Pipe()
	if err != nil {
		inR.Close()
		return err
	}
	defer pr.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, pw, pw
	err = cmd.Start()
	inR.Close()
	pw.Close()
	if err != nil {
		return fmt.Errorf("cannot start Java: %w", err)
	}
	s := &liveServer{cfg: cfg, cmd: cmd, stdin: inW, exited: make(chan struct{}), stopReq: make(chan struct{}), flushed: make(chan bool, 1), listed: make(chan bool, 1)}
	go func() {
		s.waitErr = cmd.Wait()
		close(s.exited)
	}()
	if stopGuard, err := startGuard(inW); err != nil {
		fmt.Println("WARNING: if this window is killed, Minecraft may keep running:", err)
	} else {
		defer stopGuard()
	}

	ready := make(chan struct{})
	logDone := make(chan struct{})
	go func() { defer close(logDone); s.readLog(pr, ready) }()

	ctl, err := s.serveControl()
	if err != nil {
		fmt.Println("WARNING: the \"stop\" and \"status\" commands will not work:", err)
	} else {
		defer ctl()
	}

	netCtx, netCancel := context.WithCancel(context.Background())
	defer netCancel()
	network := make(chan netReport, 1)
	if cfg.detect != nil {
		go func() { network <- cfg.detect(netCtx) }() // while Minecraft loads
	}

	if cfg.autoBackup {
		go s.autoBackup(netCtx, 10*time.Minute)
	}
	// A cancelled backup removes its unfinished file before this returns.
	defer s.backupMu.Lock()

	input := cfg.input
	quit := ctx.Done()
	stopReq := s.stopReq
	var force <-chan time.Time
	killed := false
	beginStop := func(why string) {
		if force != nil {
			return
		}
		s.asked.Store(true)
		force = time.After(cfg.stopTimeout)
		err := s.send("stop") // before printing: a frozen window must not delay it
		fmt.Printf("\n%s Saving the world and stopping. Please wait...\n", why)
		if err != nil {
			fmt.Println("The server does not take commands:", err)
		}
	}
	for {
		select {
		case <-ready:
			ready = nil
			if cfg.owner != "" {
				go s.letOwnerIn(20 * time.Second)
			}
			go s.announce(netCtx, network)
		case line, ok := <-input:
			if !ok {
				input = nil // no console, for example under a service manager
			} else if strings.EqualFold(strings.TrimSpace(line), "backup") {
				go s.typedBackup()
			} else if strings.TrimSpace(line) != "" {
				s.send(clean(line))
			}
		case <-quit:
			quit = nil
			beginStop("Stop requested.")
		case <-stopReq:
			stopReq = nil
			beginStop("Stop command received.")
		case <-force:
			fmt.Printf("The server did not stop within %s. Forcing it to close; the newest changes may be lost.\n", cfg.stopTimeout)
			killed = true
			cmd.Process.Kill()
		case <-s.exited:
			select { // let the last log lines appear
			case <-logDone:
			case <-time.After(2 * time.Second):
			}
			return s.result(killed)
		}
	}
}

func (s *liveServer) result(killed bool) error {
	log := filepath.Join(s.cfg.serverDir, "logs", "latest.log")
	if hint, _ := s.hint.Load().(string); hint != "" {
		log += ". " + hint
	}
	if !killed && s.waitErr != nil && s.waitErr.Error() == "signal: killed" {
		log += ". The system ended it, often because memory ran out. Try a smaller --ram"
	}
	crash := func(err error) error {
		if s.ready.Load() && !s.asked.Load() {
			return crashError{err}
		}
		return err
	}
	switch {
	case killed:
		return fmt.Errorf("the server had to be closed by force. See %s", log)
	case s.waitErr != nil:
		return crash(fmt.Errorf("the server closed unexpectedly (%w). See %s", s.waitErr, log))
	case s.crashed.Load(): // Minecraft can save and end normally after a crash
		return crash(fmt.Errorf("Minecraft crashed. See %s", log))
	case s.saveErr.Load():
		return fmt.Errorf("the server reported an error while saving the world. Do not delete your backups. See %s", log)
	case !s.saved.Load():
		return crash(fmt.Errorf("the server closed without saving the world. See %s", log))
	}
	fmt.Println("\nThe world is saved and the server is stopped.")
	return nil
}

var saveErrors = []string{"Failed to save chunk", "Failed to store chunk", "Failed to store entity chunk",
	"Failed to save level", "Failed to save player data", "Exception stopping the server"}

// logMessage drops the "[time] [thread/LEVEL]: " prefix. Checking the start of
// the message means that chat text cannot imitate a server message.
func logMessage(line string) string {
	_, msg, _ := strings.Cut(line, "]: ")
	return msg
}

func (s *liveServer) readLog(r io.Reader, ready chan<- struct{}) {
	// Selecting text in a Windows console blocks everything that prints. If
	// this reader blocked too, Minecraft itself would freeze, so lines that do
	// not fit in the queue are only in the log file.
	screen := make(chan string, 5000)
	printed := make(chan struct{})
	go func() {
		defer close(printed)
		for line := range screen {
			fmt.Println(line)
		}
	}()
	defer func() { close(screen); <-printed }()
	br := bufio.NewReaderSize(r, 64<<10)
	signalled := false
	for {
		b, err := br.ReadSlice('\n') // very long lines arrive in pieces
		if len(b) > 0 {
			line := strings.TrimRight(clean(string(b)), "\n")
			select {
			case screen <- line:
			default:
			}
			msg := logMessage(line)
			if !signalled && strings.HasPrefix(msg, "Done (") {
				signalled = true
				s.ready.Store(true)
				close(ready)
			}
			// Minecraft 26.4 prints no "saved" line. A good save is: saving
			// began, no save error was logged, and Java exited with code 0.
			// Minecraft 26 puts this before its answers to commands.
			reply := strings.TrimPrefix(msg, "System chat: ")
			switch {
			case msg == "Saving worlds":
				s.saved.Store(true)
			case msg == "Stopping server":
				s.saving.Store(true)
			case reply == "Stopping the server", strings.HasPrefix(reply, "[") && strings.HasSuffix(reply, ": Stopping the server]"):
				s.asked.Store(true) // "stop" typed here, or by an operator in the game
			case strings.HasPrefix(msg, "Encountered an unexpected exception"):
				s.crashed.Store(true)
			case reply == "Saved the game", strings.HasPrefix(reply, "Unable to save the game"):
				select {
				case s.flushed <- reply == "Saved the game":
				default:
				}
			case strings.HasPrefix(reply, "Added ") && strings.HasSuffix(reply, " to the whitelist"),
				reply == "Player is already whitelisted", reply == "That player does not exist":
				select {
				case s.listed <- reply != "That player does not exist":
				default:
				}
			}
			if h := crashHint(line, msg); h != "" {
				s.hint.Store(h)
			}
			for _, bad := range saveErrors {
				if strings.HasPrefix(msg, bad) {
					s.saveErr.Store(true)
				}
			}
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
	}
}

// announce reports "running" only after the server answers a real status ping.
func (s *liveServer) announce(ctx context.Context, network <-chan netReport) {
	deadline := time.Now().Add(s.cfg.pingTimeout)
	var local pingResult
	for {
		var err error
		since := time.Now()
		local, err = pingServer(fmt.Sprintf("127.0.0.1:%d", s.cfg.port), 5*time.Second)
		if s.stopping() {
			return
		}
		if err == nil {
			s.onlineSince = since
			break
		}
		if time.Now().After(deadline) {
			fmt.Printf("\nWARNING: Minecraft started but does not answer on port %d: %s\n", s.cfg.port, clean(err.Error()))
			return
		}
		time.Sleep(time.Second)
	}
	s.online.Store(true)
	if s.cfg.detect == nil {
		s.printScreen("  Friends join:  unknown")
		return
	}
	var r netReport
	select {
	case <-s.exited:
		return
	case <-s.stopReq:
		return
	case r = <-network:
	}
	var test func(context.Context, netReport) netReport
	if s.cfg.outsideTest {
		test = func(ctx context.Context, r netReport) netReport {
			return testReport(ctx, r, s.cfg.port, local, s.onlineSince)
		}
		done := make(chan netReport, 1)
		go func() { done <- test(ctx, r) }()
		select {
		case r = <-done:
		case <-time.After(10 * time.Second): // waiting for a fresh answer takes up to a minute
			early := r
			early.test4, early.test6 = testRunning, testRunning
			if s.stopping() {
				return
			}
			s.printScreen(early.screen(s.cfg.port))
			r = <-done // always arrives: the test ends with ctx
			if s.stopping() || ctx.Err() != nil {
				return
			}
			fmt.Printf("\nInternet test finished.\n%s\n\n", r.screen(s.cfg.port))
			watchNetwork(ctx, os.Stdout, r, s.cfg.port, 5*time.Minute, s.cfg.detect, test)
			return
		}
	}
	if s.stopping() || ctx.Err() != nil {
		return
	}
	s.printScreen(r.screen(s.cfg.port))
	watchNetwork(ctx, os.Stdout, r, s.cfg.port, 5*time.Minute, s.cfg.detect, test)
}

// letOwnerIn tries a few times: Minecraft also says "That player does not
// exist" when Mojang's name service is busy.
func (s *liveServer) letOwnerIn(pause time.Duration) {
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-s.exited:
				return
			case <-time.After(pause):
			}
		}
		if s.stopping() || s.send("whitelist add "+s.cfg.owner) != nil {
			return
		}
		select {
		case <-s.exited:
			return
		case ok := <-s.listed:
			if ok {
				return
			}
		case <-time.After(30 * time.Second):
		}
	}
	fmt.Printf("\nWARNING: Minecraft could not find the player %s, so you cannot join yet.\nCheck the name, then type: whitelist add NAME\n", s.cfg.owner)
}

func (s *liveServer) typedBackup() {
	fmt.Println("Backing up the world...")
	if path, err := s.backup("manual"); err != nil {
		fmt.Println("The backup failed:", clean(err.Error()))
	} else {
		fmt.Println("Backup saved:", path)
	}
}

func (s *liveServer) stopping() bool {
	select {
	case <-s.exited:
		return true
	case <-s.stopReq:
		return true
	default:
		return false
	}
}

func (s *liveServer) printScreen(lines string) {
	fmt.Printf(`
==================================================
  SERVER IS RUNNING   Minecraft %s
%s
  This PC:       localhost:%d
%s
  Type a server command here, "backup" to copy the world,
  or "stop" to save and close.
==================================================

`, s.cfg.version, lines, s.cfg.port, whitelistNote(s.cfg.serverDir))
}

func whitelistNote(serverDir string) string {
	p, err := readProps(filepath.Join(serverDir, "server.properties"))
	if err != nil {
		return "  Whitelist:     unknown"
	}
	if v, _ := p.get("white-list"); v == "true" {
		return "  Whitelist:     ON. Let a player in with: whitelist add NAME"
	}
	return "  Whitelist:     OFF. Anyone who can reach this PC can join. Turn it on with: whitelist on"
}

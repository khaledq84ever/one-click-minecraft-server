package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The running tool listens on 127.0.0.1 with a random port and token, so that
// "stop" and "status" work from another window. The token file is private.
type controlInfo struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

func controlPath(dataDir string) string { return filepath.Join(dataDir, "control.json") }

func (s *liveServer) serveControl() (func(), error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	info := controlInfo{l.Addr().String(), rand.Text()}
	b, _ := json.Marshal(info)
	path := controlPath(s.cfg.dataDir)
	if err := writeFileAtomic(path, b, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.handleControl(c, info.Token)
		}
	}()
	return func() { l.Close(); os.Remove(path) }, nil
}

func (s *liveServer) handleControl(c net.Conn, token string) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(c, 256)).ReadString('\n')
	if err != nil {
		return
	}
	got, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
		return
	}
	switch cmd {
	case "stop":
		fmt.Fprintln(c, "ok")
		s.requestStop()
	case "backup":
		c.SetDeadline(time.Time{}) // a big world takes minutes
		path, err := s.backup("manual")
		if err != nil {
			fmt.Fprintln(c, err)
			return
		}
		fmt.Fprintln(c, "ok", path)
	case "status":
		if !s.online.Load() {
			fmt.Fprintf(c, "STARTING  Minecraft %s, port %d\n", s.cfg.version, s.cfg.port)
			return
		}
		p, err := pingServer(fmt.Sprintf("127.0.0.1:%d", s.cfg.port), 5*time.Second)
		if err != nil {
			fmt.Fprintf(c, "NOT ANSWERING  Minecraft %s, port %d: %v\n", s.cfg.version, s.cfg.port, err)
			return
		}
		fmt.Fprintf(c, "RUNNING  Minecraft %s, port %d, players %d/%d\n", p.Version.Name, s.cfg.port, p.Players.Online, p.Players.Max)
	}
}

func isRunning(dataDir string) (bool, error) {
	path := filepath.Join(dataDir, "instance.lock")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	l, err := acquireLock(path)
	if errors.Is(err, errLocked) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	l.Close()
	return false, nil
}

func callControl(dataDir, cmd string) (string, error) {
	const hint = "it may still be downloading or closing. Try again in a moment"
	b, err := os.ReadFile(controlPath(dataDir))
	if err != nil {
		return "", errors.New("the running tool is not ready for commands: " + hint)
	}
	var info controlInfo
	if err := json.Unmarshal(b, &info); err != nil {
		return "", err
	}
	c, err := net.DialTimeout("tcp", info.Addr, 5*time.Second)
	if err != nil {
		return "", errors.New("the running tool does not answer: " + hint)
	}
	defer c.Close()
	limit := 15 * time.Second
	if cmd == "backup" {
		limit = time.Hour
	}
	c.SetDeadline(time.Now().Add(limit))
	if _, err := fmt.Fprintf(c, "%s %s\n", info.Token, cmd); err != nil {
		return "", err
	}
	out, err := io.ReadAll(io.LimitReader(c, 4096))
	if err == nil && len(out) == 0 {
		err = errors.New("the running tool refused the command")
	}
	return strings.TrimSpace(string(out)), err
}

func cmdStatus(_ context.Context, o options) error {
	running, err := isRunning(o.dir)
	if err != nil {
		return err
	}
	if !running {
		fmt.Println("STOPPED ", o.dir)
		return nil
	}
	out, err := callControl(o.dir, "status")
	if err != nil {
		return err
	}
	fmt.Println(clean(out))
	return nil
}

func cmdStop(ctx context.Context, o options) error {
	running, err := isRunning(o.dir)
	if err != nil {
		return err
	}
	if !running {
		fmt.Println("No server is running from", o.dir)
		return nil
	}
	if _, err := callControl(o.dir, "stop"); err != nil {
		return err
	}
	fmt.Println("Saving the world and stopping...")
	for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); {
		if running, err := isRunning(o.dir); err != nil {
			return err
		} else if !running {
			fmt.Println("Stopped. The server's own window shows whether the save succeeded.")
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("stopped waiting. The server is still saving and will close by itself")
		case <-time.After(300 * time.Millisecond):
		}
	}
	return errors.New("the server is still running after 4 minutes. Look at its window")
}

//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

var errLocked = errors.New("locked by another process")

// acquireLock uses an OS lock: it ends with the process, so a crash or reboot
// never leaves a stale one. The file itself stays.
func acquireLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = errLocked
		}
		return nil, err
	}
	return f, nil
}

func diskFreeMB(dir string) (int, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int(uint64(s.Bavail) * uint64(s.Bsize) >> 20), nil
}

// Own process group: Ctrl+C reaches only this tool, which then saves cleanly.
func setProcAttrs(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func isAdmin() bool { return os.Geteuid() == 0 }

func ownConsole() bool { return false }

func dataHome() (string, error) { return os.UserHomeDir() }

func javaSafePath(p string) string { return p }

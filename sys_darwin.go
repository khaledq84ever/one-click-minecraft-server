package main

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func setProcAttrs(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// macOS has no simple "available" figure, so assume half of the memory is free.
func memoryMB() (total, avail int, err error) {
	out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	return n >> 20, n >> 21, err
}

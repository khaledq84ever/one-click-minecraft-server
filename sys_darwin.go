package main

import (
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
)

// macOS has no simple "available" figure, so assume half of the memory is free.
func memoryMB() (total, avail int, err error) {
	out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	return n >> 20, n >> 21, err
}

func defaultGateway() netip.Addr {
	out, _ := exec.Command("/sbin/route", "-n", "get", "default").Output()
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "gateway:"); ok {
			a, _ := netip.ParseAddr(strings.TrimSpace(v))
			return a
		}
	}
	return netip.Addr{}
}

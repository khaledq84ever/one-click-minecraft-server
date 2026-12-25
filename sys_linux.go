package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func memoryMB() (total, avail int, err error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	if total, avail, err = parseMeminfo(b); err != nil {
		return
	}
	// Containers can have a lower limit than the machine (cgroup v2).
	limit, err1 := readNumber("/sys/fs/cgroup/memory.max")
	used, err2 := readNumber("/sys/fs/cgroup/memory.current")
	if err1 == nil && err2 == nil {
		total, avail = min(total, limit>>20), min(avail, (limit-used)>>20)
	}
	return total, avail, nil
}

func readNumber(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

func parseMeminfo(b []byte) (total, avail int, err error) {
	for line := range bytes.Lines(b) {
		var kb int
		if n, _ := fmt.Sscanf(string(line), "MemTotal: %d kB", &kb); n == 1 {
			total = kb / 1024
		} else if n, _ := fmt.Sscanf(string(line), "MemAvailable: %d kB", &kb); n == 1 {
			avail = kb / 1024
		}
	}
	if total == 0 || avail == 0 {
		err = errors.New("/proc/meminfo has no memory figures")
	}
	return
}

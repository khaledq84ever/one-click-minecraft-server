package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	errLocked          = errors.New("locked by another process")
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	lockFileEx         = kernel32.NewProc("LockFileEx")
	getDiskFreeSpaceEx = kernel32.NewProc("GetDiskFreeSpaceExW")
	globalMemoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
)

const (
	lockExclusiveNow   = 0x3 // LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY
	errorLockViolation = syscall.Errno(33)
)

func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func acquireLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ov syscall.Overlapped
	if r, _, e := lockFileEx.Call(f.Fd(), lockExclusiveNow, 0, 1, 0, uintptr(unsafe.Pointer(&ov))); r == 0 {
		f.Close()
		if e == errorLockViolation {
			return nil, errLocked
		}
		return nil, e
	}
	return f, nil
}

func diskFreeMB(dir string) (int, error) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	if r, _, e := getDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0); r == 0 {
		return 0, e
	}
	return int(free >> 20), nil
}

func memoryMB() (total, avail int, err error) {
	var m struct {
		length, load                                                              uint32
		totalPhys, availPhys, totalPage, availPage, totalVirt, availVirt, extVirt uint64
	}
	m.length = uint32(unsafe.Sizeof(m))
	if r, _, e := globalMemoryStatus.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		return 0, 0, e
	}
	return int(m.totalPhys >> 20), int(m.availPhys >> 20), nil
}

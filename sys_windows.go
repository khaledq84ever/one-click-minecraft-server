package main

import (
	"errors"
	"fmt"
	"net/netip"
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

// No shared console: closing this tool's window with X would otherwise end Java
// at the same moment. Java gets a hidden console and time to save.
func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func isAdmin() bool {
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("IsUserAnAdmin").Call()
	return r != 0
}

// ownConsole is true when the window belongs only to this program, which means
// that it closes with it: the user double-clicked the .exe.
func ownConsole() bool {
	var pids [2]uint32
	n, _, _ := kernel32.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pids[0])), 2)
	return n == 1
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > 126 {
			return false
		}
	}
	return true
}

// checkDataDir refuses folder names that Java for Windows cannot run from. It
// turns short 8.3 names back into the real ones, so those do not help.
func checkDataDir(p string) error {
	if isASCII(p) {
		return nil
	}
	return fmt.Errorf("Java on Windows cannot run from a folder with non-English letters: %s. Choose another, for example --dir C:\\OneClickMinecraft", p)
}

// dataHome is the user's folder, or C:\ when the user name has non-English letters.
func dataHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if isASCII(home) {
		return home, nil
	}
	return os.Getenv("SystemDrive") + `\`, nil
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

func defaultGateway() netip.Addr {
	var row [14]uint32                       // MIB_IPFORWARDROW; field 3 is the next hop in network order
	dest := uint32(1 | 1<<8 | 1<<16 | 1<<24) // 1.1.1.1
	if r, _, _ := syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetBestRoute").Call(uintptr(dest), 0, uintptr(unsafe.Pointer(&row))); r != 0 {
		return netip.Addr{}
	}
	return netip.AddrFrom4(*(*[4]byte)(unsafe.Pointer(&row[3])))
}

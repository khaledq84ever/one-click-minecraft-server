package main

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

var user32 = syscall.NewLazyDLL("user32.dll")

// testHelper lets a copy of the test program act on another program's console:
// "close" is a click on X, "ctrlc" is Ctrl+C.
func testHelper() {
	act := os.Getenv("CONSOLE_ACTION")
	if act == "" {
		return
	}
	pid, _ := strconv.Atoi(os.Getenv("CONSOLE_PID"))
	kernel32.NewProc("FreeConsole").Call()
	if r, _, e := kernel32.NewProc("AttachConsole").Call(uintptr(pid)); r == 0 {
		fmt.Println("AttachConsole:", e)
		os.Exit(1)
	}
	if act == "ctrlc" {
		kernel32.NewProc("SetConsoleCtrlHandler").Call(0, 1) // not for ourselves
		if r, _, e := kernel32.NewProc("GenerateConsoleCtrlEvent").Call(0, 0); r == 0 {
			fmt.Println("GenerateConsoleCtrlEvent:", e)
			os.Exit(1)
		}
		os.Exit(0)
	}
	hwnd, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	// With Windows Terminal, the console's own window is hidden and the
	// terminal's window owns it. With the classic console they are the same.
	top, _, _ := user32.NewProc("GetAncestor").Call(hwnd, 3) // GA_ROOTOWNER
	var class [100]uint16
	user32.NewProc("GetClassNameW").Call(top, uintptr(unsafe.Pointer(&class[0])), 100)
	fmt.Printf("console window %x, top window %x, class %s\n", hwnd, top, syscall.UTF16ToString(class[:]))
	if top != 0 {
		hwnd = top
	}
	if r, _, e := user32.NewProc("PostMessageW").Call(hwnd, 0x10, 0, 0); hwnd == 0 || r == 0 { // WM_CLOSE
		fmt.Println("PostMessage:", hwnd, e)
		os.Exit(1)
	}
	os.Exit(0)
}

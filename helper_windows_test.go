package main

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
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
	if r, _, e := user32.NewProc("PostMessageW").Call(hwnd, 0x10, 0, 0); hwnd == 0 || r == 0 { // WM_CLOSE
		fmt.Println("PostMessage:", hwnd, e)
		os.Exit(1)
	}
	os.Exit(0)
}

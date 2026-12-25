package main

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const guardArg = "__guard"

// The guard is a second copy of this program that waits for the first one to
// end. If the first is killed, nobody could tell Minecraft to save, so the
// guard types "stop" into Minecraft's console. Its input is a pipe from the
// tool, which the OS closes at the tool's death; its output is Minecraft's input.
func runGuard() {
	signal.Ignore(os.Interrupt, syscall.SIGHUP)
	io.Copy(io.Discard, os.Stdin)
	io.WriteString(os.Stdout, "\nstop\n") // fails harmlessly when Minecraft has ended
}

func startGuard(minecraftInput *os.File) (stop func(), err error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	g := exec.Command(self, guardArg)
	g.Stdout = minecraftInput
	setProcAttrs(g)
	in, err := g.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := g.Start(); err != nil {
		return nil, err
	}
	return func() { in.Close(); g.Wait() }, nil
}

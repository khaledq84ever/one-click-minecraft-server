// One Click Minecraft Server: download and run the official Minecraft Java server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

var version = "0.3.0-dev"

const usage = `One Click Minecraft Server

Usage: one-click-minecraft-server [command] [options]

Commands:
  start     download what is needed and run the server (default)
  stop      save the world and stop a server running in this folder
  status    show whether the server is running
  doctor    find your public IP and explain if friends can reach it; changes nothing
  version   show this tool's version

Options:
`

type options struct {
	dir        string
	port       int
	ramMB      int
	acceptEULA bool
	hideIP     bool
	noTest     bool
}

func main() {
	// Later Ctrl+C presses are swallowed on purpose: the first one starts a
	// clean save, and a second one must not interrupt it.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "\nCancelled. Nothing is running.")
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "\nERROR:", clean(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	cmd := "start"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	var o options
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.StringVar(&o.dir, "dir", "", "data folder (default: OneClickMinecraft in your home folder)")
	fs.IntVar(&o.port, "port", 0, "server port (default: the saved port, or 25565)")
	fs.IntVar(&o.ramMB, "ram", 0, "server memory in MB (default: chosen for this PC)")
	fs.BoolVar(&o.acceptEULA, "accept-eula", false, "you have read and accept https://aka.ms/MinecraftEULA")
	fs.BoolVar(&o.hideIP, "hide-ip", false, "doctor: hide public addresses, so the output is safe to share")
	fs.BoolVar(&o.noTest, "no-external-test", false, "do not ask mcstatus.io and mcsrvstat.us to test your public address")
	fs.Usage = func() { fmt.Fprint(fs.Output(), usage); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q. Run with --help to see the options", fs.Arg(0))
	}
	if o.port < 0 || o.port > 65535 {
		return fmt.Errorf("port %d is not valid. Use a number from 1 to 65535", o.port)
	}
	if o.ramMB != 0 && o.ramMB < 512 {
		return fmt.Errorf("--ram %d is too small. Use at least 512 (1024 or more is better)", o.ramMB)
	}
	if o.dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("cannot find your home folder: %w. Choose a folder with --dir", err)
		}
		o.dir = filepath.Join(home, "OneClickMinecraft")
	}
	abs, err := filepath.Abs(o.dir)
	if err != nil {
		return err
	}
	o.dir = abs

	switch cmd {
	case "start":
		return cmdStart(ctx, o)
	case "stop":
		return cmdStop(ctx, o)
	case "status":
		return cmdStatus(ctx, o)
	case "doctor":
		return cmdDoctor(ctx, o)
	case "version":
		fmt.Println(version)
		return nil
	case "help":
		fs.SetOutput(os.Stdout)
		fs.Usage()
		return nil
	}
	return fmt.Errorf("unknown command %q. Run with --help to see the commands", cmd)
}

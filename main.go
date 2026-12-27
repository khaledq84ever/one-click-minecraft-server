// One Click Minecraft Server: download and run the official Minecraft Java server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
)

var version = "0.6.0-dev"

const usage = `One Click Minecraft Server

Usage: one-click-minecraft-server [command] [options]

Commands:
  start     download what is needed and run the server (default)
  stop      save the world and stop a server running in this folder
  status    show whether the server is running
  backup    save a copy of the world, also while people play
  restore   bring a backup back; the world you have now is kept
  update    back up the world and install the latest Minecraft version
  doctor    find your public IP and explain if friends can reach it; changes nothing
  remove-firewall-rule
            undo the change in Windows Firewall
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
	openPort   string
	file       string
	noUpdate   bool
	noBackup   bool
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == guardArg {
		runGuard()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == firewallArg {
		os.Exit(report(firewallHelper(os.Args[2:])))
	}
	// Later Ctrl+C presses are swallowed on purpose: the first one starts a
	// clean save, and a second one must not interrupt it.
	ctx, cancel := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	closing := make(chan struct{}) // the window is closing or the PC is shutting down
	var once sync.Once
	go func() {
		for sig := range sigs {
			if sig != os.Interrupt {
				once.Do(func() { close(closing) })
			}
			cancel()
		}
	}()
	code := report(run(ctx, os.Args[1:]))
	if ownConsole() {
		pause(closing)
	}
	os.Exit(code)
}

func report(err error) int {
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "\nCancelled. Nothing is running.")
		return 130
	}
	fmt.Fprintln(os.Stderr, "\nERROR:", clean(err.Error()))
	return 1
}

// pause keeps a double-clicked window open, so its last message can be read.
func pause(closing <-chan struct{}) {
	select {
	case <-closing:
		return
	default:
	}
	fmt.Print("\nPress Enter to close this window.")
	enter := make(chan struct{})
	go func() {
		defer close(enter)
		if _, open := <-consoleInput(); !open {
			// On Windows, Ctrl+C ends the first reader; the console still works.
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
	}()
	select {
	case <-enter:
	case <-closing:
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
	fs.StringVar(&o.openPort, "open-port", "", "yes or no: open the port in the home router and in Windows Firewall (default: ask once)")
	fs.StringVar(&o.file, "file", "", "restore: the backup to use (default: the newest)")
	fs.BoolVar(&o.noUpdate, "no-update-check", false, "do not look for a newer Minecraft version at the start")
	fs.BoolVar(&o.noBackup, "no-auto-backup", false, "do not back up the world once a day while the server runs")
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
	if o.openPort != "" && o.openPort != "yes" && o.openPort != "no" {
		return fmt.Errorf("--open-port must be yes or no, not %q", o.openPort)
	}
	if o.dir == "" {
		home, err := dataHome()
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
	case "backup":
		return cmdBackup(ctx, o)
	case "restore":
		return cmdRestore(ctx, o)
	case "update":
		return cmdUpdate(ctx, o)
	case "remove-firewall-rule":
		return removeFirewallRule(ctx)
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

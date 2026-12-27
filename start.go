package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// state remembers the installed version, so a later launch neither needs the
// network nor upgrades the world silently.
type state struct {
	Minecraft string `json:"minecraft"`
	JavaMajor int    `json:"javaMajor"`
	JarURL    string `json:"jarUrl"`
	JarSHA1   string `json:"jarSha1"`
	JarSize   int64  `json:"jarSize"`
}

func cmdStart(ctx context.Context, o options) error {
	if err := checkDataDir(o.dir); err != nil {
		return err
	}
	serverDir := filepath.Join(o.dir, "server")
	if err := os.MkdirAll(serverDir, 0o755); err != nil {
		return fmt.Errorf("cannot create the data folder: %w. Choose another with --dir", err)
	}
	lock, err := acquireLock(filepath.Join(o.dir, "instance.lock"))
	if errors.Is(err, errLocked) {
		return errors.New("a server is already running from this folder. Use the \"status\" or \"stop\" command")
	} else if err != nil {
		return fmt.Errorf("cannot lock the data folder: %w", err)
	}
	defer lock.Close()

	fmt.Println("One Click Minecraft Server", version)
	fmt.Println("Folder:", o.dir)
	if isAdmin() {
		fmt.Println("WARNING: running as administrator (root). A normal user account is safer for a public server.")
	}
	input := consoleInput()

	if err := ensureEULA(ctx, serverDir, o.acceptEULA, input); err != nil {
		return err
	}
	port, err := choosePort(ctx, serverDir, o.port, input)
	if err != nil {
		return err
	}
	ram := o.ramMB
	total, avail, memErr := memoryMB()
	if ram == 0 {
		if memErr != nil {
			return fmt.Errorf("cannot read this PC's memory: %w. Set it yourself, for example --ram 2048", memErr)
		}
		if ram, err = chooseRAM(total, avail); err != nil {
			return err
		}
	} else if memErr == nil && ram > avail {
		fmt.Printf("WARNING: --ram %d is more than the %d MB free now. The PC may become slow or the server may be killed.\n", ram, avail)
	}

	firstTime := !hasWorld(serverDir)
	tidyBackups(o.dir)
	if !o.noUpdate {
		if err := offerUpdate(ctx, o.dir, serverDir, input, 30*time.Second); err != nil {
			return err
		}
	}
	st, err := ensureServerJar(ctx, o.dir, serverDir)
	if err != nil {
		return err
	}
	java, err := ensureJava(ctx, filepath.Join(o.dir, "java"), st.JavaMajor)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if !o.noTest {
		fmt.Println(outsideNotice)
	}
	allowed, err := askOpenPort(ctx, o, port, input)
	if err != nil {
		return err
	}
	if allowed {
		if err := openFirewall(ctx, java, port); err != nil {
			fmt.Println("WARNING: the firewall was not changed:", clean(err.Error()))
		}
	}
	var firstCommands []string
	if firstTime {
		name, err := askPlayerName(ctx, input, time.Minute)
		if err != nil {
			return err
		}
		if name != "" {
			firstCommands = []string{"whitelist add " + name}
		}
	}
	door := &routerDoor{port: port}
	defer door.close()
	fmt.Printf("Starting Minecraft %s on port %d with %d MB of memory...\n", st.Minecraft, port, ram)
	return superviseServer(ctx, runConfig{
		dataDir: o.dir, serverDir: serverDir, port: port, version: st.Minecraft,
		bin: java,
		args: []string{"-Xms512M", fmt.Sprintf("-Xmx%dM", ram),
			"-Dstdin.encoding=UTF-8", "-Dstdout.encoding=UTF-8", "-Dstderr.encoding=UTF-8",
			"-jar", "server.jar", "nogui"},
		input: input, stopTimeout: 3 * time.Minute, pingTimeout: 30 * time.Second,
		detect: func(ctx context.Context) netReport {
			r := detectNetwork(ctx)
			if allowed {
				r.door = door.open(ctx, r)
			} else {
				r.door = readDoor(ctx, r, port)
			}
			return r
		},
		outsideTest: !o.noTest, autoBackup: !o.noBackup, firstCommands: firstCommands,
	})
}

var playerName = regexp.MustCompile(`^[a-z0-9_]{3,16}$`) // ask gives lower case; Minecraft ignores case

// askPlayerName lets the owner in: new servers have the whitelist on.
func askPlayerName(ctx context.Context, input <-chan string, wait time.Duration) (string, error) {
	fmt.Println("\nOnly players on the whitelist can join.")
	for {
		a, err := askBriefly(ctx, input, "Your Minecraft player name (Enter = skip): ", wait)
		if err != nil || a == "" || playerName.MatchString(a) {
			return a, err
		}
		fmt.Println("A player name has 3 to 16 letters, digits or _.")
	}
}

// consoleInput is shared: only one reader may own the keyboard.
var consoleInput = sync.OnceValue(func() <-chan string {
	ch := make(chan string)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			ch <- sc.Text()
		}
	}()
	return ch
})

// ask returns the typed line, or ok=false when there is no input to read.
func ask(ctx context.Context, input <-chan string, question string) (answer string, ok bool, err error) {
	fmt.Print(question)
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case line, open := <-input:
		if !open {
			fmt.Println()
			select { // Ctrl+C also ends the input on Windows
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
		return strings.ToLower(strings.TrimSpace(line)), open, nil
	}
}

func ensureEULA(ctx context.Context, serverDir string, accepted bool, input <-chan string) error {
	path := filepath.Join(serverDir, "eula.txt")
	props, err := readProps(path)
	if err != nil {
		return err
	}
	if v, _ := props.get("eula"); strings.EqualFold(v, "true") {
		return nil
	}
	if !accepted {
		fmt.Println("\nMinecraft servers need you to accept Mojang's EULA:")
		fmt.Println("  https://aka.ms/MinecraftEULA")
		a, _, err := ask(ctx, input, "Do you accept it? [y/N] ")
		if err != nil {
			return err
		}
		if a != "y" && a != "yes" {
			return errors.New("the EULA was not accepted, so nothing was downloaded. Start again and type y, or use --accept-eula")
		}
	}
	return writeFileAtomic(path, []byte("# Accepted by the user: https://aka.ms/MinecraftEULA\neula=true\n"), 0o644)
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func choosePort(ctx context.Context, serverDir string, wanted int, input <-chan string) (int, error) {
	path := filepath.Join(serverDir, "server.properties")
	props, err := readProps(path)
	if err != nil {
		return 0, err
	}
	saved, _ := props.get("server-port")
	port := wanted
	if port == 0 {
		port = 25565
		if n, err := strconv.Atoi(saved); err == nil && n > 0 && n < 65536 {
			port = n
		}
	}
	if !portFree(port) {
		next := 0
		for p := port + 1; p <= port+100 && p < 65536; p++ {
			if portFree(p) {
				next = p
				break
			}
		}
		if next == 0 {
			return 0, fmt.Errorf("port %d cannot be used. Choose another with --port", port)
		}
		a, ok, err := ask(ctx, input, fmt.Sprintf("Port %d is in use or not allowed. Use port %d instead? [Y/n] ", port, next))
		if err != nil {
			return 0, err
		}
		if !ok || (a != "" && a != "y" && a != "yes") {
			return 0, fmt.Errorf("port %d is in use or not allowed. Port %d is free: start again with --port %d", port, next, next)
		}
		port = next
	}
	if saved != strconv.Itoa(port) {
		// Minecraft fills in every other setting with its own defaults.
		props.set("server-port", strconv.Itoa(port))
		if err := writeFileAtomic(path, props.bytes(), 0o600); err != nil {
			return 0, err
		}
	}
	return port, nil
}

// chooseRAM leaves 1 GB of the free memory for Java's own overhead and the OS.
func chooseRAM(total, avail int) (int, error) {
	ram := min(total/2, avail-1024, 4096)
	if ram < 1024 {
		return 0, fmt.Errorf("not enough free memory: %d MB free of %d MB. Close some programs, or force a size with --ram 1024", avail, total)
	}
	return ram, nil
}

func ensureServerJar(ctx context.Context, dataDir, serverDir string) (state, error) {
	jar := filepath.Join(serverDir, "server.jar")
	st, err := readState(dataDir)
	fresh := errors.Is(err, os.ErrNotExist)
	if fresh {
		if hasWorld(serverDir) {
			return st, fmt.Errorf("this folder has a world but %s is missing, so its Minecraft version is unknown. Restore that file, or use another folder with --dir", filepath.Join(dataDir, "state.json"))
		}
		fmt.Println("Looking up the latest official Minecraft version...")
		if st, err = latestRelease(ctx, fetchJSON); err != nil {
			return st, err
		}
		if err := checkDisk(dataDir, 2048); err != nil {
			return st, err
		}
	} else if err != nil {
		return st, err
	}
	if fileHashMatches(jar, "sha1", st.JarSHA1) != nil {
		if err := download(ctx, "Minecraft "+st.Minecraft, st.JarURL, jar, st.JarSize, "sha1", st.JarSHA1); err != nil {
			return st, err
		}
	}
	if fresh {
		if err := writeState(dataDir, st); err != nil {
			return st, err
		}
	}
	return st, nil
}

func checkDisk(dir string, needMB int) error {
	free, err := diskFreeMB(dir)
	if err == nil && free < needMB {
		return fmt.Errorf("not enough disk space: %d MB free, %d MB needed. Free some space or choose another drive with --dir", free, needMB)
	}
	return nil // if free space cannot be read, the download itself will report a full disk
}

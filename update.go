package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func (st state) valid() bool { return st.Minecraft != "" && st.JarSHA1 != "" && st.JavaMajor > 0 }

// readState returns os.ErrNotExist when nothing is installed yet.
func readState(dataDir string) (st state, err error) {
	path := filepath.Join(dataDir, "state.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	if json.Unmarshal(raw, &st) != nil || !st.valid() {
		return st, fmt.Errorf("%s is damaged, so the world's Minecraft version is unknown. Restore that file from a copy", path)
	}
	return st, nil
}

func writeState(dataDir string, st state) error {
	b, _ := json.MarshalIndent(st, "", "  ")
	return writeFileAtomic(filepath.Join(dataDir, "state.json"), append(b, '\n'), 0o644)
}

// installUpdate always makes a backup first: a newer Minecraft changes the
// world, and the older version cannot open it again.
func installUpdate(ctx context.Context, dataDir, serverDir string, next state) error {
	if hasWorld(serverDir) {
		fmt.Println("Backing up the world first...")
		path, err := writeBackup(dataDir, serverDir, "before-update", ctx.Err)
		if err != nil {
			return fmt.Errorf("not updated, because the backup failed: %w", err)
		}
		fmt.Println("Saved:", path)
	}
	if err := download(ctx, "Minecraft "+next.Minecraft, next.JarURL, filepath.Join(serverDir, "server.jar"), next.JarSize, "sha1", next.JarSHA1); err != nil {
		return err
	}
	// If this fails, the next start sees the wrong jar and loads the old one again.
	return writeState(dataDir, next)
}

func cmdUpdate(ctx context.Context, o options) error {
	return whileStopped(o, func(serverDir string) error {
		now, err := readState(o.dir)
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("nothing is installed yet. Use the \"start\" command")
		} else if err != nil {
			return err
		}
		next, err := latestRelease(ctx, fetchJSON)
		if err != nil {
			return err
		}
		if next.Minecraft == now.Minecraft {
			fmt.Printf("Minecraft %s is already the latest version.\n", now.Minecraft)
			return nil
		}
		if err := installUpdate(ctx, o.dir, serverDir, next); err != nil {
			return err
		}
		fmt.Printf("Updated from Minecraft %s to %s. Start the server to play.\n", now.Minecraft, next.Minecraft)
		return nil
	})
}

// offerUpdate asks at the start when a newer Minecraft is out. No answer means no.
func offerUpdate(ctx context.Context, dataDir, serverDir string, input <-chan string, wait time.Duration) error {
	now, err := readState(dataDir)
	if err != nil {
		return nil // nothing installed, or ensureServerJar explains the damage
	}
	look, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	next, err := latestRelease(look, fetchOnce)
	if err != nil || next.Minecraft == now.Minecraft {
		return ctx.Err() // offline is fine: the installed version still runs
	}
	fmt.Printf("\nMinecraft %s is out. This server has %s, and players need the same version as the server.\n", clean(next.Minecraft), now.Minecraft)
	a, err := askBriefly(ctx, input, "Back up the world and update now? [y/N] ", wait)
	if err != nil {
		return err
	}
	if a != "y" && a != "yes" {
		fmt.Printf("Staying on %s.\n", now.Minecraft)
		return nil
	}
	return installUpdate(ctx, dataDir, serverDir, next)
}

// askBriefly gives "" when nobody answers, so an unattended start goes on.
func askBriefly(ctx context.Context, input <-chan string, question string, wait time.Duration) (string, error) {
	limited, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	a, _, err := ask(limited, input, question)
	if err != nil && ctx.Err() == nil {
		fmt.Println("\nNo answer, so going on.")
		return "", nil
	}
	return a, err
}

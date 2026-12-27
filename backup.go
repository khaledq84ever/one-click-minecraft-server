package main

import (
	"archive/zip"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	keepAuto        = 7 // older automatic backups are deleted, others never
	autoBackupEvery = 24 * time.Hour
)

func backupsDir(dataDir string) string { return filepath.Join(dataDir, "backups") }

// worldDir is the world folder that server.properties names.
func worldDir(serverDir string) (string, error) {
	p, err := readProps(filepath.Join(serverDir, "server.properties"))
	if err != nil {
		return "", err
	}
	name, _ := p.get("level-name")
	if name == "" {
		name = "world"
	}
	if name = filepath.Clean(name); name == "." || !filepath.IsLocal(name) {
		return "", fmt.Errorf("the world name %q in server.properties is not a folder inside %s", name, serverDir)
	}
	return filepath.Join(serverDir, name), nil
}

func hasWorld(serverDir string) bool {
	dir, err := worldDir(serverDir)
	if err != nil {
		return true // unknown: be careful
	}
	_, err = os.Stat(dir)
	return err == nil
}

// listBackups returns the finished backups, oldest first. Names start with the date.
func listBackups(dataDir string) []string {
	found, _ := filepath.Glob(filepath.Join(backupsDir(dataDir), "????-??-??_*.zip"))
	slices.Sort(found)
	return found
}

// writeBackup zips the world and the files that belong to it. check is called
// often; its error ends the work. A half-written backup never gets its real name.
func writeBackup(dataDir, serverDir, kind string, check func() error) (string, error) {
	world, err := worldDir(serverDir)
	if err != nil {
		return "", err
	}
	if world, err = filepath.EvalSymlinks(world); err != nil {
		return "", fmt.Errorf("there is no world to back up: %w", err)
	}
	if _, err := os.Stat(filepath.Join(world, "level.dat")); err != nil {
		return "", fmt.Errorf("the world has no level.dat: %w", err)
	}
	var size int64
	filepath.WalkDir(world, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if i, err := d.Info(); err == nil {
				size += i.Size()
			}
		}
		return nil
	})
	dir := backupsDir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Leave room for the server itself: a full disk can damage the world.
	if err := checkDisk(dir, int(size>>20)+1024); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, time.Now().Format("2006-01-02_15-04-05")+"_"+kind+".zip")
	part := dest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer os.Remove(part) // no-op after a successful rename
	err = zipWorld(f, dataDir, serverDir, world, check)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = check()
	}
	if err == nil {
		err = rename(part, dest)
	}
	if err != nil {
		return "", err
	}
	return dest, nil
}

func zipWorld(w io.Writer, dataDir, serverDir, world string, check func() error) error {
	z := zip.NewWriter(w)
	z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestSpeed) // Minecraft's files are compressed already
	})
	add := func(path, name string) error {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil // optional, or a temporary file that is gone
		} else if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		e, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: st.ModTime()})
		if err != nil {
			return err
		}
		_, err = io.Copy(e, checkedReader{f, check})
		return err
	}
	// state.json holds the Minecraft version, which a restore needs.
	if err := add(filepath.Join(dataDir, "state.json"), "state.json"); err != nil {
		return err
	}
	for _, n := range []string{"server.properties", "whitelist.json", "ops.json", "banned-players.json", "banned-ips.json"} {
		if err := add(filepath.Join(serverDir, n), "server/"+n); err != nil {
			return err
		}
	}
	err := filepath.WalkDir(world, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != world && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || d.Name() == "session.lock" { // the running server holds that one
			return nil
		}
		rel, err := filepath.Rel(world, p)
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("the world contains a link, which cannot be backed up: %s", rel)
		}
		return add(p, "world/"+filepath.ToSlash(rel))
	})
	if err != nil {
		return err
	}
	return z.Close()
}

type checkedReader struct {
	r     io.Reader
	check func() error
}

func (c checkedReader) Read(p []byte) (int, error) {
	if err := c.check(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// tidyBackups deletes unfinished files and the oldest automatic backups. Call it
// only while no backup is being written.
func tidyBackups(dataDir string) {
	parts, _ := filepath.Glob(filepath.Join(backupsDir(dataDir), "*.zip.part"))
	for _, p := range parts {
		os.Remove(p)
	}
	auto := slices.DeleteFunc(listBackups(dataDir), func(p string) bool { return !strings.HasSuffix(p, "_auto.zip") })
	for i := 0; i < len(auto)-keepAuto; i++ {
		os.Remove(auto[i])
	}
}

// backup saves a copy while people play: Minecraft writes everything to disk
// and then leaves the files alone until the copy is done.
func (s *liveServer) backup(kind string) (string, error) {
	if !s.backupMu.TryLock() {
		return "", errors.New("a backup is already running")
	}
	defer s.backupMu.Unlock()
	check := func() error {
		if s.stopping() || s.asked.Load() || s.saving.Load() {
			return errors.New("the server is stopping, so the backup was cancelled")
		}
		return nil
	}
	if !s.ready.Load() {
		return "", errors.New("the server is still starting. Try again when it is running")
	}
	if err := check(); err != nil {
		return "", err
	}
	select { // forget an earlier save
	case <-s.flushed:
	default:
	}
	defer s.send("save-on")
	if err := s.send("save-off\nsave-all flush"); err != nil {
		return "", err
	}
	select {
	case ok := <-s.flushed:
		if !ok {
			return "", errors.New("Minecraft could not save the world. Is the disk full?")
		}
	case <-s.exited:
		return "", check()
	case <-time.After(5 * time.Minute):
		return "", errors.New("Minecraft did not finish saving within 5 minutes")
	}
	path, err := writeBackup(s.cfg.dataDir, s.cfg.serverDir, kind, check)
	if err == nil {
		tidyBackups(s.cfg.dataDir)
	}
	return path, err
}

// autoBackup makes one backup a day while the server runs.
func (s *liveServer) autoBackup(ctx context.Context, look time.Duration) {
	tick := time.NewTicker(look)
	defer tick.Stop()
	var failed time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if all := listBackups(s.cfg.dataDir); len(all) > 0 {
			if st, err := os.Stat(all[len(all)-1]); err == nil && time.Since(st.ModTime()) < autoBackupEvery {
				continue
			}
		}
		if !s.ready.Load() || !failed.IsZero() && time.Since(failed) < 6*time.Hour {
			continue
		}
		path, err := s.backup("auto")
		if ctx.Err() != nil || s.stopping() {
			return
		}
		if err != nil {
			failed = time.Now()
			fmt.Println("\nWARNING: the daily backup failed:", clean(err.Error()))
		} else {
			fmt.Println("\nDaily backup saved:", path)
		}
	}
}

// whileStopped runs f when no server uses this folder, and keeps it that way.
func whileStopped(o options, f func(serverDir string) error) error {
	if _, err := os.Stat(o.dir); err != nil {
		return fmt.Errorf("there is no server in %s", o.dir)
	}
	lock, err := acquireLock(filepath.Join(o.dir, "instance.lock"))
	if errors.Is(err, errLocked) {
		return errors.New("the server is running. Stop it first")
	} else if err != nil {
		return fmt.Errorf("cannot lock the data folder: %w", err)
	}
	defer lock.Close()
	return f(filepath.Join(o.dir, "server"))
}

func cmdBackup(ctx context.Context, o options) error {
	running, err := isRunning(o.dir)
	if err != nil {
		return err
	}
	fmt.Println("Backing up the world...")
	if running {
		type answer struct {
			text string
			err  error
		}
		done := make(chan answer, 1)
		go func() { out, err := callControl(o.dir, "backup"); done <- answer{out, err} }()
		select {
		case <-ctx.Done():
			return errors.New("stopped waiting. The server may still finish the backup")
		case a := <-done:
			if a.err != nil {
				return a.err
			}
			path, ok := strings.CutPrefix(a.text, "ok ")
			if !ok {
				return errors.New(a.text)
			}
			fmt.Println("Saved:", clean(path))
			return nil
		}
	}
	return whileStopped(o, func(serverDir string) error {
		tidyBackups(o.dir)
		path, err := writeBackup(o.dir, serverDir, "manual", ctx.Err)
		if err == nil {
			fmt.Println("Saved:", path)
		}
		return err
	})
}

func cmdRestore(ctx context.Context, o options) error {
	return whileStopped(o, func(serverDir string) error {
		file := o.file
		if file == "" {
			all := listBackups(o.dir)
			if len(all) == 0 {
				return fmt.Errorf("there are no backups in %s", backupsDir(o.dir))
			}
			fmt.Println("Backups:")
			for _, p := range all {
				fmt.Println(" ", filepath.Base(p))
			}
			file = all[len(all)-1]
		} else if !strings.ContainsAny(file, `/\`) {
			file = filepath.Join(backupsDir(o.dir), file)
		}
		st, size, err := inspectBackup(file)
		if err != nil {
			return fmt.Errorf("%s cannot be restored: %w", file, err)
		}
		fmt.Printf("\nThis brings back the world from %s (Minecraft %s).\nThe world you have now is kept in a folder next to it. To choose another backup, use --file NAME.\n", filepath.Base(file), clean(st.Minecraft))
		a, _, err := ask(ctx, consoleInput(), "Restore it? [y/N] ")
		if err != nil {
			return err
		}
		if a != "y" && a != "yes" {
			return errors.New("nothing was changed")
		}
		old, err := restoreBackup(o.dir, serverDir, file, st, size)
		if err != nil {
			return err
		}
		if old != "" {
			fmt.Println("The earlier world is in", old)
		}
		fmt.Println("Restored. Start the server to play.")
		return nil
	})
}

// inspectBackup reads what is in a backup and its unpacked size.
func inspectBackup(file string) (st state, size int64, err error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return st, 0, err
	}
	defer z.Close()
	level := false
	for _, e := range z.File {
		size += int64(e.UncompressedSize64)
		switch e.Name {
		case "world/level.dat":
			level = true
		case "state.json":
			r, err := e.Open()
			if err != nil {
				return st, 0, err
			}
			b, err := io.ReadAll(io.LimitReader(r, 1<<20))
			r.Close()
			if err != nil {
				return st, 0, err
			}
			if err := json.Unmarshal(b, &st); err != nil {
				return st, 0, err
			}
		}
	}
	if !level || !st.valid() {
		return st, 0, errors.New("it is not a backup made by this tool")
	}
	return st, size, nil
}

// restoreBackup unpacks first and swaps last, so a damaged file changes nothing.
func restoreBackup(dataDir, serverDir, file string, st state, size int64) (oldWorld string, err error) {
	world, err := worldDir(serverDir)
	if err != nil {
		return "", err
	}
	if err := checkDisk(dataDir, int(size>>20)+512); err != nil {
		return "", err
	}
	tmp := filepath.Join(dataDir, "restore.tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := extract(file, tmp, size); err != nil {
		return "", fmt.Errorf("cannot unpack the backup, so nothing was changed: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(world), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Lstat(world); err == nil {
		oldWorld = world + "-before-restore-" + time.Now().Format("2006-01-02_15-04-05")
		if err := rename(world, oldWorld); err != nil {
			return "", fmt.Errorf("cannot move the world aside, so nothing was changed: %w", err)
		}
	}
	err = rename(filepath.Join(tmp, "world"), world)
	if err == nil {
		if err = writeState(dataDir, st); err == nil {
			return oldWorld, nil
		}
		os.RemoveAll(world) // the copy; the backup still has it
	}
	if oldWorld != "" {
		if back := rename(oldWorld, world); back != nil {
			return "", fmt.Errorf("the restore failed: %w. Your world is safe in %s", err, oldWorld)
		}
	}
	return "", fmt.Errorf("the restore failed, so your world was put back: %w", err)
}

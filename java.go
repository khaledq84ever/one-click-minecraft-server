package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var adoptiumURL = "https://api.adoptium.net/v3/assets/latest"

type javaPackage struct {
	Name, Link, Checksum string
	Size                 int64
}

type javaChoice struct{ arch, image, note string }

func javaChoices(goos, goarch string) (string, []javaChoice) {
	osName := map[string]string{"darwin": "mac"}[goos]
	if osName == "" {
		osName = goos
	}
	if goos == "linux" {
		if m, _ := filepath.Glob("/lib/ld-musl-*"); len(m) > 0 {
			if g, _ := filepath.Glob("/lib*/ld-linux*"); len(g) == 0 {
				osName = "alpine-linux"
			}
		}
	}
	arch := map[string]string{"amd64": "x64", "arm64": "aarch64"}[goarch]
	if arch == "" {
		arch = goarch
	}
	c := []javaChoice{{arch, "jre", ""}, {arch, "jdk", ""}}
	if goarch == "arm64" && (goos == "windows" || goos == "darwin") {
		c = append(c, javaChoice{"x64", "jre", "No ARM build of this Java exists yet. Using the x64 build, which is slower."})
	}
	return osName, c
}

func findJava(ctx context.Context, major int) (javaPackage, error) {
	osName, choices := javaChoices(runtime.GOOS, runtime.GOARCH)
	for _, c := range choices {
		q := url.Values{"os": {osName}, "architecture": {c.arch}, "image_type": {c.image}}
		var assets []struct{ Binary struct{ Package javaPackage } }
		if err := fetchJSON(ctx, "the Java download list", fmt.Sprintf("%s/%d/hotspot?%s", adoptiumURL, major, q.Encode()), &assets); err != nil {
			return javaPackage{}, err
		}
		if len(assets) > 0 && assets[0].Binary.Package.Link != "" {
			if c.note != "" {
				fmt.Println(c.note)
			}
			return assets[0].Binary.Package, nil
		}
	}
	return javaPackage{}, fmt.Errorf("Minecraft needs Java %d, but Adoptium has no build for %s/%s yet", major, runtime.GOOS, runtime.GOARCH)
}

// ensureJava returns a private Java of the wanted major version. It never uses
// or changes the Java installed on the system.
func ensureJava(ctx context.Context, javaDir string, major int) (string, error) {
	home := filepath.Join(javaDir, fmt.Sprintf("java-%d", major))
	if bin, err := locateJava(home); err == nil && javaWorks(ctx, bin) == nil {
		return bin, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(javaDir, 0o755); err != nil {
		return "", err
	}
	if err := checkDisk(javaDir, 1024); err != nil {
		return "", err
	}
	pkg, err := findJava(ctx, major)
	if err != nil {
		return "", err
	}
	archive := filepath.Join(javaDir, "download.tar.gz")
	if strings.HasSuffix(pkg.Name, ".zip") {
		archive = filepath.Join(javaDir, "download.zip")
	}
	if err := download(ctx, fmt.Sprintf("Java %d", major), pkg.Link, archive, pkg.Size, "sha256", pkg.Checksum); err != nil {
		return "", err
	}
	defer os.Remove(archive)
	tmp := home + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := extract(archive, tmp); err != nil {
		return "", fmt.Errorf("cannot unpack Java: %w", err)
	}
	bin, err := locateJava(tmp)
	if err != nil {
		return "", err
	}
	if err := javaWorks(ctx, bin); err != nil {
		return "", fmt.Errorf("the downloaded Java does not run on this PC: %w. If the folder name has special letters, try a simple one with --dir", err)
	}
	if err := os.RemoveAll(home); err != nil {
		return "", err
	}
	if err := rename(tmp, home); err != nil {
		return "", err
	}
	return locateJava(home)
}

func locateJava(home string) (string, error) {
	name := "java"
	if runtime.GOOS == "windows" {
		name = "java.exe"
	}
	found := ""
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && d.Name() == name && filepath.Base(filepath.Dir(p)) == "bin" {
			found = p
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", errors.New("the Java download has no bin/" + name)
	}
	return found, nil
}

func javaWorks(ctx context.Context, bin string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

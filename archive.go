package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// extractor writes through os.Root, so nothing can land outside the target,
// even through a symlink created by an earlier entry.
type extractor struct {
	root *os.Root
	left int64
}

// extract refuses archives that unpack to more than limit bytes.
func extract(archive, dest string, limit int64) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	x := &extractor{root, limit}
	if strings.HasSuffix(archive, ".zip") {
		return x.zip(archive)
	}
	return x.targz(archive)
}

func safeName(name string) (string, error) {
	n := path.Clean(name)
	if strings.Contains(name, `\`) || !filepath.IsLocal(filepath.FromSlash(n)) {
		return "", fmt.Errorf("unsafe path in archive: %q", name)
	}
	return n, nil
}

func (x *extractor) file(name string, mode os.FileMode, r io.Reader) error {
	if err := x.root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if mode&0o100 != 0 {
		perm = 0o755
	}
	f, err := x.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, x.left+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if x.left -= n; err == nil && x.left < 0 {
		err = errors.New("the archive is too large")
	}
	return err
}

func (x *extractor) targz(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		name, err := safeName(h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = x.root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			err = x.file(name, h.FileInfo().Mode(), tr)
		case tar.TypeSymlink:
			target := path.Join(path.Dir(name), h.Linkname)
			if path.IsAbs(h.Linkname) || !filepath.IsLocal(filepath.FromSlash(target)) {
				return fmt.Errorf("unsafe link in archive: %q -> %q", h.Name, h.Linkname)
			}
			if err = x.root.MkdirAll(path.Dir(name), 0o755); err == nil {
				err = x.root.Symlink(h.Linkname, name)
			}
		case tar.TypeXGlobalHeader:
		default:
			err = fmt.Errorf("unexpected entry type %q in archive: %q", h.Typeflag, h.Name)
		}
		if err != nil {
			return err
		}
	}
}

func (x *extractor) zip(archive string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, e := range z.File {
		name, err := safeName(e.Name)
		if err != nil {
			return err
		}
		mode := e.Mode()
		if mode.IsDir() {
			if err := x.root.MkdirAll(name, 0o755); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() {
			return fmt.Errorf("unexpected entry type in archive: %q", e.Name)
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		err = x.file(name, mode, r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

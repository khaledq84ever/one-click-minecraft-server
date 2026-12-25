package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// writeFileAtomic never leaves a half-written file behind.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op after a successful rename
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	if err == nil {
		err = rename(f.Name(), path)
	}
	return err
}

// rename retries on Windows, where antivirus often holds a new file for a moment.
func rename(from, to string) error {
	err := os.Rename(from, to)
	for i := 0; err != nil && runtime.GOOS == "windows" && !errors.Is(err, os.ErrNotExist) && i < 40; i++ {
		time.Sleep(250 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}

// propsFile edits a .properties file while keeping comments and order.
type propsFile struct{ lines []string }

func readProps(path string) (*propsFile, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &propsFile{}, nil
	} else if err != nil {
		return nil, err
	}
	text := strings.TrimSuffix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if text == "" {
		return &propsFile{}, nil
	}
	return &propsFile{lines: strings.Split(text, "\n")}, nil
}

func (p *propsFile) find(key string) (int, string) {
	for i := len(p.lines) - 1; i >= 0; i-- { // the last value wins, as in Java
		line := strings.TrimSpace(p.lines[i])
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			return i, strings.TrimSpace(v)
		}
	}
	return -1, ""
}

func (p *propsFile) get(key string) (string, bool) {
	i, v := p.find(key)
	return v, i >= 0
}

func (p *propsFile) set(key, value string) {
	if i, _ := p.find(key); i >= 0 {
		p.lines[i] = key + "=" + value
		return
	}
	p.lines = append(p.lines, key+"="+value)
}

func (p *propsFile) bytes() []byte { return []byte(strings.Join(p.lines, "\n") + "\n") }

// clean removes control characters, so text from players or the network cannot
// send escape codes to the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
}

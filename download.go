package main

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	retryDelays  = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}
	stallTimeout = 30 * time.Second
	requireHTTPS = true // only tests turn this off
	httpClient   = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return checkURL(r.URL)
	}}
)

type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

func checkURL(u *url.URL) error {
	if requireHTTPS && u.Scheme != "https" {
		return permanentError{fmt.Errorf("refusing a non-HTTPS address: %s", u.Redacted())}
	}
	return nil
}

func withRetry(ctx context.Context, what string, f func() error) error {
	for i := 0; ; i++ {
		err := f()
		var perm permanentError
		if err == nil || ctx.Err() != nil {
			return errors.Join(ctx.Err(), err)
		}
		if errors.As(err, &perm) || i >= len(retryDelays) {
			return fmt.Errorf("could not download %s: %w. Check the internet connection and start again", what, err)
		}
		fmt.Printf("  %s: %s. Trying again in %s...\n", what, clean(err.Error()), retryDelays[i])
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelays[i]):
		}
	}
}

// openURL gives a body that fails when no data arrives for stallTimeout.
func openURL(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, permanentError{err}
	}
	if err := checkURL(u); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(stallTimeout, func() { cancel(errors.New("the connection stalled")) })
	fail := func(err error) (io.ReadCloser, error) {
		timer.Stop()
		if c := context.Cause(ctx); c != nil {
			err = c
		}
		cancel(nil)
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fail(permanentError{err})
	}
	req.Header.Set("User-Agent", "one-click-minecraft-server/"+version)
	res, err := httpClient.Do(req)
	if err != nil {
		return fail(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		err := fmt.Errorf("%s answered %s", u.Host, res.Status)
		if c := res.StatusCode; c >= 400 && c < 500 && c != 408 && c != 429 {
			err = permanentError{err}
		}
		return fail(err)
	}
	return &stallReader{res.Body, timer, ctx, cancel}, nil
}

type stallReader struct {
	body   io.ReadCloser
	timer  *time.Timer
	ctx    context.Context
	cancel context.CancelCauseFunc
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.body.Read(p)
	if err != nil && err != io.EOF {
		if c := context.Cause(s.ctx); c != nil {
			err = c
		}
	} else if err == nil {
		s.timer.Reset(stallTimeout)
	}
	return n, err
}

func (s *stallReader) Close() error {
	s.timer.Stop()
	s.cancel(nil)
	return s.body.Close()
}

func fetchJSON(ctx context.Context, what, rawURL string, out any) error {
	return withRetry(ctx, what, func() error { return fetchOnce(ctx, what, rawURL, out) })
}

func fetchOnce(ctx context.Context, _, rawURL string, out any) error {
	body, err := openURL(ctx, rawURL)
	if err != nil {
		return err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, 32<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("unexpected answer: %w", err)
	}
	return nil
}

func newHash(algo string) hash.Hash {
	if algo == "sha1" { // the only hash Mojang publishes
		return sha1.New()
	}
	return sha256.New()
}

func fileHashMatches(path, algo, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := newHash(algo)
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, want) {
		return fmt.Errorf("wrong checksum (%s)", got)
	}
	return nil
}

// download writes to dest.part, checks size and hash, then renames.
func download(ctx context.Context, what, rawURL, dest string, size int64, algo, sum string) error {
	if size <= 0 || sum == "" {
		return fmt.Errorf("the download information for %s has no size or checksum", what)
	}
	fmt.Printf("Downloading %s (%d MB)...\n", what, (size+(1<<20)-1)>>20)
	part := dest + ".part"
	defer os.Remove(part)
	return withRetry(ctx, what, func() error {
		body, err := openURL(ctx, rawURL)
		if err != nil {
			return err
		}
		defer body.Close()
		f, err := os.Create(part)
		if err != nil {
			return permanentError{err}
		}
		h := newHash(algo)
		n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, size+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if n != size {
			return fmt.Errorf("wrong file size: got %d bytes, expected %d", n, size)
		}
		if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, sum) {
			return errors.New("the downloaded file does not match its checksum")
		}
		if err := rename(part, dest); err != nil {
			return permanentError{err}
		}
		return nil
	})
}

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// crashError is an end that nobody asked for, after the server had been running.
type crashError struct{ error }

func (e crashError) Unwrap() error { return e.error }

var (
	restartDelays = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}
	crashWindow   = 10 * time.Minute
)

// superviseServer starts Minecraft again after a crash, at most 3 times in 10 minutes.
func superviseServer(ctx context.Context, cfg runConfig) error {
	var crashes []time.Time
	for {
		err := runServer(ctx, cfg)
		var crash crashError
		if !errors.As(err, &crash) || ctx.Err() != nil {
			return err
		}
		now := time.Now()
		for len(crashes) > 0 && now.Sub(crashes[0]) > crashWindow {
			crashes = crashes[1:]
		}
		if len(crashes) == len(restartDelays) {
			return fmt.Errorf("%w\nIt crashed %d times in a short time, so it is not started again", err, len(crashes)+1)
		}
		wait := restartDelays[len(crashes)]
		crashes = append(crashes, now)
		fmt.Printf("\nCRASH: %s\nStarting again in %s. Type stop to cancel.\n", clean(err.Error()), wait)
		if !waitUnlessStopped(ctx, cfg.input, wait) {
			return err
		}
		cfg.firstCommands = nil
	}
}

func waitUnlessStopped(ctx context.Context, input <-chan string, wait time.Duration) bool {
	timer := time.After(wait)
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer:
			return true
		case line, ok := <-input:
			if !ok {
				input = nil
			} else if strings.EqualFold(strings.TrimSpace(line), "stop") {
				return false
			}
		}
	}
}

// crashHint recognizes well-known causes. Lines of a Java error have no
// "[time]" prefix, so chat text cannot imitate them.
func crashHint(line, msg string) string {
	switch {
	case strings.HasPrefix(line, "java.lang.OutOfMemoryError"), strings.HasPrefix(line, "Caused by: java.lang.OutOfMemoryError"),
		strings.HasPrefix(line, "Exception in thread") && strings.Contains(line, "java.lang.OutOfMemoryError"):
		return "Minecraft ran out of memory. Close other programs, or give it more with --ram"
	case strings.HasPrefix(msg, "**** FAILED TO BIND TO PORT"):
		return "Another program uses the port. Choose another with --port"
	case strings.HasPrefix(msg, "A single server tick took"):
		return "Minecraft was frozen. The PC may be too slow or short of memory"
	}
	return ""
}

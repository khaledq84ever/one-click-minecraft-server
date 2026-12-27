package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const (
	mappingName  = "OneClickMinecraft"
	leaseSeconds = 3600 // a crash leaves the port open for an hour at most
)

type settings struct {
	OpenPort string `json:"openPort"` // "yes" or "no", as the user answered
}

// askOpenPort asks once whether this tool may open the way for friends.
func askOpenPort(ctx context.Context, o options, port int, input <-chan string) (bool, error) {
	if o.openPort != "" {
		return o.openPort == "yes", nil
	}
	_, lan, _, _ := localNetwork()
	if !lan.IsPrivate() && runtime.GOOS != "windows" && os.Getenv("OCMS_TEST_LAN") == "" {
		return false, nil // no router, and no firewall that this tool can change
	}
	path := filepath.Join(o.dir, "settings.json")
	var s settings
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &s) == nil && s.OpenPort != "" {
		return s.OpenPort == "yes", nil
	}
	fmt.Printf("\nFriends can only join if TCP port %d is open. May this tool open it?\n", port)
	fmt.Println("  - In your router: only this port, only to this PC, and closed again when the server stops.")
	if runtime.GOOS == "windows" {
		fmt.Println("  - In Windows Firewall: only for this tool's Java. Windows then asks for permission.")
	}
	a, ok, err := ask(ctx, input, "Open it? [Y/n] ")
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil // nobody is there to answer: change nothing, ask next time
	}
	s.OpenPort = "no"
	if a == "" || a == "y" || a == "yes" {
		s.OpenPort = "yes"
	}
	b, _ := json.Marshal(s)
	return s.OpenPort == "yes", writeFileAtomic(path, append(b, '\n'), 0o644)
}

// doorState describes the port in the router.
type doorState struct {
	open  bool
	other string // the device that has the port instead
	text  string
}

func sameClient(f *forward, lan netip.Addr, port int) bool {
	a, err := netip.ParseAddr(f.Client)
	return err == nil && a == lan && f.Port == port
}

func hasRouter(r netReport) bool {
	return r.lan.IsPrivate() && !r.wsl && (r.kind == kindNAT || r.kind == kindUnknown)
}

// readDoor only looks.
func readDoor(ctx context.Context, r netReport, port int) doorState {
	if !hasRouter(r) || r.igd.control == "" {
		return doorState{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	f, err := r.igd.lookup(ctx, port)
	switch {
	case err != nil:
		return doorState{}
	case f == nil:
		return doorState{text: fmt.Sprintf("port %d is not open", port)}
	case sameClient(f, r.lan, port):
		return doorState{open: true, text: fmt.Sprintf("port %d is open for this PC", port)}
	}
	return doorState{other: f.Client, text: fmt.Sprintf("port %d belongs to another device, %s", port, f.Client)}
}

// routerDoor opens the port in the router, keeps it open, and closes it again.
type routerDoor struct {
	port   int
	mu     sync.Mutex // open and close never overlap
	renew  func(context.Context) error
	undo   func(context.Context) error
	stop   context.CancelFunc
	closed bool
	opened doorState // the result, once it worked
}

func (d *routerDoor) open(ctx context.Context, r netReport) doorState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || !hasRouter(r) {
		return doorState{}
	}
	if d.opened.open {
		return d.opened // Minecraft was restarted after a crash
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	how := "UPnP"
	st, err := doorState{}, errors.New("the router did not answer (UPnP may be off)")
	if r.igd.control != "" {
		st, err = d.openUPnP(ctx, r.igd, r.lan)
	}
	if err != nil && st.other == "" {
		if gw := gatewayFor(r.lan); gw.IsValid() {
			if name, perr := d.openPMP(ctx, gw, r.lan); perr == nil {
				how, err = name, nil
			}
		}
	}
	if err != nil {
		if st.text == "" {
			st.text = "the port was not opened: " + err.Error()
		}
		return st
	}
	st.open = true
	if st.text == "" {
		st.text = fmt.Sprintf("port %d opened (%s); it closes when the server stops", d.port, how)
	}
	if d.renew != nil {
		var rctx context.Context
		rctx, d.stop = context.WithCancel(context.Background())
		go keepOpen(rctx, d.renew, leaseSeconds*time.Second/2)
	}
	d.opened = st
	return st
}

func keepOpen(ctx context.Context, renew func(context.Context) error, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := renew(ctx); err != nil && ctx.Err() == nil {
			fmt.Println("\nWARNING: the router did not keep the port open:", clean(err.Error()))
		}
	}
}

func (d *routerDoor) openUPnP(ctx context.Context, g igd, lan netip.Addr) (doorState, error) {
	check := func(ctx context.Context) (mine bool, st doorState, err error) {
		f, err := g.lookup(ctx, d.port)
		if err != nil || f == nil {
			return false, st, nil // some routers cannot look up; adding still reports a conflict
		}
		if !sameClient(f, lan, d.port) {
			st = doorState{other: f.Client, text: fmt.Sprintf("port %d belongs to another device, %s. It was not changed", d.port, f.Client)}
			return false, st, errConflict
		}
		return true, st, nil
	}
	mine, st, err := check(ctx)
	if err != nil {
		return st, err
	}
	if mine {
		if f, err := g.lookup(ctx, d.port); err != nil || f == nil || f.Desc != mappingName {
			// The user forwarded this port by hand. Leave it alone, also at the end.
			return doorState{text: fmt.Sprintf("port %d was already open for this PC", d.port)}, nil
		}
	}
	lease := leaseSeconds
	add := func(ctx context.Context) error {
		err := g.add(ctx, d.port, lan, lease)
		if errors.Is(err, errOnlyPermanent) && lease != 0 {
			lease = 0
			err = g.add(ctx, d.port, lan, 0)
		}
		return err
	}
	remove := func(ctx context.Context) error {
		if f, err := g.lookup(ctx, d.port); err == nil && (f == nil || !sameClient(f, lan, d.port)) {
			return nil // gone, or someone else's now
		}
		return g.remove(ctx, d.port)
	}
	d.undo = remove // set first: a request can succeed although its answer got lost
	if err := add(ctx); err != nil {
		var refused upnpError
		if errors.As(err, &refused) {
			d.undo = nil
		}
		return doorState{}, err
	}
	// Some routers say yes and keep the old owner.
	if _, st, err := check(ctx); err != nil {
		d.undo = nil
		return st, err
	}
	d.renew = func(ctx context.Context) error {
		if _, _, err := check(ctx); err != nil {
			return err
		}
		return add(ctx)
	}
	return doorState{}, nil
}

func (d *routerDoor) openPMP(ctx context.Context, gw, lan netip.Addr) (string, error) {
	m, err := newPMP(gw, lan, d.port)
	if err != nil {
		return "", err
	}
	if err := m.request(ctx, leaseSeconds); err != nil {
		return "", err
	}
	d.renew = func(ctx context.Context) error { return m.request(ctx, leaseSeconds) }
	d.undo = func(ctx context.Context) error { return m.request(ctx, 0) }
	return m.name(), nil
}

// close removes only what open added.
func (d *routerDoor) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.stop != nil {
		d.stop()
	}
	if d.undo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.undo(ctx); err != nil {
		fmt.Printf("WARNING: port %d may still be open in the router: %s\n", d.port, clean(err.Error()))
	} else {
		fmt.Printf("Port %d is closed in the router again.\n", d.port)
	}
	d.undo = nil
}

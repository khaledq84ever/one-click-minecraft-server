package main

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// cmdDoctor explains the connection. It changes nothing on the PC or router.
func cmdDoctor(ctx context.Context, o options) error {
	port := o.port
	if port == 0 {
		port = 25565
		if p, err := readProps(filepath.Join(o.dir, "server", "server.properties")); err == nil {
			v, _ := p.get("server-port")
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
				port = n
			}
		}
	}
	fmt.Println("Checking the connection (up to 15 seconds)...")
	r := detectNetwork(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	r.door = readDoor(ctx, r, port)
	r.firewall = firewallText(ctx, o.dir, port)
	server := "no server is running, so the internet test was skipped"
	if p, err := pingServer(fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second); err == nil {
		server = "Minecraft " + clean(p.Version.Name) + " answers on this PC"
		if !o.noTest {
			fmt.Println(outsideNotice)
			fmt.Println("Testing (seconds, or about a minute if a recent answer must expire first)...")
			r = testReport(ctx, r, port, p, time.Now().Add(-5*time.Second))
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	} else if !portFree(port) {
		server = "the port is in use, but not by a Minecraft server that answers"
	}
	printDoctor(os.Stdout, r, port, server, o.hideIP)
	return nil
}

func printDoctor(w io.Writer, r netReport, port int, server string, hide bool) {
	show := func(a netip.Addr) string {
		switch {
		case !a.IsValid():
			return "unknown"
		case hide && isPublic(a):
			return "(hidden)"
		}
		return a.String()
	}
	list := func(as []netip.Addr) string {
		if len(as) == 0 {
			return "not found"
		}
		var s []string
		for _, a := range as {
			s = append(s, show(a))
		}
		return strings.Join(s, " and ")
	}
	friends := r.friends(port)
	if hide && r.public.IsValid() {
		friends = strings.ReplaceAll(friends, r.public.String(), "(hidden)")
	}
	adapter := ""
	if r.lanIface != "" {
		adapter = "  (" + clean(r.lanIface) + ")"
	}
	advice := r.advice(port)
	if hide && isPublic(r.lan) {
		advice = strings.ReplaceAll(advice, r.lan.String(), "(hidden)")
	}
	fmt.Fprintf(w, "\n  Server port:      %d, %s\n", port, server)
	fmt.Fprintf(w, "  This PC:          %s%s\n", show(r.lan), adapter)
	fmt.Fprintf(w, "  Public IPv4:      %s\n", list(r.public4))
	fmt.Fprintf(w, "  Public IPv6:      %s\n", list(r.public6))
	if r.router.IsValid() {
		fmt.Fprintf(w, "  Router:           %s, its internet address is %s\n", show(r.router), show(r.wan))
	} else if r.kind != kindDirect {
		fmt.Fprintln(w, "  Router:           did not answer (UPnP may be off)")
	}
	if r.door.text != "" {
		fmt.Fprintf(w, "  Router port:      %s\n", clean(r.door.text))
	}
	fmt.Fprintf(w, "  Firewall:         %s\n", r.firewall)
	fmt.Fprintf(w, "  Connection type:  %s\n", r.kind)
	fmt.Fprintf(w, "  Friends join:     %s\n", friends)
	if r.ipv6.IsValid() {
		a := joinAddress(r.ipv6, port)
		if hide {
			a = "(hidden)"
		}
		fmt.Fprintf(w, "  Friends on IPv6:  %s   %s\n", a, r.test6)
	}
	fmt.Fprintf(w, "\n  What to do: %s\n", advice)
}

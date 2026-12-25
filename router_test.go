//go:build router

// Test with miniupnpd, the program inside many home routers. See scripts/routertest.sh.
package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"testing"
)

func fromInternet() bool {
	out, _ := exec.Command("ip", "netns", "exec", "internet", "bash", "-c", "exec 3<>/dev/tcp/9.9.9.1/25570; timeout 2 cat <&3").Output()
	return strings.Contains(string(out), "hello from the PC")
}

func TestRealRouter(t *testing.T) {
	l, err := net.Listen("tcp", ":25570")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "hello from the PC\n")
			c.Close()
		}
	}()
	ctx := context.Background()
	lan := netip.MustParseAddr("192.168.77.2")
	g, wan, ok := findIGD(ctx, lan)
	if !ok || wan.String() != "9.9.9.1" {
		t.Fatal("router not found by UPnP: ", wan)
	}
	if gw := gatewayFor(lan); gw.String() != "192.168.77.1" {
		t.Fatal("gateway: ", gw)
	}
	if a, err := natpmpExternal(ctx, gatewayFor(lan)); err != nil || a != wan {
		t.Fatal("NAT-PMP address: ", a, err)
	}
	if fromInternet() {
		t.Fatal("the port is open before the test")
	}
	r := netReport{netFacts: netFacts{lan: lan, igd: g, router: g.host, wan: wan}, kind: kindNAT}
	noUPnP := r
	noUPnP.igd = igd{}
	for name, r := range map[string]netReport{"UPnP": r, "no UPnP": noUPnP} {
		d := &routerDoor{port: 25570}
		st := d.open(ctx, r)
		t.Logf("%s: %+v", name, st)
		if !st.open || !fromInternet() {
			t.Fatal(name, ": a friend on the internet cannot connect")
		}
		if err := d.renew(ctx); err != nil || !fromInternet() {
			t.Fatal(name, ": renewing: ", err)
		}
		d.close()
		if fromInternet() {
			t.Fatal(name, ": still open after close")
		}
	}
	m, _ := newPMP(gatewayFor(lan), lan, 25570)
	m.legacy = true
	if err := m.request(ctx, 600); err != nil || !fromInternet() {
		t.Fatal("NAT-PMP: ", err)
	}
	if err := m.request(ctx, 0); err != nil || fromInternet() {
		t.Fatal("NAT-PMP close: ", err)
	}
	if err := g.add(ctx, 25570, netip.MustParseAddr("192.168.77.3"), 600); err != nil {
		t.Fatal(err)
	}
	d := &routerDoor{port: 25570}
	st := d.open(ctx, r)
	d.close()
	if f, err := g.lookup(ctx, 25570); st.open || st.other != "192.168.77.3" || err != nil || f == nil || f.Client != "192.168.77.3" {
		t.Fatalf("another device's port was touched: %+v %+v %v", st, f, err)
	}
	t.Log("ok: another device keeps its port")
}

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func addrs(s ...string) (out []netip.Addr) {
	for _, x := range s {
		out = append(out, netip.MustParseAddr(x))
	}
	return
}

func TestClassify(t *testing.T) {
	ip := func(s string) netip.Addr {
		if s == "" {
			return netip.Addr{}
		}
		return netip.MustParseAddr(s)
	}
	for _, c := range []struct {
		name, lan, wan string
		public         []netip.Addr
		vpn            bool
		want           linkKind
	}{
		{"vps", "8.8.8.8", "", addrs("8.8.8.8"), false, kindDirect},
		{"home", "192.168.1.5", "8.8.8.8", addrs("8.8.8.8"), false, kindNAT},
		{"cgnat wan", "192.168.1.5", "100.70.1.1", addrs("8.8.8.8"), false, kindCGNAT},
		{"cgnat on this PC", "100.70.1.1", "", addrs("8.8.8.8"), false, kindCGNAT},
		{"other public wan", "192.168.1.5", "9.9.9.9", addrs("8.8.8.8"), false, kindCGNAT},
		{"double nat", "192.168.1.5", "10.0.0.2", addrs("8.8.8.8"), false, kindDouble},
		{"no upnp", "192.168.1.5", "", addrs("8.8.8.8"), false, kindUnknown},
		{"services differ", "192.168.1.5", "", addrs("8.8.8.8", "9.9.9.9"), false, kindUnknown},
		{"vpn", "10.8.0.2", "", addrs("8.8.8.8"), true, kindVPN},
		{"offline", "192.168.1.5", "8.8.8.8", nil, false, kindOffline},
		{"no network", "", "", nil, false, kindOffline},
	} {
		f := netFacts{lan: ip(c.lan), wan: ip(c.wan), public4: c.public, vpn: c.vpn}
		if f.lan.IsValid() {
			f.local = []netip.Addr{f.lan}
		}
		r := classify(f)
		if r.kind != c.want {
			t.Errorf("%s: got %q, want %q", c.name, r.kind, c.want)
		}
		if strings.Contains(r.screen(25570), "OK") || strings.Contains(r.screen(25570), "tested from the internet: ") {
			t.Errorf("%s: claims OK without an outside test", c.name)
		}
		shown := strings.Contains(r.friends(25570), "8.8.8.8:25570")
		if want := c.want == kindDirect || c.want == kindNAT || c.name == "no upnp"; shown != want {
			t.Errorf("%s: address shown = %v: %s", c.name, shown, r.friends(25570))
		}
	}
	v6 := addrs("2606:4700::1")
	if r := classify(netFacts{local: v6, public6: v6}); r.ipv6 != v6[0] {
		t.Error("IPv6 on this PC not found")
	}
	if r := classify(netFacts{public6: v6}); r.ipv6.IsValid() {
		t.Error("IPv6 that is not on this PC must not be offered")
	}
}

func TestIsPublic(t *testing.T) {
	for s, want := range map[string]bool{"8.8.8.8": true, "2606:4700::1": true, "10.0.0.1": false, "172.20.0.1": false,
		"192.168.0.1": false, "100.64.0.1": false, "100.128.0.1": true, "127.0.0.1": false, "169.254.1.1": false,
		"0.0.0.0": false, "203.0.113.10": false, "224.0.0.1": false, "fe80::1": false, "fd00::1": false, "::1": false} {
		if isPublic(netip.MustParseAddr(s)) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
	if isPublic(netip.Addr{}) {
		t.Error("the zero address is not public")
	}
}

func TestJoinAddress(t *testing.T) {
	for _, c := range []struct {
		a    string
		port int
		want string
	}{{"8.8.8.8", 25565, "8.8.8.8"}, {"8.8.8.8", 25570, "8.8.8.8:25570"},
		{"2606:4700::1", 25565, "[2606:4700::1]"}, {"2606:4700::1", 25570, "[2606:4700::1]:25570"}} {
		if got := joinAddress(netip.MustParseAddr(c.a), c.port); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
}

func TestPublicIPs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a", "/a2":
			io.WriteString(w, "8.8.8.8\n")
		case "/b":
			io.WriteString(w, "9.9.9.9")
		case "/private":
			io.WriteString(w, "192.168.1.1")
		case "/v6":
			io.WriteString(w, "2606:4700::1")
		case "/html":
			io.WriteString(w, "<html>please log in to the Wi-Fi</html>")
		case "/portal":
			http.Redirect(w, r, "/a", http.StatusFound)
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	for _, c := range []struct{ a, b, want string }{
		{"/a", "/a2", "[8.8.8.8]"}, {"/a", "/b", "[8.8.8.8 9.9.9.9]"}, {"/a", "/down", "[8.8.8.8]"}, {"/down", "/html", "[]"},
		{"/private", "/v6", "[]"}, {"/portal", "/html", "[]"}} {
		if got := fmt.Sprint(publicIPs(context.Background(), "tcp4", []string{srv.URL + c.a, srv.URL + c.b})); got != c.want {
			t.Errorf("%s %s: got %s, want %s", c.a, c.b, got, c.want)
		}
	}
}

// fakeRouter answers SSDP and SOAP on 127.0.0.1.
func fakeRouter(t *testing.T, wan, location string) {
	const svc = "urn:schemas-upnp-org:service:WANIPConnection:1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desc.xml":
			fmt.Fprintf(w, `<?xml version="1.0" encoding="ISO-8859-1"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device><serviceList><service><serviceType>urn:x:Layer3Forwarding:1</serviceType><controlURL>/no</controlURL></service></serviceList><deviceList><device><deviceList><device><serviceList><service><serviceType>%s</serviceType><controlURL>/ctl</controlURL></service></serviceList></device></deviceList></device></deviceList></device></root>`, svc)
		case "/ctl":
			if r.Method != "POST" || r.Header.Get("SOAPAction") != `"`+svc+`#GetExternalIPAddress"` {
				t.Errorf("unexpected router request: %s %s", r.Method, r.Header.Get("SOAPAction"))
			}
			if wan == "error" {
				w.WriteHeader(500)
				return
			}
			fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="%s"><NewExternalIPAddress>%s</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`, svc, wan)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if location == "" {
		location = srv.URL + "/desc.xml"
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			_, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			c.WriteTo([]byte("garbage"), from)
			fmt.Fprintf(packetTo{c, from}, "HTTP/1.1 200 OK\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\nLOCATION: %s\r\n\r\n", location)
		}
	}()
	oldAddr, oldWait := ssdpAddr, ssdpWait
	ssdpAddr, ssdpWait = c.LocalAddr().String(), 200*time.Millisecond
	t.Cleanup(func() { ssdpAddr, ssdpWait = oldAddr, oldWait })
}

type packetTo struct {
	c  net.PacketConn
	to net.Addr
}

func (p packetTo) Write(b []byte) (int, error) { return p.c.WriteTo(b, p.to) }

func TestRouterWAN(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	for _, c := range []struct{ name, wan, location, want string }{
		{"public", "8.8.8.8", "", "8.8.8.8"}, {"cgnat", "100.64.3.4", "", "100.64.3.4"}, {"no link", "0.0.0.0", "", ""},
		{"empty", "", "", ""}, {"soap error", "error", "", ""},
		{"points to another host", "8.8.8.8", "http://192.168.77.1/desc.xml", ""}} {
		t.Run(c.name, func(t *testing.T) {
			fakeRouter(t, c.wan, c.location)
			router, wan := routerWAN(context.Background(), lo)
			if c.want == "" {
				if wan.IsValid() {
					t.Fatalf("got %s", wan)
				}
			} else if wan.String() != c.want || router != lo {
				t.Fatalf("got %s from %s", wan, router)
			}
		})
	}
	u, _ := url.Parse("http://8.8.8.8/x")
	if sameLocalDevice(u, netip.MustParseAddr("8.8.8.8")) {
		t.Error("a public host is not a home router")
	}
}

func TestDoctorHidesPublicIPs(t *testing.T) {
	v6 := "2606:4700::1"
	for _, f := range []netFacts{
		{lan: addrs("8.8.8.8")[0], local: addrs("8.8.8.8", v6), public4: addrs("8.8.8.8"), public6: addrs(v6)},
		{lan: addrs("192.168.1.5")[0], router: addrs("192.168.1.1")[0], wan: addrs("8.8.8.8")[0], public4: addrs("8.8.8.8")},
		{lan: addrs("192.168.1.5")[0], public4: addrs("8.8.8.8", "9.9.9.9")}} {
		var b bytes.Buffer
		printDoctor(&b, classify(f), 25570, "x", true)
		for _, secret := range []string{"8.8.8.8", "9.9.9.9", v6} {
			if strings.Contains(b.String(), secret) {
				t.Errorf("leaks %s:\n%s", secret, b.String())
			}
		}
	}
}

func TestWatchPublicIP(t *testing.T) {
	hits := make(chan struct{}, 10000)
	var out bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "9.9.9.9")
		hits <- struct{}{}
	}))
	defer srv.Close()
	defer func(s []string) { ipv4Services = s }(ipv4Services)
	ipv4Services = []string{srv.URL}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPublicIP(ctx, &out, netip.MustParseAddr("8.8.8.8"), 25565, 5*time.Millisecond)
	}()
	for range 3 {
		<-hits
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("does not stop with the server")
	}
	if n := strings.Count(out.String(), "The new address for friends is 9.9.9.9 (NOT TESTED"); n != 1 {
		t.Fatalf("announced %d times, want once: %s", n, out.String())
	}
}

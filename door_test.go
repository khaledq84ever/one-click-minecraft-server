package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	me    = "192.168.1.5"
	other = "192.168.1.9"
)

// memoryRouter is a UPnP router that remembers one port.
type memoryRouter struct {
	mu    sync.Mutex
	entry *forward
	lease string
	mode  string // "", "refuse", "conflict", "permanent", "liar", "no lookup"
	adds  int
	igd   igd
}

func newMemoryRouter(t *testing.T, mode string, entry *forward) *memoryRouter {
	m := &memoryRouter{mode: mode, entry: entry}
	fault := func(w http.ResponseWriter, code int) {
		w.WriteHeader(500)
		fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultcode>s:Client</faultcode><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>%d</errorCode></UPnPError></detail></s:Fault></s:Body></s:Envelope>`, code)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		arg := func(name string) string {
			if x := regexp.MustCompile("<" + name + ">(.*?)</" + name + ">").FindSubmatch(b); x != nil {
				return string(x[1])
			}
			return ""
		}
		if arg("NewExternalPort") != "25570" || arg("NewProtocol") != "TCP" {
			t.Errorf("wrong request: %s", b)
		}
		_, action, _ := strings.Cut(strings.Trim(r.Header.Get("SOAPAction"), `"`), "#")
		switch action {
		case "GetSpecificPortMappingEntry":
			if m.mode == "no lookup" {
				fault(w, 401)
			} else if m.entry == nil {
				fault(w, 714)
			} else {
				fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetSpecificPortMappingEntryResponse xmlns:u="x"><NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewPortMappingDescription>%s</NewPortMappingDescription></u:GetSpecificPortMappingEntryResponse></s:Body></s:Envelope>`, m.entry.Port, m.entry.Client, m.entry.Desc)
			}
		case "AddPortMapping":
			m.adds++
			switch {
			case m.mode == "refuse":
				fault(w, 606)
				return
			case m.mode == "conflict":
				fault(w, 718)
				return
			case m.mode == "permanent" && arg("NewLeaseDuration") != "0":
				fault(w, 725)
				return
			case m.mode == "liar":
				m.entry = &forward{Client: other, Port: 25570, Desc: "x"}
				return
			}
			m.lease = arg("NewLeaseDuration")
			m.entry = &forward{Client: arg("NewInternalClient"), Port: 25570, Desc: arg("NewPortMappingDescription")}
		case "DeletePortMapping":
			m.entry = nil
		default:
			t.Errorf("unexpected action %s", action)
		}
	}))
	t.Cleanup(srv.Close)
	m.igd = igd{netip.MustParseAddr("192.168.1.1"), srv.URL, "urn:schemas-upnp-org:service:WANIPConnection:1"}
	return m
}

func homeReport(g igd) netReport {
	return netReport{netFacts: netFacts{lan: netip.MustParseAddr(me), igd: g, public4: addrs("8.8.8.8")}, public: addrs("8.8.8.8")[0], kind: kindNAT}
}

func TestRouterDoor(t *testing.T) {
	for _, c := range []struct {
		name, mode string
		before     *forward
		open       bool
		text       string
		adds       int
		lease      string
		keep       bool // the entry must survive close
	}{
		{"free port", "", nil, true, "opened (UPnP)", 1, "3600", false},
		{"left over from a crash", "", &forward{me, 25570, mappingName}, true, "opened", 1, "3600", false},
		{"opened by hand", "", &forward{me, 25570, "my own rule"}, true, "already open", 0, "", true},
		{"another device", "", &forward{other, 25570, "xbox"}, false, "another device, " + other, 0, "", true},
		{"same PC, other port", "", &forward{me, 80, "web"}, false, "another device", 0, "", true},
		{"only permanent", "permanent", nil, true, "opened", 2, "0", false},
		{"refused", "refuse", nil, false, "does not allow", 1, "", false},
		{"conflict on add", "conflict", nil, false, "something else", 1, "", false},
		{"says yes, does no", "liar", nil, false, "another device", 1, "", true},
		{"cannot look up", "no lookup", nil, true, "opened", 1, "3600", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newMemoryRouter(t, c.mode, c.before)
			d := &routerDoor{port: 25570}
			st := d.open(context.Background(), homeReport(m.igd))
			if st.open != c.open || !strings.Contains(st.text, c.text) || m.adds != c.adds || m.lease != c.lease {
				t.Errorf("got %+v, %d adds, lease %q", st, m.adds, m.lease)
			}
			d.close()
			if (m.entry != nil) != c.keep {
				t.Errorf("after close: %+v", m.entry)
			}
			if again := d.open(context.Background(), homeReport(m.igd)); again.open || m.adds != c.adds {
				t.Error("opened after close")
			}
		})
	}
}

func TestDoorDoesNotTakeOver(t *testing.T) {
	m := newMemoryRouter(t, "", nil)
	d := &routerDoor{port: 25570}
	d.open(context.Background(), homeReport(m.igd))
	m.mu.Lock()
	m.entry = &forward{other, 25570, "xbox"} // the user gave the port to another device
	m.mu.Unlock()
	if err := d.renew(context.Background()); err == nil {
		t.Error("renewing must not take the port back")
	}
	d.close()
	if m.entry == nil || m.entry.Client != other || m.adds != 1 {
		t.Errorf("changed another device's port: %+v", m.entry)
	}
}

func TestDoorOnlyBehindRouter(t *testing.T) {
	m := newMemoryRouter(t, "", nil)
	for _, k := range []linkKind{kindDirect, kindCGNAT, kindDouble, kindVPN, kindOffline} {
		r := homeReport(m.igd)
		r.kind = k
		if st := (&routerDoor{port: 25570}).open(context.Background(), r); st != (doorState{}) || m.adds != 0 {
			t.Errorf("%s: %+v", k, st)
		}
	}
	if st := readDoor(context.Background(), homeReport(m.igd), 25570); st.open || m.adds != 0 {
		t.Error("looking must not change anything")
	}
}

func TestKeepOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := make(chan struct{}, 1000)
	done := make(chan struct{})
	go func() {
		defer close(done)
		keepOpen(ctx, func(context.Context) error { n <- struct{}{}; return nil }, time.Millisecond)
	}()
	<-n
	<-n
	cancel()
	<-done
}

// pmpRouter speaks PCP or only NAT-PMP on 127.0.0.1.
func pmpRouter(t *testing.T, mode string) (lifetimes func() string) {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	old := pmpPort
	pmpPort = uint16(c.LocalAddr().(*net.UDPAddr).Port)
	var mu sync.Mutex
	var seen []uint32
	note := func(b []byte) { mu.Lock(); seen = append(seen, binary.BigEndian.Uint32(b)); mu.Unlock() }
	done := make(chan struct{})
	t.Cleanup(func() { c.Close(); <-done; pmpPort = old })
	go func() {
		defer close(done)
		buf := make([]byte, 1100)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			ext := uint16(25570)
			if mode == "other port" {
				ext = 40000
			}
			switch {
			case q[0] == 2 && strings.HasPrefix(mode, "legacy"):
				c.WriteTo([]byte{0, 0x81, 0, 1, 0, 0, 0, 0}, from)
			case q[0] == 2:
				if q[1] != 1 || n < 60 || q[36] != 6 || binary.BigEndian.Uint16(q[40:]) != 25570 {
					t.Errorf("bad PCP request % x", q)
				}
				a := make([]byte, 60)
				a[0], a[1] = 2, 0x81
				if mode == "refuse" {
					a[3] = 2
				}
				copy(a[4:8], q[4:8])
				copy(a[24:], q[24:60])
				binary.BigEndian.PutUint16(a[42:], ext)
				wrong := append([]byte(nil), a...)
				wrong[24] ^= 1
				note(q[4:])
				c.WriteTo(wrong, from) // someone else's nonce must be ignored
				c.WriteTo(a, from)
			case q[1] == 0:
				c.WriteTo([]byte{0, 128, 0, 0, 0, 0, 0, 1, 100, 64, 0, 9}, from)
			case q[1] == 2:
				a := []byte{0, 130, 0, 0, 0, 0, 0, 1}
				a = append(a, q[4:6]...)
				a = binary.BigEndian.AppendUint16(a, ext)
				note(q[8:])
				c.WriteTo(append(a, q[8:12]...), from)
			}
		}
	}()
	return func() string { mu.Lock(); defer mu.Unlock(); return fmt.Sprint(seen) }
}

func TestPMP(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	for _, c := range []struct{ mode, name, wantErr, lifetimes string }{
		{"pcp", "PCP", "", "[3600 0]"}, {"legacy", "NAT-PMP", "", "[3600 0]"},
		{"refuse", "PCP", "result 2", "[3600]"}, {"other port", "PCP", "instead of", "[3600 0]"}} {
		t.Run(c.mode, func(t *testing.T) {
			lifetimes := pmpRouter(t, c.mode)
			m, _ := newPMP(lo, lo, 25570)
			err := m.request(context.Background(), 3600)
			if (err == nil) != (c.wantErr == "") || err != nil && !strings.Contains(err.Error(), c.wantErr) || m.name() != c.name {
				t.Fatal(m.name(), err)
			}
			if err == nil {
				if err := m.request(context.Background(), 0); err != nil {
					t.Fatal(err)
				}
			}
			if got := lifetimes(); got != c.lifetimes {
				t.Errorf("lifetimes %s, want %s", got, c.lifetimes)
			}
		})
	}
	pmpRouter(t, "legacy")
	if a, err := natpmpExternal(context.Background(), lo); err != nil || a.String() != "100.64.0.9" {
		t.Error(a, err)
	}
}

func TestAskOpenPort(t *testing.T) {
	if _, lan, _, _ := localNetwork(); !lan.IsPrivate() {
		t.Setenv("OCMS_TEST_LAN", "1") // this machine has no router; see askOpenPort
	}
	line := func(s ...string) <-chan string {
		c := make(chan string, 1)
		for _, x := range s {
			c <- x
		}
		close(c)
		return c
	}
	ctx := context.Background()
	for _, c := range []struct {
		in   <-chan string
		want bool
		save string
	}{{line("y"), true, "yes"}, {line(""), true, "yes"}, {line("n"), false, "no"}, {line("what"), false, "no"}, {line(), false, ""}} {
		dir := t.TempDir()
		got, err := askOpenPort(ctx, options{dir: dir}, 25570, c.in)
		if err != nil || got != c.want {
			t.Fatal(got, err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
		if (c.save != "") != strings.Contains(string(b), `"`+c.save+`"`) || c.save == "" && len(b) > 0 {
			t.Errorf("saved %q, want %q", b, c.save)
		}
		if c.save != "" {
			if again, err := askOpenPort(ctx, options{dir: dir}, 25570, line()); again != c.want || err != nil {
				t.Error("the answer was not remembered")
			}
		}
	}
}

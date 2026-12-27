package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func localPing() (p pingResult) {
	p.Version.Protocol, p.Players.Max = 779, 20
	return
}

func TestOutside(t *testing.T) {
	// Each answer: online, protocol, seconds old, seconds until it expires.
	a := func(online bool, proto, age, left int) string {
		return fmt.Sprintf("%v %d %d %d", online, proto, age, left)
	}
	up, down := a(true, 779, 0, 60), a(false, 0, 0, 60)
	staleUp, staleDown := a(true, 779, 40, 1), a(false, 0, 40, 1)
	for _, c := range []struct {
		name          string
		first, second []string // answers in order; the last one repeats
		v6            bool
		want          outcome
	}{
		{"open", []string{up}, []string{down}, false, reachable},
		{"second service finds it", []string{down}, []string{up}, false, reachable},
		{"closed", []string{down}, []string{down}, false, unreachable},
		{"closed, one service down", []string{down}, []string{"500"}, false, unreachable},
		{"both services down", []string{"500"}, []string{"500"}, false, testFailed},
		{"not JSON", []string{"junk"}, []string{"junk"}, false, testFailed},
		{"other server", []string{a(true, 47, 0, 60)}, []string{down}, false, otherServer},
		{"old OK then closed", []string{staleUp, down}, []string{a(true, 779, 200, 100)}, false, unreachable},
		{"old closed then open", []string{staleDown, up}, []string{a(false, 0, 200, 100)}, false, reachable},
		{"only old answers", []string{staleUp}, []string{staleUp}, false, testFailed},
		{"IPv6 open", []string{up}, []string{down}, true, reachable},
		{"IPv6 failure proves nothing", []string{down}, []string{down}, true, testFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var n1, n2 atomic.Int32
			next := func(list []string, n *atomic.Int32) string { return list[min(int(n.Add(1))-1, len(list)-1)] }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.UserAgent() == "" || !strings.HasSuffix(r.URL.Path, ":25570") {
					t.Errorf("bad request %s", r.URL)
				}
				one := strings.HasPrefix(r.URL.Path, "/one/")
				ans := next(c.second, &n2)
				if one {
					ans = next(c.first, &n1)
				}
				var online bool
				var proto, age, left int64
				if ans == "500" {
					w.WriteHeader(500)
					return
				}
				if k, _ := fmt.Sscan(ans, &online, &proto, &age, &left); k != 4 {
					io.WriteString(w, ans)
					return
				}
				// The service's clock is an hour off, which must not matter.
				now := time.Now().Add(time.Hour).Truncate(time.Second)
				w.Header().Set("Date", now.UTC().Format(http.TimeFormat))
				if one {
					fmt.Fprintf(w, `{"online":%v,"retrieved_at":%d,"expires_at":%d,"version":{"protocol":%d},"players":{"max":20}}`, online, now.UnixMilli()-age*1000, now.UnixMilli()+left*1000, proto)
				} else {
					fmt.Fprintf(w, `{"online":%v,"debug":{"cachetime":%d,"cacheexpire":%d},"protocol":{"version":%d},"players":{"max":20}}`, online, now.Unix()-age, now.Unix()+left, proto)
				}
			}))
			defer srv.Close()
			ip := "8.8.8.8"
			if c.v6 {
				ip = "2606:4700::1"
			}
			ctx := context.WithValue(context.Background(), statusBases{}, [2]string{srv.URL + "/one/", srv.URL + "/two/"})
			got := testOutside(ctx, netip.AddrPortFrom(netip.MustParseAddr(ip), 25570), localPing(), time.Now().Add(-10*time.Second))
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestReportText(t *testing.T) {
	f := netFacts{lan: addrs("192.168.1.5")[0], wan: addrs("100.64.1.1")[0], public4: addrs("8.8.8.8")}
	r := classify(f)
	r.test4 = reachable
	if s := r.screen(25565); !strings.Contains(s, "8.8.8.8   tested from the internet: OK") {
		t.Errorf("a passed test must win over the network guess: %s", s)
	}
	for _, o := range []outcome{notTested, testRunning, unreachable, otherServer, testFailed} {
		r := classify(netFacts{lan: f.lan, public4: f.public4})
		r.test4 = o
		if s := r.screen(25565); strings.Contains(s, "OK") || !strings.Contains(s, o.String()) {
			t.Errorf("outcome %d: %s", o, s)
		}
	}
}

func TestWatchNetwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "9.9.9.9") }))
	defer srv.Close()
	defer func(s []string) { ipv4Services = s }(ipv4Services)
	ipv4Services = []string{srv.URL}
	for _, c := range []struct{ name, first, want string }{
		{"address changed", "8.8.8.8", "The new address for friends is 9.9.9.9"}, {"port opened", "9.9.9.9", "friends can join now at 9.9.9.9"}} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			var out bytes.Buffer
			tests := 0
			r := netReport{public: netip.MustParseAddr(c.first), test4: unreachable}
			watchNetwork(ctx, &out, r, 25565, 5*time.Millisecond, nil, func(_ context.Context, r netReport) netReport {
				if tests++; tests >= 3 {
					r.test4 = reachable
				} else {
					r.test4 = unreachable
				}
				return r
			})
			if n := strings.Count(out.String(), c.want); n != 1 {
				t.Errorf("announced %d times, want once: %s", n, out.String())
			}
			if tests != 3 {
				t.Errorf("%d tests; must stop after success", tests)
			}
		})
	}
}

// Live check of a closed port: LIVE_IP=<this machine's public IP> go test -run Live
func TestLiveClosedPort(t *testing.T) {
	ip := os.Getenv("LIVE_IP")
	if ip == "" {
		t.Skip("LIVE_IP is not set")
	}
	if got := testOutside(context.Background(), netip.AddrPortFrom(netip.MustParseAddr(ip), 25573), localPing(), time.Now()); got != unreachable {
		t.Errorf("got %q", got)
	}
}

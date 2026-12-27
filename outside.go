package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"time"
)

// The outside test asks public Minecraft status services to connect to this
// server, as a friend would. Testing from this PC proves nothing: many routers
// do not let a PC reach its own public address.
const maxCacheWait = 65 * time.Second // mcstatus.io repeats an answer for 60 s

type statusBases struct{} // context key; tests put their own [2]string here

func statusBase(ctx context.Context, i int) string {
	if b, ok := ctx.Value(statusBases{}).([2]string); ok {
		return b[i]
	}
	return [2]string{"https://api.mcstatus.io/v2/status/java/", "https://api.mcsrvstat.us/3/"}[i]
}

const outsideNotice = "To test it from the internet, your public address is sent to mcstatus.io and mcsrvstat.us.\nUse --no-external-test to turn this off."

type outcome int

const (
	notTested   outcome = iota // turned off, or not possible
	testRunning                // still running
	reachable                  // this server answered from the internet
	unreachable                // the services could not connect
	otherServer                // a different Minecraft server answered
	testFailed                 // the services did not give a usable answer
)

func (o outcome) String() string {
	return [...]string{"NOT TESTED from the internet", "testing from the internet...", "tested from the internet: OK",
		"NOT REACHABLE from the internet yet", "a DIFFERENT Minecraft server answers here",
		"NOT TESTED from the internet (the test services gave no answer)"}[o]
}

type sighting struct {
	online         bool
	protocol, max  int
	age, expiresIn time.Duration // by the service's own clock
}

// testOutside accepts only answers that are newer than since. An older, cached
// answer describes an earlier run of the server.
func testOutside(ctx context.Context, addr netip.AddrPort, local pingResult, since time.Time) outcome {
	for try := 0; ; try++ {
		sawOffline, sawOther := false, false
		var wait time.Duration
		for _, ask := range []func(context.Context, netip.AddrPort) (sighting, error){askMcstatus, askMcsrvstat} {
			s, err := ask(ctx, addr)
			if ctx.Err() != nil {
				return testFailed
			}
			if err != nil {
				continue
			}
			if s.age > time.Since(since) {
				if s.expiresIn > 0 && s.expiresIn < maxCacheWait && (wait == 0 || s.expiresIn < wait) {
					wait = s.expiresIn
				}
				continue
			}
			switch {
			case !s.online:
				sawOffline = true
			case s.protocol == local.Version.Protocol && s.max == local.Players.Max:
				return reachable // one success is proof; a second opinion adds nothing
			default:
				sawOther = true
			}
		}
		switch {
		case sawOther:
			return otherServer
		case sawOffline && addr.Addr().Is4():
			return unreachable
		case sawOffline || wait == 0 || try > 0:
			// For IPv6 a failure may only mean that the service has no IPv6.
			return testFailed
		}
		select {
		case <-ctx.Done():
			return testFailed
		case <-time.After(wait + time.Second):
		}
	}
}

func askStatus(ctx context.Context, url string, out any) (serverTime time.Time, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return serverTime, err
	}
	req.Header.Set("User-Agent", "one-click-minecraft-server/"+version)
	res, err := httpClient.Do(req)
	if err != nil {
		return serverTime, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return serverTime, errors.New(res.Status)
	}
	// The service's clock, because this PC's clock may be wrong.
	if serverTime, err = http.ParseTime(res.Header.Get("Date")); err != nil {
		return serverTime, err
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return serverTime, err
	}
	return serverTime, json.Unmarshal(b, out)
}

func askMcstatus(ctx context.Context, addr netip.AddrPort) (sighting, error) {
	var a struct {
		Online      *bool
		RetrievedAt int64 `json:"retrieved_at"`
		ExpiresAt   int64 `json:"expires_at"`
		Version     struct{ Protocol int }
		Players     struct{ Max int }
	}
	now, err := askStatus(ctx, statusBase(ctx, 0)+addr.String()+"?query=false", &a)
	if err != nil {
		return sighting{}, err
	}
	if a.Online == nil || a.RetrievedAt == 0 {
		return sighting{}, errors.New("unexpected answer")
	}
	return sighting{*a.Online, a.Version.Protocol, a.Players.Max,
		now.Sub(time.UnixMilli(a.RetrievedAt)), time.UnixMilli(a.ExpiresAt).Sub(now)}, nil
}

func askMcsrvstat(ctx context.Context, addr netip.AddrPort) (sighting, error) {
	var a struct {
		Online *bool
		Debug  struct{ CacheTime, CacheExpire int64 }
		// "protocol" and "players" are missing when the server is offline.
		Protocol struct{ Version int }
		Players  struct{ Max int }
	}
	now, err := askStatus(ctx, statusBase(ctx, 1)+addr.String(), &a)
	if err != nil {
		return sighting{}, err
	}
	if a.Online == nil || a.Debug.CacheTime == 0 {
		return sighting{}, errors.New("unexpected answer")
	}
	return sighting{*a.Online, a.Protocol.Version, a.Players.Max,
		now.Sub(time.Unix(a.Debug.CacheTime, 0)), time.Unix(a.Debug.CacheExpire, 0).Sub(now)}, nil
}

// testReport tests every address in the report. IPv4 and IPv6 run together.
func testReport(ctx context.Context, r netReport, port int, local pingResult, since time.Time) netReport {
	v6 := make(chan outcome, 1)
	go func() {
		if !r.ipv6.IsValid() {
			v6 <- notTested
			return
		}
		v6 <- testOutside(ctx, netip.AddrPortFrom(r.ipv6, uint16(port)), local, since)
	}()
	if r.public.IsValid() {
		r.test4 = testOutside(ctx, netip.AddrPortFrom(r.public, uint16(port)), local, since)
	}
	r.test6 = <-v6
	return r
}

// watchNetwork runs while the server runs. It looks for a changed address, and
// repeats the outside test until it succeeds, so that a router or firewall
// change by the user shows up here. Without internet at the start, detect runs
// again until there is an address.
func watchNetwork(ctx context.Context, w io.Writer, r netReport, port int, every time.Duration, detect func(context.Context) netReport, test func(context.Context, netReport) netReport) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if r.kind == kindOffline && detect != nil {
			if r = detect(ctx); r.kind != kindOffline && test != nil {
				r = test(ctx, r)
			}
			if ctx.Err() != nil {
				return
			}
			if r.kind != kindOffline {
				fmt.Fprintf(w, "\nThe internet connection works now.\n%s\n\n", r.screen(port))
			}
			continue
		}
		changed := false
		now := publicIPs(ctx, "tcp4", ipv4Services)
		if len(now) == 1 && r.public.IsValid() && now[0] != r.public {
			r.public, r.test4, changed = now[0], notTested, true
		}
		before := r.test4
		if test != nil && r.public.IsValid() && r.test4 != reachable {
			next := test(ctx, r)
			r.test4, r.test6 = next.test4, next.test6
		}
		if ctx.Err() != nil {
			return
		}
		if changed {
			fmt.Fprintf(w, "\nYour public IP changed. The new address for friends is %s   %s\n\n", joinAddress(r.public, port), r.test4)
		} else if r.test4 != before && r.test4 == reachable {
			fmt.Fprintf(w, "\nGood news: friends can join now at %s   %s\n\n", joinAddress(r.public, port), r.test4)
		}
	}
}

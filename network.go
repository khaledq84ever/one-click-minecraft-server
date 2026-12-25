package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// Two independent services per IP family. They see this PC's address, as every
// website does, and nothing else.
var (
	ipv4Services = []string{"https://api.ipify.org", "https://checkip.amazonaws.com"}
	ipv6Services = []string{"https://api6.ipify.org", "https://ipv6.icanhazip.com"}
)

type linkKind string

const (
	kindOffline linkKind = "offline"
	kindDirect  linkKind = "direct"
	kindNAT     linkKind = "home router"
	kindCGNAT   linkKind = "shared provider address (CGNAT)"
	kindDouble  linkKind = "two routers (double NAT)"
	kindVPN     linkKind = "VPN"
	kindUnknown linkKind = "behind a router, details unknown"
)

type netFacts struct {
	lan      netip.Addr   // IPv4 address on the default route
	lanIface string       // its network adapter
	vpn      bool         // the default route goes through a VPN adapter
	wsl      bool         // inside WSL, which has its own NAT
	local    []netip.Addr // every address on this PC
	public4  []netip.Addr // distinct answers from the services
	public6  []netip.Addr
	router   netip.Addr // the router that answered UPnP
	wan      netip.Addr // the internet address that router reports
	igd      igd        // its UPnP connection, if any
}

type netReport struct {
	netFacts
	kind         linkKind
	public       netip.Addr // the IPv4 address to give to friends, if known
	ipv6         netip.Addr // a public IPv6 address that is on this PC
	test4, test6 outcome
	firewall     string    // for doctor
	door         doorState // what happened to the port in the router
}

var cgnatRange = netip.MustParsePrefix("100.64.0.0/10")

var specialRanges = func() (out []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return
}()

func isPublic(a netip.Addr) bool {
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range specialRanges {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func contains(list []netip.Addr, a netip.Addr) bool {
	for _, x := range list {
		if x == a {
			return true
		}
	}
	return false
}

func classify(f netFacts) netReport {
	r := netReport{netFacts: f}
	for _, a := range f.public6 {
		if contains(f.local, a) && !f.vpn {
			r.ipv6 = a
		}
	}
	if len(f.public4) == 1 {
		r.public = f.public4[0]
	}
	switch {
	case len(f.public4) == 0:
		r.kind = kindOffline
	case r.public.IsValid() && contains(f.local, r.public):
		r.kind = kindDirect
	case f.vpn:
		r.kind = kindVPN
	case cgnatRange.Contains(f.lan), cgnatRange.Contains(f.wan):
		r.kind = kindCGNAT
	case len(f.public4) > 1:
		// Different answers: several internet connections or a shared pool.
		r.kind = kindUnknown
	case f.wan == r.public:
		r.kind = kindNAT
	case f.wan.IsValid() && f.wan.IsPrivate():
		r.kind = kindDouble
	case isPublic(f.wan):
		// The router has one public address, but websites see another.
		r.kind = kindCGNAT
	default:
		r.kind = kindUnknown
	}
	return r
}

func detectNetwork(ctx context.Context) netReport {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var f netFacts
	f.local, f.lan, f.lanIface, f.vpn = localNetwork()
	f.wsl = inWSL()
	var wg sync.WaitGroup
	wg.Go(func() { f.public4 = publicIPs(ctx, "tcp4", ipv4Services) })
	wg.Go(func() { f.public6 = publicIPs(ctx, "tcp6", ipv6Services) })
	wg.Wait()
	// Ask the router only when there is one: never search a VPS provider's network.
	if r := classify(f); r.kind != kindDirect && !f.vpn && !f.wsl && f.lan.IsPrivate() {
		if g, wan, ok := findIGD(ctx, f.lan); ok {
			f.router, f.wan, f.igd = g.host, wan, g
		} else if gw := gatewayFor(f.lan); gw.IsValid() {
			if wan, err := natpmpExternal(ctx, gw); err == nil {
				f.router, f.wan = gw, wan
			}
		}
	}
	return classify(f)
}

// localNetwork finds the address on the default route. Connecting a UDP socket
// sends nothing; the OS only picks the route. Docker and similar adapters are
// never on the default route, so this skips them.
func localNetwork() (local []netip.Addr, lan netip.Addr, iface string, vpn bool) {
	if c, err := net.Dial("udp4", "1.1.1.1:53"); err == nil {
		lan = c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		c.Close()
	}
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, _ := netip.AddrFromSlice(n.IP)
			ip = ip.Unmap()
			local = append(local, ip)
			if ip == lan {
				iface, vpn = i.Name, vpnName(i.Name)
			}
		}
	}
	return
}

func vpnName(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{"tun", "tap", "utun", "wg", "ipsec", "zt", "tailscale", "nordlynx", "proton"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return strings.Contains(n, "vpn") || strings.Contains(n, "wireguard")
}

func inWSL() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// publicIPs returns the distinct valid answers for one IP family.
func publicIPs(ctx context.Context, network string, services []string) []netip.Addr {
	client := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Proxy: nil, // a proxy would report its own address
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	answers := make([]netip.Addr, len(services))
	var wg sync.WaitGroup
	for i, s := range services {
		wg.Go(func() {
			if a, err := askPublicIP(ctx, client, s); err == nil && a.Is4() == (network == "tcp4") {
				answers[i] = a
			}
		})
	}
	wg.Wait()
	var out []netip.Addr
	for _, a := range answers {
		if a.IsValid() && !contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

func askPublicIP(ctx context.Context, client *http.Client, service string) (netip.Addr, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, service, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 128))
	if err != nil {
		return netip.Addr{}, err
	}
	if res.StatusCode != http.StatusOK {
		return netip.Addr{}, errors.New(res.Status)
	}
	a, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err == nil && !isPublic(a) {
		err = fmt.Errorf("%s is not a public address", a)
	}
	return a, err
}

// joinAddress is what a player types. Minecraft assumes port 25565.
func joinAddress(a netip.Addr, port int) string {
	if port != 25565 {
		return netip.AddrPortFrom(a, uint16(port)).String()
	}
	if a.Is6() {
		return "[" + a.String() + "]"
	}
	return a.String()
}

// friends describes the public address without claiming that it works: only a
// test from the internet can show that.
func (r netReport) friends(port int) string {
	if r.public.IsValid() && r.test4 == reachable { // proof beats any guess about the network
		return joinAddress(r.public, port) + "   " + r.test4.String()
	}
	switch r.kind {
	case kindOffline:
		return "unknown (could not find the public IP)"
	case kindCGNAT, kindDouble, kindVPN:
		return "not reachable yet: " + string(r.kind)
	}
	if !r.public.IsValid() {
		return "unknown (the lookup services saw different addresses)"
	}
	return joinAddress(r.public, port) + "   " + r.test4.String()
}

func (r netReport) advice(port int) string {
	switch r.test4 {
	case reachable:
		return "Give friends the address above. It shows them your public IP."
	case testRunning:
		return "Wait for the test result, which appears below."
	case otherServer:
		return fmt.Sprintf("Port %d at your public IP leads to another Minecraft server. Point the router's port forwarding to %s, or start again with a different --port.", port, r.lan)
	}
	if r.wsl && r.kind != kindDirect {
		return "This runs inside WSL, which has its own network. Run the Windows version of this tool instead."
	}
	router := "your router"
	if r.router.IsValid() {
		router = "your router (http://" + r.router.String() + ")"
	}
	if r.door.open && (r.kind == kindNAT || r.kind == kindUnknown) {
		if r.test4 == unreachable {
			return "The port is open in the router, but friends still cannot connect. Check the firewall on this PC. If that is fine, your provider may block or share the address."
		}
		return "The port is open in the router."
	}
	if r.door.other != "" {
		return fmt.Sprintf("The router sends port %d to another device (%s). Start again with a different --port.", port, clean(r.door.other))
	}
	forward := fmt.Sprintf("In %s, forward TCP port %d to %s.", router, port, r.lan)
	when := "If friends cannot join,"
	if r.test4 == unreachable {
		when = "Something blocks the port:"
	}
	switch r.kind {
	case kindOffline:
		return "Check the internet connection. Players on the same network can still join."
	case kindDirect:
		return fmt.Sprintf("The public IP is on this PC. %s allow TCP port %d in its firewall and, on a VPS, in the provider's control panel.", when, port)
	case kindNAT:
		return "Your router has a real public IP. " + forward
	case kindCGNAT:
		return "Your internet provider seems to share this IP between customers, so port forwarding cannot work. Ask the provider for a public IPv4 address, or run this tool on a VPS."
	case kindDouble:
		return "Your router is behind another router. Set one of them to bridge mode, or forward the port on both. If the second one belongs to the provider, ask them for a public IPv4 address."
	case kindVPN:
		return "The internet connection goes through a VPN, so the public IP belongs to the VPN. Turn the VPN off and start again."
	}
	if !r.public.IsValid() {
		return "This PC may use several internet connections, or an address shared by the provider. Ask the provider if you have your own public IPv4 address."
	}
	return forward + " If the WAN or internet address shown in the router differs from the public IP, the provider shares it and forwarding cannot work. On a cloud server, allow the port in the provider's control panel instead."
}

// screen gives the address lines for the "server is running" screen.
func (r netReport) screen(port int) string {
	s := "  Friends join:  " + r.friends(port)
	if r.ipv6.IsValid() {
		s += "\n  On IPv6:       " + joinAddress(r.ipv6, port) + "   " + r.test6.String()
	}
	if r.lan.IsPrivate() {
		s += "\n  Same Wi-Fi:    " + joinAddress(r.lan, port)
	}
	if r.door.text != "" {
		s += "\n  Router:        " + clean(r.door.text)
	}
	return s + "\n  What to do:    " + r.advice(port)
}

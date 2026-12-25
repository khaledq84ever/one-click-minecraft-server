package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ssdpAddr = "239.255.255.250:1900"
	ssdpWait = 3 * time.Second
	// Replies are accepted only from the device itself, never via a proxy or redirect.
	upnpClient = &http.Client{
		Timeout:       4 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

// igd is one internet connection of a UPnP router.
type igd struct {
	host             netip.Addr
	control, service string
}

// findIGD asks the network for a UPnP router and its internet address.
func findIGD(ctx context.Context, lan netip.Addr) (igd, netip.Addr, bool) {
	for i, loc := range discoverRouters(ctx, lan) {
		if i == 5 || ctx.Err() != nil {
			break
		}
		if g, a, err := connection(ctx, loc); err == nil {
			return g, a, true
		}
	}
	return igd{}, netip.Addr{}, false
}

func discoverRouters(ctx context.Context, lan netip.Addr) []*url.URL {
	dst, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return nil
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: lan.AsSlice()})
	if err != nil {
		return nil
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	c.SetReadDeadline(time.Now().Add(ssdpWait))
	for range 2 { // UDP can get lost
		for _, st := range []string{"urn:schemas-upnp-org:device:InternetGatewayDevice:1", "urn:schemas-upnp-org:device:InternetGatewayDevice:2"} {
			fmt.Fprintf(udpTo{c, dst}, "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: %s\r\n\r\n", st)
		}
	}
	var out []*url.URL
	seen := map[string]bool{}
	buf := make([]byte, 4096)
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return out
		}
		res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(buf[:n])), nil)
		if err != nil || !strings.Contains(res.Header.Get("St"), "InternetGatewayDevice") {
			continue
		}
		u, err := url.Parse(res.Header.Get("Location"))
		if err != nil || u.Scheme != "http" || seen[u.String()] || !sameLocalDevice(u, from.Addr().Unmap()) {
			continue
		}
		seen[u.String()] = true
		out = append(out, u)
	}
}

type udpTo struct {
	c   *net.UDPConn
	dst *net.UDPAddr
}

func (u udpTo) Write(p []byte) (int, error) { return u.c.WriteToUDP(p, u.dst) }

// sameLocalDevice stops a reply from sending us to some other computer.
func sameLocalDevice(u *url.URL, from netip.Addr) bool {
	host, err := netip.ParseAddr(u.Hostname())
	return err == nil && host == from && (host.IsPrivate() || host.IsLoopback() || host.IsLinkLocalUnicast())
}

type upnpDevice struct {
	Services []struct {
		Type    string `xml:"serviceType"`
		Control string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []upnpDevice `xml:"deviceList>device"`
}

func decodeXML(b []byte, out any) error {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d.Decode(out)
}

func upnpDo(req *http.Request) ([]byte, error) {
	res, err := upnpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err == nil && res.StatusCode != http.StatusOK {
		var fault struct {
			Code int `xml:"Body>Fault>detail>UPnPError>errorCode"`
		}
		if decodeXML(b, &fault) == nil && fault.Code != 0 {
			return b, upnpError(fault.Code)
		}
		err = errors.New("the router answered " + res.Status)
	}
	return b, err
}

type upnpError int

const (
	errNoEntry       upnpError = 714
	errConflict      upnpError = 718
	errOnlyPermanent upnpError = 725
)

func (e upnpError) Error() string {
	switch e {
	case 606:
		return "the router does not allow programs to open ports"
	case errConflict:
		return "the router already uses this port for something else"
	}
	return fmt.Sprintf("the router refused (UPnP error %d)", int(e))
}

// connection reads the router's description and finds a working internet service.
func connection(ctx context.Context, loc *url.URL) (found igd, wan netip.Addr, err error) {
	var none netip.Addr
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
	if err != nil {
		return found, none, err
	}
	b, err := upnpDo(req)
	if err != nil {
		return found, none, err
	}
	var desc struct {
		Base   string     `xml:"URLBase"`
		Device upnpDevice `xml:"device"`
	}
	if err := decodeXML(b, &desc); err != nil {
		return found, none, err
	}
	base := loc
	if u, err := url.Parse(strings.TrimSpace(desc.Base)); err == nil && u.Host != "" {
		base = u
	}
	host, _ := netip.ParseAddr(loc.Hostname())
	err = errors.New("the router has no internet connection service")
	var walk func(upnpDevice) netip.Addr
	walk = func(d upnpDevice) netip.Addr {
		for _, s := range d.Services {
			typ := strings.TrimSpace(s.Type)
			if !strings.HasPrefix(typ, "urn:schemas-upnp-org:service:WANIPConnection:") && !strings.HasPrefix(typ, "urn:schemas-upnp-org:service:WANPPPConnection:") {
				continue
			}
			u, perr := base.Parse(strings.TrimSpace(s.Control))
			if perr != nil || u.Scheme != "http" || !sameLocalDevice(u, host) {
				continue
			}
			var a netip.Addr
			g := igd{host, u.String(), typ}
			if a, err = g.externalIP(ctx); err == nil {
				found = g
				return a
			}
		}
		for _, sub := range d.Devices {
			if a := walk(sub); a.IsValid() {
				return a
			}
		}
		return none
	}
	if a := walk(desc.Device); a.IsValid() {
		return found, a, nil
	}
	return found, none, err
}

// call runs one UPnP action. args are name, value, name, value...
func (g igd) call(ctx context.Context, action string, out any, args ...string) error {
	esc := func(v string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(v))
		return b.String()
	}
	var body strings.Builder
	fmt.Fprintf(&body, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="%s">`, action, esc(g.service))
	for i := 0; i+1 < len(args); i += 2 {
		fmt.Fprintf(&body, "<%s>%s</%s>", args[i], esc(args[i+1]), args[i])
	}
	fmt.Fprintf(&body, "</u:%s></s:Body></s:Envelope>", action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.control, strings.NewReader(body.String()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+g.service+"#"+action+`"`)
	b, err := upnpDo(req)
	if err != nil || out == nil {
		return err
	}
	return decodeXML(b, out)
}

func (g igd) externalIP(ctx context.Context) (netip.Addr, error) {
	var env struct {
		IP string `xml:"Body>GetExternalIPAddressResponse>NewExternalIPAddress"`
	}
	if err := g.call(ctx, "GetExternalIPAddress", &env); err != nil {
		return netip.Addr{}, err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(env.IP))
	if err == nil && (!a.Is4() || a.IsUnspecified()) {
		err = errors.New("the router has no internet address")
	}
	return a, err
}

// forward is an existing port forwarding in the router.
type forward struct {
	Client string `xml:"NewInternalClient"`
	Port   int    `xml:"NewInternalPort"`
	Desc   string `xml:"NewPortMappingDescription"`
}

// lookup returns nil when the router has no forwarding for this port.
func (g igd) lookup(ctx context.Context, port int) (*forward, error) {
	var env struct {
		F forward `xml:"Body>GetSpecificPortMappingEntryResponse"`
	}
	err := g.call(ctx, "GetSpecificPortMappingEntry", &env, "NewRemoteHost", "", "NewExternalPort", strconv.Itoa(port), "NewProtocol", "TCP")
	if errors.Is(err, errNoEntry) {
		return nil, nil
	}
	if err == nil && strings.TrimSpace(env.F.Client) == "" {
		return nil, nil
	}
	return &env.F, err
}

func (g igd) add(ctx context.Context, port int, lan netip.Addr, seconds int) error {
	p := strconv.Itoa(port)
	return g.call(ctx, "AddPortMapping", nil, "NewRemoteHost", "", "NewExternalPort", p, "NewProtocol", "TCP", "NewInternalPort", p,
		"NewInternalClient", lan.String(), "NewEnabled", "1", "NewPortMappingDescription", mappingName, "NewLeaseDuration", strconv.Itoa(seconds))
}

func (g igd) remove(ctx context.Context, port int) error {
	return g.call(ctx, "DeletePortMapping", nil, "NewRemoteHost", "", "NewExternalPort", strconv.Itoa(port), "NewProtocol", "TCP")
}

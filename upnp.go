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
	"strings"
	"time"
)

// This file only reads from the router. It changes nothing.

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

// routerWAN asks UPnP routers for their internet address. Both results are
// invalid when no router answers.
func routerWAN(ctx context.Context, lan netip.Addr) (router, wan netip.Addr) {
	for i, loc := range discoverRouters(ctx, lan) {
		if i == 5 || ctx.Err() != nil {
			break
		}
		if a, err := externalIP(ctx, loc); err == nil {
			host, _ := netip.ParseAddr(loc.Hostname())
			return host, a
		}
	}
	return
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
		err = errors.New("the router answered " + res.Status)
	}
	return b, err
}

func externalIP(ctx context.Context, loc *url.URL) (netip.Addr, error) {
	var none netip.Addr
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
	if err != nil {
		return none, err
	}
	b, err := upnpDo(req)
	if err != nil {
		return none, err
	}
	var desc struct {
		Base   string     `xml:"URLBase"`
		Device upnpDevice `xml:"device"`
	}
	if err := decodeXML(b, &desc); err != nil {
		return none, err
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
			if a, err = askExternalIP(ctx, u.String(), typ); err == nil {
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
		return a, nil
	}
	return none, err
}

func askExternalIP(ctx context.Context, control, service string) (netip.Addr, error) {
	var esc strings.Builder
	xml.EscapeText(&esc, []byte(service))
	body := `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:GetExternalIPAddress xmlns:u="` + esc.String() + `"></u:GetExternalIPAddress></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, control, strings.NewReader(body))
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+service+`#GetExternalIPAddress"`)
	b, err := upnpDo(req)
	if err != nil {
		return netip.Addr{}, err
	}
	var env struct {
		IP string `xml:"Body>GetExternalIPAddressResponse>NewExternalIPAddress"`
	}
	if err := decodeXML(b, &env); err != nil {
		return netip.Addr{}, err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(env.IP))
	if err == nil && (!a.Is4() || a.IsUnspecified()) {
		err = errors.New("the router has no internet address")
	}
	return a, err
}

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// PCP (RFC 6887) and its older form NAT-PMP (RFC 6886) are small UDP protocols
// that some routers offer instead of UPnP.

var pmpPort uint16 = 5351

var errPCPVersion = errors.New("the router does not know PCP")

type pmp struct {
	gw, lan netip.Addr
	port    int
	nonce   [12]byte // the same nonce is needed to renew and to close
	legacy  bool     // NAT-PMP
}

func newPMP(gw, lan netip.Addr, port int) (*pmp, error) {
	m := &pmp{gw: gw, lan: lan, port: port}
	_, err := rand.Read(m.nonce[:])
	return m, err
}

func (m *pmp) name() string {
	if m.legacy {
		return "NAT-PMP"
	}
	return "PCP"
}

// askGateway sends a request until a valid answer comes. The socket is
// connected, so the OS drops packets from anyone but the router.
func askGateway(ctx context.Context, gw netip.Addr, req []byte, valid func([]byte) bool) ([]byte, error) {
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(gw, pmpPort)))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	buf := make([]byte, 1100)
	for _, wait := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := c.Write(req); err != nil {
			return nil, err
		}
		c.SetReadDeadline(time.Now().Add(wait))
		for {
			n, err := c.Read(buf)
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				break
			} else if err != nil {
				return nil, err // for example "connection refused"
			}
			if valid(buf[:n]) {
				return buf[:n], nil
			}
		}
	}
	return nil, errors.New("the router did not answer")
}

// request opens or renews the port; zero seconds closes it.
func (m *pmp) request(ctx context.Context, seconds uint32) error {
	if !m.legacy {
		err := m.pcp(ctx, seconds)
		if !errors.Is(err, errPCPVersion) {
			return err
		}
		m.legacy = true
	}
	return m.natpmp(ctx, seconds)
}

func (m *pmp) pcp(ctx context.Context, seconds uint32) error {
	port := uint16(m.port)
	external := port
	if seconds == 0 {
		external = 0
	}
	req := []byte{2, 1, 0, 0}
	req = binary.BigEndian.AppendUint32(req, seconds)
	lan := m.lan.As16()
	req = append(req, lan[:]...)
	req = append(req, m.nonce[:]...)
	req = append(req, 6, 0, 0, 0) // TCP
	req = binary.BigEndian.AppendUint16(req, port)
	req = binary.BigEndian.AppendUint16(req, external)
	any4 := netip.IPv4Unspecified().As16()
	req = append(req, any4[:]...)
	if seconds > 0 {
		req = append(req, 2, 0, 0, 0) // PREFER_FAILURE: this port or none
	}
	b, err := askGateway(ctx, m.gw, req, func(b []byte) bool {
		if len(b) >= 4 && b[0] == 0 && b[1]&0x80 != 0 {
			return true // a NAT-PMP router
		}
		if len(b) < 24 || b[0] != 2 || b[1] != 0x81 {
			return false
		}
		return b[3] != 0 || len(b) >= 60 && bytes.Equal(b[24:36], m.nonce[:]) && b[36] == 6 && binary.BigEndian.Uint16(b[40:]) == port
	})
	if err != nil {
		return err
	}
	if b[0] == 0 || b[3] == 1 {
		return errPCPVersion
	}
	if b[3] != 0 {
		return fmt.Errorf("the router refused (PCP result %d)", b[3])
	}
	if got := binary.BigEndian.Uint16(b[42:]); seconds > 0 && got != port {
		m.pcp(ctx, 0)
		return fmt.Errorf("the router offered port %d instead of %d", got, port)
	}
	return nil
}

func (m *pmp) natpmp(ctx context.Context, seconds uint32) error {
	port := uint16(m.port)
	external := port
	if seconds == 0 {
		external = 0
	}
	req := []byte{0, 2, 0, 0} // map TCP
	req = binary.BigEndian.AppendUint16(req, port)
	req = binary.BigEndian.AppendUint16(req, external)
	req = binary.BigEndian.AppendUint32(req, seconds)
	b, err := askGateway(ctx, m.gw, req, func(b []byte) bool {
		if len(b) < 4 || b[0] != 0 || b[1] != 130 {
			return false
		}
		return binary.BigEndian.Uint16(b[2:]) != 0 || len(b) >= 16 && binary.BigEndian.Uint16(b[8:]) == port
	})
	if err != nil {
		return err
	}
	if code := binary.BigEndian.Uint16(b[2:]); code != 0 {
		return fmt.Errorf("the router refused (NAT-PMP result %d)", code)
	}
	if got := binary.BigEndian.Uint16(b[10:]); seconds > 0 && got != port {
		m.natpmp(ctx, 0)
		return fmt.Errorf("the router offered port %d instead of %d", got, port)
	}
	return nil
}

// natpmpExternal reads the router's internet address. It changes nothing.
func natpmpExternal(ctx context.Context, gw netip.Addr) (netip.Addr, error) {
	b, err := askGateway(ctx, gw, []byte{0, 0}, func(b []byte) bool { return len(b) >= 4 && b[1] == 128 })
	if err != nil {
		return netip.Addr{}, err
	}
	if len(b) < 12 || b[0] != 0 || b[2] != 0 || b[3] != 0 {
		return netip.Addr{}, errors.New("the router gave no address")
	}
	a := netip.AddrFrom4([4]byte(b[8:12]))
	if a.IsUnspecified() {
		return netip.Addr{}, errors.New("the router has no internet address")
	}
	return a, nil
}

// gatewayFor returns the router on the default route, if it is a home router.
func gatewayFor(lan netip.Addr) netip.Addr {
	if gw := defaultGateway(); lan.IsPrivate() && (gw.IsPrivate() || gw.IsLinkLocalUnicast()) {
		return gw
	}
	return netip.Addr{}
}

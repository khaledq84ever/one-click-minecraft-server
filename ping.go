package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

type pingResult struct {
	Version struct {
		Name     string
		Protocol int
	}
	Players struct{ Online, Max int }
}

// pingServer does the same status request as Minecraft's multiplayer list.
func pingServer(addr string, timeout time.Duration) (pingResult, error) {
	var res pingResult
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return res, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return res, err
	}
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return res, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))

	hs := []byte{0}                  // handshake packet
	hs = binary.AppendUvarint(hs, 0) // protocol version: any value works for status
	hs = binary.AppendUvarint(hs, uint64(len(host)))
	hs = append(hs, host...)
	hs = binary.BigEndian.AppendUint16(hs, uint16(port))
	hs = append(hs, 1) // next state: status
	out := binary.AppendUvarint(nil, uint64(len(hs)))
	out = append(out, hs...)
	out = append(out, 1, 0) // status request
	if _, err := c.Write(out); err != nil {
		return res, err
	}

	br := bufio.NewReader(c)
	n, err := binary.ReadUvarint(br)
	if err != nil {
		return res, err
	}
	if n == 0 || n > 1<<20 {
		return res, fmt.Errorf("not a Minecraft answer (length %d)", n)
	}
	pkt := make([]byte, n)
	if _, err := io.ReadFull(br, pkt); err != nil {
		return res, err
	}
	pr := bytes.NewReader(pkt)
	id, err1 := binary.ReadUvarint(pr)
	size, err2 := binary.ReadUvarint(pr)
	if err1 != nil || err2 != nil || id != 0 || size != uint64(pr.Len()) {
		return res, errors.New("not a Minecraft answer")
	}
	return res, json.NewDecoder(pr).Decode(&res)
}

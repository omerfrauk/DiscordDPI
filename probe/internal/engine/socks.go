package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"
)

// SOCKS5 (RFC 1928) values; only CONNECT without authentication is supported.
const (
	socksVersion = 5
	noAuth       = 0
	cmdConnect   = 1
	atypIPv4     = 1
	atypDomain   = 3
	atypIPv6     = 4
	replyOK      = 0
)

var errSOCKS = errors.New("socks5 negotiation failed")

// dialSOCKS opens a TCP connection to the ip:port addr through proxy.
func dialSOCKS(ctx context.Context, proxy, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("%w: unsupported network", errSOCKS)
	}
	target, err := netip.ParseAddrPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: target is not an ip:port", errSOCKS)
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", proxy)
	if err != nil {
		return nil, err
	}
	// A deadline in the past unblocks reads and writes when ctx ends.
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	err = connect(conn, target)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func connect(conn net.Conn, target netip.AddrPort) error {
	if _, err := conn.Write([]byte{socksVersion, 1, noAuth}); err != nil {
		return err
	}
	var method [2]byte
	if _, err := io.ReadFull(conn, method[:]); err != nil {
		return err
	}
	if method != [2]byte{socksVersion, noAuth} {
		return fmt.Errorf("%w: method refused", errSOCKS)
	}
	if _, err := conn.Write(connectRequest(target)); err != nil {
		return err
	}
	return readReply(conn)
}

func connectRequest(target netip.AddrPort) []byte {
	ip := target.Addr().Unmap()
	atyp := byte(atypIPv4)
	if ip.Is6() {
		atyp = atypIPv6
	}
	request := append([]byte{socksVersion, cmdConnect, 0, atyp}, ip.AsSlice()...)
	return binary.BigEndian.AppendUint16(request, target.Port())
}

// readReply consumes exactly the reply, leaving the tunnelled bytes unread.
func readReply(r io.Reader) error {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return err
	}
	if head[0] != socksVersion || head[1] != replyOK {
		return fmt.Errorf("%w: connect refused", errSOCKS)
	}
	var length int
	switch head[3] {
	case atypIPv4:
		length = net.IPv4len
	case atypIPv6:
		length = net.IPv6len
	case atypDomain:
		var size [1]byte
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return err
		}
		length = int(size[0])
	default:
		return fmt.Errorf("%w: unknown address type", errSOCKS)
	}
	const portLen = 2
	_, err := io.CopyN(io.Discard, r, int64(length+portLen))
	return err
}

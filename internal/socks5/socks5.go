// Package socks5 serves the SOCKS5 protocol (RFC 1928) with no
// authentication and the CONNECT command only.
package socks5

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Reply codes (RFC 1928 section 6).
const (
	Succeeded               byte = 0x00
	GeneralFailure          byte = 0x01
	NotAllowed              byte = 0x02
	NetworkUnreachable      byte = 0x03
	HostUnreachable         byte = 0x04
	ConnectionRefused       byte = 0x05
	TTLExpired              byte = 0x06
	CommandNotSupported     byte = 0x07
	AddressTypeNotSupported byte = 0x08
)

const (
	version       = 0x05
	methodNoAuth  = 0x00
	methodNone    = 0xff
	cmdConnect    = 0x01
	atypIPv4      = 0x01
	atypDomain    = 0x03
	atypIPv6      = 0x04
	handshakeTime = 30 * time.Second
)

// ReplyText names a reply code for logs.
func ReplyText(code byte) string {
	switch code {
	case Succeeded:
		return "succeeded"
	case GeneralFailure:
		return "general failure"
	case NotAllowed:
		return "not allowed"
	case NetworkUnreachable:
		return "network unreachable"
	case HostUnreachable:
		return "host unreachable"
	case ConnectionRefused:
		return "connection refused"
	case TTLExpired:
		return "timed out"
	case CommandNotSupported:
		return "command not supported"
	case AddressTypeNotSupported:
		return "address type not supported"
	}
	return fmt.Sprintf("reply 0x%02x", code)
}

// DialFunc opens the outbound connection for a CONNECT to address (host:port).
type DialFunc func(ctx context.Context, address string) (net.Conn, error)

// Result describes one served connection.
type Result struct {
	Target   string // host:port the client asked for; empty if the handshake failed first
	Remote   string // address actually connected to
	Local    string // local address of the outbound connection
	Reply    byte
	Up, Down int64 // bytes client → target, target → client
	Err      error // why the request failed, or why the relay ended abnormally
}

// Serve runs one SOCKS5 session on client, relaying through dial until both
// sides finish or ctx ends, without closing client.
func Serve(ctx context.Context, client net.Conn, dial DialFunc) Result {
	var r Result
	client.SetDeadline(time.Now().Add(handshakeTime))

	if err := negotiate(client); err != nil {
		r.Reply, r.Err = GeneralFailure, err
		return r
	}
	target, code, err := readRequest(client)
	r.Target = target
	if err != nil {
		r.Reply, r.Err = code, err
		if code != 0 {
			writeReply(client, code, nil)
		}
		return r
	}

	out, err := dial(ctx, target)
	if err != nil {
		r.Reply, r.Err = ReplyFor(err), err
		writeReply(client, r.Reply, nil)
		return r
	}
	defer out.Close()
	r.Remote, r.Local = out.RemoteAddr().String(), out.LocalAddr().String()
	if err := writeReply(client, Succeeded, out.LocalAddr()); err != nil {
		r.Reply, r.Err = GeneralFailure, err
		return r
	}
	r.Reply = Succeeded
	client.SetDeadline(time.Time{})

	r.Up, r.Down, r.Err = relay(ctx, client, out)
	return r
}

// negotiate reads the method list and accepts "no authentication".
func negotiate(c net.Conn) error {
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return fmt.Errorf("reading greeting: %w", err)
	}
	if hdr[0] != version {
		return fmt.Errorf("not SOCKS5 (version byte 0x%02x)", hdr[0])
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return fmt.Errorf("reading methods: %w", err)
	}
	for _, m := range methods {
		if m == methodNoAuth {
			_, err := c.Write([]byte{version, methodNoAuth})
			return err
		}
	}
	c.Write([]byte{version, methodNone})
	return errors.New("client offers no supported authentication method")
}

// readRequest returns the requested target, or on error the reply code to send
// (0 if the connection is unusable).
func readRequest(c net.Conn) (target string, code byte, err error) {
	var hdr [4]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return "", 0, fmt.Errorf("reading request: %w", err)
	}
	if hdr[0] != version {
		return "", GeneralFailure, fmt.Errorf("request version 0x%02x", hdr[0])
	}
	var host string
	switch hdr[3] {
	case atypIPv4:
		var ip [4]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return "", 0, err
		}
		host = net.IP(ip[:]).String()
	case atypIPv6:
		var ip [16]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return "", 0, err
		}
		host = net.IP(ip[:]).String()
	case atypDomain:
		var n [1]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return "", 0, err
		}
		name := make([]byte, n[0])
		if _, err := io.ReadFull(c, name); err != nil {
			return "", 0, err
		}
		host = string(name)
	default:
		return "", AddressTypeNotSupported, fmt.Errorf("address type 0x%02x", hdr[3])
	}
	var port [2]byte
	if _, err := io.ReadFull(c, port[:]); err != nil {
		return "", 0, err
	}
	target = net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:]))))
	if hdr[1] != cmdConnect {
		return target, CommandNotSupported, fmt.Errorf("command 0x%02x (only CONNECT is supported)", hdr[1])
	}
	if host == "" {
		return target, GeneralFailure, errors.New("empty host name")
	}
	return target, 0, nil
}

// writeReply sends a reply with bound address bnd (0.0.0.0:0 if nil).
func writeReply(c net.Conn, code byte, bnd net.Addr) error {
	ip, port := net.IPv4zero.To4(), 0
	if a, ok := bnd.(*net.TCPAddr); ok {
		ip, port = a.IP, a.Port
		if ip4 := ip.To4(); ip4 != nil {
			ip = ip4
		}
	}
	msg := []byte{version, code, 0x00, atypIPv4}
	if len(ip) == net.IPv6len {
		msg[3] = atypIPv6
	}
	msg = append(msg, ip...)
	msg = binary.BigEndian.AppendUint16(msg, uint16(port))
	_, err := c.Write(msg)
	return err
}

// ReplyFor maps a dial error to a SOCKS reply code.
func ReplyFor(err error) byte {
	var dnsErr *net.DNSError
	var ne net.Error
	switch {
	case errors.As(err, &dnsErr):
		return HostUnreachable
	case errors.Is(err, syscall.ECONNREFUSED):
		return ConnectionRefused
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.ENETDOWN), errors.Is(err, syscall.EADDRNOTAVAIL):
		return NetworkUnreachable
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.EHOSTDOWN):
		return HostUnreachable
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return TTLExpired
	}
	return GeneralFailure
}

// relay copies both ways, half-closing each side when the other finishes and
// closing both on an error or when ctx ends.
func relay(ctx context.Context, client, target net.Conn) (up, down int64, err error) {
	var mu sync.Mutex
	var closed bool
	var first error
	closeBoth := func(e error) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		closed, first = true, e
		client.Close()
		target.Close()
	}
	firstErr := func() error {
		mu.Lock()
		defer mu.Unlock()
		return first
	}
	stop := context.AfterFunc(ctx, func() { closeBoth(ctx.Err()) })
	defer stop()

	var wg sync.WaitGroup
	copyHalf := func(dst, src net.Conn, n *int64) {
		defer wg.Done()
		var e error
		*n, e = io.Copy(dst, src)
		if e != nil {
			closeBoth(e)
			return
		}
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
	}
	wg.Add(2)
	go copyHalf(target, client, &up)
	go copyHalf(client, target, &down)
	wg.Wait()
	stop()
	err = firstErr()
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return up, down, err
}

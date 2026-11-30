package socks5

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// proxy serves one SOCKS5 session on a loopback listener and returns its
// address and a channel with the result.
func proxy(t *testing.T, dial DialFunc) (string, <-chan Result) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	res := make(chan Result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		res <- Serve(context.Background(), c, dial)
	}()
	return ln.Addr().String(), res
}

func client(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
	t.Cleanup(func() { c.Close() })
	return c
}

func send(t *testing.T, c net.Conn, b ...byte) {
	t.Helper()
	_, err := c.Write(b)
	require.NoError(t, err)
}

func expect(t *testing.T, c net.Conn, want ...byte) {
	t.Helper()
	got := make([]byte, len(want))
	_, err := io.ReadFull(c, got)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// readReply reads a reply and returns its code and bound address.
func readReply(t *testing.T, c net.Conn) (byte, string) {
	t.Helper()
	var hdr [4]byte
	_, err := io.ReadFull(c, hdr[:])
	require.NoError(t, err)
	n := 4
	if hdr[3] == atypIPv6 {
		n = 16
	}
	addr := make([]byte, n+2)
	_, err = io.ReadFull(c, addr)
	require.NoError(t, err)
	ip := net.IP(addr[:n])
	return hdr[1], net.JoinHostPort(ip.String(), fmt.Sprint(binary.BigEndian.Uint16(addr[n:])))
}

func connectDomain(t *testing.T, c net.Conn, host string, port uint16) {
	t.Helper()
	send(t, c, version, 1, methodNoAuth)
	expect(t, c, version, methodNoAuth)
	req := []byte{version, cmdConnect, 0, atypDomain, byte(len(host))}
	req = append(req, host...)
	req = binary.BigEndian.AppendUint16(req, port)
	send(t, c, req...)
}

// echoServer echoes until the client half-closes, then closes.
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

func TestConnectAndRelay(t *testing.T) {
	echo := echoServer(t)
	var asked string
	addr, res := proxy(t, func(ctx context.Context, address string) (net.Conn, error) {
		asked = address
		return net.Dial("tcp", echo)
	})
	c := client(t, addr)
	connectDomain(t, c, "example.test", 443)
	code, bnd := readReply(t, c)
	require.Equal(t, ReplyText(Succeeded), ReplyText(code))
	require.Equal(t, "example.test:443", asked)

	send(t, c, []byte("hello")...)
	require.NoError(t, c.(*net.TCPConn).CloseWrite()) // half-close: the echo must still come back
	got, err := io.ReadAll(c)
	require.NoError(t, err)
	require.Equal(t, "hello", string(got))

	r := <-res
	require.NoError(t, r.Err)
	require.Equal(t, int64(5), r.Up)
	require.Equal(t, int64(5), r.Down)
	require.Equal(t, "example.test:443", r.Target)
	// The reply's bound address is the outbound connection's local address.
	require.Equal(t, r.Local, bnd)
}

func TestAddressTypes(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  []byte
		want string
	}{
		{"ipv4", []byte{atypIPv4, 93, 184, 216, 34, 0x01, 0xbb}, "93.184.216.34:443"},
		{"ipv6", append(append([]byte{atypIPv6}, net.ParseIP("2001:db8::1")...), 0x00, 0x50), "[2001:db8::1]:80"},
		{"domain", append([]byte{atypDomain, 11}, append([]byte("example.org"), 0x1f, 0x90)...), "example.org:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := make(chan string, 1)
			addr, _ := proxy(t, func(_ context.Context, a string) (net.Conn, error) {
				asked <- a
				return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
			})
			c := client(t, addr)
			send(t, c, version, 1, methodNoAuth)
			expect(t, c, version, methodNoAuth)
			send(t, c, append([]byte{version, cmdConnect, 0}, tc.req...)...)
			code, _ := readReply(t, c)
			require.Equal(t, ReplyText(ConnectionRefused), ReplyText(code))
			require.Equal(t, tc.want, <-asked)
		})
	}
}

func TestRefusals(t *testing.T) {
	var dialed atomic.Bool
	noDial := func(context.Context, string) (net.Conn, error) {
		dialed.Store(true)
		return nil, errors.New("no")
	}

	t.Run("no acceptable auth method", func(t *testing.T) {
		addr, res := proxy(t, noDial)
		c := client(t, addr)
		send(t, c, version, 1, 0x02) // username/password only
		expect(t, c, version, methodNone)
		r := <-res
		require.Error(t, r.Err)
	})
	t.Run("BIND", func(t *testing.T) {
		addr, _ := proxy(t, noDial)
		c := client(t, addr)
		send(t, c, version, 1, methodNoAuth)
		expect(t, c, version, methodNoAuth)
		send(t, c, version, 0x02, 0, atypIPv4, 127, 0, 0, 1, 0, 80)
		code, _ := readReply(t, c)
		require.Equal(t, ReplyText(CommandNotSupported), ReplyText(code))
	})
	t.Run("UDP ASSOCIATE", func(t *testing.T) {
		addr, _ := proxy(t, noDial)
		c := client(t, addr)
		send(t, c, version, 1, methodNoAuth)
		expect(t, c, version, methodNoAuth)
		send(t, c, version, 0x03, 0, atypIPv4, 0, 0, 0, 0, 0, 0)
		code, _ := readReply(t, c)
		require.Equal(t, ReplyText(CommandNotSupported), ReplyText(code))
	})
	t.Run("unknown address type", func(t *testing.T) {
		addr, _ := proxy(t, noDial)
		c := client(t, addr)
		send(t, c, version, 1, methodNoAuth)
		expect(t, c, version, methodNoAuth)
		send(t, c, version, cmdConnect, 0, 0x09)
		code, _ := readReply(t, c)
		require.Equal(t, ReplyText(AddressTypeNotSupported), ReplyText(code))
	})
	t.Run("SOCKS4", func(t *testing.T) {
		addr, res := proxy(t, noDial)
		c := client(t, addr)
		send(t, c, 0x04, 0x01, 0, 80, 127, 0, 0, 1, 0)
		r := <-res
		require.Error(t, r.Err)
	})
	require.False(t, dialed.Load())
}

func TestReplyFor(t *testing.T) {
	op := func(e error) error { return &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", e)} }
	for _, tc := range []struct {
		err  error
		want byte
	}{
		{&net.DNSError{Err: "no such host", Name: "x.invalid", IsNotFound: true}, HostUnreachable},
		{op(syscall.ECONNREFUSED), ConnectionRefused},
		{op(syscall.ENETUNREACH), NetworkUnreachable},
		{op(syscall.EADDRNOTAVAIL), NetworkUnreachable},
		{op(syscall.EHOSTUNREACH), HostUnreachable},
		{fmt.Errorf("dial: %w", context.DeadlineExceeded), TTLExpired},
		{errors.New("something else"), GeneralFailure},
	} {
		require.Equal(t, ReplyText(tc.want), ReplyText(ReplyFor(tc.err)))
	}
}

func TestContextEndsRelay(t *testing.T) {
	echo := echoServer(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan Result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			res <- Result{Err: err}
			return
		}
		res <- Serve(ctx, c, func(context.Context, string) (net.Conn, error) { return net.Dial("tcp", echo) })
	}()
	c := client(t, ln.Addr().String())
	connectDomain(t, c, "example.test", 80)
	code, _ := readReply(t, c)
	require.Equal(t, ReplyText(Succeeded), ReplyText(code))
	cancel()
	select {
	case r := <-res:
		require.ErrorIs(t, r.Err, context.Canceled)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "relay did not stop when the context ended")
	}
}

type netDown struct{}

func (netDown) Error() string        { return "interface is down" }
func (netDown) Is(target error) bool { return target == syscall.ENETDOWN }

func TestReplyForInterfaceDown(t *testing.T) {
	require.Equal(t, ReplyText(NetworkUnreachable), ReplyText(ReplyFor(fmt.Errorf("en0: %w", netDown{}))))
}

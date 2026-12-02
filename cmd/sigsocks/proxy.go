package main

import (
	"context"
	"flag"
	"log"
	"net"
	"strings"
	"time"

	"github.com/darinpp/sigsocks/internal/egress"
	"github.com/darinpp/sigsocks/internal/peer"
	"github.com/darinpp/sigsocks/internal/server"
	"github.com/darinpp/sigsocks/internal/socks5"
)

// proxyFlags are the flags launch and serve share.
type proxyFlags struct {
	iface   string
	dns     string
	verbose bool
}

func addProxyFlags(fs *flag.FlagSet) *proxyFlags {
	p := &proxyFlags{}
	fs.StringVar(&p.iface, "interface", egress.Auto, "network `interface` all traffic and DNS queries go out of, or "+
		egress.Auto+" for the one macOS uses for the internet, never a tunnel")
	fs.StringVar(&p.dns, "dns", strings.Join(egress.DefaultDNS, ","),
		"DNS `servers`, queried over the interface: comma-separated IPs (optionally ip:port), or "+
			egress.NetworkDNS+" for the ones the interface's network provides")
	fs.BoolVar(&p.verbose, "v", false, "verbose: log every connection with its destination, addresses and byte counts")
	fs.BoolVar(&p.verbose, "verbose", false, "same as -v")
	return p
}

func (p *proxyFlags) egress() (*egress.Egress, error) {
	var servers []string
	for _, s := range strings.Split(p.dns, ",") {
		if s = strings.TrimSpace(s); s != "" {
			servers = append(servers, s)
		}
	}
	return egress.New(p.iface, servers)
}

// socksHandler serves SOCKS5 through eg, calling onAccept first if it isn't
// nil.
func socksHandler(eg *egress.Egress,
	logger *log.Logger, verbose bool, onAccept func(peer.Result),
) server.Handler {
	return func(ctx context.Context, conn *net.UnixConn, p peer.Result) {
		if onAccept != nil {
			onAccept(p)
		}
		start := time.Now()
		r := socks5.Serve(ctx, conn, eg.Dial)
		took := time.Since(start).Round(time.Millisecond)
		switch {
		case r.Reply != socks5.Succeeded && (r.Target != "" || verbose):
			logger.Printf("connect failed pid=%d target=%s reply=%q err=%q", p.PID, r.Target, socks5.ReplyText(r.Reply), errText(r.Err))
		case verbose && r.Reply == socks5.Succeeded:
			logger.Printf("conn pid=%d target=%s remote=%s local=%s up=%d down=%d time=%v%s",
				p.PID, r.Target, r.Remote, r.Local, r.Up, r.Down, took, errSuffix(r.Err))
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func errSuffix(err error) string {
	if err == nil {
		return ""
	}
	return " err=" + `"` + err.Error() + `"`
}

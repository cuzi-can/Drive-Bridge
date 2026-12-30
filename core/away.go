package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"crypto/tls"

	"tailscale.com/envknob"
	"tailscale.com/net/netmon"
	"tailscale.com/tsnet"
)

// Away connects paired devices that are not on the same network. DriveBridge
// becomes a device in the user's own Tailscale network, which finds a way
// between the two, and passes the data along where there is no direct one. Our
// own encryption and pairing apply on top, exactly as at home.

const awayPort = 47810

type away struct {
	srv    *tsnet.Server
	status string // starting, sign-in, on, error
	url    string // where to sign in
	ip     string
	err    string
	direct string // how the other device was last reached
}

type awayState struct {
	On     bool   `json:"on"`
	Status string `json:"status"`
	URL    string `json:"url"`
	Err    string `json:"err"`
	Path   string `json:"path"`
}

var (
	awayRange4 = netip.MustParsePrefix("100.64.0.0/10")
	awayRange6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// isAway reports whether an address, with or without port, is a Tailscale one.
func isAway(addr string) bool {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		addr = h
	}
	ip, err := netip.ParseAddr(addr)
	return err == nil && (awayRange4.Contains(ip.Unmap()) || awayRange6.Contains(ip))
}

// Android does not let native code list the network interfaces, so the app does.
type androidIf struct {
	Name  string
	Index int
	MTU   int
	Addrs []string
}

var (
	ifsMu    sync.Mutex
	ifs      []netmon.Interface
	ifsReady = make(chan struct{})
	ifsOnce  sync.Once
)

func setInterfaces(l []androidIf, def string) {
	var out []netmon.Interface
	for _, a := range l {
		i := netmon.Interface{Interface: &net.Interface{Index: a.Index, MTU: a.MTU, Name: a.Name,
			Flags: net.FlagUp | net.FlagRunning | net.FlagBroadcast | net.FlagMulticast}, AltAddrs: []net.Addr{}}
		for _, s := range a.Addrs {
			if ip, n, err := net.ParseCIDR(s); err == nil {
				i.AltAddrs = append(i.AltAddrs, &net.IPNet{IP: ip, Mask: n.Mask})
			}
		}
		out = append(out, i)
	}
	ifsMu.Lock()
	ifs = out
	ifsMu.Unlock()
	setDefaultInterface(def)
	ifsOnce.Do(func() { close(ifsReady) })
}

func (c *Core) awayFlag() string { return filepath.Join(c.dataDir, "away-on") }

// resumeAway switches it on again if it was on when the program last ran.
func (c *Core) resumeAway() {
	if _, err := os.Stat(c.awayFlag()); err == nil {
		c.setAway(true)
	}
}

func (c *Core) setAway(on bool) {
	c.mu.Lock()
	a := c.away
	if on == (a != nil) {
		c.mu.Unlock()
		return
	}
	if !on {
		c.away = nil
		c.mu.Unlock()
		os.Remove(c.awayFlag())
		if l := c.current(); l != nil && l.away {
			c.disconnect(false)
		}
		if a.srv != nil {
			go a.srv.Close()
		}
		c.changed()
		return
	}
	a = &away{status: "starting"}
	c.away = a
	c.mu.Unlock()
	os.WriteFile(c.awayFlag(), nil, 0o600)
	c.changed()
	go c.runAway(a)
}

func (c *Core) awayUpdate(a *away, f func()) {
	c.mu.Lock()
	f()
	c.mu.Unlock()
	c.changed()
}

var notHost = regexp.MustCompile(`[^a-z0-9]+`)

func (c *Core) runAway(a *away) {
	if c.platform == "android" {
		<-ifsReady
		netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
			ifsMu.Lock()
			defer ifsMu.Unlock()
			return ifs, nil
		})
	}
	// Tailscale normally receives diagnostic logs from its programs.
	envknob.SetNoLogsNoSupport()
	dir := filepath.Join(c.dataDir, "away")
	os.MkdirAll(dir, 0o700)
	os.Setenv("TS_LOGS_DIR", dir)
	name := strings.Trim(notHost.ReplaceAllString(strings.ToLower(c.name), "-"), "-")
	srv := &tsnet.Server{Dir: dir, Hostname: strings.TrimRight("drivebridge-"+clip(name, 40), "-"), UserLogf: func(string, ...any) {}, Logf: func(string, ...any) {}}
	c.mu.Lock()
	a.srv = srv
	gone := c.away != a
	c.mu.Unlock()
	if gone {
		return
	}
	fail := func(err error) { c.awayUpdate(a, func() { a.status, a.err = "error", err.Error() }) }
	if err := srv.Start(); err != nil {
		fail(err)
		return
	}
	lc, err := srv.LocalClient()
	if err != nil {
		fail(err)
		return
	}
	ln, err := srv.Listen("tcp", ":"+strconv.Itoa(awayPort))
	if err != nil {
		fail(err)
		return
	}
	go func() {
		slots := make(chan struct{}, 8)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				c.handshake(tls.Server(conn, c.tlsConfig("")), false, false, "")
			}()
		}
	}()
	for {
		c.mu.Lock()
		gone := c.away != a
		var peer string
		if c.link != nil && c.link.away {
			peer = c.trusted[c.link.id].Away
		}
		c.mu.Unlock()
		if gone {
			srv.Close()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st, err := lc.Status(ctx)
		cancel()
		if err == nil {
			var status, url, ip, path string
			switch st.BackendState {
			case "Running":
				status = "on"
				if len(st.TailscaleIPs) > 0 {
					ip = st.TailscaleIPs[0].String()
				}
			case "NeedsLogin":
				status, url = "sign-in", st.AuthURL
			case "NeedsMachineAuth":
				status = "approval"
			default:
				status = "starting"
			}
			for _, p := range st.Peer {
				for _, x := range p.TailscaleIPs {
					if peer != "" && x.String() == peer {
						if p.CurAddr != "" {
							path = "direct"
						} else {
							path = "relayed"
						}
					}
				}
			}
			c.mu.Lock()
			diff := a.status != status || a.url != url || a.ip != ip || a.direct != path
			a.status, a.url, a.ip, a.direct = status, url, ip, path
			c.mu.Unlock()
			if diff {
				c.changed()
			}
		}
		time.Sleep(2 * time.Second)
	}
}

// awayDial reaches a Tailscale address through our own connection to that
// network, or through the Tailscale app if that is what the device uses.
func (c *Core) awayDial(addr string) (net.Conn, error) {
	c.mu.Lock()
	var srv *tsnet.Server
	ready := false
	if a := c.away; a != nil {
		srv, ready = a.srv, a.status == "on"
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if srv != nil {
		if !ready {
			return nil, errors.New("not signed in yet")
		}
		return srv.Dial(ctx, "tcp", addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

// awaySignIn opens the page where the user signs in. The phone app does this itself.
func (c *Core) awaySignIn() error {
	c.mu.Lock()
	url := ""
	if c.away != nil {
		url = c.away.url
	}
	c.mu.Unlock()
	if !strings.HasPrefix(url, "https://login.tailscale.com/") {
		return errors.New("the sign-in page is not ready yet")
	}
	return shellOpen(url)
}

// awayIP is what we tell paired devices, so that they can find us from outside.
func (c *Core) awayIP() string {
	if c.away == nil {
		return ""
	}
	return c.away.ip
}

func (c *Core) awayState() awayState {
	if c.away == nil {
		return awayState{}
	}
	return awayState{true, c.away.status, c.away.url, c.away.err, c.away.direct}
}

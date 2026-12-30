package main

import (
	"encoding/json"
	"net"
	"strconv"
	"sync"
	"time"
)

type beacon struct {
	App, ID, Name, Platform string
	Port                    int
	Reply                   bool
}

var (
	netsMu sync.Mutex
	given  []*net.IPNet // supplied by the Android app, where Go may not list interfaces
	isSet  bool
)

func setNets(l []string) {
	var out []*net.IPNet
	for _, s := range l {
		if ip, n, err := net.ParseCIDR(s); err == nil && ip.To4() != nil {
			out = append(out, &net.IPNet{IP: ip.To4(), Mask: n.Mask})
		}
	}
	netsMu.Lock()
	given, isSet = out, true
	netsMu.Unlock()
}

func localNets() []*net.IPNet {
	netsMu.Lock()
	defer netsMu.Unlock()
	if isSet {
		return given
	}
	var out []*net.IPNet
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
				out = append(out, &net.IPNet{IP: n.IP.To4(), Mask: n.Mask})
			}
		}
	}
	return out
}

func localIPs() []string {
	out := []string{}
	for _, n := range localNets() {
		out = append(out, n.IP.String())
	}
	return out
}

func (c *Core) discover() {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: c.udp})
	if err != nil {
		c.setNotice("Automatic discovery is unavailable; connect by address instead.")
		return
	}
	msg := func(reply bool) []byte {
		b, _ := json.Marshal(beacon{"drivebridge1", c.id, c.name, c.platform, c.port, reply})
		return b
	}
	go func() {
		for {
			targets := []net.IP{net.IPv4bcast}
			for _, n := range localNets() {
				if ones, bits := n.Mask.Size(); bits == 32 && ones < 31 {
					b := make(net.IP, 4)
					for i := range b {
						b[i] = n.IP[i] | ^n.Mask[i]
					}
					targets = append(targets, b)
				}
			}
			for _, t := range targets {
				conn.WriteToUDP(msg(false), &net.UDPAddr{IP: t, Port: c.udp})
			}
			c.expire()
			time.Sleep(3 * time.Second)
		}
	}()
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		var b beacon
		if json.Unmarshal(buf[:n], &b) != nil || b.App != "drivebridge1" || b.ID == c.id || len(b.ID) != 64 ||
			b.Port < 1 || b.Port > 65535 {
			continue
		}
		// Answering directly gets through a Windows firewall that drops broadcasts.
		if !b.Reply {
			conn.WriteToUDP(msg(true), from)
		}
		addr := (&net.TCPAddr{IP: from.IP, Port: b.Port}).String()
		now := time.Now()
		c.mu.Lock()
		p := c.seen[b.ID]
		fresh := p == nil || p.Addr != addr
		if p == nil && len(c.seen) < 50 {
			p = &Peer{ID: b.ID, first: now}
			c.seen[b.ID] = p
		}
		if p != nil {
			p.Name, p.Platform, p.Addr, p.last = clip(b.Name, 60), b.Platform, addr, now
		}
		c.mu.Unlock()
		if fresh {
			c.changed()
		}
	}
}

func (c *Core) expire() {
	gone := false
	c.mu.Lock()
	for id, p := range c.seen {
		if time.Since(p.last) > 13*time.Second {
			delete(c.seen, id)
			gone = true
		}
	}
	c.mu.Unlock()
	if gone {
		c.changed()
	}
}

// autoConnect reconnects paired devices as soon as they can see each other.
func (c *Core) autoConnect() {
	for range time.Tick(2 * time.Second) {
		var addr, target string
		now := time.Now()
		c.mu.Lock()
		if c.link == nil && !c.paused && !c.dialing && c.pairing == nil {
			for id, t := range c.trusted {
				if now.Before(c.retry[id]) {
					continue
				}
				if p := c.seen[id]; p != nil {
					// One side goes first so that they do not dial each other at once.
					if c.id < id || now.Sub(p.first) > 5*time.Second {
						addr, target = p.Addr, id
						c.retry[id] = now.Add(6 * time.Second)
						break
					}
				} else if t.Away != "" && c.away != nil && c.away.status == "on" && now.Unix()/10%2 == 0 {
					addr, target = net.JoinHostPort(t.Away, strconv.Itoa(awayPort)), id
					c.retry[id] = now.Add(10 * time.Second)
					break
				} else if t.Addr != "" {
					addr, target = t.Addr, id
					c.retry[id] = now.Add(10 * time.Second)
					break
				}
			}
		}
		// Back on the same network: change to the faster direct connection, but
		// not in the middle of something.
		if l := c.link; l != nil && l.away && !c.dialing && !now.Before(c.retry[l.id]) {
			busy := false
			for _, j := range c.jobs {
				busy = busy || j.State == "running"
			}
			if p := c.seen[l.id]; p != nil && !busy && (c.id < l.id || now.Sub(p.first) > 12*time.Second) {
				addr, target = p.Addr, l.id
				c.retry[l.id] = now.Add(20 * time.Second)
			}
		}
		c.mu.Unlock()
		if target != "" {
			c.dial(addr, target, false)
		}
	}
}

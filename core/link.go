package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/hashicorp/yamux"
)

// Link is the encrypted connection to the other device. It is multiplexed, so
// whichever side managed to dial, both can send requests over it.
type Link struct {
	id, name, platform string
	away               bool // over the internet: files only
	sess               *yamux.Session
	client             *http.Client
}

type hello struct {
	Name, Platform string
	Port           int
	Away           string // address in the Tailscale network, if it has one
	Trust          bool   // I have paired with you before
	Pair           bool   // the user asked to pair (caller only)
	Manual         bool   // the user asked for this connection (caller only)
	Busy           bool   // not accepting connections now
}

func (c *Core) tlsConfig(expect string) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{c.cert}, MinVersion: tls.VersionTLS13,
		ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true,
		// There is no certificate authority: a device is identified by the
		// hash of its certificate, which is checked against the paired list.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || expect != "" && certID(raw[0]) != expect {
				return errors.New("a different device answered at this address")
			}
			return nil
		},
	}
}

func writeMsg(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...))
	return err
}

func readMsg(r io.Reader, v any) error {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return err
	}
	l := binary.BigEndian.Uint32(n[:])
	if l > 1<<16 {
		return errors.New("bad message")
	}
	b := make([]byte, l)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func (c *Core) listen(port int) error {
	var ln net.Listener
	var err error
	for i := 0; i < 10; i++ {
		if ln, err = net.Listen("tcp", ":"+strconv.Itoa(port+i)); err == nil {
			c.port = port + i
			break
		}
	}
	if err != nil {
		return err
	}
	slots := make(chan struct{}, 16)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					c.handshake(tls.Server(conn, c.tlsConfig("")), false, false, "")
				}()
			default:
				conn.Close()
			}
		}
	}()
	return nil
}

// dial connects to addr. manual means the user pressed a button.
func (c *Core) dial(addr, expect string, manual bool) error {
	c.mu.Lock()
	if c.dialing {
		c.mu.Unlock()
		return errors.New("already connecting")
	}
	c.dialing = true
	if manual {
		c.paused, c.notice = false, ""
	}
	c.mu.Unlock()
	c.changed()
	defer func() {
		c.mu.Lock()
		c.dialing = false
		c.mu.Unlock()
		c.changed()
	}()
	var conn net.Conn
	var err error
	if isAway(addr) {
		conn, err = c.awayDial(addr)
	} else {
		conn, err = net.DialTimeout("tcp", addr, 5*time.Second)
	}
	if err != nil {
		return errors.New("could not reach the other device: make sure DriveBridge is open on it and both are on the same network")
	}
	return c.handshake(tls.Client(conn, c.tlsConfig(expect)), true, manual, addr)
}

func (c *Core) handshake(conn *tls.Conn, caller, manual bool, addr string) (err error) {
	defer func() {
		if err != nil {
			conn.Close()
		}
	}()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err = conn.Handshake(); err != nil {
		return err
	}
	cs := conn.ConnectionState()
	id := certID(cs.PeerCertificates[0].Raw)
	if id == c.id {
		return errors.New("that is this device")
	}
	c.mu.Lock()
	t, trust := c.trusted[id]
	me := hello{Name: c.name, Platform: c.platform, Port: c.port, Trust: trust, Pair: manual, Manual: manual, Away: c.awayIP()}
	other := c.link != nil && c.link.id != id
	paused := c.paused
	c.mu.Unlock()
	var you hello
	if caller {
		if err = writeMsg(conn, me); err != nil {
			return err
		}
		if err = readMsg(conn, &you); err != nil {
			return err
		}
	} else {
		if err = readMsg(conn, &you); err != nil {
			return err
		}
		me.Busy = other || paused && !you.Manual
		if err = writeMsg(conn, me); err != nil {
			return err
		}
	}
	if me.Busy || you.Busy {
		return errors.New("the other device is busy or was disconnected on purpose")
	}
	you.Name = clip(you.Name, 60)
	if !me.Trust || !you.Trust {
		if caller && !manual || !caller && !you.Pair {
			return errors.New("not paired with this device")
		}
		if err = c.pair(conn, cs, caller, id, you.Name); err != nil {
			return err
		}
	}
	conn.SetDeadline(time.Time{})

	if addr == "" {
		host, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
		addr = net.JoinHostPort(host, strconv.Itoa(you.Port))
	}
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.MaxStreamWindowSize = 4 << 20
	cfg.KeepAliveInterval = 8 * time.Second
	cfg.ConnectionWriteTimeout = 20 * time.Second
	var sess *yamux.Session
	if caller {
		sess, err = yamux.Client(conn, cfg)
	} else {
		sess, err = yamux.Server(conn, cfg)
	}
	if err != nil {
		return err
	}
	far := isAway(conn.RemoteAddr().String())
	l := &Link{id: id, name: you.Name, platform: you.Platform, sess: sess, away: far}
	l.client = &http.Client{Transport: &http.Transport{
		DialContext:       func(context.Context, string, string) (net.Conn, error) { return sess.Open() },
		DisableKeepAlives: true, DisableCompression: true, WriteBufferSize: 256 << 10, ReadBufferSize: 256 << 10,
	}}
	c.mu.Lock()
	old := c.link
	c.link = l
	c.paused, c.notice = false, ""
	if far { // keep the address used at home
		addr = t.Addr
	}
	if you.Away == "" {
		you.Away = t.Away
	}
	if nt := (Trusted{Name: you.Name, Platform: you.Platform, Addr: addr, Control: t.Control, Away: you.Away}); nt != t || !trust {
		c.trusted[id] = nt
		c.saveTrusted()
	}
	c.mu.Unlock()
	if old != nil {
		old.sess.Close()
	}
	c.changed()
	go (&http.Server{Handler: c.peerHandler(l)}).Serve(sess)
	go func() {
		<-sess.CloseChan()
		c.mu.Lock()
		if c.link == l {
			c.link = nil
		}
		c.mu.Unlock()
		c.changed()
	}()
	return nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// pair shows the same six digits on both screens. The caller commits to its
// random number before seeing the other one, so somebody sitting in the middle
// of the connection cannot search for values that make the two codes agree.
func (c *Core) pair(conn *tls.Conn, cs tls.ConnectionState, caller bool, id, name string) error {
	mine := make([]byte, 32)
	rand.Read(mine)
	theirs := make([]byte, 32)
	if caller {
		h := sha256.Sum256(mine)
		if err := writeMsg(conn, h[:]); err != nil {
			return err
		}
		if err := readMsg(conn, &theirs); err != nil {
			return err
		}
		if err := writeMsg(conn, mine); err != nil {
			return err
		}
	} else {
		var commit []byte
		if err := readMsg(conn, &commit); err != nil {
			return err
		}
		if err := writeMsg(conn, mine); err != nil {
			return err
		}
		if err := readMsg(conn, &theirs); err != nil {
			return err
		}
		if h := sha256.Sum256(theirs); string(h[:]) != string(commit) {
			return errors.New("pairing check failed")
		}
	}
	if len(theirs) != 32 {
		return errors.New("pairing check failed")
	}
	key, err := cs.ExportKeyingMaterial("drivebridge pairing", nil, 32)
	if err != nil {
		return err
	}
	h := sha256.New()
	h.Write(key)
	if caller {
		io.WriteString(h, c.id+id)
		h.Write(mine)
		h.Write(theirs)
	} else {
		io.WriteString(h, id+c.id)
		h.Write(theirs)
		h.Write(mine)
	}
	n := binary.BigEndian.Uint64(h.Sum(nil)) % 1000000
	p := &Pairing{Name: name, Code: fmt.Sprintf("%03d %03d", n/1000, n%1000), decide: make(chan bool, 1)}
	c.mu.Lock()
	if c.pairing != nil {
		c.mu.Unlock()
		return errors.New("another pairing is in progress")
	}
	c.pairing = p
	c.mu.Unlock()
	c.changed()
	defer func() {
		c.mu.Lock()
		c.pairing = nil
		c.mu.Unlock()
		c.changed()
	}()

	conn.SetDeadline(time.Now().Add(2 * time.Minute))
	type answer struct {
		ok  bool
		err error
	}
	remote := make(chan answer, 1)
	go func() {
		var ok bool
		err := readMsg(conn, &ok)
		remote <- answer{ok, err}
	}()
	local, far := false, false
	for !local || !far {
		select {
		case ok := <-p.decide:
			if err := writeMsg(conn, ok); err != nil {
				return errors.New("pairing was cancelled")
			}
			if !ok {
				return errors.New("pairing was cancelled")
			}
			local = true
		case a := <-remote:
			if a.err != nil || !a.ok {
				return errors.New("pairing was cancelled or timed out on the other device")
			}
			far = true
		}
	}
	return nil
}

func (c *Core) decide(ok bool) {
	c.mu.Lock()
	if p := c.pairing; p != nil && !p.Accepted {
		p.Accepted = true
		p.decide <- ok
	}
	c.mu.Unlock()
	c.changed()
}

func (c *Core) disconnect(pause bool) {
	c.mu.Lock()
	l := c.link
	c.link = nil
	c.paused = pause
	c.mu.Unlock()
	if l != nil {
		l.sess.Close()
	}
	c.changed()
}

func (c *Core) forget(id string) {
	c.mu.Lock()
	delete(c.trusted, id)
	c.saveTrusted()
	on := c.link != nil && c.link.id == id
	c.mu.Unlock()
	if on {
		c.disconnect(false)
	}
	c.changed()
}

func (c *Core) current() *Link {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link
}

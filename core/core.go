package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Trusted struct {
	Away     string `json:"away,omitempty"`    // its address when it is not on our network
	Control  bool   `json:"control,omitempty"` // may see and use this PC's screen
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Addr     string `json:"addr"`
}

type Peer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Addr     string `json:"addr"`
	Paired   bool   `json:"paired"`
	Away     bool   `json:"away"` // can be reached from other networks
	first    time.Time
	last     time.Time
}

type Pairing struct {
	Name     string `json:"name"`
	Code     string `json:"code"`
	Accepted bool   `json:"accepted"`
	decide   chan bool
}

type Core struct {
	name, platform   string
	id               string
	cert             tls.Certificate
	dataDir, tempDir string
	port, udp        int
	quit             chan struct{}

	mu      sync.Mutex
	trusted map[string]Trusted
	seen    map[string]*Peer
	retry   map[string]time.Time
	link    *Link
	pairing *Pairing
	paused  bool
	dialing bool
	notice  string
	viewer  *viewer
	away    *away
	jobs    []*Job
	jobSeq  int
	subs    map[chan struct{}]bool
	uiGone  time.Time // when the last window disconnected; zero while one is open
	uiEver  bool
}

func newCore(name, platform, dataDir, tempDir string, udp int) (*Core, error) {
	c := &Core{name: name, platform: platform, dataDir: dataDir, tempDir: tempDir, udp: udp,
		quit: make(chan struct{}), trusted: map[string]Trusted{}, seen: map[string]*Peer{},
		retry: map[string]time.Time{}, subs: map[chan struct{}]bool{}}
	if err := c.loadIdentity(); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(filepath.Join(dataDir, "trusted.json")); err == nil {
		json.Unmarshal(b, &c.trusted)
		if c.trusted == nil {
			c.trusted = map[string]Trusted{}
		}
	}
	return c, nil
}

func certID(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

func (c *Core) loadIdentity() error {
	file := filepath.Join(c.dataDir, "identity.pem")
	b, err := os.ReadFile(file)
	if err == nil {
		c.cert, err = tls.X509KeyPair(b, b)
	}
	if err != nil {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		t := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "DriveBridge"},
			NotBefore: time.Unix(0, 0), NotAfter: time.Date(2120, 1, 1, 0, 0, 0, 0, time.UTC)}
		der, err := x509.CreateCertificate(rand.Reader, t, t, pub, key)
		if err != nil {
			return err
		}
		k, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}
		b = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k})...)
		if err := writeFileAtomic(file, b); err != nil {
			return err
		}
		if c.cert, err = tls.X509KeyPair(b, b); err != nil {
			return err
		}
	}
	c.id = certID(c.cert.Certificate[0])
	return nil
}

func writeFileAtomic(file string, b []byte) error {
	if err := os.WriteFile(file+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// saveTrusted must be called with mu held.
func (c *Core) saveTrusted() {
	b, _ := json.MarshalIndent(c.trusted, "", " ")
	writeFileAtomic(filepath.Join(c.dataDir, "trusted.json"), b)
}

func (c *Core) clearTemp() { os.RemoveAll(filepath.Join(c.tempDir, "open")) }

// changed tells every open window to refresh its state.
func (c *Core) changed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ch := range c.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (c *Core) setNotice(s string) {
	c.mu.Lock()
	c.notice = s
	c.mu.Unlock()
	c.changed()
}

func (c *Core) state() any {
	c.mu.Lock()
	defer c.mu.Unlock()
	peers := []Peer{}
	for _, p := range c.seen {
		q := *p
		t, ok := c.trusted[p.ID]
		q.Paired, q.Away = ok, t.Away != ""
		peers = append(peers, q)
	}
	for id, t := range c.trusted {
		if c.seen[id] == nil {
			peers = append(peers, Peer{ID: id, Name: t.Name, Platform: t.Platform, Paired: true, Away: t.Away != ""})
		}
	}
	var link any
	if c.link != nil {
		link = map[string]any{"id": c.link.id, "name": c.link.name, "platform": c.link.platform,
			"control": c.trusted[c.link.id].Control, "viewing": c.viewer != nil, "away": c.link.away}
	}
	var pairing any
	if c.pairing != nil {
		pairing = *c.pairing
	}
	jobs := []Job{}
	for _, j := range c.jobs {
		jobs = append(jobs, j.snapshot())
	}
	return map[string]any{
		"self":  map[string]any{"name": c.name, "platform": c.platform, "port": c.port, "addrs": localIPs(), "screen": screenSupported()},
		"peers": peers, "link": link, "pairing": pairing, "jobs": jobs, "notice": c.notice, "dialing": c.dialing, "away": c.awayState(),
	}
}

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Side is one of the two devices, seen from the one running the request.
type Side interface {
	Stat(ctx context.Context, p string) (Entry, error)
	List(ctx context.Context, p string) (Listing, error)
	Open(ctx context.Context, p string) (io.ReadCloser, int64, error)
	Put(ctx context.Context, dir, name string, size, mod int64, body io.Reader) (PutResult, error)
	Do(ctx context.Context, o Op) (string, error)
}

type localSide struct{}

func (localSide) Stat(_ context.Context, p string) (Entry, error)   { return statEntry(p) }
func (localSide) List(_ context.Context, p string) (Listing, error) { return listDir(p) }
func (localSide) Do(_ context.Context, o Op) (string, error)        { return doOp(o) }
func (localSide) Put(ctx context.Context, dir, name string, size, mod int64, body io.Reader) (PutResult, error) {
	return putFile(ctx, dir, name, size, mod, body)
}
func (localSide) Open(_ context.Context, p string) (io.ReadCloser, int64, error) {
	f, fi, err := openFile(p)
	if err != nil {
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

func openFile(p string) (*os.File, os.FileInfo, error) {
	p, _, err := check(p)
	if err != nil {
		return nil, nil, err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, nil, plain(err)
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, errors.New("this is not a regular file")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, plain(err)
	}
	return f, fi, nil
}

type remoteSide struct{ l *Link }

func (r remoteSide) do(ctx context.Context, method, path string, q url.Values, body io.Reader, size int64, hdr http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://peer"+path+"?"+q.Encode(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	res, err := r.l.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if r.l.sess.IsClosed() {
			return nil, errors.New("the other device disconnected")
		}
		return nil, errors.New("the transfer was interrupted")
	}
	if e := res.Header.Get("X-Error"); e != "" {
		res.Body.Close()
		if s, err := url.QueryUnescape(e); err == nil {
			e = s
		}
		if e == errOtherDrive.Error() {
			return nil, errOtherDrive
		}
		return nil, errors.New(e)
	}
	if res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		return nil, errors.New("the other device needs a newer version of DriveBridge for this")
	}
	return res, nil
}

func (r remoteSide) json(ctx context.Context, method, path string, q url.Values, body io.Reader, size int64, out any) error {
	res, err := r.do(ctx, method, path, q, body, size, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if json.NewDecoder(res.Body).Decode(out) != nil {
		return errors.New("the other device disconnected")
	}
	return nil
}

func (r remoteSide) Stat(ctx context.Context, p string) (e Entry, err error) {
	err = r.json(ctx, "GET", "/stat", url.Values{"path": {p}}, nil, 0, &e)
	return
}
func (r remoteSide) List(ctx context.Context, p string) (l Listing, err error) {
	err = r.json(ctx, "GET", "/list", url.Values{"path": {p}}, nil, 0, &l)
	return
}
func (r remoteSide) Do(ctx context.Context, o Op) (s string, err error) {
	b, _ := json.Marshal(o)
	err = r.json(ctx, "POST", "/op", nil, bytes.NewReader(b), int64(len(b)), &s)
	return
}
func (r remoteSide) Put(ctx context.Context, dir, name string, size, mod int64, body io.Reader) (p PutResult, err error) {
	q := url.Values{"dir": {dir}, "name": {name}, "mod": {strconv.FormatInt(mod, 10)}}
	err = r.json(ctx, "PUT", "/file", q, body, size, &p)
	return
}
func (r remoteSide) Open(ctx context.Context, p string) (io.ReadCloser, int64, error) {
	res, err := r.do(ctx, "GET", "/file", url.Values{"path": {p}}, nil, 0, nil)
	if err != nil {
		return nil, 0, err
	}
	return res.Body, res.ContentLength, nil
}

type Job struct {
	ID      int    `json:"id"`
	Kind    string `json:"kind"` // copy move delete open
	Label   string `json:"label"`
	Current string `json:"current"`
	State   string `json:"state"` // running done failed canceled
	Err     string `json:"err"`
	Result  string `json:"result"`
	Files   int64  `json:"files"`
	FilesDn int64  `json:"filesDone"`
	Total   int64  `json:"total"`
	Done    int64  `json:"done"`
	Started int64  `json:"started"`

	core   *Core
	cancel context.CancelFunc
	last   time.Time
	bytes  atomic.Int64
}

// snapshot must be called with core.mu held.
func (j *Job) snapshot() Job {
	return Job{ID: j.ID, Kind: j.Kind, Label: j.Label, Current: j.Current, State: j.State, Err: j.Err, Result: j.Result,
		Files: j.Files, FilesDn: j.FilesDn, Total: j.Total, Done: j.bytes.Load(), Started: j.Started}
}

func (j *Job) set(f func()) {
	j.core.mu.Lock()
	f()
	j.core.mu.Unlock()
	j.core.changed()
}

func (c *Core) startJob(kind, label string, run func(context.Context, *Job) error) int {
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.jobSeq++
	j := &Job{ID: c.jobSeq, Kind: kind, Label: label, State: "running", Started: time.Now().UnixMilli(), core: c, cancel: cancel}
	c.jobs = append(c.jobs, j)
	for i := 0; len(c.jobs) > 30 && i < len(c.jobs); i++ {
		if c.jobs[i].State != "running" {
			c.jobs = append(c.jobs[:i:i], c.jobs[i+1:]...)
			i--
		}
	}
	c.mu.Unlock()
	c.changed()
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				c.changed()
			}
		}
	}()
	go func() {
		defer cancel()
		err := run(ctx, j)
		close(stop)
		j.set(func() {
			switch {
			case err == nil:
				j.State = "done"
			case ctx.Err() != nil:
				j.State = "canceled"
			default:
				j.State, j.Err = "failed", err.Error()
			}
			j.Current = ""
		})
	}()
	return j.ID
}

type problems struct {
	n     int
	first string
}

func (p *problems) add(name string, err error) {
	if p.n == 0 {
		p.first = name + ": " + err.Error()
	}
	p.n++
}
func (p *problems) err() error {
	switch p.n {
	case 0:
		return nil
	case 1:
		return errors.New(p.first)
	}
	return fmt.Errorf("%d problems. First: %s", p.n, p.first)
}

func (c *Core) side(name string) (Side, error) {
	if name == "local" {
		return localSide{}, nil
	}
	if l := c.current(); name == "remote" && l != nil {
		return remoteSide{l}, nil
	}
	return nil, errors.New("the other device is not connected")
}

type node struct {
	Entry
	kids []*node
}

func (j *Job) scan(ctx context.Context, s Side, e Entry, bad *problems) *node {
	n := &node{Entry: e}
	if ctx.Err() != nil {
		return n
	}
	if !e.Dir {
		j.core.mu.Lock()
		j.Files++
		j.Total += e.Size
		j.core.mu.Unlock()
		return n
	}
	l, err := s.List(ctx, e.Path)
	if err != nil {
		bad.add(e.Name, err)
		return n
	}
	for _, k := range l.Entries {
		if k.Link && k.Dir {
			bad.add(k.Name, errors.New("skipped, it is a link to another folder"))
			continue
		}
		n.kids = append(n.kids, j.scan(ctx, s, k, bad))
	}
	return n
}

func (c *Core) transfer(fromName, toName string, paths []string, dir string, move bool) (int, error) {
	from, err := c.side(fromName)
	if err != nil {
		return 0, err
	}
	to, err := c.side(toName)
	if err != nil {
		return 0, err
	}
	kind := "copy"
	if move {
		kind = "move"
	}
	return c.startJob(kind, label(paths), func(ctx context.Context, j *Job) error {
		bad := &problems{}
		dl, err := to.List(ctx, dir)
		if err != nil {
			return fmt.Errorf("destination folder: %w", err)
		}
		var tops []*node
		for _, p := range paths {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if fromName == toName {
				if move {
					_, err := from.Do(ctx, Op{Op: "move", Path: p, Dir: dir})
					if err == nil {
						continue
					}
					if !errors.Is(err, errOtherDrive) {
						bad.add(baseName(p), err)
						continue
					}
				}
				a, b := dl.Path+dl.Sep, strings.TrimSuffix(p, dl.Sep)+dl.Sep
				if dl.Sep == `\` {
					a, b = strings.ToLower(a), strings.ToLower(b)
				}
				if strings.HasPrefix(a, b) {
					bad.add(baseName(p), errors.New("a folder cannot be copied into itself"))
					continue
				}
			}
			e, err := from.Stat(ctx, p)
			if err != nil {
				bad.add(baseName(p), err)
				continue
			}
			tops = append(tops, j.scan(ctx, from, e, bad))
		}
		for _, n := range tops {
			j.copyNode(ctx, from, to, n, dl.Path, move, bad)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return bad.err()
	}), nil
}

func baseName(p string) string {
	t := strings.TrimRight(p, `/\`)
	return t[strings.LastIndexAny(t, `/\`)+1:]
}

func label(paths []string) string {
	if len(paths) == 1 {
		return baseName(paths[0])
	}
	return fmt.Sprintf("%d items", len(paths))
}

func (j *Job) copyNode(ctx context.Context, from, to Side, n *node, dir string, move bool, bad *problems) {
	if ctx.Err() != nil {
		return
	}
	if n.Dir {
		before := bad.n
		dst, err := to.Do(ctx, Op{Op: "mkdir", Path: dir, Name: n.Name, Uniq: true})
		if err != nil {
			bad.add(n.Name, err)
			return
		}
		for _, k := range n.kids {
			j.copyNode(ctx, from, to, k, dst, move, bad)
		}
		// rm only removes empty folders, so anything that appeared or was
		// skipped in the meantime keeps its folder.
		if move && ctx.Err() == nil && bad.n == before {
			if _, err := from.Do(ctx, Op{Op: "rm", Path: n.Path}); err != nil {
				bad.add(n.Name, errors.New("copied, but the original folder was kept because it is not empty"))
			}
		}
		return
	}
	j.core.mu.Lock()
	j.Current = n.Name
	j.core.mu.Unlock()
	err := j.copyFile(ctx, from, to, n.Entry, dir)
	if err == nil && move {
		if _, e := from.Do(ctx, Op{Op: "rm", Path: n.Path}); e != nil {
			err = fmt.Errorf("copied, but the original could not be deleted: %w", e)
		}
	}
	j.core.mu.Lock()
	j.FilesDn++
	j.core.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		bad.add(n.Name, err)
	}
}

type counter struct {
	r io.Reader
	n *atomic.Int64
}

func (c counter) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n.Add(int64(n))
	return n, err
}

// copyFile succeeds only if the destination reports the same size and checksum
// as the bytes that were read, which is what makes deleting the original safe.
func (j *Job) copyFile(ctx context.Context, from, to Side, e Entry, dir string) error {
	r, size, err := from.Open(ctx, e.Path)
	if err != nil {
		return err
	}
	defer r.Close()
	h := sha256.New()
	res, err := to.Put(ctx, dir, e.Name, size, e.Mod, counter{io.TeeReader(io.LimitReader(r, size), h), &j.bytes})
	if err != nil {
		return err
	}
	if res.Size != size || res.Sum != hex.EncodeToString(h.Sum(nil)) {
		return errors.New("the copy does not match the original")
	}
	return nil
}

func (c *Core) remove(side string, paths []string) (int, error) {
	s, err := c.side(side)
	if err != nil {
		return 0, err
	}
	return c.startJob("delete", label(paths), func(ctx context.Context, j *Job) error {
		j.set(func() { j.Files = int64(len(paths)) })
		bad := &problems{}
		for _, p := range paths {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, err := s.Do(ctx, Op{Op: "trash", Path: p}); err != nil {
				bad.add(baseName(p), err)
			}
			j.set(func() { j.FilesDn++ })
		}
		return bad.err()
	}), nil
}

// Files that would run code when opened are never launched from a remote device.
var runnable = " .exe .com .bat .cmd .scr .pif .msi .msix .appx .ps1 .vbs .vbe .js .jse .wsf .wsh .hta .lnk .url .reg .cpl .jar .apk .msc .inf .scf .chm .iso .img .vhd .vhdx .application .appinstaller .settingcontent-ms .library-ms .search-ms .website "

// openTemp fetches a temporary copy and opens it with the default program. The
// Android app does the last step itself when it sees the finished job.
func (c *Core) openTemp(side, p string) (int, error) {
	s, err := c.side(side)
	if err != nil {
		return 0, err
	}
	name, err := safeName(baseName(p))
	if err != nil {
		return 0, err
	}
	if strings.Contains(runnable, " "+strings.ToLower(filepath.Ext(name))+" ") {
		return 0, errors.New("programs and shortcuts are not opened from here. Copy the file over first if you trust it")
	}
	return c.startJob("open", name, func(ctx context.Context, j *Job) error {
		target := p
		if side == "remote" {
			r, size, err := s.Open(ctx, p)
			if err != nil {
				return err
			}
			defer r.Close()
			j.set(func() { j.Total = size })
			base := filepath.Join(c.tempDir, "open")
			if err := os.MkdirAll(base, 0o700); err != nil {
				return plain(err)
			}
			if total, free := diskSpace(base); total > 0 && uint64(size) > free {
				return errors.New("not enough free space for a temporary copy")
			}
			dir, err := os.MkdirTemp(base, "")
			if err != nil {
				return plain(err)
			}
			target = filepath.Join(dir, name)
			f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return plain(err)
			}
			n, err := io.Copy(f, counter{ctxReader{ctx, r}, &j.bytes})
			if e := f.Close(); err == nil {
				err = e
			}
			if err == nil && n != size {
				err = errors.New("the transfer was interrupted")
			}
			if err != nil {
				os.RemoveAll(dir)
				return plain(err)
			}
		} else if _, _, err := check(p); err != nil {
			return err
		}
		j.set(func() { j.Result = target })
		if c.platform == "android" {
			return nil
		}
		return openLocal(target)
	}), nil
}

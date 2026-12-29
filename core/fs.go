package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Root struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
}

type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Link bool   `json:"link,omitempty"`
	Size int64  `json:"size"`
	Mod  int64  `json:"mod"` // ms
}

type Crumb struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type Listing struct {
	Path    string  `json:"path"`
	Sep     string  `json:"sep"`
	Crumbs  []Crumb `json:"crumbs"`
	Entries []Entry `json:"entries"`
}

type PutResult struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Sum  string `json:"sum"`
}

type Op struct {
	Op   string `json:"op"`   // mkdir rename move trash rm
	Path string `json:"path"` // what to act on (mkdir: parent folder)
	Dir  string `json:"dir"`  // move: destination folder
	Name string `json:"name"` // mkdir, rename
	Uniq bool   `json:"uniq"` // mkdir: pick a free name instead of failing
}

const partPrefix = ".drivebridge-"

var (
	rootsMu    sync.Mutex
	fixedRoots []Root
	nameMu     sync.Mutex // held between picking a free name and using it
)

func setRoots(r []Root) {
	rootsMu.Lock()
	fixedRoots = r
	rootsMu.Unlock()
}

func baseRoots() []Root {
	rootsMu.Lock()
	defer rootsMu.Unlock()
	if fixedRoots != nil {
		return append([]Root{}, fixedRoots...)
	}
	return systemRoots()
}

func listRoots() []Root {
	r := baseRoots()
	var wg sync.WaitGroup
	type space struct {
		i           int
		total, free uint64
	}
	ch := make(chan space, len(r))
	for i := range r {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t, f := diskSpace(r[i].Path)
			ch <- space{i, t, f}
		}()
	}
	go func() { wg.Wait(); close(ch) }()
	timeout := time.After(2 * time.Second) // a disconnected network drive can hang
	out := append([]Root{}, r...)
	for {
		select {
		case s, ok := <-ch:
			if !ok {
				return out
			}
			out[s.i].Total, out[s.i].Free = s.total, s.free
		case <-timeout:
			return out
		}
	}
}

func under(p, root string) bool {
	if caseInsensitive {
		p, root = strings.ToLower(p), strings.ToLower(root)
	}
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, sep)+sep)
}

const sep = string(filepath.Separator)

// check returns the cleaned path and the storage drive it belongs to. Nothing
// outside the listed drives can be reached (network shares, app private data).
func check(p string) (string, Root, error) {
	if p == "" || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", Root{}, errors.New("not a valid location")
	}
	p = filepath.Clean(p)
	var best Root
	for _, r := range baseRoots() {
		if under(p, r.Path) && len(r.Path) > len(best.Path) {
			best = r
		}
	}
	if best.Path != "" && !offLimits(p) {
		return p, best, nil
	}
	return "", Root{}, errors.New("that location is not on a shared drive")
}

func isRoot(p string, r Root) bool { return under(r.Path, p) }

func toEntry(p string, fi os.FileInfo) Entry {
	e := Entry{Name: filepath.Base(p), Path: p, Dir: fi.IsDir(), Size: fi.Size(), Mod: fi.ModTime().UnixMilli()}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		e.Link = true
		if t, err := os.Stat(p); err == nil {
			e.Dir, e.Size = t.IsDir(), t.Size()
		}
	}
	if e.Dir {
		e.Size = 0
	}
	return e
}

func statEntry(p string) (Entry, error) {
	p, _, err := check(p)
	if err != nil {
		return Entry{}, err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return Entry{}, plain(err)
	}
	return toEntry(p, fi), nil
}

func listDir(p string) (Listing, error) {
	p, root, err := check(p)
	if err != nil {
		return Listing{}, err
	}
	des, err := os.ReadDir(p)
	if err != nil {
		return Listing{}, plain(err)
	}
	l := Listing{Path: p, Sep: sep, Entries: make([]Entry, 0, len(des))}
	for _, d := range des {
		if strings.HasPrefix(d.Name(), partPrefix) {
			continue
		}
		if fi, err := d.Info(); err == nil {
			l.Entries = append(l.Entries, toEntry(filepath.Join(p, d.Name()), fi))
		}
	}
	for q := p; !isRoot(q, root); q = filepath.Dir(q) {
		l.Crumbs = append([]Crumb{{filepath.Base(q), q}}, l.Crumbs...)
	}
	l.Crumbs = append([]Crumb{{root.Name, root.Path}}, l.Crumbs...)
	return l, nil
}

// plain turns system errors into something a person can read.
func plain(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, io.ErrUnexpectedEOF):
		return errors.New("the connection was lost during the copy")
	case errors.Is(err, os.ErrPermission):
		return errors.New("the system does not allow access to this item")
	case errors.Is(err, os.ErrNotExist):
		return errors.New("this item no longer exists")
	case errors.Is(err, os.ErrExist):
		return errors.New("something with that name already exists")
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

var reserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

func init() {
	for _, d := range "123456789" {
		reserved["COM"+string(d)], reserved["LPT"+string(d)] = true, true
	}
}

// safeName makes a name from the other device legal here and strips any path.
func safeName(n string) (string, error) {
	n = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.TrimRight(n, " .")
	stem, _, _ := strings.Cut(n, ".")
	if reserved[strings.ToUpper(strings.TrimSpace(stem))] {
		n = "_" + n
	}
	if n == "" {
		return "", errors.New("not a valid name")
	}
	return n, nil
}

func freeName(dir, name string) string {
	p := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem, ext = name, ""
	}
	for i := 1; ; i++ {
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return p
		} else if err != nil && !errors.Is(err, os.ErrPermission) || i > 100000 {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// putFile stores a file under a temporary name and gives it its real name only
// when every byte has arrived, so an interrupted copy never looks complete.
func putFile(ctx context.Context, dir, name string, size, mod int64, body io.Reader) (PutResult, error) {
	var res PutResult
	dir, _, err := check(dir)
	if err != nil {
		return res, err
	}
	if name, err = safeName(name); err != nil {
		return res, err
	}
	if total, free := diskSpace(dir); total > 0 && uint64(size) > free {
		return res, errors.New("not enough free space at the destination")
	}
	f, err := os.CreateTemp(dir, partPrefix+"*.part")
	if err != nil {
		return res, plain(err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	h := sha256.New()
	n, err := io.CopyBuffer(struct{ io.Writer }{io.MultiWriter(f, h)}, ctxReader{ctx, body}, make([]byte, 256<<10))
	if err == nil && n != size {
		err = errors.New("the file changed or the connection dropped during the copy")
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return res, plain(err)
	}
	if mod > 0 {
		t := time.UnixMilli(mod)
		os.Chtimes(tmp, t, t)
	}
	finishFile(tmp)
	nameMu.Lock()
	defer nameMu.Unlock()
	dst := freeName(dir, name)
	if err := os.Rename(tmp, dst); err != nil {
		return res, plain(err)
	}
	touched(dst)
	return PutResult{dst, n, hex.EncodeToString(h.Sum(nil))}, nil
}

// touched is told about every path that appeared, moved or went away, so that
// the Android app can keep the phone's gallery up to date.
var touched = func(paths ...string) {}

var errOtherDrive = errors.New("different drive")

// doOp performs a change and returns the resulting path.
func doOp(o Op) (string, error) {
	p, err := change(o)
	if err == nil && o.Op != "mkdir" {
		touched(filepath.Clean(o.Path), p)
	}
	return p, err
}

func change(o Op) (string, error) {
	p, root, err := check(o.Path)
	if err != nil {
		return "", err
	}
	if o.Op != "mkdir" && isRoot(p, root) {
		return "", errors.New("a whole drive cannot be moved, renamed or deleted")
	}
	nameMu.Lock()
	defer nameMu.Unlock()
	switch o.Op {
	case "mkdir":
		n, err := safeName(o.Name)
		if err != nil {
			return "", err
		}
		dst := filepath.Join(p, n)
		if o.Uniq {
			dst = freeName(p, n)
		}
		return dst, plain(os.Mkdir(dst, 0o777))
	case "rename":
		n, err := safeName(o.Name)
		if err != nil {
			return "", err
		}
		dst := filepath.Join(filepath.Dir(p), n)
		if a, err := os.Lstat(dst); err == nil {
			if b, err := os.Lstat(p); err != nil || !os.SameFile(a, b) {
				return "", plain(os.ErrExist)
			}
		}
		return dst, plain(os.Rename(p, dst))
	case "move":
		dir, _, err := check(o.Dir)
		if err != nil {
			return "", err
		}
		if under(dir, p) {
			return "", errors.New("a folder cannot be moved into itself")
		}
		if under(filepath.Dir(p), dir) && under(dir, filepath.Dir(p)) {
			return p, nil // already there
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return "", errors.New("the destination folder is not available")
		}
		dst := freeName(dir, filepath.Base(p))
		if err := os.Rename(p, dst); err != nil {
			if crossDevice(err) {
				return "", errOtherDrive
			}
			return "", plain(err)
		}
		return dst, nil
	case "trash":
		if _, err := os.Lstat(p); err != nil {
			return "", plain(err)
		}
		return p, plain(trash(p))
	case "rm": // a single file or an empty folder, used after a verified move
		return p, plain(os.Remove(p))
	}
	return "", errors.New("unknown request")
}

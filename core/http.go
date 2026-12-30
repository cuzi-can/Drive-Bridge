package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.Header().Set("X-Error", url.QueryEscape(err.Error()))
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(v)
}

// peerHandler answers the paired device over the encrypted link.
func (c *Core) peerHandler(l *Link) http.Handler {
	m := http.NewServeMux()
	c.screenRoutes(m, l)
	m.HandleFunc("GET /roots", func(w http.ResponseWriter, r *http.Request) { reply(w, listRoots(), nil) })
	m.HandleFunc("GET /stat", func(w http.ResponseWriter, r *http.Request) {
		e, err := statEntry(r.FormValue("path"))
		reply(w, e, err)
	})
	m.HandleFunc("GET /list", func(w http.ResponseWriter, r *http.Request) {
		l, err := listDir(r.FormValue("path"))
		reply(w, l, err)
	})
	m.HandleFunc("GET /file", func(w http.ResponseWriter, r *http.Request) {
		f, fi, err := openFile(r.FormValue("path"))
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer f.Close()
		// When the viewer skips ahead it abandons the old request; stop at once
		// instead of waiting for the flow-control window to drain.
		stop := context.AfterFunc(r.Context(), func() {
			http.NewResponseController(w).SetWriteDeadline(time.Now())
		})
		defer stop()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", fi.ModTime(), f)
	})
	m.HandleFunc("GET /thumb", func(w http.ResponseWriter, r *http.Request) { sendThumb(w, r.FormValue("path")) })
	m.HandleFunc("PUT /file", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mod, _ := strconv.ParseInt(q.Get("mod"), 10, 64)
		if r.ContentLength < 0 {
			reply(w, nil, errors.New("missing size"))
			return
		}
		p, err := putFile(r.Context(), q.Get("dir"), q.Get("name"), r.ContentLength, mod, r.Body)
		reply(w, p, err)
	})
	m.HandleFunc("POST /op", func(w http.ResponseWriter, r *http.Request) {
		var o Op
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&o); err != nil {
			reply(w, nil, err)
			return
		}
		p, err := doOp(o)
		reply(w, p, err)
	})
	return m
}

var mediaTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".jfif": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp",
	".bmp": "image/bmp", ".avif": "image/avif", ".ico": "image/x-icon", ".svg": "image/svg+xml", ".heic": "image/heic", ".heif": "image/heif",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", ".webm": "video/webm", ".mkv": "video/x-matroska", ".3gp": "video/3gpp", ".ogv": "video/ogg",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".wav": "audio/wav", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".flac": "audio/flac",
	".pdf": "application/pdf",
}

func thumbHeader(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
}

func sendThumb(w http.ResponseWriter, p string) {
	b, err := thumbBytes(p)
	if err != nil {
		reply(w, nil, err)
		return
	}
	thumbHeader(w)
	w.Write(b)
}

// raw streams a file from either device to the window, with seeking.
func (c *Core) raw(w http.ResponseWriter, r *http.Request) {
	p := r.FormValue("path")
	ct := mediaTypes[strings.ToLower(path.Ext(baseName(p)))]
	if ct == "" {
		ct = "text/plain; charset=utf-8"
	}
	h := w.Header()
	head := func() {
		h.Set("Content-Type", ct)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		if ct != "application/pdf" {
			h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
		}
	}
	if r.FormValue("side") == "local" {
		f, fi, err := openFile(p)
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer f.Close()
		head()
		http.ServeContent(w, r, "", fi.ModTime(), f)
		return
	}
	s, err := c.side("remote")
	if err != nil {
		reply(w, nil, err)
		return
	}
	fwd := http.Header{}
	for _, k := range []string{"Range", "If-Range"} {
		if v := r.Header.Get(k); v != "" {
			fwd.Set(k, v)
		}
	}
	res, err := s.(remoteSide).do(r.Context(), "GET", "/file", url.Values{"path": {p}}, nil, 0, fwd)
	if err != nil {
		reply(w, nil, err)
		return
	}
	defer res.Body.Close()
	head()
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	io.CopyBuffer(struct{ io.Writer }{w}, res.Body, make([]byte, 256<<10))
}

// serveUI starts the private web server behind the window. It listens on this
// device only, and every request needs the random token from the start URL.
func (c *Core) serveUI() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	host := ln.Addr().String()
	b := make([]byte, 24)
	rand.Read(b)
	token := hex.EncodeToString(b)
	same := func(s string) bool { return subtle.ConstantTimeCompare([]byte(s), []byte(token)) == 1 }

	m := http.NewServeMux()
	page := func(w http.ResponseWriter, name, ct string) {
		b, _ := web.ReadFile("web/" + name)
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		w.Write(b)
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { page(w, "index.html", "text/html; charset=utf-8") })
	m.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) { page(w, "app.js", "text/javascript; charset=utf-8") })
	m.HandleFunc("GET /app.css", func(w http.ResponseWriter, r *http.Request) { page(w, "app.css", "text/css; charset=utf-8") })
	m.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) { page(w, "icon.png", "image/png") })
	m.HandleFunc("GET /api/events", c.events)
	m.HandleFunc("GET /api/raw", c.raw)
	m.HandleFunc("GET /api/thumb", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("side") == "local" {
			sendThumb(w, r.FormValue("path"))
			return
		}
		s, err := c.side("remote")
		if err != nil {
			reply(w, nil, err)
			return
		}
		res, err := s.(remoteSide).do(r.Context(), "GET", "/thumb", url.Values{"path": {r.FormValue("path")}}, nil, 0, nil)
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer res.Body.Close()
		thumbHeader(w)
		io.Copy(w, io.LimitReader(res.Body, 1<<20))
	})
	m.HandleFunc("GET /api/roots", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("side") == "local" {
			reply(w, listRoots(), nil)
			return
		}
		s, err := c.side("remote")
		var out []Root
		if err == nil {
			err = s.(remoteSide).json(r.Context(), "GET", "/roots", nil, nil, 0, &out)
		}
		reply(w, out, err)
	})
	m.HandleFunc("GET /api/screen", func(w http.ResponseWriter, r *http.Request) {
		s, err := c.side("remote")
		var out screenInfo
		if err == nil {
			err = s.(remoteSide).json(r.Context(), "GET", "/screen", nil, nil, 0, &out)
		}
		reply(w, out, err)
	})
	m.HandleFunc("GET /api/frame", func(w http.ResponseWriter, r *http.Request) {
		s, err := c.side("remote")
		if err != nil {
			reply(w, nil, err)
			return
		}
		res, err := s.(remoteSide).do(r.Context(), "GET", "/screen/frame", url.Values{"m": {r.FormValue("m")}, "seq": {r.FormValue("seq")}}, nil, 0, nil)
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		io.Copy(w, res.Body)
	})
	m.HandleFunc("GET /api/seen", func(w http.ResponseWriter, r *http.Request) {
		s, err := c.side("remote")
		var out any
		if err == nil {
			err = s.(remoteSide).json(r.Context(), "GET", "/screen/seen", url.Values{"n": {r.FormValue("n")}}, nil, 0, &out)
		}
		reply(w, out, err)
	})
	m.HandleFunc("GET /api/video", func(w http.ResponseWriter, r *http.Request) {
		s, err := c.side("remote")
		if err != nil {
			reply(w, nil, err)
			return
		}
		res, err := s.(remoteSide).do(r.Context(), "GET", "/screen/video", url.Values{"m": {r.FormValue("m")}}, nil, 0, nil)
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		rc := http.NewResponseController(w)
		b := make([]byte, 256<<10)
		for {
			n, err := res.Body.Read(b)
			if n > 0 {
				if _, e := w.Write(b[:n]); e != nil || rc.Flush() != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	})
	m.HandleFunc("GET /api/list", func(w http.ResponseWriter, r *http.Request) {
		s, err := c.side(r.FormValue("side"))
		var l Listing
		if err == nil {
			l, err = s.List(r.Context(), r.FormValue("path"))
		}
		reply(w, l, err)
	})
	m.HandleFunc("POST /api/{act}", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Side, To, Dir, Path, Name, ID, Addr string
			Paths                               []string
			Move, OK                            bool
			Job, M                              int
			Ev                                  []InputEvent
			Op                                  Op
		}
		// A custom header cannot be sent by another website.
		if r.Header.Get("X-DriveBridge") == "" || json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&q) != nil {
			reply(w, nil, errors.New("bad request"))
			return
		}
		var out any = true
		var err error
		switch r.PathValue("act") {
		case "connect":
			err = c.connect(q.ID, q.Addr)
		case "decide":
			c.decide(q.OK)
		case "disconnect":
			c.disconnect(true)
		case "forget":
			c.forget(q.ID)
		case "away":
			c.setAway(q.OK)
		case "awaysignin":
			err = c.awaySignIn()
		case "control":
			c.allowControl(q.ID, q.OK)
		case "input", "screenstop":
			var s Side
			if s, err = c.side("remote"); err == nil {
				b, _ := json.Marshal(map[string]any{"m": q.M, "ev": q.Ev})
				to := "/screen/input"
				if r.PathValue("act") == "screenstop" {
					to = "/screen/stop"
				}
				err = s.(remoteSide).json(r.Context(), "POST", to, nil, bytes.NewReader(b), int64(len(b)), &out)
			}
		case "transfer":
			out, err = c.transfer(q.Side, q.To, q.Paths, q.Dir, q.Move)
		case "delete":
			out, err = c.remove(q.Side, q.Paths)
		case "open":
			out, err = c.openTemp(q.Side, q.Path)
		case "op":
			var s Side
			if s, err = c.side(q.Side); err == nil {
				if q.Op.Op != "mkdir" && q.Op.Op != "rename" {
					err = errors.New("bad request")
				} else {
					out, err = s.Do(r.Context(), q.Op)
				}
			}
		case "cancel":
			c.mu.Lock()
			for _, j := range c.jobs {
				if j.ID == q.Job {
					j.cancel()
				}
			}
			c.mu.Unlock()
		case "clear":
			c.mu.Lock()
			keep := []*Job{}
			for _, j := range c.jobs {
				if j.State == "running" {
					keep = append(keep, j)
				}
			}
			c.jobs, c.notice = keep, ""
			c.mu.Unlock()
			c.changed()
		default:
			err = errors.New("bad request")
		}
		reply(w, out, err)
	})

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if t := r.URL.Query().Get("token"); r.URL.Path == "/" && same(t) {
			http.SetCookie(w, &http.Cookie{Name: "drivebridge", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if ck, err := r.Cookie("drivebridge"); err != nil || !same(ck.Value) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		m.ServeHTTP(w, r)
	})
	go (&http.Server{Handler: h}).Serve(ln)
	return "http://" + host + "/?token=" + token, nil
}

func (c *Core) connect(id, addr string) error {
	if id != "" {
		c.mu.Lock()
		if p := c.seen[id]; p != nil {
			addr = p.Addr
		} else {
			addr = c.trusted[id].Addr
		}
		c.mu.Unlock()
		if addr == "" {
			return errors.New("that device is not visible right now")
		}
	} else if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.TrimSpace(addr), "47810")
	}
	go func() {
		if err := c.dial(addr, id, true); err != nil {
			s := err.Error()
			c.setNotice(strings.ToUpper(s[:1]) + s[1:] + ".")
		}
	}()
	return nil
}

func (c *Core) events(w http.ResponseWriter, r *http.Request) {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}
	c.mu.Lock()
	c.subs[ch] = true
	c.uiGone, c.uiEver = time.Time{}, true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.subs, ch)
		if len(c.subs) == 0 {
			c.uiGone = time.Now()
		}
		c.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(15 * time.Second):
			fmt.Fprint(w, ": ping\n\n")
		case <-ch:
			b, _ := json.Marshal(c.state())
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if rc.Flush() != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

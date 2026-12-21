package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type agent struct {
	cfg    config
	secret [sha256.Size]byte
	// client is for MediaMTX only. It follows no redirect and goes through no
	// proxy, so a request can reach the two configured addresses and nothing
	// else.
	client  *http.Client
	stills  *stills
	hls     *gate
	control *gate
}

func newAgent(cfg config) *agent {
	a := &agent{
		cfg:    cfg,
		secret: sha256.Sum256([]byte(cfg.agentSecret)),
		client: &http.Client{
			Transport: &http.Transport{
				DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
				MaxIdleConnsPerHost:   64,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: 10 * time.Second,
				DisableCompression:    true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		hls:     newGate(hlsMax, hlsMaxPerCamera),
		control: newGate(controlMax, controlMax),
	}
	a.stills = newStills(a)
	return a
}

// camPath is the only path name there is: the API derives it from the camera's
// number (docs/streaming-mediamtx.md, "What is stored"). Being this narrow, a
// name can be no other address, file, regular expression or catch-all.
var camPath = regexp.MustCompile(`^live/cam-[1-9][0-9]{0,9}$`)

func (a *agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", a.health)
	mux.HandleFunc("GET /stills/live/{file}", a.still)
	mux.HandleFunc("GET /hls/live/{cam}/{file}", a.serveHLS)
	a.controlRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusNotFound, "there is nothing at this address")
	})
	return a.guard(mux)
}

// guard is in front of everything, the health check included. It also writes
// the request log: method, path, answer. Never a header, a query or a body,
// which can hold secrets.
func (a *agent) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.allowed(r) {
			slog.Warn("refused: wrong or missing secret", "from", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", `Bearer realm="agent"`)
			refuse(w, http.StatusUnauthorized, "wrong or missing secret")
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		level := slog.LevelInfo
		switch {
		case sw.status >= 500:
			level = slog.LevelWarn
		case sw.status < 400 && (r.URL.Path == "/health" || strings.HasPrefix(r.URL.Path, "/hls/")):
			level = slog.LevelDebug // several a second for every viewer
		}
		slog.Log(r.Context(), level, "request", "method", r.Method, "path", cut(r.URL.Path, 200),
			"status", sw.status, "ms", time.Since(start).Milliseconds())
	})
}

// allowed compares hashes, so neither the time taken nor the length says
// anything about the secret. The secret comes as a bearer token, or as the
// password of HTTP Basic, which is what api/internal/mediamtx sends.
func (a *agent) allowed(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		if _, got, ok = r.BasicAuth(); !ok {
			return false
		}
	}
	sum := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(sum[:], a.secret[:]) == 1
}

// health is 200 when the agent can do its work, which needs MediaMTX.
func (a *agent) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var info struct {
		Version string `json:"version"`
		Started string `json:"started"`
	}
	if status, err := a.ask(ctx, "/v3/info", &info); err != nil || status != http.StatusOK {
		refuse(w, http.StatusServiceUnavailable, "MediaMTX does not answer")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "mediamtx": info})
}

// ask reads a small answer of MediaMTX's control API.
func (a *agent) ask(ctx context.Context, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.mtxAPI+path, nil)
	if err != nil {
		return 0, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// refuse answers an error in MediaMTX's own shape, which api/internal/mediamtx
// reads. The text is always one of ours.
func refuse(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"status": "error", "error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// cause is an error's text without the address that was asked.
func cause(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return cut(err.Error(), 500)
}

func cut(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(s int) {
	w.status = s
	w.ResponseWriter.WriteHeader(s)
}

// gate limits how much goes on at once, in all and for one camera, so that one
// camera whose requests hang cannot use up everything. It never waits.
type gate struct {
	mu             sync.Mutex
	all            int
	each           map[string]int
	max, perCamera int
}

func newGate(max, perCamera int) *gate {
	return &gate{each: map[string]int{}, max: max, perCamera: perCamera}
}

func (g *gate) enter(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.all >= g.max || g.each[key] >= g.perCamera {
		return false
	}
	g.all++
	g.each[key]++
	return true
}

func (g *gate) leave(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.all--
	if g.each[key]--; g.each[key] <= 0 {
		delete(g.each, key)
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

const (
	controlTimeout = 10 * time.Second
	controlMax     = 32 // calls at once
	maxSettings    = 64 << 10
	maxAnswer      = 16 << 20
	maxForwards    = 10
)

// controlRoutes are the control calls that are passed on. MediaMTX's API can
// also redirect any camera, run commands on its host and show every setting;
// all of that ends here. There is no PATCH and no add on purpose: a refused
// patch blocks changes to every camera (docs/streaming-mediamtx.md, "Restart").
func (a *agent) controlRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v3/info", a.pass("/v3/info"))
	mux.HandleFunc("GET /v3/paths/list", a.pass("/v3/paths/list"))
	mux.HandleFunc("GET /v3/config/paths/list", a.pass("/v3/config/paths/list"))
	mux.HandleFunc("GET /v3/paths/forward-dests/list", a.forwards)

	mux.HandleFunc("GET /v3/paths/get/{name...}", a.passCamera("/v3/paths/get/"))
	mux.HandleFunc("GET /v3/paths/static-sources/get/{name...}", a.passCamera("/v3/paths/static-sources/get/"))
	mux.HandleFunc("GET /v3/config/paths/get/{name...}", a.passCamera("/v3/config/paths/get/"))
	mux.HandleFunc("DELETE /v3/config/paths/delete/{name...}", a.passCamera("/v3/config/paths/delete/"))
	mux.HandleFunc("POST /v3/config/paths/replace/{name...}", a.replace)

	// 403 and not 404: the API's client reads a 404 as "no such path".
	mux.HandleFunc("/v3/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusForbidden, "this control call is not passed on")
	})
}

func (a *agent) pass(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := url.Values{}
		if pageQuery(w, r, q) {
			a.send(w, r, path, q, nil)
		}
	}
}

func (a *agent) passCamera(prefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if name, ok := camera(w, r.PathValue("name")); ok {
			a.send(w, r, prefix+name, nil, nil)
		}
	}
}

// forwards: the answer holds stream keys in clear. It is for the API, which
// set them, and is not logged.
func (a *agent) forwards(w http.ResponseWriter, r *http.Request) {
	name, ok := camera(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	q := url.Values{"path": {name}}
	if pageQuery(w, r, q) {
		a.send(w, r, "/v3/paths/forward-dests/list", q, nil)
	}
}

func camera(w http.ResponseWriter, name string) (string, bool) {
	if !camPath.MatchString(name) {
		refuse(w, http.StatusBadRequest, "not a camera's path")
		return "", false
	}
	return name, true
}

// pageQuery copies the two paging numbers, checked; anything else in the query
// is dropped.
func pageQuery(w http.ResponseWriter, r *http.Request, to url.Values) bool {
	for _, k := range []string{"page", "itemsPerPage"} {
		v := r.URL.Query().Get(k)
		if v == "" {
			continue
		}
		n, err := strconv.ParseUint(v, 10, 31)
		if err != nil {
			refuse(w, http.StatusBadRequest, k+" must be a number")
			return false
		}
		to.Set(k, strconv.FormatUint(n, 10))
	}
	return true
}

// pathSettings is everything the API may set. The names are MediaMTX's. What is
// not here is refused: above all the runOn... settings, which run commands, and
// the recording ones, until recording is a feature with a volume of its own.
type pathSettings struct {
	Source         *string    `json:"source,omitempty"`
	SourceOnDemand *bool      `json:"sourceOnDemand,omitempty"`
	RTSPTransport  *string    `json:"rtspTransport,omitempty"`
	MaxReaders     *int       `json:"maxReaders,omitempty"`
	Forward        *[]forward `json:"forward,omitempty"`
}

type forward struct {
	Dest            string `json:"dest"`
	DestFingerprint string `json:"destFingerprint,omitempty"`
}

func (s pathSettings) check() error {
	switch {
	case s.Source == nil:
		// The default would quietly turn a pulled camera into a pushing one.
		return errors.New("source is required")
	case *s.Source != "publisher" && !goodAddress(*s.Source, "rtsp", "rtsps"):
		return errors.New(`source must be "publisher" or an rtsp:// or rtsps:// address`)
	case s.RTSPTransport != nil && !slices.Contains([]string{"tcp", "udp", "automatic"}, *s.RTSPTransport):
		return errors.New("rtspTransport must be tcp, udp or automatic")
	case s.MaxReaders != nil && *s.MaxReaders < 0:
		return errors.New("maxReaders must not be negative")
	case s.Forward == nil:
		return nil
	case len(*s.Forward) > maxForwards:
		return errors.New("too many forwards")
	}
	for _, f := range *s.Forward {
		if !goodAddress(f.Dest, "rtmp", "rtmps", "srt") {
			return errors.New("a forward must be an rtmp://, rtmps:// or srt:// address")
		}
	}
	return nil
}

// goodAddress: one of the schemes, and a host. Which hosts are allowed is the
// API's decision, made when the address is entered.
func goodAddress(s string, schemes ...string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 2048 && u.Hostname() != "" && slices.Contains(schemes, u.Scheme)
}

// replace is the only way settings get in. What is sent on is written again
// from what was read, so MediaMTX cannot see anything we did not.
func (a *agent) replace(w http.ResponseWriter, r *http.Request) {
	name, ok := camera(w, r.PathValue("name"))
	if !ok {
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettings))
	dec.DisallowUnknownFields()
	var s pathSettings
	if err := dec.Decode(&s); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		// Not the decoder's words: they can repeat what was sent.
		refuse(w, http.StatusBadRequest,
			"the body must be one JSON object with only source, sourceOnDemand, rtspTransport, maxReaders and forward")
		return
	}
	if err := s.check(); err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	body, err := json.Marshal(s)
	if err != nil {
		refuse(w, http.StatusBadRequest, "the settings cannot be sent on")
		return
	}
	a.send(w, r, "/v3/config/paths/replace/"+name, nil, body)
}

// send passes a checked call on and MediaMTX's answer back.
func (a *agent) send(w http.ResponseWriter, r *http.Request, path string, q url.Values, body []byte) {
	if !a.control.enter("") {
		w.Header().Set("Retry-After", "1")
		refuse(w, http.StatusServiceUnavailable, "too many control calls at once")
		return
	}
	defer a.control.leave("")
	ctx, cancel := context.WithTimeout(r.Context(), controlTimeout)
	defer cancel()
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, a.cfg.mtxAPI+path, bytes.NewReader(body))
	if err != nil {
		refuse(w, http.StatusBadGateway, "MediaMTX cannot be asked")
		return
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	var raw []byte
	if err == nil {
		defer resp.Body.Close()
		raw, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
		if err == nil && len(raw) > maxAnswer {
			err = errors.New("the answer is too large")
		}
	}
	if err != nil {
		slog.Warn("control: MediaMTX does not answer", "error", cause(err))
		refuse(w, http.StatusBadGateway, "MediaMTX does not answer")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

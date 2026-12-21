// Package mediamtx is a small client for the control API of a stock MediaMTX
// server: the path settings our streaming control service owns, and the state
// of the live paths. Written against v1.22.1 and tested on payloads captured
// from that release (testdata, see streamer/trial/capture_payloads.py).
//
// MediaMTX does not keep what is added here: a restart, or an edit of its
// settings file, empties it. Whoever uses this client owns the list of paths
// and puts it back (docs/streaming-mediamtx.md, "Restart").
//
// Nothing uses the package yet (DAN-638).
package mediamtx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	timeout  = 10 * time.Second
	pageSize = 500
	maxPages = 200
	maxBody  = 16 << 20
)

var (
	// ErrNotFound: MediaMTX has no such path.
	ErrNotFound = errors.New("mediamtx: path not found")
	// ErrExists: AddPathConfig on a path that is already there.
	ErrExists = errors.New("mediamtx: path already exists")
)

// Error is a refusal by the server other than ErrNotFound and ErrExists.
type Error struct {
	Op      string // what was asked, such as "patch path config"
	Status  int    // the HTTP status
	Message string // the server's words, or a fixed text when they could repeat an address that was sent
}

func (e *Error) Error() string {
	return fmt.Sprintf("mediamtx: %s: status %d: %s", e.Op, e.Status, e.Message)
}

// Client talks to one MediaMTX server.
type Client struct {
	base       string
	user, pass string
	http       *http.Client
}

// New returns a client for the control API at baseURL, such as
// "http://10.0.0.2:9997". An empty user sends no credentials. The address may
// not carry credentials itself, since addresses end up in error texts.
func New(baseURL, user, pass string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		// The address itself is not repeated: it may hold a password.
		return nil, errors.New("mediamtx: the base URL must be http(s)://host[:port][/path] without credentials")
	}
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		user: user,
		pass: pass,
		http: &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// ForwardDest is one place a path is sent on to. Dest holds the destination's
// stream key and MediaMTX answers it in clear: never log it, never pass it on.
type ForwardDest struct {
	Dest string `json:"dest"` // rtmp(s)://, srt:// or rtsp(s):// address
	// DestFingerprint pins the certificate of a TLS destination that has no
	// publicly trusted one.
	DestFingerprint string `json:"destFingerprint,omitempty"`
}

// PathSettings are the settings of a path that our service sets. A nil field
// is left out of the request: the server keeps its value on a patch and uses
// its default on an add or a replace. Durations are written as MediaMTX does
// ("2s", "24h").
type PathSettings struct {
	// Source is "publisher" for a camera that pushes, or the address the
	// server pulls from. Credentials in it come back as "<redacted>", so what
	// is read cannot be written back or compared.
	Source         *string `json:"source,omitempty"`
	SourceOnDemand *bool   `json:"sourceOnDemand,omitempty"`
	RTSPTransport  *string `json:"rtspTransport,omitempty"`
	MaxReaders     *int    `json:"maxReaders,omitempty"`

	// Forward is the whole list; a pointer to an empty one removes them all.
	Forward *[]ForwardDest `json:"forward,omitempty"`

	Record                *bool   `json:"record,omitempty"`
	RecordPath            *string `json:"recordPath,omitempty"`
	RecordFormat          *string `json:"recordFormat,omitempty"`
	RecordPartDuration    *string `json:"recordPartDuration,omitempty"`
	RecordSegmentDuration *string `json:"recordSegmentDuration,omitempty"`
	// RecordDeleteAfter defaults to one day on the server; "0s" keeps
	// everything. Always set it with Record.
	RecordDeleteAfter *string `json:"recordDeleteAfter,omitempty"`
}

// carriesAddress reports whether an error about these settings could repeat a
// credential or a stream key.
func (s PathSettings) carriesAddress() bool { return s.Source != nil || s.Forward != nil }

// PathConfig is a path's settings as the server holds them, defaults filled in.
type PathConfig struct {
	Name string `json:"name"`
	PathSettings
}

// Path is the state of a live path.
type Path struct {
	Name     string `json:"name"`
	ConfName string `json:"confName"`
	// Available says there is video now. Use this for "live": Online is also
	// true for a pulled camera that cannot be reached.
	Available     bool       `json:"available"`
	AvailableTime *time.Time `json:"availableTime"`
	Online        bool       `json:"online"`
	Recording     bool       `json:"recording"`
	Source        *Source    `json:"source"` // nil while nothing publishes
	Tracks        []Track    `json:"tracks2"`
	ReaderCount   uint64     `json:"readerCount"`
	InboundBytes  uint64     `json:"inboundBytes"`
	OutboundBytes uint64     `json:"outboundBytes"`
	// InboundFramesInError counts frames that arrived damaged.
	InboundFramesInError uint64 `json:"inboundFramesInError"`
	ForwardDestCount     uint64 `json:"forwardDestCount"`
}

// Source is what a path's video comes from. For a camera that pushes, ID is
// the connection's id, the same the access check was asked about.
type Source struct {
	Type string `json:"type"` // "rtspSource", "rtmpConn", "srtConn", ...
	ID   string `json:"id"`
}

// Track is one video or audio track of a live path.
type Track struct {
	Codec string `json:"codec"` // "H264", "H265", "MPEG-4 Audio", ...
}

// ListPathConfigs returns every path that is configured.
func (c *Client) ListPathConfigs(ctx context.Context) ([]PathConfig, error) {
	return list[PathConfig](ctx, c, "list path configs", "/v3/config/paths/list")
}

// GetPathConfig returns one path's settings, or ErrNotFound.
func (c *Client) GetPathConfig(ctx context.Context, name string) (PathConfig, error) {
	var out PathConfig
	err := c.onPath(ctx, "get path config", http.MethodGet, "/v3/config/paths/get/", name, nil, &out)
	return out, err
}

// AddPathConfig adds a path, or answers ErrExists.
func (c *Client) AddPathConfig(ctx context.Context, name string, s PathSettings) error {
	return c.onPath(ctx, "add path config", http.MethodPost, "/v3/config/paths/add/", name, &s, nil)
}

// PatchPathConfig changes the given settings only, or answers ErrNotFound.
//
// Do not change production paths with it. In v1.22.1 a patch the server
// refuses is still remembered inside it (GetPathConfig does not show it), and
// from then on every add, patch, replace and remove of any other path is
// refused too, until that one path is replaced or removed. ReplacePathConfig
// does not have this fault.
func (c *Client) PatchPathConfig(ctx context.Context, name string, s PathSettings) error {
	return c.onPath(ctx, "patch path config", http.MethodPatch, "/v3/config/paths/patch/", name, &s, nil)
}

// ReplacePathConfig makes the path exactly this, adding it when it is not
// there. Repeating it with the same settings does not touch a running stream,
// so it is what puts paths back after a restart. A change of Forward or of the
// recording does not touch the stream either; a change of Source,
// SourceOnDemand or MaxReaders restarts it.
func (c *Client) ReplacePathConfig(ctx context.Context, name string, s PathSettings) error {
	return c.onPath(ctx, "replace path config", http.MethodPost, "/v3/config/paths/replace/", name, &s, nil)
}

// RemovePathConfig removes a path and ends its stream, or answers ErrNotFound.
func (c *Client) RemovePathConfig(ctx context.Context, name string) error {
	return c.onPath(ctx, "remove path config", http.MethodDelete, "/v3/config/paths/delete/", name, nil, nil)
}

// ListPaths returns the state of every live path.
func (c *Client) ListPaths(ctx context.Context) ([]Path, error) {
	return list[Path](ctx, c, "list paths", "/v3/paths/list")
}

// GetPath returns the state of one live path, or ErrNotFound.
func (c *Client) GetPath(ctx context.Context, name string) (Path, error) {
	var out Path
	err := c.onPath(ctx, "get path", http.MethodGet, "/v3/paths/get/", name, nil, &out)
	return out, err
}

// list reads every page.
func list[T any](ctx context.Context, c *Client, op, path string) ([]T, error) {
	all := []T{}
	for page := 0; page < maxPages; page++ {
		var out struct {
			PageCount int `json:"pageCount"`
			Items     []T `json:"items"`
		}
		q := "?itemsPerPage=" + strconv.Itoa(pageSize) + "&page=" + strconv.Itoa(page)
		if err := c.do(ctx, op, http.MethodGet, path+q, nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Items...)
		if page+1 >= out.PageCount {
			return all, nil
		}
	}
	return nil, fmt.Errorf("mediamtx: %s: more than %d pages", op, maxPages)
}

// pathName is what our service names paths: no regular expression ("~..."),
// nothing that needs escaping.
var pathName = regexp.MustCompile(`^[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*$`)

func (c *Client) onPath(ctx context.Context, op, method, route, name string, s *PathSettings, out any) error {
	// "all" and "all_others" are MediaMTX's catch-all: adding one would let
	// any path name in.
	if !pathName.MatchString(name) || name == "all" || name == "all_others" {
		return fmt.Errorf("mediamtx: %s: not a valid path name", op)
	}
	return c.do(ctx, op, method, route+name, s, out)
}

func (c *Client) do(ctx context.Context, op, method, path string, s *PathSettings, out any) error {
	var body io.Reader
	if s != nil {
		b, err := json.Marshal(s)
		if err != nil {
			return fmt.Errorf("mediamtx: %s: %w", op, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return fmt.Errorf("mediamtx: %s: the request could not be made", op)
	}
	if s != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Only the cause: the wrapper would add the whole address.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("mediamtx: %s: %w", op, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("mediamtx: %s: reading the answer: %w", op, err)
	}
	if len(raw) > maxBody {
		return fmt.Errorf("mediamtx: %s: the answer is too large", op)
	}
	if resp.StatusCode != http.StatusOK {
		return refusal(op, resp.StatusCode, raw, s != nil && s.carriesAddress())
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("mediamtx: %s: the answer is not what this client expects: %w", op, err)
	}
	return nil
}

func refusal(op string, status int, raw []byte, secret bool) error {
	var e struct {
		Error string `json:"error"`
	}
	known := json.Unmarshal(raw, &e) == nil && e.Error != ""
	switch {
	case known && status == http.StatusNotFound:
		return ErrNotFound
	case known && status == http.StatusBadRequest && e.Error == "path already exists":
		return ErrExists
	case !known:
		// Not MediaMTX's own answer: a proxy in front, or a wrong address.
		e.Error = "no reason given"
	case status == http.StatusUnauthorized:
		e.Error = "the credentials were refused"
	case secret:
		e.Error = "refused (the reason is in the server's log)"
	}
	return &Error{Op: op, Status: status, Message: e.Error}
}

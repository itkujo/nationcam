package mediamtx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The payloads in testdata are what MediaMTX v1.22.1 answered
// (streamer/trial/capture_payloads.py); status.json holds the HTTP statuses.
func fixture(t *testing.T, name string) (int, []byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	var status map[string]int
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatal(err)
	}
	if status[name] == 0 {
		t.Fatalf("no status recorded for %s", name)
	}
	return status[name], b
}

type call struct {
	method, uri, user, pass, contentType string
	hasAuth                              bool
	body                                 string
}

// serve answers every request with one captured payload and records it.
func serve(t *testing.T, name string) (*Client, *[]call) {
	t.Helper()
	status, body := fixture(t, name)
	calls := &[]call{}
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		user, pass, ok := r.BasicAuth()
		*calls = append(*calls, call{r.Method, r.RequestURI, user, pass, r.Header.Get("Content-Type"), ok, string(b)})
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	return c, calls
}

func clientFor(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/", "control", "api-password")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ptr[T any](v T) *T { return &v }

func TestWritesSendWhatIsSetAndNothingElse(t *testing.T) {
	ctx := context.Background()
	settings := PathSettings{
		Source:            ptr("rtsp://viewer:s3cret@camera/1"),
		SourceOnDemand:    ptr(false),
		Forward:           &[]ForwardDest{{Dest: "rtmp://host/live#key"}},
		Record:            ptr(true),
		RecordDeleteAfter: ptr("0s"),
	}
	const sent = `{"source":"rtsp://viewer:s3cret@camera/1","sourceOnDemand":false,` +
		`"forward":[{"dest":"rtmp://host/live#key"}],"record":true,"recordDeleteAfter":"0s"}`
	tests := []struct {
		name, method, uri, body string
		do                      func(*Client) error
	}{
		{"add", "POST", "/v3/config/paths/add/live/cam-2", sent,
			func(c *Client) error { return c.AddPathConfig(ctx, "live/cam-2", settings) }},
		{"replace", "POST", "/v3/config/paths/replace/cam-1", sent,
			func(c *Client) error { return c.ReplacePathConfig(ctx, "cam-1", settings) }},
		{"patch", "PATCH", "/v3/config/paths/patch/cam-1", `{"maxReaders":5}`,
			func(c *Client) error { return c.PatchPathConfig(ctx, "cam-1", PathSettings{MaxReaders: ptr(5)}) }},
		{"patch removes every forward", "PATCH", "/v3/config/paths/patch/cam-1", `{"forward":[]}`,
			func(c *Client) error {
				return c.PatchPathConfig(ctx, "cam-1", PathSettings{Forward: &[]ForwardDest{}})
			}},
		{"remove", "DELETE", "/v3/config/paths/delete/cam-1", "",
			func(c *Client) error { return c.RemovePathConfig(ctx, "cam-1") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, calls := serve(t, "ok")
			if err := tt.do(c); err != nil {
				t.Fatal(err)
			}
			want := call{method: tt.method, uri: tt.uri, user: "control", pass: "api-password", hasAuth: true, body: tt.body}
			if tt.body != "" {
				want.contentType = "application/json"
			}
			if len(*calls) != 1 || (*calls)[0] != want {
				t.Errorf("sent %+v\nwant %+v", *calls, want)
			}
		})
	}
}

func TestReadPathConfigs(t *testing.T) {
	c, calls := serve(t, "config_get")
	got, err := c.GetPathConfig(context.Background(), "cam-1")
	if err != nil {
		t.Fatal(err)
	}
	if (*calls)[0].uri != "/v3/config/paths/get/cam-1" || (*calls)[0].method != "GET" {
		t.Errorf("asked %+v", (*calls)[0])
	}
	if got.Name != "cam-1" || *got.Source != "rtsp://<redacted>:<redacted>@127.0.0.1:18554/cam" ||
		*got.RTSPTransport != "tcp" || *got.Record || *got.RecordDeleteAfter != "1d" {
		t.Errorf("got %+v", got)
	}
	if want := []ForwardDest{{Dest: "rtmp://127.0.0.1:11935/live2#stream-key"}}; !reflect.DeepEqual(*got.Forward, want) {
		t.Errorf("forward %+v, want %+v", *got.Forward, want)
	}

	c, _ = serve(t, "config_list")
	all, err := c.ListPathConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range all {
		names = append(names, p.Name+" "+*p.Source)
	}
	want := []string{"cam-1 rtsp://<redacted>:<redacted>@127.0.0.1:18554/cam", "cam-3 rtsp://127.0.0.1:18999/dead", "live/cam-2 publisher"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("listed %q, want %q", names, want)
	}
}

func TestReadLivePaths(t *testing.T) {
	c, _ := serve(t, "path_get_push")
	p, err := c.GetPath(context.Background(), "live/cam-2")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "live/cam-2" || !p.Available || p.AvailableTime == nil || p.Source == nil ||
		p.Source.Type != "rtmpConn" || p.Source.ID == "" || p.InboundBytes == 0 {
		t.Errorf("got %+v", p)
	}
	if want := []Track{{Codec: "H264"}, {Codec: "MPEG-4 Audio"}}; !reflect.DeepEqual(p.Tracks, want) {
		t.Errorf("tracks %+v, want %+v", p.Tracks, want)
	}

	// A pulled camera that cannot be reached: "online", but not available.
	c, _ = serve(t, "path_get_dead_pull")
	p, err = c.GetPath(context.Background(), "cam-3")
	if err != nil {
		t.Fatal(err)
	}
	if p.Available || p.AvailableTime != nil || !p.Online {
		t.Errorf("a dead camera reads %+v", p)
	}
}

func TestListFollowsPages(t *testing.T) {
	var asked []string
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		name := "paths_list_page1"
		if r.URL.Query().Get("page") == "1" {
			name = "paths_list_page2"
		}
		_, b := fixture(t, name)
		_, _ = w.Write(b)
	})
	got, err := c.ListPaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range got {
		names = append(names, p.Name)
	}
	if want := []string{"cam-1", "cam-3", "live/cam-2"}; !reflect.DeepEqual(names, want) {
		t.Errorf("listed %q, want %q", names, want)
	}
	if want := []string{"itemsPerPage=500&page=0", "itemsPerPage=500&page=1"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}

func TestEmptyListIsNotNil(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"itemCount":0,"pageCount":0,"items":[]}`)
	})
	if got, err := c.ListPaths(context.Background()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %#v, %v", got, err)
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	secret := PathSettings{Source: ptr("rtsp://viewer:s3cret@camera/1")}
	forward := PathSettings{Forward: &[]ForwardDest{{Dest: "http://host/live#stream-key"}}}
	const withheld = "refused (the reason is in the server's log)"
	tests := []struct {
		fixture string
		do      func(*Client) error
		want    error // for errors.Is
		message string
	}{
		{"add_exists", func(c *Client) error { return c.AddPathConfig(ctx, "cam-1", secret) }, ErrExists, ""},
		{"not_found", func(c *Client) error { _, err := c.GetPathConfig(ctx, "nobody"); return err }, ErrNotFound, ""},
		{"patch_not_found", func(c *Client) error { return c.PatchPathConfig(ctx, "nobody", secret) }, ErrNotFound, ""},
		{"remove_not_found", func(c *Client) error { return c.RemovePathConfig(ctx, "nobody") }, ErrNotFound, ""},
		{"path_not_found", func(c *Client) error { _, err := c.GetPath(ctx, "nobody"); return err }, ErrNotFound, ""},
		{"bad_source", func(c *Client) error { return c.AddPathConfig(ctx, "cam-9", secret) }, nil, withheld},
		{"bad_source_url", func(c *Client) error { return c.ReplacePathConfig(ctx, "cam-9", secret) }, nil, withheld},
		{"bad_forward", func(c *Client) error { return c.PatchPathConfig(ctx, "cam-1", forward) }, nil, withheld},
		{"bad_duration", func(c *Client) error {
			return c.PatchPathConfig(ctx, "cam-1", PathSettings{RecordDeleteAfter: ptr("soon")})
		}, nil, `time: invalid duration "soon"`},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			c, _ := serve(t, tt.fixture)
			err := tt.do(c)
			if tt.want != nil {
				if !errors.Is(err, tt.want) {
					t.Errorf("got %v, want %v", err, tt.want)
				}
				return
			}
			var e *Error
			if !errors.As(err, &e) || e.Status != 400 || e.Message != tt.message {
				t.Errorf("got %v, want 400 %q", err, tt.message)
			}
		})
	}
}

// Whatever goes wrong, and even if a server repeats what it was sent, no
// error holds a credential, a stream key or the control API's password.
func TestErrorsCarryNoCredentials(t *testing.T) {
	settings := PathSettings{
		Source:  ptr("rtsp://viewer:s3cret@camera/1"),
		Forward: &[]ForwardDest{{Dest: "rtmp://host/live#stream-key"}},
	}
	echo := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": string(b) + r.Header.Get("Authorization")})
		}
	}
	gone := httptest.NewServer(nil)
	gone.Close()
	unreachable, err := New(gone.URL, "control", "api-password")
	if err != nil {
		t.Fatal(err)
	}
	clients := map[string]*Client{
		"refused":      clientFor(t, echo(400)),
		"unauthorized": clientFor(t, echo(401)),
		"failed":       clientFor(t, echo(500)),
		"not json":     clientFor(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502); _, _ = io.Copy(w, r.Body) }),
		"unreachable":  unreachable,
	}
	for name, c := range clients {
		t.Run(name, func(t *testing.T) {
			err := c.ReplacePathConfig(context.Background(), "cam-1", settings)
			if err == nil {
				t.Fatal("no error")
			}
			for _, bad := range []string{"s3cret", "viewer", "stream-key", "api-password", "Basic "} {
				if strings.Contains(err.Error(), bad) {
					t.Errorf("the error holds %q: %v", bad, err)
				}
			}
		})
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	err := c.ReplacePathConfig(context.Background(), "cam-1", PathSettings{Source: ptr("publisher")})
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusTemporaryRedirect || reached {
		t.Errorf("got %v, other server reached: %v", err, reached)
	}
}

func TestTimeouts(t *testing.T) {
	release := make(chan struct{})
	c := clientFor(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	if c.http.Timeout != timeout {
		t.Errorf("the client's own timeout is %v", c.http.Timeout)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.ListPaths(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestPathNames(t *testing.T) {
	c, calls := serve(t, "ok")
	for _, bad := range []string{"", "/", "/cam", "cam/", "a//b", "../info", "a/../b", "cam 1", "cam?x=1", "cam%2f", "~^.*$", "all", "all_others"} {
		if err := c.RemovePathConfig(context.Background(), bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("the server was asked: %+v", *calls)
	}
}

func TestNew(t *testing.T) {
	for _, bad := range []string{"", "10.0.0.2:9997", "ftp://host", "http://", "http://u:s3cret@host:9997", "http://host?x=1", "http://ho st"} {
		_, err := New(bad, "", "")
		if err == nil {
			t.Errorf("%q was accepted", bad)
		} else if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("the error repeats the address: %v", err)
		}
	}
	// Without a user no credentials are sent.
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"items":[]}`)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListPathConfigs(context.Background()); err != nil || auth != "" {
		t.Errorf("err %v, sent %q", err, auth)
	}
}

// TestAgainstARealServer runs the client on a real MediaMTX when
// MEDIAMTX_TEST_URL names one (streamer/README.md says how to start it).
func TestAgainstARealServer(t *testing.T) {
	addr := os.Getenv("MEDIAMTX_TEST_URL")
	if addr == "" {
		t.Skip("MEDIAMTX_TEST_URL is not set")
	}
	ctx := context.Background()
	c, err := New(addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	const name = "client-test/cam-1"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	settings := PathSettings{Source: ptr("publisher"), RecordDeleteAfter: ptr("0s")}
	must(c.ReplacePathConfig(ctx, name, settings))
	defer c.RemovePathConfig(ctx, name) //nolint:errcheck // already removed when the test passed
	if err := c.AddPathConfig(ctx, name, settings); !errors.Is(err, ErrExists) {
		t.Errorf("adding it again: %v", err)
	}
	must(c.PatchPathConfig(ctx, name, PathSettings{MaxReaders: ptr(3)}))
	got, err := c.GetPathConfig(ctx, name)
	must(err)
	// "0s", keep for ever, reads back as "".
	if got.Name != name || *got.Source != "publisher" || *got.MaxReaders != 3 || *got.RecordDeleteAfter != "" {
		t.Errorf("read back %+v", got)
	}
	all, err := c.ListPathConfigs(ctx)
	must(err)
	if !slices.ContainsFunc(all, func(p PathConfig) bool { return p.Name == name }) {
		t.Error("the path is not in the list")
	}
	_, err = c.ListPaths(ctx)
	must(err)
	if _, err := c.GetPath(ctx, "client-test/nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a path nobody added: %v", err)
	}
	must(c.RemovePathConfig(ctx, name))
	if _, err := c.GetPathConfig(ctx, name); !errors.Is(err, ErrNotFound) {
		t.Errorf("after removing it: %v", err)
	}
}

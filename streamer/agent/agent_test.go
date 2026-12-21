package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testSecret = "0123456789abcdef0123456789abcdef-agent"
	testHLS    = "0123456789abcdef0123456789abcdef-hls"
)

// The test binary plays ffmpeg when it is started the way the agent starts it.
// What it does depends on its input: the text of the "segment", or the camera
// at the end of the RTSP address.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "-v" && os.Args[2] == "error" {
		fakeFFmpeg()
		return
	}
	os.Exit(m.Run())
}

func fakeFFmpeg() {
	for _, e := range os.Environ() {
		if strings.Contains(e, "SECRET") {
			fmt.Fprint(os.Stderr, "the secrets are in my environment")
			os.Exit(3)
		}
	}
	input := ""
	for i, a := range os.Args {
		if a == "-i" {
			input = os.Args[i+1]
		}
	}
	if input == "pipe:0" {
		b, _ := io.ReadAll(os.Stdin)
		input = string(b)
	}
	switch {
	case strings.Contains(input, "hang"):
		time.Sleep(time.Minute)
	case strings.Contains(input, "broken"), strings.HasSuffix(input, "cam-66"):
		fmt.Fprintf(os.Stderr, "cannot open %s", input)
		os.Exit(1)
	default:
		os.Stdout.WriteString("\xff\xd8 picture")
	}
}

type call struct{ method, uri, body, auth string }

// mtx is a MediaMTX that remembers what it was asked.
type mtx struct {
	*httptest.Server
	mu    sync.Mutex
	calls []call
}

func fakeMTX(t *testing.T, h http.HandlerFunc) *mtx {
	m := &mtx{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.calls = append(m.calls, call{r.Method, r.RequestURI, string(b), r.Header.Get("Authorization")})
		m.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *mtx) seen() []call {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]call(nil), m.calls...)
}

func testAgent(t *testing.T, base string) (*agent, http.Handler) {
	t.Helper()
	a := newAgent(config{agentSecret: testSecret, hlsSecret: testHLS, mtxAPI: base, mtxHLS: base,
		mtxRTSP: "127.0.0.1:1", ffmpeg: os.Args[0], stillWorkers: 2})
	return a, a.handler()
}

func ask(h http.Handler, method, path, body string, auth ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if len(auth) == 0 {
		auth = []string{"Bearer " + testSecret}
	}
	if auth[0] != "" {
		r.Header.Set("Authorization", auth[0])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func captureLog(t *testing.T) *bytes.Buffer {
	var mu sync.Mutex
	b := &bytes.Buffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return b.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return b
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestSecretOnEveryRequest(t *testing.T) {
	log := captureLog(t)
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	_, h := testAgent(t, m.URL)
	paths := []string{"/health", "/stills/live/cam-1.jpg", "/hls/live/cam-1/index.m3u8", "/v3/info",
		"/v3/config/paths/list", "/v3/config/global/get", "/nothing", "/", "//v3/../health"}
	for _, p := range paths {
		for _, auth := range []string{"", "Bearer ", "Bearer wrong-" + testSecret, "Bearer " + testSecret + "x",
			"Bearer " + testSecret[:20], testSecret, "Bearer " + testHLS, "Basic !!", "Basic YXBpOndyb25n"} {
			w := ask(h, "GET", p, "", auth)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s with %q: %d", p, auth, w.Code)
			}
			if strings.Contains(w.Body.String(), testSecret) {
				t.Errorf("%s: the secret is in the answer", p)
			}
		}
	}
	if n := len(m.seen()); n != 0 {
		t.Errorf("MediaMTX was asked %d times without the secret", n)
	}
	r := httptest.NewRequest("GET", "/v3/info", nil)
	r.SetBasicAuth("api", testSecret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("HTTP Basic, as the API's client sends it: %d", w.Code)
	}
	if strings.Contains(log.String(), testSecret) || strings.Contains(log.String(), testHLS) {
		t.Error("a secret is in the log")
	}
}

func TestHealth(t *testing.T) {
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"version":"v1.22.1","started":"2026-12-20T00:00:00Z"}`)
	})
	_, h := testAgent(t, m.URL)
	if w := ask(h, "GET", "/health", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "v1.22.1") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	m.Close()
	if w := ask(h, "GET", "/health", ""); w.Code != 503 {
		t.Errorf("MediaMTX down: %d", w.Code)
	}
}

func TestControlCallsPassedOn(t *testing.T) {
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"status":"error","error":"path not found"}`)
	})
	_, h := testAgent(t, m.URL)
	for in, out := range map[string]string{
		"GET /v3/info": "GET /v3/info",
		"GET /v3/paths/list?itemsPerPage=500&page=2&search=x": "GET /v3/paths/list?itemsPerPage=500&page=2",
		"GET /v3/config/paths/list":                           "GET /v3/config/paths/list",
		"GET /v3/paths/get/live/cam-7":                        "GET /v3/paths/get/live/cam-7",
		"GET /v3/paths/static-sources/get/live/cam-7":         "GET /v3/paths/static-sources/get/live/cam-7",
		"GET /v3/paths/forward-dests/list?path=live/cam-7":    "GET /v3/paths/forward-dests/list?path=live%2Fcam-7",
		"GET /v3/config/paths/get/live/cam-7":                 "GET /v3/config/paths/get/live/cam-7",
		"DELETE /v3/config/paths/delete/live/cam-7":           "DELETE /v3/config/paths/delete/live/cam-7",
	} {
		method, path, _ := strings.Cut(in, " ")
		w := ask(h, method, path, "")
		calls := m.seen()
		last := calls[len(calls)-1]
		if got := last.method + " " + last.uri; got != out {
			t.Errorf("%s: MediaMTX was asked %s", in, got)
		}
		if last.auth != "" {
			t.Errorf("%s: our secret was passed on", in)
		}
		// Its status and words reach the API, whose client tells errors by them.
		if w.Code != 404 || !strings.Contains(w.Body.String(), "path not found") {
			t.Errorf("%s: %d %s", in, w.Code, w.Body)
		}
	}
}

func TestControlCallsRefused(t *testing.T) {
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	_, h := testAgent(t, m.URL)
	for call, want := range map[string]int{
		"GET /v3/config/global/get":                      403,
		"PATCH /v3/config/global/patch":                  403,
		"PATCH /v3/config/pathdefaults/patch":            403,
		"PATCH /v3/config/paths/patch/live/cam-1":        403,
		"POST /v3/config/paths/add/live/cam-1":           403,
		"POST /v3/config/internal-users/add":             403,
		"POST /v3/rtmp/conns/kick/1":                     403,
		"GET /v3/rtmp/conns/list":                        403,
		"GET /v3/recordings/list":                        403,
		"DELETE /v3/recordings/deletesegment":            403,
		"POST /v3/info":                                  403,
		"PUT /v3/config/paths/replace/live/cam-1":        403,
		"GET /v3/config/paths/delete/live/cam-1":         403,
		"DELETE /v3/config/paths/delete/all":             400,
		"DELETE /v3/config/paths/delete/all_others":      400,
		"DELETE /v3/config/paths/delete/live/cam-0":      400,
		"DELETE /v3/config/paths/delete/live/cam-1/x":    400,
		"DELETE /v3/config/paths/delete/~%5Elive":        400,
		"GET /v3/config/paths/get/live/cam-1%3Fa=b":      400,
		"GET /v3/config/paths/get/live%2F..%2F..%2Finfo": 400,
		"GET /v3/paths/get/cam-1":                        400,
		"GET /v3/paths/get/live/cam-1%0A":                400,
		"GET /v3/paths/forward-dests/list":               400,
		"GET /v3/paths/forward-dests/list?path=x":        400,
		"GET /v3/paths/list?page=-1":                     400,
		"GET /metrics":                                   404,
	} {
		method, path, _ := strings.Cut(call, " ")
		if w := ask(h, method, path, `{"source":"publisher"}`); w.Code != want {
			t.Errorf("%s: %d, want %d", call, w.Code, want)
		}
	}
	// ServeMux cleans the path and sends the caller there; it does not pass on.
	if w := ask(h, "GET", "/v3/paths/../config/global/get", ""); w.Code < 300 || w.Code > 403 {
		t.Errorf("dots: %d", w.Code)
	}
	if c := m.seen(); len(c) != 0 {
		t.Errorf("MediaMTX was asked: %v", c)
	}
}

func TestReplace(t *testing.T) {
	log := captureLog(t)
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"status":"ok"}`) })
	_, h := testAgent(t, m.URL)
	const path = "/v3/config/paths/replace/live/cam-1"
	for in, out := range map[string]string{
		`{"source":"publisher"}`: `{"source":"publisher"}`,
		`{"source":"rtsp://u:p%40ss@cam.example.com/s?a=1&b=2","sourceOnDemand":false,"rtspTransport":"tcp","maxReaders":0}`: "",
		`{"source":"publisher","forward":[]}`:                                             "",
		`{"source":"publisher","forward":[{"dest":"rtmps://a.example.com/live2#key-1"}]}`: "",
		// Of a repeated name MediaMTX gets the one that was checked.
		`{"source":"redirect","source":"publisher","maxReaders":null}`: `{"source":"publisher"}`,
	} {
		w := ask(h, "POST", path, in)
		calls := m.seen()
		if w.Code != 200 || len(calls) == 0 {
			t.Errorf("%s: %d %s", in, w.Code, w.Body)
			continue
		}
		if out == "" {
			out = in
		}
		var got, want any
		json.Unmarshal([]byte(calls[len(calls)-1].body), &got)
		json.Unmarshal([]byte(out), &want)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: sent on as %s", in, calls[len(calls)-1].body)
		}
	}
	before := len(m.seen())
	many := strings.TrimSuffix(strings.Repeat(`{"dest":"rtmp://a.example.com/x"},`, maxForwards+1), ",")
	for _, in := range []string{
		``, `[]`, `null`, `{}`, `{"source":"publisher"} {}`, `{"source":"publisher"}x`,
		`{"source":"publisher","runOnInit":"sh -c secretword"}`,
		`{"source":"publisher","runOnReady":""}`,
		`{"source":"publisher","record":true}`,
		`{"source":"publisher","recordPath":"/etc/%path"}`,
		`{"source":"publisher","srtPublishPassphrase":"x"}`,
		`{"source":"redirect"}`, `{"source":"rpiCamera"}`, `{"source":"/etc/passwd"}`, `{"source":"file:///etc/passwd"}`,
		`{"source":"http://a.example.com/x.m3u8"}`, `{"source":"udp://0.0.0.0:1"}`, `{"source":"rtsp://"}`, `{"source":"rtsp:///x"}`,
		`{"source":"publisher","rtspTransport":"multicast"}`,
		`{"source":"publisher","maxReaders":-1}`,
		`{"source":"publisher","forward":[{"dest":"http://a.example.com/x"}]}`,
		`{"source":"publisher","forward":[{"dest":""}]}`,
		`{"source":"publisher","forward":[{"dest":"rtmp://a.example.com/x","whipBearerToken":"x"}]}`,
		`{"source":"publisher","forward":[` + many + `]}`,
		`{"source":"rtsp://cam.example.com/` + strings.Repeat("a", maxSettings) + `"}`,
	} {
		w := ask(h, "POST", path, in)
		if w.Code != 400 {
			t.Errorf("%.80s: %d", in, w.Code)
		}
		if strings.Contains(w.Body.String(), "secretword") {
			t.Errorf("%.80s: the answer repeats the body", in)
		}
	}
	if n := len(m.seen()); n != before {
		t.Errorf("%d refused bodies reached MediaMTX", n-before)
	}
	for _, s := range []string{"p%40ss", "key-1", "secretword"} {
		if strings.Contains(log.String(), s) {
			t.Errorf("%q is in the log", s)
		}
	}
}

func TestHLS(t *testing.T) {
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live/cam-1/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Set-Cookie", "a=b")
			io.WriteString(w, "#EXTM3U")
		case "/live/cam-2/index.m3u8":
			w.WriteHeader(404)
			io.WriteString(w, "words of MediaMTX")
		case "/live/cam-3/index.m3u8":
			http.Redirect(w, r, "/elsewhere.m3u8", http.StatusFound)
		default:
			w.WriteHeader(500)
		}
	})
	_, h := testAgent(t, m.URL)
	w := ask(h, "GET", "/hls/live/cam-1/index.m3u8?cookieCheck=1", "")
	if w.Code != 200 || w.Body.String() != "#EXTM3U" || w.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" ||
		w.Header().Get("Set-Cookie") != "" {
		t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
	}
	if c := m.seen()[0]; c.uri != "/live/cam-1/index.m3u8" || c.auth != "Bearer "+testHLS {
		t.Errorf("asked %+v", c)
	}
	for path, want := range map[string]int{
		"/hls/live/cam-2/index.m3u8": 404, "/hls/live/cam-3/index.m3u8": 502, "/hls/live/cam-4/index.m3u8": 502,
	} {
		if w := ask(h, "GET", path, ""); w.Code != want || strings.Contains(w.Body.String(), "words") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	before := len(m.seen())
	for _, path := range []string{"/hls/live/cam-1/", "/hls/live/cam-1/x.html", "/hls/live/cam-1/..%2Fcam-2%2Findex.m3u8",
		"/hls/live/cam-1/.ts", "/hls/live/cam-1/a%3Fb.ts", "/hls/live/x/index.m3u8", "/hls/live/cam-1%2F..%2F..%2Fv3/index.m3u8",
		"/hls/cam-1/index.m3u8", "/hls/live/cam-1/" + strings.Repeat("a", 300) + ".ts"} {
		if w := ask(h, "GET", path, ""); w.Code != 400 && w.Code != 404 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if len(m.seen()) != before {
		t.Error("a bad name reached MediaMTX")
	}
}

// A camera whose segment breaks off must not look like a complete one.
func TestHLSCutShort(t *testing.T) {
	m := fakeMTX(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat("x", 5000))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	_, h := testAgent(t, m.URL)
	srv := httptest.NewServer(h)
	defer srv.Close()
	r, _ := http.NewRequest("GET", srv.URL+"/hls/live/cam-1/a.ts", nil)
	r.Header.Set("Authorization", "Bearer "+testSecret)
	resp, err := http.DefaultClient.Do(r)
	if err == nil {
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
	}
	if err == nil {
		t.Error("half a segment was answered as a whole one")
	}
}

func TestGate(t *testing.T) {
	g := newGate(3, 2)
	if !g.enter("a") || !g.enter("a") || g.enter("a") {
		t.Error("one camera is limited to 2")
	}
	if !g.enter("b") || g.enter("c") {
		t.Error("all together are limited to 3")
	}
	g.leave("a")
	if !g.enter("c") {
		t.Error("a place that was left is free")
	}
	g.leave("a")
	g.leave("b")
	g.leave("c")
	if g.all != 0 || len(g.each) != 0 {
		t.Errorf("left over: %+v", g)
	}
}

// cameras is a MediaMTX with one camera of each kind.
func cameras(t *testing.T) *mtx {
	const playlist = "#EXTM3U\n#EXTINF:2.0,\nx_main_seg0.ts\n#EXTINF:2.0,\nx_main_seg1.ts\n"
	return fakeMTX(t, func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/v3/paths/get/live/cam-404":
			w.WriteHeader(404)
		case p == "/v3/paths/get/live/cam-5":
			io.WriteString(w, `{"available":false,"online":true}`)
		case strings.HasPrefix(p, "/v3/paths/get/"):
			io.WriteString(w, `{"available":true}`)
		case strings.HasPrefix(p, "/live/cam-265/"), strings.HasPrefix(p, "/live/cam-66/"):
			w.WriteHeader(500)
		case strings.HasSuffix(p, "/main_stream.m3u8"):
			io.WriteString(w, playlist)
		case p == "/live/cam-9/x_main_seg1.ts":
			io.WriteString(w, "hang")
		case p == "/live/cam-8/x_main_seg1.ts":
			io.WriteString(w, "broken")
		case strings.HasSuffix(p, "/x_main_seg1.ts"):
			io.WriteString(w, "video")
		default:
			t.Errorf("unexpected: %s", p)
		}
	})
}

func TestStill(t *testing.T) {
	log := captureLog(t)
	a, h := testAgent(t, cameras(t).URL)
	for cam, want := range map[string]struct {
		code int
		from string
	}{
		"cam-1":   {200, "segment"},
		"cam-265": {200, "rtsp"}, // no HLS at all
		"cam-8":   {200, "rtsp"}, // a segment that cannot be decoded
		"cam-66":  {502, ""},     // neither way
		"cam-404": {404, ""},
		"cam-5":   {503, ""},
	} {
		w := ask(h, "GET", "/stills/live/"+cam+".jpg", "")
		if w.Code != want.code || w.Header().Get("X-Still-From") != want.from {
			t.Errorf("%s: %d from %q: %s", cam, w.Code, w.Header().Get("X-Still-From"), w.Body)
		}
		if w.Code == 200 && (w.Header().Get("Content-Type") != "image/jpeg" || !strings.HasPrefix(w.Body.String(), "\xff\xd8")) {
			t.Errorf("%s: not a JPEG", cam)
		}
	}
	for _, p := range []string{"cam-1", "cam-1.png", "cam-01.jpg", "..%2Fcam-1.jpg", "cam-1.jpg.jpg", ".jpg"} {
		if w := ask(h, "GET", "/stills/live/"+p, ""); w.Code != 400 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if s := log.String(); strings.Contains(s, a.stills.rtspPass) || !strings.Contains(s, "agent:***@") {
		t.Error("ffmpeg's words must be in the log, without the password:", s)
	}
	if len(a.stills.running) != 0 {
		t.Error("a finished still is still listed as running")
	}
}

// One camera that hangs holds one worker, however often it is asked for, and
// the others go on.
func TestStuckCameraDoesNotHoldUpOthers(t *testing.T) {
	m := cameras(t)
	a, h := testAgent(t, m.URL)
	var ended atomic.Int32
	for range 20 {
		go func() { ask(h, "GET", "/stills/live/cam-9.jpg", ""); ended.Add(1) }()
	}
	for len(a.stills.decode) == 0 {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	for range 3 {
		if w := ask(h, "GET", "/stills/live/cam-1.jpg", ""); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if d := time.Since(start); d > segmentTimeout-time.Second {
		t.Errorf("the good camera waited %v", d)
	}
	if n := len(a.stills.decode); n != 1 {
		t.Errorf("the stuck camera holds %d workers", n)
	}
	// It is given up on, falls back to RTSP and is answered.
	for deadline := time.Now().Add(segmentTimeout + 5*time.Second); ended.Load() < 20; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stuck camera never ended")
		}
	}
	n := 0
	for _, c := range m.seen() {
		if c.uri == "/live/cam-9/x_main_seg1.ts" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("20 requests at once made %d stills", n)
	}
}

func TestNewestSegment(t *testing.T) {
	for in, want := range map[string]string{
		"#EXTM3U\n#EXTINF:2,\na.ts\n#EXTINF:2,\r\nb.ts\r\n": "b.ts",
		"#EXTM3U\n":                        "",
		"":                                 "",
		"a.ts\nhttp://evil.example/b.ts\n": "",
		"../other/a.ts":                    "",
		"/a.ts":                            "",
		"a.mp4":                            "",
	} {
		if got := newestSegment(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestLimited(t *testing.T) {
	l := &limited{max: 4}
	if _, err := l.Write([]byte("abc")); err != nil {
		t.Error(err)
	}
	if _, err := l.Write([]byte("de")); err == nil {
		t.Error("past the limit")
	}
	d := &limited{max: 4, drop: true}
	if n, err := d.Write([]byte("abcdef")); n != 6 || err != nil || string(d.buf) != "abcd" {
		t.Error(n, err, string(d.buf))
	}
}

// The API works the same password out for its access check: do not change it
// on one side only.
func TestReadPassword(t *testing.T) {
	const want = "383a0bf79d5c1e2b49494ec8ebf2eaa0cbe73ac3be096ef86c472e55cc93f5fb"
	if got := readPassword("0123456789abcdef0123456789abcdef"); got != want {
		t.Error(got)
	}
}

func TestReadConfig(t *testing.T) {
	good := map[string]string{"AGENT_SECRET": testSecret, "HLS_SECRET": testHLS}
	c, err := readConfig(func(k string) string { return good[k] })
	if err != nil || c.listen != ":8080" || c.mtxAPI != "http://mediamtx:9997" || c.stillWorkers != 4 {
		t.Errorf("%v", err)
	}
	for k, vs := range map[string][]string{
		"AGENT_SECRET":  {"", "short", testHLS},
		"HLS_SECRET":    {"", "short"},
		"MEDIAMTX_API":  {"mediamtx:9997", "https://mediamtx:9997", "http://u:hidden@mediamtx:9997", "http://mediamtx:9997/x", "http://"},
		"MEDIAMTX_HLS":  {"ftp://mediamtx"},
		"MEDIAMTX_RTSP": {"mediamtx", ":8554"},
		"STILL_WORKERS": {"0", "x", "65"},
	} {
		for _, v := range vs {
			_, err := readConfig(func(n string) string {
				if n == k {
					return v
				}
				return good[n]
			})
			if err == nil {
				t.Errorf("%s=%q was accepted", k, v)
			} else if strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), testSecret) {
				t.Errorf("%s: the message repeats the value", k)
			}
		}
	}
}

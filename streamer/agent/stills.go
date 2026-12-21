package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// stillTimeout is the whole answer, waiting for a free worker included. The
	// API gives a capture 20 s.
	stillTimeout   = 18 * time.Second
	segmentTimeout = 5 * time.Second
	rtspTimeout    = 12 * time.Second
	rtspWorkers    = 2
	maxSegment     = 64 << 20
	maxJPEG        = 32 << 20
)

// stills makes a JPEG of what a camera shows now. Nothing is kept, so a dead
// camera never yields an old picture.
//
// One picture per camera is made at a time, and whoever asks meanwhile gets the
// same one: a camera can hold one worker, however often it is asked for. The
// slow way (RTSP) has workers of its own, so cameras that need it, or hang in
// it, never hold up the others.
type stills struct {
	a        *agent
	decode   chan struct{}
	rtsp     chan struct{}
	rtspPass string

	mu      sync.Mutex
	running map[string]*picture
}

// picture is one still being made. Its fields are set before done is closed.
type picture struct {
	done chan struct{}
	jpeg []byte
	from string // "segment" or "rtsp"
	err  *stillError
}

// stillError is an answer for the API. Its text never holds an address.
type stillError struct {
	status int
	msg    string
}

var (
	errUnknown = &stillError{http.StatusNotFound, "this camera is not on the streaming server"}
	errOffline = &stillError{http.StatusServiceUnavailable, "the camera sends no video"}
	errBusy    = &stillError{http.StatusServiceUnavailable, "too many stills at once"}
	errNoMTX   = &stillError{http.StatusBadGateway, "MediaMTX does not answer"}
	errNoStill = &stillError{http.StatusBadGateway, "no still could be made from the camera's video"}
)

var errNoWorker = errors.New("no free worker")

func newStills(a *agent) *stills {
	return &stills{
		a:        a,
		decode:   make(chan struct{}, a.cfg.stillWorkers),
		rtsp:     make(chan struct{}, rtspWorkers),
		rtspPass: readPassword(a.cfg.agentSecret),
		running:  map[string]*picture{},
	}
}

// readPassword is what the agent shows (as user "agent") when it opens RTSP.
// MediaMTX hands it to the API's access check, which works it out the same way.
// It is not the secret itself, because ffmpeg takes it on its command line.
func readPassword(agentSecret string) string {
	m := hmac.New(sha256.New, []byte(agentSecret))
	m.Write([]byte("mediamtx-read"))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *agent) still(w http.ResponseWriter, r *http.Request) {
	cam, ok := strings.CutSuffix(r.PathValue("file"), ".jpg")
	name := "live/" + cam
	if !ok || !camPath.MatchString(name) {
		refuse(w, http.StatusBadRequest, "not a camera's still")
		return
	}
	p := a.stills.get(name)
	select {
	case <-p.done:
	case <-r.Context().Done():
		return
	}
	if p.err != nil {
		if p.err == errBusy {
			w.Header().Set("Retry-After", "2")
		}
		refuse(w, p.err.status, p.err.msg)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(p.jpeg)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Still-From", p.from)
	_, _ = w.Write(p.jpeg)
}

// get joins the picture being made, or starts one. It is not tied to the
// request that started it, since others may be waiting for it too.
func (s *stills) get(name string) *picture {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.running[name]; p != nil {
		return p
	}
	p := &picture{done: make(chan struct{})}
	s.running[name] = p
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), stillTimeout)
		defer cancel()
		defer func() {
			s.mu.Lock()
			delete(s.running, name)
			s.mu.Unlock()
			close(p.done)
		}()
		p.jpeg, p.from, p.err = s.take(ctx, name)
	}()
	return p
}

func (s *stills) take(ctx context.Context, name string) ([]byte, string, *stillError) {
	// Asked first, because this answers for a dead camera at once. "available"
	// and not "online", which is true for a camera that cannot be reached.
	var path struct {
		Available bool `json:"available"`
	}
	ask, cancel := context.WithTimeout(ctx, 3*time.Second)
	status, err := s.a.ask(ask, "/v3/paths/get/"+name, &path)
	cancel()
	switch {
	case err != nil:
		slog.Warn("still: MediaMTX does not answer", "camera", name, "error", cause(err))
		return nil, "", errNoMTX
	case status == http.StatusNotFound:
		return nil, "", errUnknown
	case status != http.StatusOK:
		return nil, "", errNoMTX
	case !path.Available:
		return nil, "", errOffline
	}

	jpeg, err := with(ctx, s.decode, segmentTimeout, func(ctx context.Context) ([]byte, error) {
		return s.fromSegment(ctx, name)
	})
	if err == nil {
		return jpeg, "segment", nil
	}
	if errors.Is(err, errNoWorker) {
		return nil, "", errBusy
	}
	slog.Info("still: no picture from HLS, trying RTSP", "camera", name, "error", cause(err))
	jpeg, err = with(ctx, s.rtsp, rtspTimeout, func(ctx context.Context) ([]byte, error) {
		return s.fromRTSP(ctx, name)
	})
	if err == nil {
		return jpeg, "rtsp", nil
	}
	if errors.Is(err, errNoWorker) {
		return nil, "", errBusy
	}
	slog.Warn("still: failed", "camera", name, "error", cause(err))
	return nil, "", errNoStill
}

// with runs f on one of the workers, for at most limit.
func with(ctx context.Context, workers chan struct{}, limit time.Duration, f func(context.Context) ([]byte, error)) ([]byte, error) {
	select {
	case workers <- struct{}{}:
	case <-ctx.Done():
		return nil, errNoWorker
	}
	defer func() { <-workers }()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return f(ctx)
}

// fromSegment decodes the keyframe the newest complete segment starts with.
func (s *stills) fromSegment(ctx context.Context, name string) ([]byte, error) {
	raw, err := s.readHLS(ctx, name, hlsPlaylist, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("playlist: %w", err)
	}
	file := newestSegment(string(raw))
	if file == "" {
		return nil, errors.New("playlist: no segment")
	}
	if raw, err = s.readHLS(ctx, name, file, maxSegment); err != nil {
		return nil, fmt.Errorf("segment: %w", err)
	}
	return s.ffmpeg(ctx, raw, "-protocol_whitelist", "pipe", "-skip_frame", "nokey", "-f", "mpegts", "-i", "pipe:0")
}

func (s *stills) readHLS(ctx context.Context, name, file string, max int64) ([]byte, error) {
	resp, err := s.a.getHLS(ctx, name, file)
	if err != nil {
		return nil, errors.New(cause(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err == nil && int64(len(raw)) > max {
		err = errors.New("too large")
	}
	return raw, err
}

// newestSegment is the last file of a playlist, or "" when that is not a plain
// .ts name beside it.
func newestSegment(playlist string) string {
	last := ""
	for line := range strings.Lines(playlist) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			last = line
		}
	}
	if !hlsFile.MatchString(last) || !strings.HasSuffix(last, ".ts") {
		return ""
	}
	return last
}

// fromRTSP is for a camera without a segment: it has only just come up, or it
// sends H.265, which HLS as we make it cannot carry. It waits for the next
// keyframe.
func (s *stills) fromRTSP(ctx context.Context, name string) ([]byte, error) {
	return s.ffmpeg(ctx, nil, "-protocol_whitelist", "rtsp,rtp,tcp", "-rtsp_transport", "tcp", "-timeout", "5000000",
		"-skip_frame", "nokey", "-i", "rtsp://agent:"+s.rtspPass+"@"+s.a.cfg.mtxRTSP+"/"+name)
}

// ffmpeg turns one frame of the input into a JPEG, on one thread.
func (s *stills) ffmpeg(ctx context.Context, stdin []byte, input ...string) ([]byte, error) {
	args := append([]string{"-v", "error", "-threads", "1"}, input...)
	args = append(args, "-map", "0:v:0", "-frames:v", "1", "-q:v", "2", "-threads", "1",
		"-f", "image2pipe", "-c:v", "mjpeg", "pipe:1")
	cmd := exec.CommandContext(ctx, s.a.cfg.ffmpeg, args...)
	// Not our environment, which holds the secrets.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.WaitDelay = time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, words := &limited{max: maxJPEG}, &limited{max: 4 << 10, drop: true}
	cmd.Stdout, cmd.Stderr = out, words
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, errors.New("ffmpeg: out of time")
	}
	if err == nil && bytes.HasPrefix(out.buf, []byte{0xff, 0xd8}) {
		used := cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		slog.Info("still made", "bytes", len(out.buf), "ffmpeg_cpu_ms", used.Milliseconds())
		return out.buf, nil
	}
	// ffmpeg repeats the address it was given.
	said := strings.ReplaceAll(strings.TrimSpace(string(words.buf)), s.rtspPass, "***")
	return nil, fmt.Errorf("ffmpeg: %v: %s", err, said)
}

// limited keeps up to max bytes. What is past that fails the write, or with
// drop is thrown away.
type limited struct {
	buf  []byte
	max  int
	drop bool
}

func (l *limited) Write(p []byte) (int, error) {
	n := len(p)
	if room := l.max - len(l.buf); n > room {
		if !l.drop {
			return 0, errors.New("too much output")
		}
		p = p[:room]
	}
	l.buf = append(l.buf, p...)
	return n, nil
}

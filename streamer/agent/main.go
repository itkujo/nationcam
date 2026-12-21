// The agent is the one program of ours on the streaming host, next to a stock
// MediaMTX. It is the API's only way in: it makes a still of a camera on
// demand, passes HLS on, and passes on the few control calls the API needs. It
// decides nothing and keeps nothing. The design is in
// docs/streaming-mediamtx.md, "Deployment".
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// config is what the environment says. Both secrets stay in here: nothing
// prints a config.
type config struct {
	listen       string
	agentSecret  string // what the API shows us
	hlsSecret    string // what we show MediaMTX to read HLS
	mtxAPI       string // http://mediamtx:9997
	mtxHLS       string // http://mediamtx:8888
	mtxRTSP      string // mediamtx:8554
	ffmpeg       string
	stillWorkers int
}

const minSecret = 32

func readConfig(getenv func(string) string) (config, error) {
	or := func(k, def string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return def
	}
	c := config{
		listen:      or("AGENT_LISTEN", ":8080"),
		agentSecret: getenv("AGENT_SECRET"),
		hlsSecret:   getenv("HLS_SECRET"),
		mtxAPI:      or("MEDIAMTX_API", "http://mediamtx:9997"),
		mtxHLS:      or("MEDIAMTX_HLS", "http://mediamtx:8888"),
		mtxRTSP:     or("MEDIAMTX_RTSP", "mediamtx:8554"),
		ffmpeg:      "ffmpeg",
	}
	// The messages name the variable, never its value.
	switch {
	case len(c.agentSecret) < minSecret:
		return c, fmt.Errorf("AGENT_SECRET must be set and at least %d characters long", minSecret)
	case len(c.hlsSecret) < minSecret:
		return c, fmt.Errorf("HLS_SECRET must be set and at least %d characters long", minSecret)
	case c.agentSecret == c.hlsSecret:
		return c, errors.New("AGENT_SECRET and HLS_SECRET must differ")
	}
	for k, v := range map[string]string{"MEDIAMTX_API": c.mtxAPI, "MEDIAMTX_HLS": c.mtxHLS} {
		if u, err := url.Parse(v); err != nil || v != "http://"+u.Host || u.Host == "" {
			return c, fmt.Errorf("%s must look like http://host:port", k)
		}
	}
	if h, p, err := net.SplitHostPort(c.mtxRTSP); err != nil || h == "" || p == "" {
		return c, errors.New("MEDIAMTX_RTSP must look like host:port")
	}
	n, err := strconv.Atoi(or("STILL_WORKERS", "4"))
	if err != nil || n < 1 || n > 64 {
		return c, errors.New("STILL_WORKERS must be a number from 1 to 64")
	}
	c.stillWorkers = n
	return c, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	cfg, err := readConfig(os.Getenv)
	switch {
	case err != nil:
	case len(os.Args) == 2 && os.Args[1] == "health":
		err = checkHealth(cfg)
	default:
		err = run(cfg)
	}
	if err != nil {
		slog.Error("agent stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(cfg config) error {
	path, err := exec.LookPath(cfg.ffmpeg)
	if err != nil {
		return errors.New("ffmpeg is not installed")
	}
	cfg.ffmpeg = path

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           newAgent(cfg).handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		// Longer than the longest answer: an HLS segment on a slow link.
		WriteTimeout:   hlsTimeout + 10*time.Second,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 16 << 10,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("agent started", "listen", cfg.listen, "mediamtx_api", cfg.mtxAPI,
		"mediamtx_hls", cfg.mtxHLS, "mediamtx_rtsp", cfg.mtxRTSP, "still_workers", cfg.stillWorkers)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return srv.Shutdown(end)
}

// checkHealth is "agent health", what the container's health check runs: the
// image needs no other program to ask, and the secret stays in the
// environment.
func checkHealth(cfg config) error {
	host, port, err := net.SplitHostPort(cfg.listen)
	if err != nil {
		return errors.New("AGENT_LISTEN must look like host:port")
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/health", nil)
	if err != nil {
		return errors.New("AGENT_LISTEN must look like host:port")
	}
	req.Header.Set("Authorization", "Bearer "+cfg.agentSecret)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the agent answered %d", resp.StatusCode)
	}
	return nil
}

// The weather service (weather.nationcam.com): what NationCam's weather
// screens are drawn on and with, kept out of the API so that serving large
// public files never competes with it. Today that is the base map (DAN-646)
// the wind (DAN-652), the sea (DAN-658) and what NOAA's buoys measured
// (DAN-661).
//
// Everything here is the same for everyone who may ask: whoever carries a pass
// from the API (pass.go, DAN-650). It has no database and no idea who is
// asking, and it never learns which site a page is about: a browser asks it
// for squares of a map and nothing else. Its one secret is the key that checks
// passes.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func env(name, otherwise string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return otherwise
}

func envInt(name string, otherwise int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 {
		return n
	}
	return otherwise
}

func main() {
	port := env("PORT", "8080")
	if len(os.Args) > 1 && os.Args[1] == "health" {
		os.Exit(health("http://127.0.0.1:" + port + "/health"))
	}
	addr := os.Getenv("HOST") + ":" + port // every address unless HOST says one
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Never logs the key.
	key := strings.TrimSpace(os.Getenv("WEATHER_SIGNING_KEY"))
	switch {
	case key == "":
		slog.Warn("WEATHER_SIGNING_KEY not set: the weather service answers anyone, with or without a pass")
	case len(key) < 32:
		slog.Warn("WEATHER_SIGNING_KEY is shorter than 32 characters; use 32+ random characters")
	}
	s := newServer(key, envInt("PROXY_HOPS", 1), time.Now)
	f := &fetcher{
		file: env("MAP_FILE", "/data/basemap.pmtiles"), region: env("MAP_REGION", "/region.geojson"),
		maxZoom: envInt("MAP_MAX_ZOOM", 13), run: runTool, now: time.Now, pause: firstPause,
	}
	var jobs sync.WaitGroup
	jobs.Go(func() {
		if m := f.open(ctx); m != nil {
			s.ground.Store(m)
		}
	})
	jobs.Go(func() { s.wind.Run(ctx) })
	jobs.Go(func() { s.swell.Run(ctx) })
	jobs.Go(func() { s.buoys.Run(ctx) })

	srv := &http.Server{Addr: addr, Handler: s.routes(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	slog.Info("weather service listening", "addr", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		slog.Error("weather service stopped", "error", err)
		os.Exit(1)
	}
	jobs.Wait() // so that a fetch cut off here takes its unfinished file with it
}

func health(url string) int {
	hc := &http.Client{Timeout: 5 * time.Second}
	resp, err := hc.Get(url)
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

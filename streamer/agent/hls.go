package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"
)

const (
	hlsTimeout      = 50 * time.Second // one file, slow reader included
	hlsMax          = 512
	hlsMaxPerCamera = 128
	hlsPlaylist     = "main_stream.m3u8" // what hlsVariant mpegts calls it
)

// hlsFile is the same list of names the API's proxy lets through.
var hlsFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.(m3u8|ts|m4s|mp4|aac|mp3|vtt|webvtt)$`)

// serveHLS passes one HLS file on, for the API's signed proxy. Who may watch is
// the API's business; the caller has already shown our secret.
func (a *agent) serveHLS(w http.ResponseWriter, r *http.Request) {
	name, file := "live/"+r.PathValue("cam"), r.PathValue("file")
	if !camPath.MatchString(name) || len(file) > 200 || !hlsFile.MatchString(file) {
		refuse(w, http.StatusBadRequest, "not a camera's HLS file")
		return
	}
	if !a.hls.enter(name) {
		w.Header().Set("Retry-After", "1")
		refuse(w, http.StatusServiceUnavailable, "too many requests at once")
		return
	}
	defer a.hls.leave(name)
	ctx, cancel := context.WithTimeout(r.Context(), hlsTimeout)
	defer cancel()
	resp, err := a.getHLS(ctx, name, file)
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn("hls: MediaMTX does not answer", "camera", name, "error", cause(err))
		}
		refuse(w, http.StatusBadGateway, "MediaMTX does not answer")
		return
	}
	defer resp.Body.Close()
	if status, msg := hlsProblem(resp.StatusCode); status != 0 {
		refuse(w, status, msg)
		return
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Cache-Control"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, resp.Body); err != nil {
		if r.Context().Err() == nil {
			slog.Warn("hls: cut short", "camera", name, "error", cause(err))
		}
		// Ends the connection, so that half a segment is not taken for a whole one.
		panic(http.ErrAbortHandler)
	}
}

// getHLS asks MediaMTX as the "CDN" it knows by hlsCDNSecret: no redirect, no
// session, no access check.
func (a *agent) getHLS(ctx context.Context, name, file string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.mtxHLS+"/"+name+"/"+file, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.hlsSecret)
	return a.client.Do(req)
}

// hlsProblem is 0 for a file, else what to say instead of MediaMTX's answer.
func hlsProblem(status int) (int, string) {
	switch status {
	case http.StatusOK:
		return 0, ""
	case http.StatusNotFound:
		return http.StatusNotFound, "no such file, or the camera sends no video"
	case http.StatusFound, http.StatusUnauthorized:
		return http.StatusBadGateway, "MediaMTX refused HLS_SECRET"
	default:
		// 500: a path nobody added, or video HLS cannot carry (H.265 with mpegts).
		return http.StatusBadGateway, "MediaMTX has no HLS for this camera"
	}
}

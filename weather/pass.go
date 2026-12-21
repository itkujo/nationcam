package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Passes (DAN-650). NationCam's API gives a signed-in caller a pass that works
// for ten minutes; this service checks it with the key the two share
// (WEATHER_SIGNING_KEY) and asks nobody. api/internal/apiv1/weatherpass.go is
// the other half, and both tests hold the same worked example.
const (
	// A header, never the address: a tile's address must stay the same for a
	// browser to keep the tile.
	passHeader = "X-Weather-Pass"
	// passTTL is how long the API makes a pass work. One that claims longer
	// was not made by it.
	passTTL = 10 * time.Minute
	// clockSkew is how far the two servers' clocks may differ.
	clockSkew = 30 * time.Second
)

// passOK reports whether the pass ("{exp}.{signature}") is one of ours and
// still works.
func passOK(key []byte, pass string, now time.Time) bool {
	at, sig, _ := strings.Cut(pass, ".")
	given, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("nc-weather-v1\n" + at))
	if !hmac.Equal(given, m.Sum(nil)) {
		return false
	}
	unix, err := strconv.ParseInt(at, 10, 64)
	exp := time.Unix(unix, 0)
	return err == nil && !now.After(exp.Add(clockSkew)) && !exp.After(now.Add(passTTL+clockSkew))
}

// fromOurPages reports whether every page the request names is one of ours. A
// browser always names the page of a request with a pass; a program with an
// account token names none, and its pass is enough.
func fromOurPages(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && !mayRead(o) {
		return false
	}
	ref := r.Header.Get("Referer")
	if ref == "" {
		return true
	}
	u, err := url.Parse(ref)
	return err == nil && mayRead(u.Scheme+"://"+u.Host)
}

// locked lets through only requests with a pass, from our own pages. With no
// key there is no lock.
func (s *server) locked(files http.Handler) http.Handler {
	if len(s.key) == 0 {
		return files
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !fromOurPages(r):
			refuse(w, http.StatusForbidden, "not allowed")
		case !passOK(s.key, r.Header.Get(passHeader), s.now()):
			refuse(w, http.StatusUnauthorized, "a valid pass is needed")
		default:
			files.ServeHTTP(w, r)
		}
	})
}

// preflight answers a browser that asks, before the request itself, whether
// it may send the header.
func preflight(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Methods", "GET")
	w.Header().Set("Access-Control-Allow-Headers", passHeader)
	w.Header().Set("Access-Control-Max-Age", "86400")
	w.WriteHeader(http.StatusNoContent)
}

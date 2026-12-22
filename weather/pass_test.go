package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testKey = "0123456789abcdef0123456789abcdef"

// The worked example, made by the API's own code: the same three values are in
// api/internal/apiv1/weatherpass_test.go.
const (
	exampleAt   = 1_800_000_600
	examplePass = "1800000600.IA9WN_3b_wl7J_UpqsrPgd-Ca83oiqivvouy-cguNK0"
)

func TestPass(t *testing.T) {
	exp := time.Unix(exampleAt, 0)
	made := exp.Add(-passTTL)
	other := strings.Replace(examplePass, strconv.Itoa(exampleAt), strconv.Itoa(exampleAt+60), 1)
	for name, c := range map[string]struct {
		key, pass string
		now       time.Time
		ok        bool
	}{
		"just made":                     {testKey, examplePass, made, true},
		"made by a clock a bit ahead":   {testKey, examplePass, made.Add(-clockSkew), true},
		"good for longer than any pass": {testKey, examplePass, made.Add(-clockSkew - time.Second), false},
		"at its end":                    {testKey, examplePass, exp, true},
		"checked by a clock a bit on":   {testKey, examplePass, exp.Add(clockSkew), true},
		"run out":                       {testKey, examplePass, exp.Add(clockSkew + time.Second), false},
		"another key":                   {strings.ToUpper(testKey), examplePass, made, false},
		"another time, same signature":  {testKey, other, made, false},
		"signature cut short":           {testKey, examplePass[:len(examplePass)-4], made, false},
		"no signature":                  {testKey, strconv.Itoa(exampleAt) + ".", made, false},
		"no dot":                        {testKey, strconv.Itoa(exampleAt), made, false},
		"not base64":                    {testKey, strconv.Itoa(exampleAt) + ".???", made, false},
		"nothing":                       {testKey, "", made, false},
		"a dot":                         {testKey, ".", made, false},
	} {
		if got := passOK([]byte(c.key), c.pass, c.now); got != c.ok {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestLockedMap(t *testing.T) {
	s, _ := withMap(t, 1)
	s.key = []byte(testKey)
	now := time.Unix(exampleAt, 0).Add(-time.Minute)
	s.now = func() time.Time { return now }
	s.wind = someWind(s.now)
	s.swell = someSwell(s.now)
	s.buoys = someBuoys(s.now)
	h := s.routes()
	paths := []string{"/map/style", "/map/tiles/" + s.ground.Load().Build() + "/0/0/0", "/map/glyphs/noto-sans-regular/0-255", "/wind/now", "/wind/pictures/hrrr-1", "/swell/now", "/swell/pictures/gfswave-1", "/buoys/now"}
	for name, c := range map[string]struct {
		headers []string
		status  int
	}{
		"our page":                  {[]string{passHeader, examplePass, "Origin", "https://nationcam.com", "Referer", "https://nationcam.com/dashboard"}, 200},
		"a program, no page":        {[]string{passHeader, examplePass}, 200},
		"no pass":                   {[]string{"Origin", "https://nationcam.com"}, 401},
		"forged":                    {[]string{passHeader, examplePass + "A", "Origin", "https://nationcam.com"}, 401},
		"someone else's page":       {[]string{passHeader, examplePass, "Origin", "https://evil.example"}, 403},
		"someone else's referer":    {[]string{passHeader, examplePass, "Referer", "https://nationcam.com.evil.example/"}, 403},
		"ours in one, not in other": {[]string{passHeader, examplePass, "Origin", "https://nationcam.com", "Referer", "https://evil.example/"}, 403},
		"a page that hides":         {[]string{passHeader, examplePass, "Origin", "null"}, 403},
	} {
		for _, path := range paths {
			w := get(h, path, c.headers...)
			if w.Code != c.status {
				t.Errorf("%s, %s: %d", name, path, w.Code)
			}
			if c.status != 200 && (w.Header().Get("Cache-Control") != "no-store" || len(w.Body.String()) > 30) {
				t.Errorf("%s: %v %s", name, w.Header(), w.Body)
			}
		}
	}
	// Refused, our page still learns why, or it could not ask for a new pass.
	if w := get(h, "/map/style", "Origin", "https://nationcam.com"); w.Header().Get("Access-Control-Allow-Origin") != "https://nationcam.com" {
		t.Errorf("a refusal our page cannot read: %v", w.Header())
	}
	now = now.Add(2 * time.Minute)
	if w := get(h, "/map/style", passHeader, examplePass); w.Code != 401 {
		t.Errorf("run out: %d", w.Code)
	}
	if w := get(h, "/health"); w.Code != 200 {
		t.Errorf("health: %d", w.Code)
	}
	// Without a key anyone may ask, pass or not.
	_, open := withMap(t, 1)
	for _, headers := range [][]string{nil, {passHeader, "nonsense", "Referer", "https://evil.example/"}} {
		if w := get(open, "/map/style", headers...); w.Code != 200 {
			t.Errorf("no key, %v: %d", headers, w.Code)
		}
	}
}

func TestPreflight(t *testing.T) {
	s, _ := withMap(t, 1)
	s.key = []byte(testKey)
	h := s.routes()
	for origin, may := range map[string]bool{"https://nationcam.com": true, "https://evil.example": false} {
		r := httptest.NewRequest(http.MethodOptions, "/map/tiles/x/0/0/0", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "GET")
		r.Header.Set("Access-Control-Request-Headers", strings.ToLower(passHeader))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := w.Header()
		if w.Code != 204 || (got.Get("Access-Control-Allow-Origin") == origin) != may ||
			got.Get("Access-Control-Allow-Headers") != passHeader || got.Get("Access-Control-Max-Age") == "" || got.Get("Vary") == "" {
			t.Errorf("%s: %d %v", origin, w.Code, got)
		}
	}
}

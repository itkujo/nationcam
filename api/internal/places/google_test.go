package places

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "test-key-not-real"

// google returns a client whose both hosts are h, and the last request.
func google(t *testing.T, status int, answer string) (*Google, *http.Request, *string) {
	t.Helper()
	last, body := &http.Request{}, new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*last, *body = *r, string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	g := NewGoogle(testKey)
	g.places, g.geocode = srv.URL, srv.URL
	return g, last, body
}

func TestGoogleHosts(t *testing.T) {
	g := NewGoogle("k")
	if g.places != "https://places.googleapis.com" || g.geocode != "https://maps.googleapis.com" {
		t.Fatalf("hosts = %s, %s", g.places, g.geocode)
	}
}

func TestSuggest(t *testing.T) {
	g, req, body := google(t, 200, `{"suggestions":[
		{"placePrediction":{"placeId":"ChIJa","text":{"text":"1 Pier Rd, Grand Isle, LA, USA","matches":[{"endOffset":3}]}}},
		{"queryPrediction":{"text":{"text":"pier"}}},
		{"placePrediction":{"placeId":"ChIJb","text":{"text":"1 Pier St, Mobile, AL, USA"}}}]}`)
	got, err := g.Suggest(context.Background(), `1 "pier`, "sess-1")
	if err != nil || len(got) != 2 || got[0] != (Suggestion{"ChIJa", "1 Pier Rd, Grand Isle, LA, USA"}) || got[1].ID != "ChIJb" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if req.Method != "POST" || req.URL.Path != "/v1/places:autocomplete" || req.URL.RawQuery != "" ||
		req.Header.Get("X-Goog-Api-Key") != testKey || req.Header.Get("Content-Type") != "application/json" ||
		req.Header.Get("X-Goog-FieldMask") != "suggestions.placePrediction.placeId,suggestions.placePrediction.text.text" {
		t.Errorf("request = %s %s %v", req.Method, req.URL, req.Header)
	}
	var sent map[string]string
	if json.Unmarshal([]byte(*body), &sent) != nil || sent["input"] != `1 "pier` || sent["sessionToken"] != "sess-1" || sent["regionCode"] != "us" {
		t.Errorf("body = %s", *body)
	}
	// No match is an empty object.
	g, _, _ = google(t, 200, `{}`)
	if got, err := g.Suggest(context.Background(), "x", "s"); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no match = %v, %v", got, err)
	}
}

func TestResolve(t *testing.T) {
	g, req, _ := google(t, 200, `{"id":"ChIJnew","formattedAddress":"1 Pier Rd, Grand Isle, LA 70358, USA","location":{"latitude":29.26,"longitude":-89.95}}`)
	p, err := g.Resolve(context.Background(), "ChIJ_a-b", "sess-1")
	if err != nil || p != (Place{"ChIJnew", "1 Pier Rd, Grand Isle, LA 70358, USA", 29.26, -89.95}) {
		t.Fatalf("got %+v, %v", p, err)
	}
	if req.Method != "GET" || req.URL.Path != "/v1/places/ChIJ_a-b" || req.URL.RawQuery != "sessionToken=sess-1" ||
		req.Header.Get("X-Goog-Api-Key") != testKey || req.Header.Get("X-Goog-FieldMask") != "id,formattedAddress,location" {
		t.Errorf("request = %s %s %v", req.Method, req.URL, req.Header)
	}
	for name, tc := range map[string]struct {
		status   int
		answer   string
		notFound bool
	}{
		"gone":        {404, `{"error":{"code":404,"message":"x","status":"NOT_FOUND"}}`, true},
		"not an id":   {400, `{"error":{"code":400,"message":"Not a valid Place ID","status":"INVALID_ARGUMENT"}}`, true},
		"no position": {200, `{"formattedAddress":"x"}`, true},
		"a bad key":   {400, `{"error":{"code":400,"message":"API key not valid","status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}`, false},
		"over quota":  {429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`, false},
		"broken":      {200, `<html>`, false},
	} {
		g, _, _ := google(t, tc.status, tc.answer)
		if _, err := g.Resolve(context.Background(), "a", "s"); err == nil || errors.Is(err, ErrNotFound) != tc.notFound {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The payloads are written by hand from Google's documentation of Place
// Details (New); a real call needs the key.
func TestPosition(t *testing.T) {
	g, req, _ := google(t, 200, `{"id":"ChIJ_a-b","location":{"latitude":29.26,"longitude":-89.95}}`)
	p, err := g.Position(context.Background(), "ChIJ_a-b")
	if err != nil || p != (Place{ID: "ChIJ_a-b", Lat: 29.26, Lng: -89.95}) {
		t.Fatalf("got %+v, %v", p, err)
	}
	// The mask decides the price: the id and the location, nothing dearer.
	if req.Method != "GET" || req.URL.Path != "/v1/places/ChIJ_a-b" || req.URL.RawQuery != "" ||
		req.Header.Get("X-Goog-Api-Key") != testKey || req.Header.Get("X-Goog-FieldMask") != "id,location" {
		t.Errorf("request = %s %s %v", req.Method, req.URL, req.Header)
	}
	g, _, _ = google(t, 200, `{"id":"ChIJnewer","location":{"latitude":1,"longitude":2}}`)
	if p, err := g.Position(context.Background(), "ChIJolder"); err != nil || p.ID != "ChIJnewer" {
		t.Errorf("a replaced id: %+v, %v", p, err)
	}
	// Only Google saying it does not know the id is "gone".
	for name, tc := range map[string]struct {
		status int
		answer string
		gone   bool
	}{
		"obsolete":       {404, `{"error":{"code":404,"message":"x","status":"NOT_FOUND"}}`, true},
		"malformed":      {400, `{"error":{"code":400,"message":"Not a valid Place ID","status":"INVALID_ARGUMENT"}}`, true},
		"some other 404": {404, `<html>not here</html>`, false},
		"a bad key":      {400, `{"error":{"code":400,"status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}`, false},
		"over the cap":   {429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`, false},
		"no location":    {200, `{"id":"ChIJa"}`, false},
		"broken":         {500, `oops`, false},
	} {
		g, _, _ := google(t, tc.status, tc.answer)
		if _, err := g.Position(context.Background(), "a"); err == nil || errors.Is(err, ErrNotFound) != tc.gone {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAddressAt(t *testing.T) {
	g, req, _ := google(t, 200, `{"status":"OK","results":[
		{"formatted_address":"7362+QF Grand Isle, LA, USA","types":["plus_code"]},
		{"formatted_address":"1 Pier Rd, Grand Isle, LA 70358, USA","types":["street_address"]}]}`)
	a, err := g.AddressAt(context.Background(), 29.2601, -89.95)
	if err != nil || a != "1 Pier Rd, Grand Isle, LA 70358, USA" {
		t.Fatalf("got %q, %v", a, err)
	}
	if q := req.URL.Query(); req.URL.Path != "/maps/api/geocode/json" || q.Get("latlng") != "29.2601,-89.95" || q.Get("key") != testKey {
		t.Errorf("request = %s", req.URL)
	}
	for _, answer := range []string{
		`{"status":"ZERO_RESULTS","results":[]}`,
		`{"status":"OK","results":[{"formatted_address":"Louisiana, USA","types":["administrative_area_level_1","political"]}]}`,
	} {
		g, _, _ := google(t, 200, answer)
		if _, err := g.AddressAt(context.Background(), 0, 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", answer, err)
		}
	}
}

func TestLocate(t *testing.T) {
	at := `"formatted_address":"X","geometry":{"location":{"lat":29.26,"lng":-89.95}}`
	g, req, _ := google(t, 200, `{"status":"OK","results":[{"place_id":"ChIJgeo",`+at+`,"types":["premise"]}]}`)
	p, err := g.Locate(context.Background(), "1 Pier Rd & Main")
	if err != nil || p.ID != "ChIJgeo" || p.Lat != 29.26 || p.Lng != -89.95 {
		t.Fatalf("got %+v, %v", p, err)
	}
	if q := req.URL.Query(); q.Get("address") != "1 Pier Rd & Main" || q.Get("region") != "us" {
		t.Errorf("request = %s", req.URL)
	}
	for name, answer := range map[string]string{
		"half matched": `{"status":"OK","results":[{` + at + `,"types":["route"],"partial_match":true}]}`,
		"a state":      `{"status":"OK","results":[{` + at + `,"types":["administrative_area_level_1"]}]}`,
		"nothing":      `{"status":"ZERO_RESULTS","results":[]}`,
	} {
		g, _, _ := google(t, 200, answer)
		if _, err := g.Locate(context.Background(), "x"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// No failure's text carries the key, what was asked, or Google's message.
func TestGoogleErrorsSayNothingPrivate(t *testing.T) {
	all := func(g *Google) map[string]error {
		ctx := context.Background()
		_, e1 := g.Suggest(ctx, "private street", "private-session")
		_, e2 := g.Resolve(ctx, "private-id", "private-session")
		_, e3 := g.AddressAt(ctx, 12.345, 6)
		_, e4 := g.Locate(ctx, "private street")
		_, e5 := g.Position(ctx, "private-id")
		return map[string]error{"position": e5, "suggest": e1, "resolve": e2, "address-at": e3, "locate": e4}
	}
	check := func(what string, errs map[string]error) {
		for op, err := range errs {
			if err == nil {
				t.Errorf("%s, %s: no error", what, op)
				continue
			}
			for _, secret := range []string{testKey, "private", "12.345", "quoted"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("%s, %s: %v", what, op, err)
				}
			}
		}
	}
	g, _, _ := google(t, 403, `{"error":{"code":403,"message":"quoted `+testKey+`","status":"PERMISSION_DENIED"},"status":"REQUEST_DENIED","error_message":"quoted"}`)
	check("refused", all(g))
	g, _, _ = google(t, 200, `{"status":"REQUEST_DENIED","error_message":"quoted"}`)
	if _, err := g.Locate(context.Background(), "x"); err == nil || err.Error() != "google: HTTP 200 REQUEST_DENIED" {
		t.Errorf("refused in a 200: %v", err)
	}
	g, _, _ = google(t, 500, `quoted private`)
	check("broken", all(g))

	g = NewGoogle(testKey) // nothing listens here
	g.places, g.geocode = "http://127.0.0.1:1", "http://127.0.0.1:1"
	check("unreachable", all(g))

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }))
	defer slow.Close()
	g = NewGoogle(testKey)
	g.places, g.geocode, g.hc.Timeout = slow.URL, slow.URL, 20*time.Millisecond
	check("too slow", all(g))
}

func TestGoogleFollowsNoRedirect(t *testing.T) {
	hits := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	g := NewGoogle(testKey)
	g.places, g.geocode = srv.URL, srv.URL
	_, err1 := g.Suggest(context.Background(), "x", "s")
	_, err2 := g.Locate(context.Background(), "x")
	if err1 == nil || err2 == nil || hits != 0 {
		t.Errorf("errors %v, %v; the other host was called %d times", err1, err2, hits)
	}
}

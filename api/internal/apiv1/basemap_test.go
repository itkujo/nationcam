package apiv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/basemap"
)

func testMap(t *testing.T) *basemap.Map {
	t.Helper()
	m, err := basemap.NewFake(map[basemap.Address][]byte{{Z: 0}: []byte("the world"), {Z: 1, X: 1}: []byte("a quarter")}, [4]float64{-180, -85, 180, 85})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

const mapAt = "/v1/catalogue/map"

// Any credential reads the map, the website's included, and nobody else.
func TestMapOperations(t *testing.T) {
	store := newFakeStore()
	seedCameras(store)
	m := testMap(t)
	h := routerFor(t, Deps{Store: store, SiteKey: testSiteKey, Basemap: m})
	tok := mustCreate(t, h, "read:cameras").Token
	tile := mapAt + "/tiles/" + m.Build() + "/0/0/0"
	for path, want := range map[string]struct{ contentType, cache, body string }{
		mapAt + "/style":                {"application/json", mapStyleCache, string(m.Style())},
		tile:                            {mvtType, mapTileCache, "the world"},
		mapAt + "/tiles/00000000/0/0/0": {mvtType, mapOldTileCache, "the world"},
		mapAt + "/glyphs/noto-sans-regular/19968-20223": {pbfType, mapGlyphCache, ""},
	} {
		for who, hdr := range map[string]map[string]string{"website": site("203.0.113.7"), "sign-in": as("bob"), "token": bearer(tok)} {
			rec := do(t, h, http.MethodGet, path, hdr)
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != want.contentType || rec.Header().Get("Cache-Control") != want.cache || rec.Body.String() != want.body {
				t.Errorf("%s, %s: %d %v %.40q", path, who, rec.Code, rec.Header(), rec.Body.String())
			}
		}
		if rec := do(t, h, http.MethodGet, path, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s with no credential: %d", path, rec.Code)
		}
	}
	for path, want := range map[string]int{
		"/tiles/" + m.Build() + "/1/0/0":  404,
		"/tiles/" + m.Build() + "/9/0/0":  404,
		"/tiles/" + m.Build() + "/0/5/5":  404,
		"/tiles/" + m.Build() + "/0/-1/0": 422,
		"/tiles/" + m.Build() + "/0/0/x":  422,
		"/tiles/..%2F..%2F/0/0/0":         422,
		"/glyphs/..%2Fstyle.json/0-255":   404,
		"/glyphs/noto-sans-regular/1-256": 404,
		"/glyphs/noto-sans-regular/..":    422,
	} {
		rec := do(t, h, http.MethodGet, mapAt+path, site())
		if rec.Code != want || strings.Contains(rec.Header().Get("Cache-Control"), "public") {
			t.Errorf("%s: %d %q, want %d", path, rec.Code, rec.Header().Get("Cache-Control"), want)
		}
	}
}

// A server without the data says so, and may not be remembered saying it.
func TestMapNotOnThisServer(t *testing.T) {
	h := routerFor(t, Deps{Store: newFakeStore(), SiteKey: testSiteKey})
	for _, path := range []string{"/style", "/tiles/00000000/0/0/0"} {
		rec := do(t, h, http.MethodGet, mapAt+path, site())
		if rec.Code != http.StatusServiceUnavailable || decodeError(t, rec).Code != "unavailable" || strings.Contains(rec.Header().Get("Cache-Control"), "public") {
			t.Errorf("%s: %d %v %s", path, rec.Code, rec.Header(), rec.Body.String())
		}
	}
}

// Looking at a map does not use up what the caller's other requests need.
func TestMapHasItsOwnAllowance(t *testing.T) {
	store := newFakeStore()
	seedCameras(store)
	counter := &memCounter{n: map[string]int64{}}
	h := routerFor(t, Deps{Store: store, SiteKey: testSiteKey, Basemap: testMap(t), RateLimits: RateLimits{
		SessionPerMinute: 2, SitePerMinute: 2, Hit: counter.hit, Now: func() time.Time { return testNow },
	}})
	for _, hdr := range []map[string]string{as("bob"), site("203.0.113.7")} {
		for range 5 {
			if rec := do(t, h, http.MethodGet, mapAt+"/style", hdr); rec.Code != http.StatusOK || rec.Header().Get("RateLimit-Limit") != "3000" {
				t.Fatalf("%d %v", rec.Code, rec.Header())
			}
		}
		if rec := do(t, h, http.MethodGet, "/v1/billing/config", hdr); rec.Header().Get("RateLimit-Remaining") != "1" {
			t.Errorf("after five map files: %v", rec.Header())
		}
	}
	for key := range counter.n {
		if strings.Contains(key, ":map") {
			counter.n[key] = DefaultMapRate
		}
	}
	if rec := do(t, h, http.MethodGet, mapAt+"/style", as("bob")); rec.Code != http.StatusTooManyRequests {
		t.Errorf("past the map's own allowance: %d", rec.Code)
	}
}

func TestMapInTheSpec(t *testing.T) {
	s := newSiteHarness(t)
	n := 0
	for path, item := range s.api.OpenAPI().Paths {
		if strings.HasPrefix(path, "/catalogue/map/") {
			n++
			if item.Get.Metadata[metaMapRate] != true || item.Get.Tags[0] != "Catalogue" {
				t.Errorf("%s: %+v", path, item.Get)
			}
		}
	}
	tools, err := mcpTools(s.api)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tools)
	if n != 3 || strings.Contains(string(b), "map_style") || strings.Contains(string(b), "map_tile") {
		t.Errorf("%d operations; as tools: %v", n, strings.Contains(string(b), "map_"))
	}
}

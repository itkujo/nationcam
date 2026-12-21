package apiv1

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/radar"
)

type radarCache struct{ m sync.Map }

func (c *radarCache) Get(_ context.Context, k string) (string, error) {
	v, _ := c.m.Load(k)
	s, _ := v.(string)
	return s, nil
}
func (c *radarCache) Set(_ context.Context, k, v string, _ time.Duration) error {
	c.m.Store(k, v)
	return nil
}

// newRadarHarness is the site harness with a radar source in memory whose
// newest picture is three minutes old.
func newRadarHarness(t *testing.T) (*siteHarness, *radar.Fake) {
	t.Helper()
	s := newSiteHarness(t)
	src := &radar.Fake{}
	for i := 60; i >= 0; i-- {
		src.At = append(src.At, testNow.UTC().Truncate(time.Second).Add(-3*time.Minute-time.Duration(i)*2*time.Minute))
	}
	now := func() time.Time { return testNow }
	s.h = routerFor(t, Deps{Store: s.store, Streams: s.store.fs, Now: now,
		Radar: radar.NewService(src, &radarCache{}, now)}, &s.api)
	return s, src
}

type radarList struct {
	Data    []RadarFrame `json:"data"`
	Picture RadarPicture `json:"picture"`
	Scale   []RadarShade `json:"scale"`
	Source  string       `json:"source"`
}

func TestRadarForThoseWhoMaySee(t *testing.T) {
	s, src := newRadarHarness(t)
	tok := s.tokenFor(t, 1, "alice", "read:weather")
	for who, hdr := range map[string]map[string]string{"admin": as("alice"), "viewer": as("victor"), "token": tok, "staff": staff()} {
		rec := s.get(t, hdr, "/locations/7/radar/frames")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != sitePrivateCache {
			t.Fatalf("%s: %d %q %s", who, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
		}
		list := decode[radarList](t, rec.Body.Bytes())
		if len(list.Data) < 12 || !list.Data[len(list.Data)-1].Time.Equal(src.At[60]) || list.Source != radar.Credit || len(list.Scale) != len(radar.Scale) {
			t.Fatalf("%s: %+v", who, list)
		}
		p := list.Picture
		if p.WidthPx != 480 || p.HeightPx != 480 || p.SiteX != 240 || p.SiteY != 240 || p.MilesPerPixel*240 != 40 {
			t.Errorf("picture = %+v", p)
		}
		url, ok := strings.CutPrefix(list.Data[0].URL, PublicPath)
		if !ok {
			t.Fatalf("url = %s", list.Data[0].URL)
		}
		img := s.get(t, hdr, url)
		if img.Code != http.StatusOK || img.Header().Get("Content-Type") != "image/png" || img.Header().Get("Cache-Control") != radarFrameCache {
			t.Fatalf("%s: %d %v", who, img.Code, img.Header())
		}
		if cfg, err := png.DecodeConfig(bytes.NewReader(img.Body.Bytes())); err != nil || cfg.Width != 480 || cfg.Height != 480 {
			t.Errorf("%s: %+v %v", who, cfg, err)
		}
	}
	// Four callers, one request to NOAA for the picture they all saw, and it
	// names whole degrees.
	if _, cells := src.Calls(); len(cells) != 1 || cells[0].Box != (radar.Box{South: 29, West: -92, North: 32, East: -89}) {
		t.Errorf("asked NOAA for %+v", cells)
	}
}

// The map of the same hour (DAN-646): the same people, and an area that says
// nothing about where in its square degree the location is.
func TestRadarMap(t *testing.T) {
	s, src := newRadarHarness(t)
	type answer struct {
		Data   []RadarFrame    `json:"data"`
		Grid   RadarMapGrid    `json:"grid"`
		Site   Coordinates     `json:"site"`
		Scale  []RadarMapShade `json:"scale"`
		Source string          `json:"source"`
	}
	for who, hdr := range map[string]map[string]string{"admin": as("alice"), "viewer": as("victor"), "token": s.tokenFor(t, 1, "alice", "read:weather"), "staff": staff()} {
		rec := s.get(t, hdr, "/locations/7/radar/map")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != sitePrivateCache {
			t.Fatalf("%s: %d %q %s", who, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
		}
		got := decode[answer](t, rec.Body.Bytes())
		b := got.Grid.Bounds
		if len(got.Data) != 31 || !got.Data[len(got.Data)-1].Time.Equal(src.At[60]) || got.Source != radar.Credit || len(got.Scale) != len(radar.MapScale) ||
			got.Grid.FloorDBZ != radar.MapFloorDBZ || got.Grid.StepDBZ != radar.MapStepDBZ ||
			got.Grid.WidthPx != (b.East-b.West)*radar.PixelsPerDegree || got.Grid.HeightPx != (b.North-b.South)*radar.PixelsPerDegree ||
			got.Site.Lat <= float64(b.South) || got.Site.Lat >= float64(b.North) || got.Site.Lng <= float64(b.West) || got.Site.Lng >= float64(b.East) {
			t.Fatalf("%s: %+v", who, got)
		}
		url, ok := strings.CutPrefix(got.Data[0].URL, PublicPath+"/locations/7/radar/map/")
		if !ok {
			t.Fatalf("url = %s", got.Data[0].URL)
		}
		img := s.get(t, hdr, "/locations/7/radar/map/"+url)
		if img.Code != http.StatusOK || img.Header().Get("Content-Type") != "image/png" || img.Header().Get("Cache-Control") != radarFrameCache {
			t.Fatalf("%s: %d %v", who, img.Code, img.Header())
		}
		if cfg, err := png.DecodeConfig(bytes.NewReader(img.Body.Bytes())); err != nil || cfg.Width != got.Grid.WidthPx || cfg.Height != got.Grid.HeightPx || cfg.ColorModel != color.GrayModel {
			t.Errorf("%s: %+v %v", who, cfg, err)
		}
	}
	if _, cells := src.Calls(); len(cells) != 1 {
		t.Errorf("four callers asked NOAA for %+v", cells)
	}

	for _, file := range []string{"20270301T115959Z.png", src.At[60].Format(radarTime) + ".jpg", ".png"} {
		if rec := s.get(t, as("alice"), "/locations/7/radar/map/"+file); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", file, rec.Code, rec.Body.String())
		}
	}
	src.Set(src.At, &radar.UpstreamError{Reason: "upstream 5xx"})
	rec := s.get(t, as("alice"), "/locations/7/radar/map/"+src.At[59].Format(radarTime)+".png")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Cache-Control") != sitePrivateCache {
		t.Errorf("down: %d %v", rec.Code, rec.Header())
	}
}

// Everyone else is told what the other readings tell them, and NOAA is not
// asked: an outsider and an unknown id get the same 404, whether or not the
// location has coordinates.
func TestRadarRefusals(t *testing.T) {
	s, src := newRadarHarness(t)
	frame := "/radar/frames/" + src.At[60].Format(radarTime) + ".png"
	camsOnly := s.tokenFor(t, 1, "alice", "read:cameras")
	mapFrame := "/radar/map/" + src.At[60].Format(radarTime) + ".png"
	for _, op := range []string{"/radar/frames", frame, "/radar/map", mapFrame} {
		unknown := s.get(t, as("bob"), "/locations/999"+op)
		if unknown.Code != http.StatusNotFound {
			t.Fatalf("unknown id: %d", unknown.Code)
		}
		for _, loc := range []string{"7", "71"} {
			if rec := s.get(t, as("bob"), "/locations/"+loc+op); sameRefusal(rec) != sameRefusal(unknown) {
				t.Errorf("outsider at %s%s: %s", loc, op, sameRefusal(rec))
			}
		}
		if rec := s.get(t, camsOnly, "/locations/7"+op); rec.Code != http.StatusForbidden {
			t.Errorf("a token without read:weather%s: %d", op, rec.Code)
		}
		if rec := s.get(t, nil, "/locations/7"+op); rec.Code != http.StatusUnauthorized {
			t.Errorf("nobody%s: %d", op, rec.Code)
		}
		if rec := s.get(t, as("alice"), "/locations/71"+op); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "coordinates") {
			t.Errorf("no coordinates%s: %d %s", op, rec.Code, rec.Body.String())
		}
		s.store.setBilling(1, offStates()["frozen"])
		if rec := s.get(t, as("alice"), "/locations/7"+op); rec.Code != http.StatusForbidden {
			t.Errorf("frozen%s: %d", op, rec.Code)
		}
		s.store.setBilling(1, onStates()["exempt"])
	}
	if n, cells := src.Calls(); n != 0 || len(cells) != 0 {
		t.Errorf("NOAA was asked %d times, for %v", n, cells)
	}
}

func TestRadarAnswersWithoutAPicture(t *testing.T) {
	s, src := newRadarHarness(t)
	for _, file := range []string{"20270301T115959Z.png", src.At[60].Format(radarTime) + ".jpg", "now.png", ".png"} {
		if rec := s.get(t, as("alice"), "/locations/7/radar/frames/"+file); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "radar frame not found") {
			t.Errorf("%s: %d %s", file, rec.Code, rec.Body.String())
		}
	}
	good := src.At

	// Down: 503 with the envelope, never a picture.
	src.Set(good, &radar.UpstreamError{Reason: "upstream 5xx"})
	rec := s.get(t, as("alice"), "/locations/7/radar/frames/"+good[59].Format(radarTime)+".png")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"unavailable"`) || !strings.Contains(rec.Header().Get("Content-Type"), "json") ||
		rec.Header().Get("Cache-Control") != sitePrivateCache {
		t.Errorf("down: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}

	// Outside the mosaics.
	s, _ = newRadarHarness(t)
	for i := range s.store.locs {
		if s.store.locs[i].SublocationID == 7 {
			s.store.locs[i].Lat, s.store.locs[i].Lng = pgtype.Float8{Float64: 51.5, Valid: true}, pgtype.Float8{Float64: -0.1, Valid: true}
		}
	}
	if rec := s.get(t, as("alice"), "/locations/7/radar/frames"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "do not cover") {
		t.Errorf("London: %d %s", rec.Code, rec.Body.String())
	}

	// A server without radar, after the same checks.
	bare := routerFor(t, Deps{Store: s.store, Now: func() time.Time { return testNow }})
	for who, want := range map[string]int{"alice": http.StatusServiceUnavailable, "bob": http.StatusNotFound} {
		for _, op := range []string{"frames", "map", "map/20270301T115959Z.png"} {
			if rec := call(t, bare, http.MethodGet, "/v1/locations/7/radar/"+op, as(who), nil); rec.Code != want {
				t.Errorf("no radar, %s, %s: %d", who, op, rec.Code)
			}
		}
	}
}

// The list is offered to an account's token and as a tool of the AI
// connector; the picture is a file, which a tool cannot answer.
func TestRadarInTheSpec(t *testing.T) {
	s, _ := newRadarHarness(t)
	found := 0
	for path, item := range s.api.OpenAPI().Paths {
		if !strings.Contains(path, "/radar/") {
			continue
		}
		op := item.Get
		found++
		if !slices.Equal(op.Tags, []string{tagSite}) || !slices.Equal(op.Security[0][securityScheme], []string{scopeReadWeather}) || op.Metadata["session_only"] == true {
			t.Errorf("%s: %+v", op.OperationID, op)
		}
		if uncounted := op.Metadata[metaSessionUncounted] == true; uncounted != (op.OperationID == "get-location-radar-frame") {
			t.Errorf("%s: uncounted = %v", op.OperationID, uncounted)
		}
	}
	if found != 4 {
		t.Errorf("%d radar operations", found)
	}
	tools, err := mcpTools(s.api)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools {
		if strings.Contains(tool.Name, "radar") {
			names = append(names, tool.Name)
		}
	}
	if fmt.Sprint(names) != "[get_location_radar_map list_location_radar_frames]" {
		t.Errorf("tools = %v", names)
	}
}

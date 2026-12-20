package apiv1

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	stdjpeg "image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/archive"
	"github.com/brandon-relentnet/nationcam/api/internal/billing"
	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/stamp"
)

// The stamped download (DAN-592) on the conditions rig: camera 11 has a
// recorded model reading, a station reading, lightning and alerts at 09:00.

const stampPhotoW, stampPhotoH = 640, 320

// stampPhoto is a real JPEG for the rig's frames (the rig writes "jpeg").
func stampPhoto(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, stampPhotoW, stampPhotoH))
	for y := 0; y < stampPhotoH; y++ {
		for x := 0; x < stampPhotoW; x++ {
			img.Set(x, y, color.RGBA{uint8(40 + x/8), uint8(90 + y/6), 160, 0xff})
		}
	}
	var buf bytes.Buffer
	if err := stdjpeg.Encode(&buf, img, &stdjpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newStampRig(t *testing.T) (*condRig, []byte) {
	t.Helper()
	r := newCondRig(t)
	pic := stampPhoto(t)
	for _, id := range []int32{10, 11, 12, 13, 20} {
		file, err := r.snaps.Resolve(archive.KeyOf(id, r.store.camera(id).AccountID), condDay, "0900.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, pic, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r, pic
}

func stampPath(cam int, day, file string) string {
	return fmt.Sprintf("/v1/cameras/%d/frames/%s/%s/stamped.jpg", cam, day, file)
}

// What the strip says, exactly.
func TestStampLines(t *testing.T) {
	at := condAt(14, 0) // 09:00 CDT
	f := func(v float64) *float64 { return &v }
	model := &FrameReading{Source: "open-meteo", Kind: "model", ObservedAt: at, TempF: f(88.4), FeelsF: f(97.12),
		HumidityPct: f(71), WindMph: f(9.5), GustMph: f(18.2), WindDirDeg: f(190), PrecipIn: f(0.05), PrecipRateInHr: f(0.2),
		VisibilityMi: f(9.9), Condition: "Partly cloudy"}
	station := &FrameReading{Source: "nws:KMSY", Kind: "observed", ObservedAt: condAt(13, 53), DistanceMi: f(6.2), TempF: f(87), WindMph: f(8)}
	for name, tc := range map[string]struct {
		primary *FrameReading
		want    string
	}{
		"model": {model, "North gate|Wed, Jul 1, 2026 · 9:00 AM CDT|" +
			"88°F, feels 97°F · Humidity 71% · Wind S 10 mph, gusts 18 · Rain 0.2 in/hr · Visibility 9.9 mi · Partly cloudy|" +
			"Model reading for 9:00 AM CDT · Weather data by Open-Meteo.com"},
		// A station that gave no rain, humidity or direction: nothing is said about them.
		"station":   {station, "North gate|Wed, Jul 1, 2026 · 9:00 AM CDT|87°F · Wind 8 mph|Measured at KMSY, 6 mi away, 8:53 AM CDT"},
		"none":      {nil, "North gate|Wed, Jul 1, 2026 · 9:00 AM CDT"},
		"no values": {&FrameReading{Source: "open-meteo", Kind: "model", ObservedAt: at}, "North gate|Wed, Jul 1, 2026 · 9:00 AM CDT"},
		"no rain":   {&FrameReading{Source: "open-meteo", Kind: "model", ObservedAt: at, PrecipIn: f(0)}, "North gate|Wed, Jul 1, 2026 · 9:00 AM CDT|No rain|Model reading for 9:00 AM CDT · Weather data by Open-Meteo.com"},
	} {
		if got := strings.Join(stampLines("North gate", at, tc.primary), "|"); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tc.want)
		}
	}
	// Winter is CST; the clocks-back hour gives the zone that tells the two apart.
	if got := stampLines("x", time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC), nil)[1]; got != "Sun, Nov 1, 2026 · 1:30 AM CDT" {
		t.Errorf("first 01:30: %s", got)
	}
	if got := stampLines("x", time.Date(2026, 11, 1, 7, 30, 0, 0, time.UTC), nil)[1]; got != "Sun, Nov 1, 2026 · 1:30 AM CST" {
		t.Errorf("second 01:30: %s", got)
	}
}

// The whole thing, as a picture: the strip under the photo, the photo as it
// was. UPDATE_GOLDEN=1 rewrites testdata/golden/stamped_frame.png.
func TestStampedFrameGolden(t *testing.T) {
	r, pic := newStampRig(t)
	rec := call(t, r.h, http.MethodGet, stampPath(11, condDay, "0900.jpg"), as("alice"), nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if ct, cc := rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"); ct != "image/jpeg" || !strings.HasPrefix(cc, "private") {
		t.Errorf("Content-Type %q, Cache-Control %q", ct, cc)
	}
	got, err := stdjpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	b := got.Bounds()
	if b.Dx() != stampPhotoW || b.Dy() <= stampPhotoH {
		t.Fatalf("stamped frame is %v", b)
	}
	// The photo's part is the photo (within JPEG re-encoding).
	orig, _ := stdjpeg.Decode(bytes.NewReader(pic))
	if d := diff(orig, got, image.Rect(0, 0, stampPhotoW, stampPhotoH-8)); d > 0.001 {
		t.Errorf("the photo changed: %.4f of pixels differ", d)
	}
	golden := filepath.Join("testdata", "golden", "stamped_frame.png")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, got); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(golden)
	if err != nil {
		t.Fatalf("%v (UPDATE_GOLDEN=1 writes it)", err)
	}
	defer f.Close()
	want, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if want.Bounds() != b {
		t.Fatalf("size %v, golden %v", b, want.Bounds())
	}
	// Exact on amd64; the tolerance allows for a rasteriser rounding a
	// little differently elsewhere.
	if d := diff(want, got, b); d > 0.005 {
		t.Errorf("%.4f of pixels differ from %s", d, golden)
	}
	// The archived file is untouched.
	file, _ := r.snaps.Resolve(archive.KeyOf(11, r.store.camera(11).AccountID), condDay, "0900.jpg")
	if on, _ := os.ReadFile(file); !bytes.Equal(on, pic) {
		t.Error("the archived frame was changed")
	}
}

// diff is the share of pixels in rect that differ by more than 8 in any
// channel.
func diff(a, b image.Image, rect image.Rectangle) float64 {
	n, bad := 0, 0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			n++
			if far(ar, br) || far(ag, bg) || far(ab, bb) {
				bad++
			}
		}
	}
	return float64(bad) / float64(n)
}

func far(a, b uint32) bool {
	d := int(a>>8) - int(b>>8)
	return d > 8 || d < -8
}

// linesRig stamps with a recorder instead of drawing, to see what is said.
func linesRig(t *testing.T) (*condRig, *[]stamp.Lines) {
	t.Helper()
	r, _ := newStampRig(t)
	var said []stamp.Lines
	r.h = routerFor(t, Deps{Store: r.store, Snapshots: r.snaps, Now: func() time.Time { return testNow },
		Stamp: func(j []byte, l stamp.Lines) ([]byte, error) {
			said = append(said, l)
			return stamp.Compose(j, l)
		}})
	return r, &said
}

// A frame with nothing recorded gets the strip with the name, date and time,
// never an error; a frame with only gap rows the same.
func TestStampedFrameWithoutConditions(t *testing.T) {
	r, said := linesRig(t)
	for _, cam := range []int{10, 12, 13} { // never recorded, no coordinates, no location
		*said = nil
		rec := call(t, r.h, http.MethodGet, stampPath(cam, condDay, "0900.jpg"), as("alice"), nil)
		if rec.Code != 200 || len(*said) != 1 || len((*said)[0]) != 2 || !strings.Contains((*said)[0][1], "9:00 AM CDT") {
			t.Errorf("camera %d: %d %v", cam, rec.Code, *said)
		}
	}
	// Camera 11 before it was recorded.
	r.frame(t, 11, "2026-05-01", 9, 0)
	file, _ := r.snaps.Resolve(archive.KeyOf(11, r.store.camera(11).AccountID), "2026-05-01", "0900.jpg")
	_ = os.WriteFile(file, stampPhoto(t), 0o644)
	*said = nil
	if rec := call(t, r.h, http.MethodGet, stampPath(11, "2026-05-01", "0900.jpg"), as("alice"), nil); rec.Code != 200 || len((*said)[0]) != 2 {
		t.Errorf("before recording: %d %v", rec.Code, *said)
	}
	// Only gap rows at the time.
	r.store.samples = []db.ListSiteObservationsBetweenRow{
		sample(7, "open-meteo", "model", condAt(14, 0), func(r *db.ListSiteObservationsBetweenRow) {
			r.Status, r.Error = "failed", "timeout"
		}),
		sample(7, "goes-glm", "observed", condAt(14, 0), func(r *db.ListSiteObservationsBetweenRow) {
			r.LightningStatus = pgtype.Text{String: "alert", Valid: true}
		}),
	}
	*said = nil
	if rec := call(t, r.h, http.MethodGet, stampPath(11, condDay, "0900.jpg"), as("alice"), nil); rec.Code != 200 || len((*said)[0]) != 2 {
		t.Errorf("gap rows only: %d %v", rec.Code, *said)
	}
	// Lightning and alerts are never printed, even when stored.
	for _, l := range *said {
		if s := strings.Join(l, " "); strings.Contains(strings.ToLower(s), "lightning") || strings.Contains(s, "Warning") {
			t.Errorf("printed %q", s)
		}
	}
}

// The recorded reading: the camera's name, its time, the primary reading.
func TestStampedFrameSaysThePrimaryReading(t *testing.T) {
	r, said := linesRig(t)
	if rec := call(t, r.h, http.MethodGet, stampPath(11, condDay, "0900.jpg"), as("alice"), nil); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	got := strings.Join((*said)[0], "|")
	want := r.store.camera(11).Title + "|Wed, Jul 1, 2026 · 9:00 AM CDT|" +
		"88°F, feels 97°F · Humidity 71% · Wind S 10 mph, gusts 18 · Rain 0.2 in/hr · Visibility 9.9 mi · Partly cloudy|" +
		"Model reading for 9:00 AM CDT · Weather data by Open-Meteo.com"
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

// Who may have the stamped frame is who may have the frame.
func TestStampedFrameAccess(t *testing.T) {
	r, _ := newStampRig(t)
	archiveTok := bearer(mustCreate(t, r.h, "read:archive").Token)
	weatherTok := bearer(mustCreate(t, r.h, "read:weather", "read:cameras").Token)
	path := stampPath(11, condDay, "0900.jpg")
	for who, hdr := range map[string]map[string]string{"account admin": as("alice"), "viewer": as("victor"), "token": archiveTok, "staff": staff()} {
		if rec := call(t, r.h, http.MethodGet, path, hdr, nil); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %d %s", who, rec.Code, rec.Body.String())
		}
	}
	for name, tc := range map[string]struct {
		who  map[string]string
		path string
		code int
	}{
		"nobody":                         {nil, path, 401},
		"a member of another account":    {as("bob"), path, 404},
		"a stranger":                     {as("mallory"), path, 404},
		"a token without read:archive":   {weatherTok, path, 403},
		"a token, another account's cam": {archiveTok, stampPath(20, condDay, "0900.jpg"), 404},
		"a frame the archive lacks":      {as("alice"), stampPath(11, condDay, "0915.jpg"), 404},
		"not a frame name":               {as("alice"), stampPath(11, condDay, "passwd"), 404},
		"not a day":                      {as("alice"), stampPath(11, "yesterday", "0900.jpg"), 404},
		"climbing out":                   {as("alice"), "/v1/cameras/11/frames/..%2F..%2F10%2F2026-07-01/0900.jpg/stamped.jpg", 404},
	} {
		rec := call(t, r.h, http.MethodGet, tc.path, tc.who, nil)
		if rec.Code != tc.code || rec.Header().Get("Content-Type") == "image/jpeg" {
			t.Errorf("%s: %d, want %d (%s)", name, rec.Code, tc.code, rec.Body.String())
		}
	}
	// Another account's camera and one that does not exist: the same answer.
	hidden := call(t, r.h, http.MethodGet, path, as("bob"), nil)
	unknown := call(t, r.h, http.MethodGet, stampPath(999, condDay, "0900.jpg"), as("bob"), nil)
	if hidden.Code != 404 || decodeError(t, hidden).Message != decodeError(t, unknown).Message {
		t.Errorf("hidden = %d %s, unknown = %s", hidden.Code, hidden.Body.String(), unknown.Body.String())
	}
}

// A private camera of an account whose service is off: 403 for all but staff.
func TestStampedFrameFrozen(t *testing.T) {
	for name, freeze := range offStates() {
		r, _ := newStampRig(t)
		tok := bearer(mustCreate(t, r.h, "read:archive").Token)
		r.store.setBilling(1, freeze)
		path := stampPath(11, condDay, "0900.jpg")
		for who, hdr := range map[string]map[string]string{"account admin": as("alice"), "viewer": as("victor"), "token": tok} {
			rec := call(t, r.h, http.MethodGet, path, hdr, nil)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), billing.FrozenViewing) {
				t.Errorf("%s: %s: %d %s", name, who, rec.Code, rec.Body.String())
			}
		}
		if rec := call(t, r.h, http.MethodGet, path, staff(), nil); rec.Code != 200 {
			t.Errorf("%s: staff: %d", name, rec.Code)
		}
		if rec := call(t, r.h, http.MethodGet, stampPath(10, condDay, "0900.jpg"), as("alice"), nil); rec.Code != 200 {
			t.Errorf("%s: public camera: %d", name, rec.Code)
		}
	}
}

// One stamped frame costs the three reads of frameConditions and no more; a
// camera never recorded, two.
func TestStampedFrameReads(t *testing.T) {
	r, _ := newStampRig(t)
	r.store.condReads = nil
	if rec := call(t, r.h, http.MethodGet, stampPath(11, condDay, "0900.jpg"), as("alice"), nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if got := r.store.condReads; len(got) != 3 || got["placements"] != 1 || got["observations"] != 1 || got["alerts"] != 1 {
		t.Errorf("reads = %v, want one each of placements, observations, alerts", got)
	}
	r.store.condReads = nil
	if rec := call(t, r.h, http.MethodGet, stampPath(10, condDay, "0900.jpg"), as("alice"), nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if got := r.store.condReads; len(got) != 2 || got["placements"] != 1 || got["coordinates"] != 1 {
		t.Errorf("never recorded: reads = %v", got)
	}
}

// A file in the archive that is not a JPEG: a 500 that says nothing of why.
func TestStampedFrameBadFile(t *testing.T) {
	r := newCondRig(t) // its frames are the bytes "jpeg"
	rec := call(t, r.h, http.MethodGet, stampPath(11, condDay, "0900.jpg"), as("alice"), nil)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "decode") || strings.Contains(rec.Body.String(), "stamp:") {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestStampedFrameInSpec(t *testing.T) {
	r, _ := newStampRig(t)
	op := r.api.OpenAPI().Paths["/cameras/{camera_id}/frames/{day}/{file}/stamped.jpg"]
	if op == nil || op.Get == nil || op.Get.OperationID != "get-camera-frame-stamped" || !strings.Contains(fmt.Sprint(op.Get.Security), scopeReadArchive) ||
		op.Get.Tags[0] != "Archive" || op.Get.Responses["200"].Content["image/jpeg"] == nil {
		t.Fatalf("spec: %+v", op)
	}
	if op.Get.Metadata[metaSessionUncounted] == true || op.Get.Metadata["session_only"] == true {
		t.Errorf("metadata = %v", op.Get.Metadata)
	}
}

// ── The public stamped frame (DAN-634) ──────────────────────────────

// publicStampRig is the stamp rig with the catalogue's view of its cameras:
// camera 11 (recorded) and 10 (never recorded) public at the pier, 12
// private, 13 pending. The stamp is recorded as well as drawn.
func publicStampRig(t *testing.T) (*condRig, *[]stamp.Lines, []byte) {
	t.Helper()
	r, pic := newStampRig(t)
	pier := &fakeLoc{status: "approved", visibility: "public", row: db.ListPublicLocationsV1Row{SublocationID: 7, Name: "Pier", Slug: "pier"}}
	title := func(id int32) string { return r.store.camera(id).Title }
	r.store.cat.cams = []fakeCam{
		pubCam(11, title(11), "active", pier, func(c *fakeCam) { c.row.Slug = "north-gate" }),
		pubCam(10, title(10), "active", pier, func(c *fakeCam) { c.row.Slug = "south-gate" }),
		pubCam(12, title(12), "active", pier, func(c *fakeCam) { c.row.Slug = "yard-cam"; c.visibility = "private" }),
		pubCam(13, title(13), "pending", pier, func(c *fakeCam) { c.row.Slug = "new-cam" }),
	}
	var said []stamp.Lines
	r.h = routerFor(t, Deps{Store: r.store, Snapshots: r.snaps, SiteKey: testSiteKey, Now: func() time.Time { return testNow },
		Stamp: func(j []byte, l stamp.Lines) ([]byte, error) {
			said = append(said, l)
			return stamp.Compose(j, l)
		}}, &r.api)
	return r, &said, pic
}

func publicStampPath(camera, day, file string) string {
	return "/v1/catalogue/cameras/louisiana/pier/" + camera + "/frames/" + day + "/" + file + "/stamped.jpg"
}

// The same strip as the member operation, the same picture as its golden,
// for any credential, cacheable publicly.
func TestCatalogueStampedFrame(t *testing.T) {
	r, said, pic := publicStampRig(t)
	rec := call(t, r.h, http.MethodGet, publicStampPath("north-gate", condDay, "0900.jpg"), site(), nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if ct, cc := rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"); ct != "image/jpeg" || cc != publicStampCache {
		t.Errorf("Content-Type %q, Cache-Control %q", ct, cc)
	}
	want := r.store.camera(11).Title + "|Wed, Jul 1, 2026 · 9:00 AM CDT|" +
		"88°F, feels 97°F · Humidity 71% · Wind S 10 mph, gusts 18 · Rain 0.2 in/hr · Visibility 9.9 mi · Partly cloudy|" +
		"Model reading for 9:00 AM CDT · Weather data by Open-Meteo.com"
	if len(*said) != 1 || strings.Join((*said)[0], "|") != want {
		t.Errorf("said %v", *said)
	}
	// The picture is the member operation's golden: one composition.
	got, err := stdjpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join("testdata", "golden", "stamped_frame.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	golden, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if golden.Bounds() != got.Bounds() {
		t.Fatalf("size %v, golden %v", got.Bounds(), golden.Bounds())
	}
	if d := diff(golden, got, got.Bounds()); d > 0.005 {
		t.Errorf("%.4f of pixels differ from the member golden", d)
	}
	// The archived file is untouched.
	file, _ := r.snaps.Resolve(archive.KeyOf(11, r.store.camera(11).AccountID), condDay, "0900.jpg")
	if on, _ := os.ReadFile(file); !bytes.Equal(on, pic) {
		t.Error("the archived frame was changed")
	}
	// The website's proxy asks with Accept: application/json by default; the
	// picture comes back all the same.
	h := site()
	h["Accept"] = "application/json"
	if rec := call(t, r.h, http.MethodGet, publicStampPath("north-gate", condDay, "0900.jpg"), h, nil); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("Accept json: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	// A signed-in member and an account token may read the catalogue too.
	if rec := call(t, r.h, http.MethodGet, publicStampPath("north-gate", condDay, "0900.jpg"), as("bob"), nil); rec.Code != 200 {
		t.Errorf("signed in: %d", rec.Code)
	}
}

// No recorded weather is no error: name, date and time.
func TestCatalogueStampedFrameWithoutConditions(t *testing.T) {
	r, said, _ := publicStampRig(t)
	rec := call(t, r.h, http.MethodGet, publicStampPath("south-gate", condDay, "0900.jpg"), site(), nil)
	if rec.Code != 200 || len(*said) != 1 || strings.Join((*said)[0], "|") != r.store.camera(10).Title+"|Wed, Jul 1, 2026 · 9:00 AM CDT" {
		t.Errorf("%d %v", rec.Code, *said)
	}
}

// Private, pending and unknown cameras: the same 404, and nothing stamped.
func TestCatalogueStampedFrameNotPublic(t *testing.T) {
	r, said, _ := publicStampRig(t)
	unknown := call(t, r.h, http.MethodGet, publicStampPath("nope", condDay, "0900.jpg"), site(), nil)
	for name, path := range map[string]string{
		"private":           publicStampPath("yard-cam", condDay, "0900.jpg"),
		"pending":           publicStampPath("new-cam", condDay, "0900.jpg"),
		"unknown":           publicStampPath("nope", condDay, "0900.jpg"),
		"wrong state":       "/v1/catalogue/cameras/texas/pier/north-gate/frames/" + condDay + "/0900.jpg/stamped.jpg",
		"frame not held":    publicStampPath("north-gate", condDay, "0915.jpg"),
		"not a frame name":  publicStampPath("north-gate", condDay, "passwd"),
		"not a day":         publicStampPath("north-gate", "yesterday", "0900.jpg"),
		"climbing out":      "/v1/catalogue/cameras/louisiana/pier/north-gate/frames/..%2F..%2F10%2F2026-07-01/0900.jpg/stamped.jpg",
		"no credential 401": "",
	} {
		if path == "" {
			if rec := call(t, r.h, http.MethodGet, publicStampPath("north-gate", condDay, "0900.jpg"), nil, nil); rec.Code != 401 {
				t.Errorf("no credential: %d", rec.Code)
			}
			continue
		}
		rec := call(t, r.h, http.MethodGet, path, site(), nil)
		if rec.Code != 404 || rec.Header().Get("Content-Type") == "image/jpeg" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		if name == "private" || name == "pending" {
			if decodeError(t, rec).Message != decodeError(t, unknown).Message {
				t.Errorf("%s answers differently from an unknown camera: %s", name, rec.Body.String())
			}
		}
	}
	if len(*said) != 0 {
		t.Errorf("stamped %v", *said)
	}
}

func TestCatalogueStampedFrameInSpec(t *testing.T) {
	r, _, _ := publicStampRig(t)
	op := r.api.OpenAPI().Paths["/catalogue/cameras/{state_slug}/{location_slug}/{camera_slug}/frames/{day}/{file}/stamped.jpg"]
	if op == nil || op.Get == nil || op.Get.OperationID != "get-catalogue-camera-frame-stamped" ||
		op.Get.Tags[0] != tagCatalogue || op.Get.Responses["200"].Content["image/jpeg"] == nil {
		t.Fatalf("spec: %+v", op)
	}
}

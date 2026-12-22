package wind

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func clock(hour, minute int) time.Time {
	return time.Date(2026, 12, 21, hour, minute, 0, 0, time.UTC)
}

// Which files are looked for, as run+hours ahead, the best first.
func TestSteps(t *testing.T) {
	for _, c := range []struct {
		src  *Source
		now  time.Time
		want string
	}{
		{HRRR, clock(12, 0), "11+1 10+2 09+3 08+4 07+5 06+6"},
		{HRRR, clock(12, 29), "11+1 10+2 09+3 08+4 07+5 06+6"},
		// The next hour is the nearer one now; its best run is not out yet.
		{HRRR, clock(12, 30), "11+2 10+3 09+4 08+5 07+6"},
		{HRRR, clock(12, 50), "12+1 11+2 10+3 09+4 08+5 07+6"},
		{GFS, clock(12, 0), "06+6 00+12 18+18"},
		{GFS, clock(15, 0), "06+9 00+15"},
		{GFS, clock(15, 29), "06+9 00+15"},
		{GFS, clock(15, 30), "12+4 06+10 00+16"},
	} {
		var got []string
		for _, s := range c.src.steps(c.now) {
			got = append(got, fmt.Sprintf("%02d+%d", s.run.Hour(), s.ahead))
			if d := s.valid().Sub(c.now).Abs(); d > 30*time.Minute {
				t.Errorf("%s at %v: %v away from now", c.src.ID, c.now, d)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s at %v: %q", c.src.ID, c.now, got)
		}
	}
	at := step{noon, 7}
	if u := HRRR.url(at.run, at.ahead); u != "https://noaa-hrrr-bdp-pds.s3.amazonaws.com/hrrr.20261221/conus/hrrr.t12z.wrfsfcf07.grib2" {
		t.Error(u)
	}
	if u := GFS.url(at.run, at.ahead); u != "https://noaa-gfs-bdp-pds.s3.amazonaws.com/gfs.20261221/12/atmos/gfs.t12z.pgrb2.0p25.f007" {
		t.Error(u)
	}
}

func TestEncode(t *testing.T) {
	none := float32(math.NaN())
	// Two points wide, two high; the southern row comes first.
	v := []float32{
		0, 10, -10, none, // u
		0.2, 0.3, 63.5, 99, // v
		0, 5, none, 200, // gust
	}
	b, err := encode(Planes, v, Grid{Width: 2, Height: 2})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{108, 0, 128, 148, 255, 255, 128, 129, 0, 255, 1, 11}
	if got := img.(*image.Gray); got.Rect != image.Rect(0, 0, 2, 6) || !bytes.Equal(got.Pix, want) {
		t.Errorf("%v %v", got.Rect, got.Pix)
	}
	if _, err := encode(Planes, v[1:], Grid{Width: 2, Height: 2}); err == nil {
		t.Error("a part of a field was taken for one")
	}
}

func TestFind(t *testing.T) {
	const index = "1:0:d=2026122112:UGRD:10 m above ground:1 hour fcst:\n2:50:d=2026122112:VGRD:10 m above ground:1 hour fcst:\n" +
		"3:50:d=2026122112:GUST:surface:1 hour fcst:\n4:99999999:d=2026122112:TMP:surface:1 hour fcst:\n"
	of := step{noon, 1}
	if a, b, err := find(index, of.inventory(windFields[0])); a != 0 || b != 49 || err != nil {
		t.Error(a, b, err)
	}
	for what, want := range map[string]string{
		"an empty field": of.inventory(windFields[1]), "a field too large": of.inventory(windFields[2]),
		"another hour": step{noon, 2}.inventory(windFields[0]), "another run": step{clock(6, 0), 1}.inventory(windFields[0]),
	} {
		if _, _, err := find(index, want); err == nil {
			t.Error(what)
		}
	}
	if _, _, err := find("", "x"); err == nil {
		t.Error("nothing")
	}
}

// noaa is a bucket with small files and a wgrib2 that decodes them, both of
// which can be told to fail.
type noaa struct {
	t     *testing.T
	runs  map[string]bool // which are there, as "11+1"
	asked []string
	bad   func(w http.ResponseWriter, r *http.Request) bool
	run   func() error
	wind  float32
}

func world(t *testing.T) (*noaa, *Feed, *time.Time) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	n := &noaa{t: t, runs: map[string]bool{}, wind: 5}
	srv := httptest.NewServer(n)
	t.Cleanup(srv.Close)
	src := *HRRR
	src.Grid = Grid{West: 226, South: 21, Width: 3, Height: 3, Step: 10}
	src.url = func(run time.Time, ahead int) string {
		return fmt.Sprintf("%s/%s/%d", srv.URL, run.Format("2006010215"), ahead)
	}
	now := clock(12, 0)
	f := New("wind", func() time.Time { return now })
	f.states = []*state{{source: &src}}
	f.run = func(context.Context) runner { return n.wgrib2 }
	return n, f, &now
}

func (n *noaa) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimSuffix(r.URL.Path, ".idx"), "/")
	run, ahead := parts[1], parts[2]
	index := strings.HasSuffix(r.URL.Path, ".idx")
	if index {
		n.asked = append(n.asked, run[8:]+"+"+ahead)
	}
	if n.bad != nil && n.bad(w, r) {
		return
	}
	switch {
	case !n.runs[run[8:]+"+"+ahead]:
		w.WriteHeader(http.StatusNotFound)
	case index:
		for i, field := range append(windFields[:3:3], "TMP:surface") {
			fmt.Fprintf(w, "%d:%d:d=%s:%s:%s hour fcst:\n", i+1, 40*i, run, field, ahead)
		}
	default:
		body := ""
		for _, field := range append(windFields[:3:3], "TMP:surface") {
			body += fmt.Sprintf("%-40s", fmt.Sprintf("d=%s:%s:%s", run, field, ahead))
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(body))
	}
}

// wgrib2 answers for the file as the real one does, and writes the same wind
// everywhere.
func (n *noaa) wgrib2(args ...string) (string, error) {
	if n.run != nil {
		if err := n.run(); err != nil {
			return "", err
		}
	}
	if len(args) == 1 {
		b, err := os.ReadFile(args[0])
		if err != nil {
			return "", err
		}
		out := ""
		for i := 0; i+40 <= len(b); i += 40 {
			out += fmt.Sprintf("%d:%d:%s hour fcst:\n", i/40+1, i, strings.TrimSpace(string(b[i:i+40])))
		}
		return out, nil
	}
	if i := len(args) - 2; args[i] == "-bin" {
		var raw []byte
		for range 27 {
			raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(n.wind))
		}
		return "", os.WriteFile(args[i+1], raw, 0o600)
	}
	return "", nil
}

func (n *noaa) expect(what, asked string, f *Feed, held string) {
	n.t.Helper()
	got := ""
	if now := f.Now(); len(now) > 0 {
		got = fmt.Sprintf("%02d for %02d", now[0].Run.Hour(), now[0].Valid.Hour())
	}
	if a := strings.Join(n.asked, " "); a != asked || got != held {
		n.t.Errorf("%s: asked for %q and has %q, not %q and %q", what, a, got, asked, held)
	}
	n.asked = nil
}

func TestKeepsTheBestForNow(t *testing.T) {
	n, f, now := world(t)
	look := func(hour, minute int) {
		*now = clock(hour, minute)
		f.look(t.Context(), f.states[0])
	}
	n.runs["10+2"] = true
	look(12, 0)
	n.expect("the newest that is there", "11+1 10+2", f, "10 for 12")
	look(12, 1)
	n.expect("a minute later", "", f, "10 for 12")
	look(12, 2)
	n.expect("still only a better one is asked for", "11+1", f, "10 for 12")
	n.runs["11+1"] = true
	n.wind = 6
	first := f.Now()[0]
	look(12, 4)
	n.expect("the better one", "11+1", f, "11 for 12")
	look(12, 20)
	n.expect("nothing better can be", "", f, "11 for 12")
	if f.Picture(first.ID) != first || f.Picture(f.Now()[0].ID) == nil || f.Picture("other") != nil {
		t.Error("the picture before must still be had, and no others")
	}

	// Nothing new comes: it is kept, with its own time, and then it is over.
	look(12, 30)
	n.expect("the next hour", "11+2 10+3 09+4 08+5 07+6", f, "11 for 12")
	look(14, 59)
	n.expect("nearly three hours old", "14+1 13+2 12+3 11+4 10+5 09+6", f, "11 for 12")
	*now = clock(15, 0)
	if len(f.Now()) != 0 {
		t.Error("a picture past its time passes for now")
	}
	n.runs["14+1"] = true
	look(15, 1)
	n.expect("back again", "14+1", f, "14 for 15")
}

func TestFailuresKeepThePictureAndWaitLonger(t *testing.T) {
	n, f, now := world(t)
	n.runs["11+1"], n.runs["12+1"] = true, true
	f.look(t.Context(), f.states[0])
	n.expect("first", "11+1", f, "11 for 12")
	*now = clock(12, 50)

	answer := func(status int, body string) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if strings.HasSuffix(r.URL.Path, ".idx") {
				return false
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return true
		}
	}
	pause := firstPause
	for _, c := range []struct {
		what string
		bad  func(http.ResponseWriter, *http.Request) bool
		run  func() error
		wind float32
	}{
		{"the server is down", func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(503); return true }, nil, 5},
		{"it is somewhere else now", func(w http.ResponseWriter, r *http.Request) bool {
			http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
			return true
		}, nil, 5},
		{"an index without end", func(w http.ResponseWriter, _ *http.Request) bool {
			_, _ = w.Write(make([]byte, mostIndex+1))
			return true
		}, nil, 5},
		{"a whole file instead of a part", answer(200, strings.Repeat("x", 40)), nil, 5},
		{"less than was asked for", answer(206, "x"), nil, 5},
		{"another field than asked for", answer(206, strings.Repeat("x", 40)), nil, 5},
		{"wgrib2 fails", nil, func() error { return errors.New("broken") }, 5},
		{"no wind where there must be", nil, nil, 9.999e20},
	} {
		n.bad, n.run, n.wind = c.bad, c.run, c.wind
		f.look(t.Context(), f.states[0])
		n.expect(c.what, "12+1", f, "11 for 12")
		if got := f.states[0].next.Sub(*now); got != pause {
			t.Errorf("%s: waits %v, not %v", c.what, got, pause)
		}
		f.states[0].next = *now // as if it had waited: the hour stays the same
		pause = min(2*pause, lastPause)
	}
	n.bad, n.run, n.wind = nil, nil, 5
	f.look(t.Context(), f.states[0])
	n.expect("well again", "12+1", f, "12 for 13")
	if f.states[0].pause != 0 {
		t.Error("it still remembers the failures")
	}
	if left, _ := os.ReadDir(os.TempDir()); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

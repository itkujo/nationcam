package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/brandon-relentnet/nationcam/weather/basemap"
)

func archive(highest int) []byte {
	return basemap.Encode(map[basemap.Address][]byte{{}: []byte("the world"), {Z: highest}: []byte("a corner")}, [4]float64{})
}

// tool stands in for Protomaps' tool: what each call to it leaves in the
// output file and answers.
type tool struct {
	t     *testing.T
	file  string // the map's own place
	calls []string
	do    func(n int, out string) error // the nth extract, from 1
	bad   error                         // what verify answers
}

func (l *tool) run(_ context.Context, args ...string) error {
	if _, err := os.Stat(l.file); err == nil {
		l.t.Error("the map's own place is taken while it is still being made")
	}
	if args[0] == "verify" {
		l.calls = append(l.calls, "verify")
		return l.bad
	}
	l.calls = append(l.calls, args[1]+" "+strings.Join(args[3:], " "))
	n := 0
	for _, c := range l.calls {
		if c != "verify" {
			n++
		}
	}
	return l.do(n, args[2])
}

func logged(f func()) string {
	var log bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	f()
	return log.String()
}

func setup(t *testing.T) (*tool, *fetcher) {
	l := &tool{t: t, file: filepath.Join(t.TempDir(), "basemap.pmtiles")}
	return l, &fetcher{file: l.file, region: "/region.geojson", maxZoom: 13, run: l.run, now: time.Now, pause: firstPause}
}

func TestFetchesWhatIsMissing(t *testing.T) {
	l, f := setup(t)
	f.now = func() time.Time { return time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC) }
	l.do = func(_ int, out string) error { return os.WriteFile(out, archive(13), 0o600) }
	leftover := filepath.Join(filepath.Dir(l.file), ".unfinished-123")
	if err := os.WriteFile(leftover, []byte("half a map"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := logged(func() {
		m := f.open(context.Background())
		if m == nil {
			t.Fatal("no map")
		}
		m.Close()
	})
	want := []string{"https://build.protomaps.com/20261220.pmtiles --region=/region.geojson --maxzoom=13", "verify"}
	if strings.Join(l.calls, "|") != strings.Join(want, "|") {
		t.Errorf("ran %q", l.calls)
	}
	if files, _ := os.ReadDir(filepath.Dir(l.file)); len(files) != 1 {
		t.Errorf("left behind: %v", files)
	}
	if strings.Count(out, "\n") != 3 || !strings.Contains(out, "map: serving") {
		t.Errorf("log:\n%s", out)
	}
	// Started again, it asks nobody.
	l.calls = nil
	if m := f.open(context.Background()); m == nil || len(l.calls) != 0 {
		t.Errorf("with the file there: %v, ran %q", m, l.calls)
	} else {
		m.Close()
	}
}

// Every way a fetch can go wrong leaves nothing in the map's place, says so
// once, and is tried again after a longer and longer pause with another build.
func TestTriesAgainAndNeverKeepsAPart(t *testing.T) {
	good := archive(13)
	synctest.Test(t, func(t *testing.T) {
		l, f := setup(t)
		l.do = func(n int, out string) error {
			l.bad = nil
			switch n {
			case 1:
				_ = os.WriteFile(out, good[:len(good)/2], 0o600)
				return errors.New("the line broke")
			case 2: // it says it is done, and is not
				return os.WriteFile(out, good[:len(good)-1], 0o600)
			case 3:
				l.bad = errors.New("not in order")
			case 4:
				return os.WriteFile(out, archive(9), 0o600)
			}
			return os.WriteFile(out, good, 0o600)
		}
		began := time.Now()
		out := logged(func() {
			m := f.open(context.Background())
			if m == nil {
				t.Fatal("no map")
			}
			m.Close()
		})
		if took := time.Since(began); took != (15+30+60+120)*time.Minute {
			t.Errorf("took %v", took)
		}
		if strings.Count(out, "map: not fetched") != 4 || !strings.Contains(out, "the line broke") || !strings.Contains(out, "not complete") ||
			!strings.Contains(out, "not in order") || !strings.Contains(out, "zoom 9") {
			t.Errorf("log:\n%s", out)
		}
		builds := map[string]bool{}
		for _, c := range l.calls {
			if c != "verify" {
				builds[strings.Fields(c)[0]] = true
			}
		}
		if len(builds) != daysTried {
			t.Errorf("builds tried: %v", builds)
		}
		if files, _ := os.ReadDir(filepath.Dir(l.file)); len(files) != 1 {
			t.Errorf("left behind: %v", files)
		}
	})
}

func TestAFileThatCannotBeUsedIsReplaced(t *testing.T) {
	l, f := setup(t)
	if err := os.WriteFile(l.file, []byte("not a map"), 0o600); err != nil {
		t.Fatal(err)
	}
	ran := 0
	f.run = func(_ context.Context, args ...string) error {
		if args[0] == "extract" {
			ran++
			return os.WriteFile(args[2], archive(13), 0o600)
		}
		return nil
	}
	m := f.open(context.Background())
	if m == nil || ran != 1 {
		t.Fatalf("%v after %d fetches", m, ran)
	}
	m.Close()
}

func TestStopsWhenTold(t *testing.T) {
	l, f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	l.do = func(_ int, out string) error {
		_ = os.WriteFile(out, []byte("a part"), 0o600)
		cancel()
		return ctx.Err()
	}
	if m := f.open(ctx); m != nil {
		t.Error("a map from nowhere")
	}
	if files, _ := os.ReadDir(filepath.Dir(l.file)); len(files) != 0 {
		t.Errorf("left behind: %v", files)
	}
}

func TestTheRegionInTheImage(t *testing.T) {
	b, err := os.ReadFile("Dockerfile")
	if err != nil || !strings.Contains(string(b), "COPY basemap/region.geojson /region.geojson") {
		t.Errorf("the image has no region to cut out: %v", err)
	}
}

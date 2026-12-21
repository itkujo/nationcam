package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandon-relentnet/nationcam/api/internal/basemap"
)

// Without usable map data the server starts as ever and says so once.
func TestOpenBasemap(t *testing.T) {
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "good.pmtiles"), filepath.Join(dir, "bad.pmtiles")
	b := basemap.Encode(map[basemap.Address][]byte{{}: []byte("tile")}, [4]float64{})
	for path, b := range map[string][]byte{good: b, bad: b[:len(b)-2]} {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		"": "BASEMAP_PATH not set", filepath.Join(dir, "none.pmtiles"): "no usable map data", bad: "not complete", good: "base map is on",
	} {
		var log bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		m := openBasemap(path)
		slog.SetDefault(old)
		if out := log.String(); (m != nil) != (path == good) || strings.Count(out, "\n") != 1 || !strings.Contains(out, "level=INFO") || !strings.Contains(out, want) {
			t.Errorf("%q: %v, log %q", path, m != nil, out)
		}
		if m != nil {
			m.Close()
		}
	}
}

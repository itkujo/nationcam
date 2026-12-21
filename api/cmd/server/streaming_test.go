package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestStreamSecrets(t *testing.T) {
	good := strings.Repeat("0f1e2d3c", 8)
	for _, tc := range []struct {
		name, key, level string
		on               bool
	}{
		{"unset", "", "INFO", false},
		{"usable", good, "INFO", true},
		{"too short", good[:40], "ERROR", false},
		{"not hexadecimal", "Zk" + good[2:], "ERROR", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
			defer slog.SetDefault(old)

			if s := streamSecrets(tc.key); (s != nil) != tc.on {
				t.Errorf("sealer = %v, want on = %v", s, tc.on)
			}
			out := log.String()
			if strings.Count(out, "\n") != 1 || !strings.Contains(out, "level="+tc.level) || !strings.Contains(out, "STREAM_SECRETS_KEY") {
				t.Errorf("want one %s line naming the variable, got %q", tc.level, out)
			}
			// No piece of the key either: a decoder's error quotes characters.
			if strings.Contains(out, "0f1e2d3c") || strings.Contains(out, "Zk") || strings.Contains(out, `'Z'`) {
				t.Errorf("the key shows in the log: %q", out)
			}
		})
	}
}

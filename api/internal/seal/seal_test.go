package seal

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const (
	testKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	secret  = "rtsp://viewer:hunter2@camera.example.com/stream1"
)

func sealer(t *testing.T, key string) *Sealer {
	t.Helper()
	s, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSealAndOpen(t *testing.T) {
	s := sealer(t, testKey)
	for _, plain := range []string{secret, ""} {
		a, err := s.Seal(PullURL(42), plain)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := s.Seal(PullURL(42), plain)
		if bytes.Equal(a, b) || bytes.Equal(a[1:13], b[1:13]) {
			t.Error("two seals of one value share a nonce")
		}
		if a[0] != version || len(a) != 1+12+len(plain)+16 {
			t.Errorf("layout: version %d, %d bytes", a[0], len(a))
		}
		if plain != "" && bytes.Contains(a, []byte("hunter2")) {
			t.Error("the secret is readable in the sealed value")
		}
		if got, err := s.Open(PullURL(42), a); err != nil || got != plain {
			t.Errorf("Open = %q, %v", got, err)
		}
	}
}

// A sealed value opens only with its key, in its own row and column, unchanged.
func TestOpenRefuses(t *testing.T) {
	s := sealer(t, testKey)
	v, err := s.Seal(RestreamURL(7), secret)
	if err != nil {
		t.Fatal(err)
	}
	changed := func(i int) Value {
		c := append(Value{}, v...)
		c[i] ^= 1
		return c
	}
	for name, tc := range map[string]struct {
		s *Sealer
		p Place
		v Value
	}{
		"another row":     {s, RestreamURL(8), v},
		"another column":  {s, RestreamKey(7), v},
		"another table":   {s, PullURL(7), v},
		"another key":     {sealer(t, strings.Repeat("ab", 32)), RestreamURL(7), v},
		"another version": {s, RestreamURL(7), changed(0)},
		"nonce changed":   {s, RestreamURL(7), changed(1)},
		"text changed":    {s, RestreamURL(7), changed(20)},
		"tag changed":     {s, RestreamURL(7), changed(len(v) - 1)},
		"cut short":       {s, RestreamURL(7), v[:12]},
		"head only":       {s, RestreamURL(7), v[:13]},
		"empty":           {s, RestreamURL(7), nil},
	} {
		if got, err := tc.s.Open(tc.p, tc.v); err != ErrOpen || got != "" {
			t.Errorf("%s: Open = %q, %v, want ErrOpen", name, got, err)
		}
	}
}

func TestNoKey(t *testing.T) {
	var s *Sealer
	if _, err := s.Seal(PullURL(1), secret); !errors.Is(err, ErrOff) {
		t.Errorf("Seal: %v", err)
	}
	if _, err := s.Open(PullURL(1), nil); !errors.Is(err, ErrOff) {
		t.Errorf("Open: %v", err)
	}
}

func TestBadKeys(t *testing.T) {
	for _, key := range []string{"", "short", testKey[:62], testKey + "00", strings.Replace(testKey, "0a", "zz", 1)} {
		s, err := New(key)
		if s != nil || err != ErrKey {
			t.Errorf("New(%d characters) = %v, %v, want ErrKey", len(key), s, err)
		}
	}
}

// Nothing printed, logged or marshalled shows the key, the secret or the
// sealed bytes in any usual spelling.
func TestNothingLeaks(t *testing.T) {
	s := sealer(t, testKey)
	v, err := s.Seal(PullURL(42), secret)
	if err != nil {
		t.Fatal(err)
	}
	row := struct {
		ID  int32 `json:"id"`
		URL Value `json:"url"`
	}{42, v}
	_, openErr := s.Open(PullURL(43), v)
	_, keyErr := New("zz" + testKey[2:])

	var out strings.Builder
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
		fmt.Fprintf(&out, f+f+f+f+f+"\n", v, &row, row, s, []Value{v})
	}
	fmt.Fprintln(&out, openErr, keyErr, fmt.Errorf("wrapped: %w", openErr))
	for _, h := range []slog.Handler{slog.NewJSONHandler(&out, nil), slog.NewTextHandler(&out, nil)} {
		slog.New(h).Error("x", "value", v, "row", row, "sealer", s, "error", openErr)
	}
	b, err := json.Marshal(map[string]any{"row": row, "value": v, "none": Value(nil), "sealer": s})
	if err != nil {
		t.Fatal(err)
	}
	out.Write(b)

	got := strings.ToLower(out.String())
	for name, bad := range map[string]string{
		"password":         "hunter2",
		"password in hex":  hex.EncodeToString([]byte("hunter2")),
		"key":              testKey[:16],
		"sealed in hex":    hex.EncodeToString(v[1:9]),
		"sealed as list":   strings.Trim(fmt.Sprint([]byte(v[1:7])), "[]"),
		"sealed as base64": strings.ToLower(mustBase64(v)[:12]),
	} {
		if strings.Contains(got, bad) {
			t.Errorf("%s shows in the output", name)
		}
	}
	if !strings.Contains(got, redacted) {
		t.Error("the redacted form is missing")
	}
}

func mustBase64(b []byte) string {
	s, _ := json.Marshal(b)
	return strings.Trim(string(s), `"`)
}

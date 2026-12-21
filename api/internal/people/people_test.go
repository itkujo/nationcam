package people

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

type memStore struct {
	mu    sync.Mutex
	saved []db.SavePersonParams
	err   error
}

func (s *memStore) SavePerson(_ context.Context, p db.SavePersonParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, p)
	return s.err
}

const token = "the-persons-token"

// provider is an OpenID Connect provider with a discovery document and a
// userinfo endpoint.
type provider struct {
	*httptest.Server
	mu       sync.Mutex
	userinfo string // the endpoint named; "" for its own
	answer   string
	status   int
	asked    []string // "path bearer"
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	p := &provider{answer: `{"sub":"s1","name":"Dana Reyes","email":"dana@example.net"}`}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.asked = append(p.asked, r.URL.Path+" "+r.Header.Get("Authorization"))
		if strings.HasSuffix(r.URL.Path, "/.well-known/openid-configuration") {
			at := p.userinfo
			if at == "" {
				at = p.URL + "/userinfo"
			}
			fmt.Fprintf(w, `{"issuer":%q,"userinfo_endpoint":%q}`, p.URL+"/app/", at)
			return
		}
		if p.status != 0 {
			w.WriteHeader(p.status)
		}
		fmt.Fprint(w, p.answer)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) recorder() (*Recorder, *memStore, *time.Time) {
	store, at := &memStore{}, time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	r := New(store, p.URL+"/app/")
	r.now = func() time.Time { return at }
	return r, store, &at
}

func seen(r *Recorder, p Person) {
	r.Seen(p)
	r.wg.Wait()
}

func TestNamesFromTheToken(t *testing.T) {
	p := newProvider(t)
	r, store, at := p.recorder()
	who := Person{UserID: "u1", Subject: "s1", Name: "Dana\r\n Reyes ", Email: "dana@example.net", Token: token}
	seen(r, who)
	seen(r, who)
	if len(store.saved) != 1 || store.saved[0] != (db.SavePersonParams{UserID: "u1", Name: "Dana Reyes", Email: "dana@example.net"}) || len(p.asked) != 0 {
		t.Fatalf("saved %+v, provider asked %v", store.saved, p.asked)
	}
	who.Name = "Dana R"
	seen(r, who) // the token says something new
	*at = at.Add(refreshEvery)
	seen(r, who) // a day later
	if len(store.saved) != 3 {
		t.Errorf("saved %d times, want 3", len(store.saved))
	}
	seen(r, Person{Name: "nobody"})
	(*Recorder)(nil).Seen(who)
	if len(store.saved) != 3 {
		t.Error("someone with no id was saved")
	}
}

func TestNamesFromTheProvider(t *testing.T) {
	p := newProvider(t)
	r, store, _ := p.recorder()
	seen(r, Person{UserID: "u1", Subject: "s1", Token: token})
	seen(r, Person{UserID: "u1", Subject: "s1", Token: token})
	if len(store.saved) != 1 || store.saved[0] != (db.SavePersonParams{UserID: "u1", Name: "Dana Reyes", Email: "dana@example.net"}) {
		t.Fatalf("saved %+v", store.saved)
	}
	// The endpoint is found without the token, asked with it, and found once.
	if got := strings.Join(p.asked, ", "); got != "/app/.well-known/openid-configuration , /userinfo Bearer "+token {
		t.Errorf("asked %s", got)
	}
	p.answer = `{"sub":"s2","email":"omar@example.net"}`
	seen(r, Person{UserID: "u2", Subject: "s2", Name: "Omar", Token: token})
	if len(p.asked) != 3 || len(store.saved) != 2 || store.saved[1] != (db.SavePersonParams{UserID: "u2", Name: "Omar", Email: "omar@example.net"}) {
		t.Errorf("asked %v, saved %+v", p.asked, store.saved)
	}
}

func TestNamesNotKnown(t *testing.T) {
	other := newProvider(t)
	for name, change := range map[string]func(*provider){
		"refused":              func(p *provider) { p.status = 401 },
		"someone else":         func(p *provider) { p.answer = `{"sub":"s9","name":"Eve","email":"eve@example.net"}` },
		"not JSON":             func(p *provider) { p.answer = "<html>" },
		"endpoint elsewhere":   func(p *provider) { p.userinfo = other.URL + "/userinfo" },
		"redirected elsewhere": func(p *provider) { p.status = 302 },
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			was := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
			defer slog.SetDefault(was)
			p := newProvider(t)
			change(p)
			r, store, at := p.recorder()
			seen(r, Person{UserID: "u1", Subject: "s1", Token: token})
			n := len(p.asked)
			seen(r, Person{UserID: "u1", Subject: "s1", Token: token})
			if len(store.saved) != 0 || len(p.asked) != n || len(other.asked) != 0 {
				t.Fatalf("saved %+v, asked %v, other asked %v", store.saved, p.asked, other.asked)
			}
			if strings.Contains(logged.String(), token) || !strings.Contains(logged.String(), "could not record") {
				t.Errorf("logged %s", logged.String())
			}
			*at = at.Add(retryAfter)
			seen(r, Person{UserID: "u1", Subject: "s1", Token: token})
			if len(p.asked) == n {
				t.Error("not tried again an hour later")
			}
			// What the token says is kept although the provider is no help.
			seen(r, Person{UserID: "u2", Subject: "s1", Name: "Dana", Token: token})
			if len(store.saved) != 1 || store.saved[0].Name != "Dana" {
				t.Errorf("saved %+v", store.saved)
			}
		})
	}
}

func TestStoreDown(t *testing.T) {
	r, store, at := newProvider(t).recorder()
	store.err = errors.New("down")
	who := Person{UserID: "u1", Subject: "s1", Name: "Dana", Email: "dana@example.net"}
	seen(r, who)
	store.err = nil
	*at = at.Add(retryAfter)
	seen(r, who)
	if len(store.saved) != 2 {
		t.Errorf("tried %d times, want 2", len(store.saved))
	}
}

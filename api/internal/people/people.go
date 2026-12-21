// Package people remembers what signed-in people are called (DAN-593), so an
// account's member list can show names instead of ids. Everything comes from
// the person's own sign-in: the claims of their token, and what those lack
// from the provider's standard userinfo endpoint (OpenID Connect Core, 5.3),
// asked with that same token. No provider's management API is involved, so
// any OpenID Connect provider works, and someone who has not signed in since
// this was added is simply not known yet.
package people

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

const (
	// refreshEvery is how often one person is looked at again.
	refreshEvery = 24 * time.Hour
	// retryAfter is how soon after a failure.
	retryAfter = time.Hour
	// maxKnown bounds the memory of who was looked at; past it, everyone is
	// looked at again.
	maxKnown = 10000
	// maxAtOnce bounds the look-ups running at a time. Past it a request is
	// skipped: the person's next one tries again.
	maxAtOnce = 4

	lookTimeout = 10 * time.Second
	maxDocument = 1 << 20
	// maxText is the longest name or address kept.
	maxText = 200
)

// Store is where people are kept.
type Store interface {
	SavePerson(ctx context.Context, arg db.SavePersonParams) error
}

// Person is someone making a request with a sign-in session.
type Person struct {
	UserID      string // who they are to NationCam
	Subject     string // the token's sub
	Name, Email string // from the token, "" when it has none
	Token       string // the token itself, for the userinfo endpoint; never logged
}

// Recorder keeps people's names current. A nil Recorder does nothing.
type Recorder struct {
	store  Store
	issuer string
	hc     *http.Client
	now    func() time.Time
	slots  chan struct{}
	wg     sync.WaitGroup // for tests

	mu       sync.Mutex
	known    map[string]look
	userinfo string // the endpoint, once discovered
}

type look struct {
	name, email string // the claims it was made for
	next        time.Time
}

// New makes a Recorder for the provider with this issuer (AUTH_ISSUER). It
// makes no call.
func New(store Store, issuer string) *Recorder {
	return &Recorder{store: store, issuer: strings.TrimRight(issuer, "/"), now: time.Now,
		slots: make(chan struct{}, maxAtOnce), known: map[string]look{},
		hc: &http.Client{Timeout: lookTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // the person's token goes nowhere else
		}}}
}

// Seen notes that a person made a request. It returns at once; at most once a
// day per person, or when their token says something new, it stores what they
// are called in the background. Nothing it does can fail the request.
func (r *Recorder) Seen(p Person) {
	if r == nil || p.UserID == "" {
		return
	}
	p.Name, p.Email = tidy(p.Name), tidy(p.Email)
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if l, ok := r.known[p.UserID]; ok && now.Before(l.next) && l.name == p.Name && l.email == p.Email {
		return
	}
	select {
	case r.slots <- struct{}{}:
	default:
		return
	}
	if len(r.known) >= maxKnown {
		clear(r.known)
	}
	// Set before the look-up, so the requests of one page load make one.
	r.known[p.UserID] = look{p.Name, p.Email, now.Add(refreshEvery)}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() { <-r.slots }()
		defer func() {
			if v := recover(); v != nil {
				slog.Error("people: panic", "panic", v)
			}
		}()
		if err := r.record(p); err != nil {
			slog.Warn("people: could not record what a member is called", "user_id", p.UserID, "error", err)
			r.mu.Lock()
			r.known[p.UserID] = look{p.Name, p.Email, r.now().Add(retryAfter)}
			r.mu.Unlock()
		}
	}()
}

func (r *Recorder) record(p Person) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*lookTimeout)
	defer cancel()
	var asked error
	if p.Name == "" || p.Email == "" {
		var name, email string
		if name, email, asked = r.ask(ctx, p); asked == nil {
			if p.Name == "" {
				p.Name = tidy(name)
			}
			if p.Email == "" {
				p.Email = tidy(email)
			}
		}
	}
	// What the token did say is kept although the provider did not answer.
	if p.Name != "" || p.Email != "" {
		if err := r.store.SavePerson(ctx, db.SavePersonParams{UserID: p.UserID, Name: p.Name, Email: p.Email}); err != nil {
			return err
		}
	}
	return asked
}

// ask reads the provider's userinfo endpoint as the person.
func (r *Recorder) ask(ctx context.Context, p Person) (name, email string, err error) {
	r.mu.Lock()
	endpoint := r.userinfo
	r.mu.Unlock()
	if endpoint == "" {
		if endpoint, err = r.discover(ctx); err != nil {
			return "", "", fmt.Errorf("find the provider's userinfo endpoint: %w", err)
		}
		r.mu.Lock()
		r.userinfo = endpoint
		r.mu.Unlock()
	}
	var info struct {
		Subject string `json:"sub"`
		Name    string `json:"name"`
		Email   string `json:"email"`
	}
	if err := r.get(ctx, endpoint, p.Token, &info); err != nil {
		return "", "", fmt.Errorf("userinfo: %w", err)
	}
	if info.Subject == "" || info.Subject != p.Subject {
		// Core 5.3.2: an answer about someone else must not be used.
		return "", "", errors.New("userinfo answered for someone else")
	}
	return info.Name, info.Email, nil
}

// discover reads the endpoint from the issuer's openid-configuration. The
// person's token is sent to it, so it must be on the issuer's own host.
func (r *Recorder) discover(ctx context.Context) (string, error) {
	issuer, err := url.Parse(r.issuer)
	if err != nil || issuer.Host == "" {
		return "", errors.New("no usable issuer")
	}
	var doc struct {
		Issuer   string `json:"issuer"`
		Userinfo string `json:"userinfo_endpoint"`
	}
	if err := r.get(ctx, r.issuer+"/.well-known/openid-configuration", "", &doc); err != nil {
		return "", fmt.Errorf("openid-configuration: %w", err)
	}
	if strings.TrimRight(doc.Issuer, "/") != r.issuer {
		return "", errors.New("openid-configuration is for another issuer")
	}
	u, err := url.Parse(doc.Userinfo)
	if err != nil || u.Scheme != issuer.Scheme || u.Host != issuer.Host {
		return "", errors.New("no userinfo_endpoint on the issuer's host")
	}
	return doc.Userinfo, nil
}

// get reads a JSON document. Its errors carry a status or a kind of failure,
// never an address, a token or a body.
func (r *Recorder) get(ctx context.Context, address, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("not a usable address")
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := r.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the provider answered %d", resp.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, maxDocument)).Decode(out) != nil {
		return errors.New("the provider's answer is not the JSON expected")
	}
	return nil
}

// tidy makes a name or an address one line of printable text, not too long.
func tidy(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}), " ")
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText])
	}
	return s
}

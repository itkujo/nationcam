package handler

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/mail"
	mw "github.com/brandon-relentnet/nationcam/api/internal/middleware"
	"github.com/brandon-relentnet/nationcam/api/internal/people"
	dbschema "github.com/brandon-relentnet/nationcam/api/sql"
)

// TestEmailedInvitationDB is the whole of DAN-593 through the real router: a
// person signs in at an OpenID Connect provider, invites someone by email,
// the message arrives at a JMAP server, its link lets the other person in,
// and the member list then names both.
//
// It needs TEST_DATABASE_URL and removes the rows it makes.
func TestEmailedInvitationDB(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, dbschema.Schema); err != nil {
		t.Fatal(err)
	}
	const alice, dana = "e2e-mail-alice", "e2e-mail-dana"
	clean := func() {
		for _, q := range []string{
			`DELETE FROM accounts WHERE created_by = '` + alice + `'`,
			`DELETE FROM mail_log WHERE triggered_by = '` + alice + `'`,
			`DELETE FROM people WHERE user_id IN ('` + alice + `', '` + dana + `')`,
		} {
			if _, err := pool.Exec(context.Background(), q); err != nil {
				t.Error(err)
			}
		}
	}
	clean()
	defer clean()

	// The provider: keys, discovery and userinfo. Alice's token carries her
	// name; Dana's does not, so the API asks for it.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idp := httptest.NewServer(nil)
	defer idp.Close()
	idp.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":%q,"userinfo_endpoint":%q}`, idp.URL, idp.URL+"/keys", idp.URL+"/me")
		case "/keys":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k", Algorithm: "ES256", Use: "sig"}}})
		case "/me":
			fmt.Fprintf(w, `{"sub":%q,"name":"Dana Reyes","email":"dana@example.net"}`, dana)
		}
	})
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "k"))
	if err != nil {
		t.Fatal(err)
	}
	token := func(claims map[string]any) string {
		claims["iss"], claims["aud"], claims["exp"] = idp.URL, "nationcam", time.Now().Add(time.Hour).Unix()
		b, _ := json.Marshal(claims)
		signed, err := signer.Sign(b)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := signed.CompactSerialize()
		return s
	}
	aliceToken := token(map[string]any{"sub": alice, "name": "Alice Moor", "email": "alice@example.net"})
	danaToken := token(map[string]any{"sub": dana})

	// The mail server.
	var mu sync.Mutex
	var letters []string
	post := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"apiUrl":"/jmap/","primaryAccounts":{"urn:ietf:params:jmap:mail":"c","urn:ietf:params:jmap:submission":"c"}}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "Identity/get") {
			fmt.Fprint(w, `{"methodResponses":[["Identity/get",{"list":[{"id":"i","email":"hello@example.com"}]},"i"],["Mailbox/get",{"list":[{"id":"d","role":"drafts"}]},"m"]]}`)
			return
		}
		mu.Lock()
		letters = append(letters, string(b))
		mu.Unlock()
		fmt.Fprint(w, `{"methodResponses":[["Email/set",{"created":{"mail":{"id":"e"}}},"e"],["EmailSubmission/set",{"created":{"send":{"id":"s"}}},"s"]]}`)
	}))
	defer post.Close()
	sender, err := mail.NewJMAP(mail.JMAPOptions{URL: post.URL, User: "u", Password: "p", From: "NationCam <hello@example.com>"})
	if err != nil {
		t.Fatal(err)
	}
	queue := &mail.Queue{Sender: sender, Log: db.New(pool), Origin: "https://nationcam.test"}
	stopped := make(chan struct{})
	qctx, stop := context.WithCancel(ctx)
	go func() { queue.Run(qctx); close(stopped) }()
	defer func() { stop(); <-stopped }()

	auth := mw.NewAuthWithOptions(mw.AuthOptions{Issuer: idp.URL, Audience: "nationcam"})
	c, _ := newReadableCache(t)
	api := NewRouter(pool, c, auth, nil, nil, "", nil, "", t.TempDir(), nil, nil, "", nil, "", 0, false, nil, nil, nil, "", nil, nil, nil, nil,
		queue, people.New(db.New(pool), idp.URL), nil)
	call := func(bearer, method, path, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for until := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("%s did not happen", what)
			}
		}
	}

	var account struct{ ID int32 }
	call(aliceToken, "POST", "/v1/accounts", `{"name":"E2E Mail"}`, 201, &account)
	var made struct {
		Token     string `json:"token"`
		EmailedTo string `json:"emailed_to"`
	}
	invites := fmt.Sprintf("/v1/accounts/%d/invites", account.ID)
	call(aliceToken, "POST", invites, `{"role":"viewer","email":"dana@example.net"}`, 201, &made)
	status := func() (s string) {
		_ = pool.QueryRow(ctx, `SELECT status FROM mail_log WHERE account_id = $1`, account.ID).Scan(&s)
		return s
	}
	eventually("the message being sent", func() bool { return status() == "sent" })

	mu.Lock()
	link := regexp.MustCompile(`https://nationcam\.test/invite#t=([\w-]+)`).FindStringSubmatch(letters[0])
	mu.Unlock()
	if link == nil || link[1] != made.Token || made.EmailedTo != "dana@example.net" {
		t.Fatalf("link = %v, answer = %+v", link, made)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM mail_log m WHERE m::text LIKE '%' || $1 || '%')
		+ (SELECT count(*) FROM account_invites i WHERE i::text LIKE '%' || $1 || '%')`, made.Token).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("the token is stored in %d rows (%v)", stored, err)
	}

	var joined struct {
		UserID string `json:"user_id"`
	}
	call(danaToken, "POST", "/v1/invites/accept", `{"token":"`+link[1]+`"}`, 200, &joined)
	var list struct {
		Data []struct {
			UserID string `json:"user_id"`
			Name   string `json:"name"`
			Email  string `json:"email"`
		} `json:"data"`
	}
	eventually("both members having names", func() bool {
		list.Data = nil
		call(aliceToken, "GET", fmt.Sprintf("/v1/accounts/%d/members", account.ID), "", 200, &list)
		named := 0
		for _, m := range list.Data {
			if (m.UserID == alice && m.Name == "Alice Moor" && m.Email == "alice@example.net") ||
				(m.UserID == dana && m.Name == "Dana Reyes" && m.Email == "dana@example.net") {
				named++
			}
		}
		return named == 2
	})
}

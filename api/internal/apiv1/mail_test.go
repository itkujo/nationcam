package apiv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/mail"
	mw "github.com/brandon-relentnet/nationcam/api/internal/middleware"
	"github.com/brandon-relentnet/nationcam/api/internal/people"
)

// Emailed invitations, member names and the mail log (DAN-593).

func (f *fakeStore) ListAccountPeople(_ context.Context, id int32) ([]db.ListAccountPeopleRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []db.ListAccountPeopleRow
	for user := range f.members[id] {
		if p, ok := f.people[user]; ok {
			rows = append(rows, db.ListAccountPeopleRow{UserID: user, Name: p.Name, Email: p.Email})
		}
	}
	return rows, f.peopleErr
}

func (f *fakeStore) SavePerson(_ context.Context, p db.SavePersonParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.people == nil {
		f.people = map[string]db.SavePersonParams{}
	}
	f.people[p.UserID] = p
	return nil
}

func (f *fakeStore) LockMail(context.Context, string) error { return nil }

func (f *fakeStore) CountMailSince(_ context.Context, a db.CountMailSinceParams) (n db.CountMailSinceRow, _ error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.mails {
		if m.AccountID != nil && a.AccountID != nil && *m.AccountID == *a.AccountID {
			n.ByAccount++
		}
		if m.TriggeredBy == a.TriggeredBy {
			n.ByActor++
		}
		if m.RecipientKey == a.RecipientKey {
			n.ByRecipient++
		}
	}
	return n, nil
}

func (f *fakeStore) InsertMail(_ context.Context, a db.InsertMailParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := int64(len(f.mails) + 1)
	f.mails = append(f.mails, db.MailLog{MailID: id, Template: a.Template, Recipient: a.Recipient, RecipientKey: a.RecipientKey,
		AccountID: a.AccountID, TriggeredBy: a.TriggeredBy, Status: "queued", CreatedAt: a.At, UpdatedAt: a.At})
	return id, nil
}

func (f *fakeStore) UpdateMail(_ context.Context, a db.UpdateMailParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := &f.mails[a.MailID-1]
	m.Status, m.Reason, m.Attempts, m.UpdatedAt = a.Status, a.Reason, a.Attempts, a.At
	if a.Status == "sent" {
		m.SentAt = pgtype.Timestamptz{Time: a.At, Valid: true}
	}
	return 1, nil
}

func (f *fakeStore) FailLostMail(context.Context, db.FailLostMailParams) (int64, error) {
	return 0, nil
}

func (f *fakeStore) ListMail(_ context.Context, a db.ListMailParams) ([]db.ListMailRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []db.ListMailRow
	for i := len(f.mails) - 1; i >= 0 && len(rows) < int(a.RowLimit); i-- {
		m := f.mails[i]
		if (a.BeforeID != 0 && m.MailID >= a.BeforeID) || (a.Status != "" && m.Status != a.Status) ||
			(a.AccountID != nil && (m.AccountID == nil || *m.AccountID != *a.AccountID)) {
			continue
		}
		rows = append(rows, db.ListMailRow{MailID: m.MailID, Template: m.Template, Recipient: m.Recipient, AccountID: m.AccountID,
			TriggeredBy: m.TriggeredBy, Status: m.Status, Reason: m.Reason, Attempts: m.Attempts, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt, SentAt: m.SentAt})
	}
	return rows, nil
}

type mailRig struct {
	h     http.Handler
	store *fakeStore
	queue *mail.Queue
	fake  *mail.Fake
}

func newMailRig(t *testing.T) *mailRig {
	t.Helper()
	store := newFakeStore()
	seedCameras(store)
	r := &mailRig{store: store, fake: &mail.Fake{}}
	r.queue = &mail.Queue{Sender: r.fake, Log: store, Origin: "https://nationcam.test"}
	r.h = routerFor(t, Deps{Store: store, Mail: r.queue})
	return r
}

type emailedInvite struct {
	Token     string `json:"token"`
	EmailedTo string `json:"emailed_to"`
}

func TestInviteByEmail(t *testing.T) {
	var logged bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	defer slog.SetDefault(was)

	r := newMailRig(t)
	rec := call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), map[string]any{"role": "viewer", "email": " Dana@Example.net "})
	want(t, rec, 201, "invite")
	inv := decode[emailedInvite](t, rec.Body.Bytes())
	if len(inv.Token) < 40 || inv.EmailedTo != "Dana@example.net" {
		t.Fatalf("answer = %+v", inv)
	}
	// Answered before anything was sent; then the queue sends the link.
	if len(r.fake.Tried()) != 0 {
		t.Error("the request waited for the mail")
	}
	r.queue.Process(context.Background())
	sent := r.fake.Tried()
	link := "https://nationcam.test/invite#t=" + inv.Token
	if len(sent) != 1 || sent[0].To != "Dana@example.net" || !strings.Contains(sent[0].Text, link) || !strings.Contains(sent[0].HTML, link) {
		t.Fatalf("sent = %+v", sent)
	}
	// The token is nowhere but in the answer and the message.
	stored := fmt.Sprintf("%+v %+v", r.store.mails, *r.store.invites[0])
	if strings.Contains(stored, inv.Token) || strings.Contains(logged.String(), inv.Token) || r.store.invites[0].TokenHash != hashInvite(inv.Token) {
		t.Errorf("the token is stored or logged: %s / %s", stored, logged.String())
	}
	if m := r.store.mails[0]; m.Status != "sent" || *m.AccountID != 1 || m.TriggeredBy != "alice" || m.Template != "invite" {
		t.Errorf("log = %+v", m)
	}
	// And it works.
	want(t, call(t, r.h, http.MethodPost, "/v1/invites/accept", as("dana"), map[string]any{"token": inv.Token}), 200, "accept")

	// Without an address nothing is sent, and the answer is the one it was.
	rec = call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), map[string]any{"role": "viewer"})
	want(t, rec, 201, "invite by link")
	if strings.Contains(rec.Body.String(), "emailed_to") || len(r.store.mails) != 1 {
		t.Errorf("by link: %s, %d mails", rec.Body.String(), len(r.store.mails))
	}

	// Who may, and with what.
	tok := mustCreate(t, r.h, "write:members").Token
	made := len(r.store.invites)
	for name, tc := range map[string]struct {
		headers map[string]string
		email   string
		status  int
	}{
		"nobody":         {nil, "x@example.net", 401},
		"viewer":         {as("victor"), "x@example.net", 403},
		"outsider":       {as("bob"), "x@example.net", 404},
		"not an address": {as("alice"), "dana", 422},
		"two addresses":  {as("alice"), "a@example.net, b@example.net", 422},
		"a header":       {as("alice"), "a@example.net\r\nBcc: b@example.net", 422},
	} {
		rec := call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", tc.headers, map[string]any{"role": "viewer", "email": tc.email})
		if rec.Code != tc.status {
			t.Errorf("%s: %d, want %d", name, rec.Code, tc.status)
		}
		if rec.Code == 422 && !strings.Contains(rec.Body.String(), `"body.email"`) {
			t.Errorf("%s does not name the field: %s", name, rec.Body.String())
		}
	}
	if len(r.store.invites) != made || len(r.store.mails) != 1 {
		t.Error("a refused invite left something behind")
	}
	want(t, call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", bearer(tok), map[string]any{"role": "viewer", "email": "x@example.net"}), 201, "a token")
	if by := r.store.mails[1].TriggeredBy; !strings.HasPrefix(by, "api-token:") {
		t.Errorf("recorded against %q", by)
	}
}

func TestInviteEmailLimit(t *testing.T) {
	r := newMailRig(t)
	body := map[string]any{"role": "viewer", "email": "dana@example.net"}
	for i := range 3 {
		want(t, call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), body), 201, fmt.Sprint("invite ", i+1))
	}
	rec := call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), body)
	if e := decodeError(t, rec); rec.Code != 429 || !strings.Contains(e.Message, "this address has been sent 3") || !strings.Contains(e.Message, "share the link") {
		t.Fatalf("fourth: %d %+v", rec.Code, e)
	}
	if len(r.store.mails) != 3 {
		t.Errorf("%d mails", len(r.store.mails))
	}
	delete(body, "email")
	want(t, call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), body), 201, "by link")
}

// The state the server ships in: mail is not set up.
func TestInviteWithMailNotSetUp(t *testing.T) {
	h, _, store := testRouterWithStore(t)
	enabled := func(h http.Handler) bool {
		rec := call(t, h, http.MethodGet, "/v1/mail/config", as("bob"), nil)
		want(t, rec, 200, "config")
		return decode[struct{ Enabled bool }](t, rec.Body.Bytes()).Enabled
	}
	if enabled(h) || !enabled(newMailRig(t).h) {
		t.Error("get-mail-config is wrong about whether mail is on")
	}
	want(t, call(t, h, http.MethodGet, "/v1/mail/config", nil, nil), 401, "config with no credential")
	rec := call(t, h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), map[string]any{"role": "viewer", "email": "dana@example.net"})
	if e := decodeError(t, rec); rec.Code != 503 || e.Code != "unavailable" || !strings.Contains(e.Message, "send mail") {
		t.Fatalf("%d %+v", rec.Code, e)
	}
	// A viewer is still told they may not, not how the server is set up.
	want(t, call(t, h, http.MethodPost, "/v1/accounts/1/invites", as("victor"), map[string]any{"role": "viewer", "email": "dana@example.net"}), 403, "viewer")
	want(t, call(t, h, http.MethodPost, "/v1/staff/accounts", staff(), map[string]any{"name": "Acme", "invite": map[string]any{"role": "admin", "email": "dana@example.net"}}), 503, "staff")
	if len(store.invites) != 0 {
		t.Error("an invite was made")
	}
	want(t, call(t, h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), map[string]any{"role": "viewer"}), 201, "by link")
}

func TestCustomerInvitedByEmail(t *testing.T) {
	r := newMailRig(t)
	rec := call(t, r.h, http.MethodPost, "/v1/staff/accounts", staff(), map[string]any{"name": "Harbour Build", "invite": map[string]any{"role": "admin", "email": "dana@example.net"}})
	want(t, rec, 201, "create")
	a := decode[CreatedStaffAccount](t, rec.Body.Bytes())
	r.queue.Process(context.Background())
	sent := r.fake.Tried()
	if a.InviteEmailedTo != "dana@example.net" || a.InviteToken == "" || len(sent) != 1 ||
		!strings.Contains(sent[0].Subject, "Harbour Build") || !strings.Contains(sent[0].Text, "#t="+a.InviteToken) || !strings.Contains(sent[0].Text, "manage its cameras") {
		t.Fatalf("answer %+v, sent %+v", a, sent)
	}
	if m := r.store.mails[0]; *m.AccountID != a.ID || m.TriggeredBy != "staff" {
		t.Errorf("log = %+v", m)
	}
	rec = call(t, r.h, http.MethodPost, "/v1/staff/accounts", staff(), map[string]any{"name": "X", "invite": map[string]any{"role": "admin", "email": "nope"}})
	if e := decodeError(t, rec); rec.Code != 422 || !strings.Contains(rec.Body.String(), "body.invite.email") {
		t.Errorf("bad address: %d %+v", rec.Code, e)
	}
}

func TestSentMailLog(t *testing.T) {
	r := newMailRig(t)
	r.fake.Errs = []error{nil, &mail.Error{Reason: mail.ReasonRecipient, Detail: "invalidRecipients"}}
	for _, to := range []string{"a@example.net", "b@example.net", "c@example.net"} {
		want(t, call(t, r.h, http.MethodPost, "/v1/accounts/1/invites", as("alice"), map[string]any{"role": "viewer", "email": to}), 201, to)
	}
	r.queue.Process(context.Background())
	list := func(query string) (rows []SentMail, next string) {
		t.Helper()
		rec := call(t, r.h, http.MethodGet, "/v1/staff/mail"+query, staff(), nil)
		want(t, rec, 200, "list "+query)
		out := decode[struct {
			Data []SentMail `json:"data"`
			Next string     `json:"next_cursor"`
		}](t, rec.Body.Bytes())
		return out.Data, out.Next
	}
	rows, next := list("?limit=2")
	if len(rows) != 2 || rows[0].Recipient != "c@example.net" || rows[1].Status != "failed" || rows[1].Reason != "recipient_refused" || rows[1].SentAt != nil || next == "" {
		t.Fatalf("page 1 = %+v, %q", rows, next)
	}
	if rows, next = list("?limit=2&cursor=" + next); len(rows) != 1 || rows[0].Status != "sent" || rows[0].SentAt == nil || next != "" {
		t.Errorf("page 2 = %+v, %q", rows, next)
	}
	if rows, _ = list("?status=failed"); len(rows) != 1 {
		t.Errorf("failed = %+v", rows)
	}
	if rows, _ = list("?account_id=2"); len(rows) != 0 {
		t.Errorf("another account = %+v", rows)
	}
	tok := mustCreate(t, r.h, "write:members").Token
	for name, h := range map[string]map[string]string{"account admin": as("alice"), "token": bearer(tok)} {
		want(t, call(t, r.h, http.MethodGet, "/v1/staff/mail", h, nil), 403, name)
	}
}

func TestMemberNames(t *testing.T) {
	h, api, store := testRouterWithStore(t)
	seedCameras(store)
	_ = store.SavePerson(context.Background(), db.SavePersonParams{UserID: "alice", Name: "Alice Moor", Email: "alice@example.net"})
	_ = store.SavePerson(context.Background(), db.SavePersonParams{UserID: "bob", Name: "Bob Other", Email: "bob@example.net"})

	list := func(headers map[string]string) []Member {
		t.Helper()
		rec := call(t, h, http.MethodGet, "/v1/accounts/1/members", headers, nil)
		want(t, rec, 200, "members")
		if strings.Contains(rec.Body.String(), "bob@") {
			t.Error("someone outside the account is named")
		}
		return decode[struct{ Data []Member }](t, rec.Body.Bytes()).Data
	}
	for who, headers := range map[string]map[string]string{"admin": as("alice"), "staff": staff()} {
		got := map[string]Member{}
		for _, m := range list(headers) {
			got[m.UserID] = m
		}
		if a := got["alice"]; a.Name != "Alice Moor" || a.Email != "alice@example.net" {
			t.Errorf("%s sees alice as %+v", who, a)
		}
		if v, ok := got["victor"]; !ok || v.Name != "" || v.Email != "" { // not signed in yet
			t.Errorf("%s sees victor as %+v", who, v)
		}
	}
	for name, tc := range map[string]struct {
		headers map[string]string
		status  int
	}{"viewer": {as("victor"), 403}, "outsider": {as("bob"), 404}, "nobody": {nil, 401}} {
		rec := call(t, h, http.MethodGet, "/v1/accounts/1/members", tc.headers, nil)
		if rec.Code != tc.status || strings.Contains(rec.Body.String(), "example.net") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}

	rec := call(t, h, http.MethodPut, "/v1/accounts/1/members/alice", as("alice"), map[string]any{"role": "admin"})
	if m := decode[Member](t, rec.Body.Bytes()); rec.Code != 200 || m.Name != "Alice Moor" {
		t.Errorf("update answers %d %+v", rec.Code, m)
	}

	// The names cannot be read: the members still can.
	store.peopleErr = errors.New("down")
	if got := list(as("alice")); len(got) < 2 || got[0].Name != "" {
		t.Errorf("without names: %+v", got)
	}

	// Only a member's own shape says what someone is called.
	spec, _ := json.Marshal(api.OpenAPI().Components.Schemas.Map())
	for name, s := range api.OpenAPI().Components.Schemas.Map() {
		if name != "Member" && name != "AcceptInviteOutputBody" && s.Properties["user_id"] != nil && s.Properties["email"] != nil {
			t.Errorf("%s carries a person's email", name)
		}
	}
	if !strings.Contains(string(spec), `"emailed_to"`) {
		t.Error("the spec does not say where an invitation went")
	}
}

// A webhook's payload stays what it was: an account's receiver is not told
// anyone's address.
func TestMemberWebhookHasNoEmail(t *testing.T) {
	h, _, store := testRouterWithStore(t)
	_ = store.SavePerson(context.Background(), db.SavePersonParams{UserID: "victor", Name: "Victor", Email: "victor@example.net"})
	rec := call(t, h, http.MethodPost, "/v1/accounts/1/webhooks", as("alice"), map[string]any{"url": "https://example.com/hook", "events": []string{"member.updated"}})
	want(t, rec, 201, "webhook")
	want(t, call(t, h, http.MethodPut, "/v1/accounts/1/members/victor", as("alice"), map[string]any{"role": "viewer"}), 200, "update")
	if len(store.deliveries) != 1 || strings.Contains(fmt.Sprintf("%s", store.deliveries[0].payload), "victor@") {
		t.Errorf("deliveries = %+v", store.deliveries)
	}
}

// A request made with a sign-in session is what makes someone known; one made
// with a token is not.
func TestSignInRecordsThePerson(t *testing.T) {
	store := newFakeStore()
	h := routerFor(t, Deps{Store: store, People: people.New(store, "https://id.example.com")})
	withPerson := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(mw.WithPerson(r.Context(), mw.Person{Subject: "s", Name: "Alice Moor", Email: "alice@example.net"})))
	})
	known := func() int {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.people)
	}
	tok := mustCreate(t, h, "read:cameras").Token
	call(t, withPerson, http.MethodGet, "/v1/credential", bearer(tok), nil)
	call(t, withPerson, http.MethodGet, "/v1/credential", nil, nil)
	time.Sleep(20 * time.Millisecond)
	if known() != 0 {
		t.Fatalf("people = %+v", store.people)
	}
	want(t, call(t, withPerson, http.MethodGet, "/v1/credential", as("carol"), nil), 200, "session")
	for deadline := time.Now().Add(5 * time.Second); known() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if p := store.people["carol"]; p.Name != "Alice Moor" || p.Email != "alice@example.net" {
		t.Errorf("people = %+v", store.people)
	}
}

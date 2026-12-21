package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

// memLog is mail_log in memory, counting as the queries do.
type memLog struct {
	mu    sync.Mutex
	rows  []db.MailLog
	locks []string
	fail  error
}

func (l *memLog) LockMail(_ context.Context, key string) error {
	l.locks = append(l.locks, key)
	return nil
}

func (l *memLog) CountMailSince(_ context.Context, a db.CountMailSinceParams) (n db.CountMailSinceRow, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range l.rows {
		if r.Template != a.Template || !r.CreatedAt.After(a.Since) {
			continue
		}
		if r.AccountID != nil && a.AccountID != nil && *r.AccountID == *a.AccountID {
			n.ByAccount++
		}
		if r.TriggeredBy == a.TriggeredBy {
			n.ByActor++
		}
		if r.RecipientKey == a.RecipientKey {
			n.ByRecipient++
		}
	}
	return n, nil
}

func (l *memLog) InsertMail(_ context.Context, a db.InsertMailParams) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, db.MailLog{MailID: int64(len(l.rows) + 1), Template: a.Template, Recipient: a.Recipient, RecipientKey: a.RecipientKey,
		AccountID: a.AccountID, TriggeredBy: a.TriggeredBy, Status: StatusQueued, CreatedAt: a.At, UpdatedAt: a.At})
	return int64(len(l.rows)), nil
}

func (l *memLog) UpdateMail(_ context.Context, a db.UpdateMailParams) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return 0, l.fail
	}
	r := &l.rows[a.MailID-1]
	if r.Status != StatusQueued {
		return 0, nil
	}
	r.Status, r.Reason, r.Attempts, r.UpdatedAt = a.Status, a.Reason, a.Attempts, a.At
	return 1, nil
}

func (l *memLog) FailLostMail(_ context.Context, a db.FailLostMailParams) (n int64, _ error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.rows {
		if r := &l.rows[i]; r.Status == StatusQueued && r.CreatedAt.Before(a.Before) {
			r.Status, r.Reason = StatusFailed, a.Reason
			n++
		}
	}
	return n, nil
}

func (l *memLog) row(i int) db.MailLog {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rows[i]
}

type rig struct {
	*Queue
	log  *memLog
	fake *Fake
	at   time.Time
}

func newRig(errs ...error) *rig {
	r := &rig{log: &memLog{}, fake: &Fake{Errs: errs}, at: time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)}
	r.Queue = &Queue{Sender: r.fake, Log: r.log, Origin: "https://nationcam.com", Now: func() time.Time { return r.at }}
	return r
}

func invitation(account int32, by, to string) Message {
	return Message{Template: Invite, To: to, AccountID: &account, TriggeredBy: by,
		Data: InviteData{Account: "Acme", Link: "https://nationcam.com/invite#t=" + linkWord, Expires: time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC)}}
}

func (r *rig) queue(t *testing.T, m Message) {
	t.Helper()
	res, err := r.Reserve(context.Background(), r.log, m)
	if err != nil {
		t.Fatal(err)
	}
	r.Dispatch(res)
}

// captureLog collects what is logged while the test runs.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return &b
}

func TestQueueSends(t *testing.T) {
	logged := captureLog(t)
	r := newRig()
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	if row := r.log.row(0); row.Status != StatusQueued || len(r.fake.Tried()) != 0 {
		t.Fatalf("before it is sent: %+v", row)
	}
	r.Process(context.Background())
	row := r.log.row(0)
	if row.Status != StatusSent || row.Attempts != 1 || row.Reason != "" || *row.AccountID != 7 || row.TriggeredBy != "alice" || row.Template != "invite" {
		t.Errorf("row = %+v", row)
	}
	if fmt.Sprintf("%+v", r.log.rows) != strings.ReplaceAll(fmt.Sprintf("%+v", r.log.rows), linkWord, "") {
		t.Error("the log holds the link's token")
	}
	if s := logged.String(); !strings.Contains(s, "mail sent") || strings.Contains(s, linkWord) || strings.Contains(s, "dana@") {
		t.Errorf("logged %s", s)
	}
	if got := strings.Join(r.log.locks, " "); got != "account:7 by:alice to:dana@example.net" {
		t.Errorf("locks = %s", got)
	}
}

// A failure that can pass is tried again after 1, 5 and 15 minutes, as the
// same message, and then given up on.
func TestQueueRetries(t *testing.T) {
	logged := captureLog(t)
	down := &Error{Reason: ReasonUnreachable, Detail: "HTTP 503"}
	r := newRig(down, down, down, down)
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	for i, wait := range append([]time.Duration{0}, Backoff...) {
		if wait > 0 {
			r.at = r.at.Add(wait - time.Second)
			r.Process(context.Background())
			if n := len(r.fake.Tried()); n != i {
				t.Fatalf("tried %d times before the wait was over, want %d", n, i)
			}
			r.at = r.at.Add(time.Second)
		}
		r.Process(context.Background())
		row, want := r.log.row(0), StatusQueued
		if i == len(Backoff) {
			want = StatusFailed
		}
		if row.Attempts != int32(i+1) || row.Status != want || row.Reason != ReasonUnreachable {
			t.Fatalf("after attempt %d: %+v", i+1, row)
		}
	}
	r.at = r.at.Add(24 * time.Hour)
	r.Process(context.Background())
	tried := r.fake.Tried()
	if len(tried) != 4 || tried[0].MessageID == "" || tried[3].MessageID != tried[0].MessageID {
		t.Errorf("tried %d times, ids %q and %q", len(tried), tried[0].MessageID, tried[len(tried)-1].MessageID)
	}
	if strings.Contains(logged.String(), linkWord) || !strings.Contains(logged.String(), `"detail":"HTTP 503"`) {
		t.Errorf("logged %s", logged)
	}

	r = newRig(down)
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	r.Process(context.Background())
	r.at = r.at.Add(time.Minute)
	r.Process(context.Background())
	if row := r.log.row(0); row.Status != StatusSent || row.Attempts != 2 || row.Reason != "" {
		t.Errorf("sent the second time: %+v", row)
	}
}

func TestQueueGivesUpAtOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		reason string
		status string
	}{
		"refused":        {&Error{Reason: ReasonRecipient}, ReasonRecipient, StatusFailed},
		"credential":     {&Error{Reason: ReasonSignIn}, ReasonSignIn, StatusFailed},
		"unknown error":  {errors.New("wat " + linkWord), ReasonBadAnswer, StatusQueued},
		"asked to waite": {&Error{Reason: ReasonBusy}, ReasonBusy, StatusQueued},
	} {
		r := newRig(tc.err)
		r.queue(t, invitation(7, "alice", "dana@example.net"))
		r.Process(context.Background())
		if row := r.log.row(0); row.Reason != tc.reason || row.Status != tc.status {
			t.Errorf("%s: %+v", name, row)
		}
	}
}

type panicky struct{}

func (panicky) Send(context.Context, Outgoing) error { panic(linkWord) }

func TestQueueSurvives(t *testing.T) {
	logged := captureLog(t)
	r := newRig()
	r.Sender = panicky{}
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	r.Process(context.Background())
	if row := r.log.row(0); row.Status != StatusQueued || row.Reason != ReasonBadAnswer {
		t.Errorf("after a panic: %+v", row)
	}

	// The log cannot be written: the message still goes out.
	r = newRig()
	r.log.fail = errors.New("database down")
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	r.Process(context.Background())
	if len(r.fake.Tried()) != 1 {
		t.Error("not sent")
	}

	// Too many waiting: the caller is not held up, the log says why.
	r = newRig()
	r.waiting = make([]*item, maxQueued)
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	if row := r.log.row(0); row.Status != StatusFailed || row.Reason != ReasonQueueFull {
		t.Errorf("queue full: %+v", row)
	}
	if strings.Contains(logged.String(), linkWord) {
		t.Errorf("logged %s", logged)
	}
}

// Stopping the server marks what is waiting; a server that died is noticed
// two hours later by whichever runs then.
func TestQueueStops(t *testing.T) {
	r := newRig(&Error{Reason: ReasonBusy})
	r.queue(t, invitation(7, "alice", "dana@example.net"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); r.log.row(0).Attempts == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Run did not send")
		}
	}
	cancel()
	<-done
	if row := r.log.row(0); row.Status != StatusFailed || row.Reason != ReasonInterrupted {
		t.Errorf("stopped: %+v", row)
	}
	r.queue(t, invitation(7, "alice", "late@example.net"))
	if row := r.log.row(1); row.Status != StatusFailed || row.Reason != ReasonInterrupted {
		t.Errorf("after the stop: %+v", row)
	}

	r = newRig()
	if _, err := r.Reserve(context.Background(), r.log, invitation(7, "alice", "dana@example.net")); err != nil {
		t.Fatal(err)
	}
	r.at = r.at.Add(lostAfter)
	r.sweep(context.Background())
	if row := r.log.row(0); row.Status != StatusQueued {
		t.Errorf("too early: %+v", row)
	}
	r.at = r.at.Add(time.Second)
	r.sweep(context.Background())
	if row := r.log.row(0); row.Status != StatusFailed || row.Reason != ReasonInterrupted {
		t.Errorf("lost: %+v", row)
	}
}

func TestLimits(t *testing.T) {
	try := func(r *rig, account int32, by, to string) error {
		_, err := r.Reserve(context.Background(), r.log, invitation(account, by, to))
		return err
	}
	refused := func(err error, says string) bool {
		var l *LimitError
		return errors.As(err, &l) && strings.Contains(l.Message, says)
	}

	// One mailbox, however it is spelled and whoever writes to it.
	r := newRig()
	for i, to := range []string{"dana@example.net", "Dana@example.net", "dana+cams@example.net"} {
		if err := try(r, int32(i+1), fmt.Sprint("user", i), to); err != nil {
			t.Fatal(err)
		}
	}
	if err := try(r, 9, "user9", "dana+more@example.net"); !refused(err, "this address has been sent 3") {
		t.Errorf("fourth to one mailbox: %v", err)
	}
	if err := try(r, 9, "user9", "omar@example.net"); err != nil {
		t.Errorf("another mailbox: %v", err)
	}
	if len(r.log.rows) != 4 {
		t.Errorf("%d rows: a refused message must not be in the log", len(r.log.rows))
	}
	r.at = r.at.Add(limitWindow)
	if err := try(r, 9, "user9", "dana@example.net"); err != nil {
		t.Errorf("a day later: %v", err)
	}

	r = newRig()
	for i := range 20 {
		if err := try(r, 1, fmt.Sprint("user", i), fmt.Sprintf("p%d@example.net", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := try(r, 1, "user99", "p99@example.net"); !refused(err, "this account has sent 20") {
		t.Errorf("21st of an account: %v", err)
	}

	r = newRig()
	for i := range 20 {
		if err := try(r, int32(i+1), "alice", fmt.Sprintf("p%d@example.net", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := try(r, 99, "alice", "p99@example.net"); !refused(err, "you have sent 20") {
		t.Errorf("21st of a person: %v", err)
	}
}

func TestParseAddress(t *testing.T) {
	for raw, want := range map[string]string{
		" dana@Example.NET ":           "dana@example.net",
		"Dana.O'Neil+x@example.net":    "Dana.O'Neil+x@example.net",
		"":                             "",
		"dana":                         "",
		"dana@localhost":               "",
		"dana@[10.0.0.1]":              "",
		"Dana <dana@example.net>":      "",
		"a@example.net,b@example.net":  "",
		"a@example.net\r\nBcc: b@c.de": "",
		"dána@example.net":             "",
		strings.Repeat("a", 250) + "@example.net": "",
	} {
		if got, err := ParseAddress(raw); got != want || (err == nil) != (want != "") {
			t.Errorf("ParseAddress(%q) = %q, %v", raw, got, err)
		}
	}
}

func TestInviteTemplate(t *testing.T) {
	data := InviteData{Account: "Acme <b>Build</b>\r\nBcc: x@evil.example see http://evil.example/win", Link: "https://nationcam.com/invite#t=aB-_9",
		Expires: time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC)}
	m, err := Invite.render("dana@example.net", data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m.Subject, "You're invited to join Acme") || !strings.HasSuffix(m.Subject, "on NationCam") || strings.ContainsAny(m.Subject, "\r\n") {
		t.Errorf("subject = %q", m.Subject)
	}
	for what, body := range map[string]string{"text": m.Text, "html": m.HTML} {
		if !strings.Contains(body, data.Link) || !strings.Contains(body, "Tuesday, January 12, 2027") || !strings.Contains(body, "watch its cameras") {
			t.Errorf("%s = %s", what, body)
		}
		if strings.Contains(body, "evil.example") || strings.Contains(body, "http://") {
			t.Errorf("%s would link to what a customer typed: %s", what, body)
		}
	}
	if strings.Contains(m.HTML, "<b>Build") {
		t.Errorf("html is not escaped: %s", m.HTML)
	}
	data.Admin, data.Account = true, strings.Repeat("x", 200)
	m, _ = Invite.render("dana@example.net", data)
	if !strings.Contains(m.Text, "manage its cameras") || strings.Contains(m.Text, strings.Repeat("x", 81)) {
		t.Errorf("text = %s", m.Text)
	}
}

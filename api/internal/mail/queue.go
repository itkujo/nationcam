package mail

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

// Backoff is the wait after each failed attempt; a message is given up on
// when it runs out. Only a failure that can pass is tried again.
var Backoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

const (
	// limitWindow is what a template's Limits are counted over.
	limitWindow = 24 * time.Hour
	// maxQueued is how many messages may wait in memory.
	maxQueued = 1000
	// maxAge is how long one message is tried for, so that a long line
	// behind a dead server ends well before lostAfter.
	maxAge = time.Hour
	// lostAfter is when a message still marked queued belongs to no server.
	lostAfter = 2 * time.Hour

	pollEvery  = 5 * time.Second
	sweepEvery = time.Hour
	// attemptTimeout bounds one attempt, logTimeout one write to the log.
	attemptTimeout = 45 * time.Second
	logTimeout     = 5 * time.Second
)

// Statuses of a message in the log.
const (
	StatusQueued = "queued"
	StatusSent   = "sent" // our mail server accepted it
	StatusFailed = "failed"
)

// LogStore is what the queue writes about a message once it is dispatched.
type LogStore interface {
	UpdateMail(ctx context.Context, arg db.UpdateMailParams) (int64, error)
	FailLostMail(ctx context.Context, arg db.FailLostMailParams) (int64, error)
}

// ReserveStore is what Reserve needs, inside its caller's transaction.
type ReserveStore interface {
	LockMail(ctx context.Context, key string) error
	CountMailSince(ctx context.Context, arg db.CountMailSinceParams) (db.CountMailSinceRow, error)
	InsertMail(ctx context.Context, arg db.InsertMailParams) (int64, error)
}

// Queue sends messages in the background, one at a time. They wait in memory
// and not in the database, because a message can hold a secret that is stored
// nowhere: what a restart cuts off is marked failed ("interrupted") in the
// log, never silently lost. A nil Queue is "mail is not set up".
type Queue struct {
	Sender Sender
	Log    LogStore
	// Origin is the website's origin that links in a message start with.
	Origin string
	Now    func() time.Time // nil means time.Now

	mu      sync.Mutex
	waiting []*item
	stopped bool
	once    sync.Once
	wake    chan struct{}
}

type item struct {
	id       int64
	template string
	out      Outgoing
	made     time.Time
	next     time.Time
	attempts int32
}

// Ready reports whether mail can be sent.
func (q *Queue) Ready() bool { return q != nil && q.Sender != nil }

func (q *Queue) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// Message is what a feature asks to have sent.
type Message struct {
	Template *Template
	To       string // from ParseAddress
	Data     any    // the template's
	// AccountID is the account it is about, if any; TriggeredBy the person or
	// token that set it off, "" for the server itself.
	AccountID   *int32
	TriggeredBy string
}

// Reserved is a message that is written and in the log, and not yet handed to
// the queue.
type Reserved struct {
	id       int64
	template string
	out      Outgoing
}

// LimitError is a message refused because of its template's Limits.
type LimitError struct{ Message string }

func (e *LimitError) Error() string { return e.Message }

// Reserve writes the message, checks the limits and puts it in the log as
// queued. Call it inside the transaction that makes whatever the message is
// about, so there is never one without the other, and Dispatch once that has
// committed. The counting is done under a lock per account, person and
// recipient held to the end of the transaction, so calls made in parallel
// cannot all pass.
func (q *Queue) Reserve(ctx context.Context, s ReserveStore, m Message) (*Reserved, error) {
	out, err := m.Template.render(m.To, m.Data)
	if err != nil {
		return nil, err
	}
	if out.MessageID, err = q.messageID(); err != nil {
		return nil, err
	}

	now, key, limits := q.now(), recipientKey(m.To), m.Template.Limits
	// Always in this order, so two callers cannot each hold what the other
	// waits for.
	var locks []string
	if m.AccountID != nil {
		locks = append(locks, fmt.Sprintf("account:%d", *m.AccountID))
	}
	if m.TriggeredBy != "" {
		locks = append(locks, "by:"+m.TriggeredBy)
	}
	for _, k := range append(locks, "to:"+key) {
		if err := s.LockMail(ctx, k); err != nil {
			return nil, err
		}
	}
	n, err := s.CountMailSince(ctx, db.CountMailSinceParams{AccountID: m.AccountID, Template: m.Template.Name,
		Since: now.Add(-limitWindow), TriggeredBy: m.TriggeredBy, RecipientKey: key})
	if err != nil {
		return nil, err
	}
	over := func(who string, limit int32) error {
		return &LimitError{fmt.Sprintf("%s %d %s emails in 24 hours, the most allowed; try again later", who, limit, m.Template.Name)}
	}
	switch {
	case limits.PerAccount > 0 && m.AccountID != nil && n.ByAccount >= limits.PerAccount:
		return nil, over("this account has sent", limits.PerAccount)
	case limits.PerActor > 0 && m.TriggeredBy != "" && n.ByActor >= limits.PerActor:
		return nil, over("you have sent", limits.PerActor)
	case limits.PerRecipient > 0 && n.ByRecipient >= limits.PerRecipient:
		return nil, over("this address has been sent", limits.PerRecipient)
	}
	id, err := s.InsertMail(ctx, db.InsertMailParams{Template: m.Template.Name, Recipient: m.To, RecipientKey: key,
		AccountID: m.AccountID, TriggeredBy: m.TriggeredBy, At: now})
	if err != nil {
		return nil, err
	}
	return &Reserved{id: id, template: m.Template.Name, out: out}, nil
}

// messageID makes a Message-ID at the website's host.
func (q *Queue) messageID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	host := "nationcam.com"
	if u, err := url.Parse(q.Origin); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	return hex.EncodeToString(b[:]) + "@" + host, nil
}

// Dispatch hands a reserved message to the queue. It never waits for the mail
// server and never fails its caller.
func (q *Queue) Dispatch(r *Reserved) {
	now := q.now()
	it := &item{id: r.id, template: r.template, out: r.out, made: now, next: now}
	q.mu.Lock()
	stopped, full := q.stopped, len(q.waiting) >= maxQueued
	if !stopped && !full {
		q.waiting = append(q.waiting, it)
	}
	q.mu.Unlock()
	switch {
	case stopped:
		q.finish(it, StatusFailed, &Error{Reason: ReasonInterrupted})
	case full:
		q.finish(it, StatusFailed, &Error{Reason: ReasonQueueFull})
	default:
		select {
		case q.waker() <- struct{}{}:
		default:
		}
	}
}

func (q *Queue) waker() chan struct{} {
	q.once.Do(func() { q.wake = make(chan struct{}, 1) })
	return q.wake
}

// Run sends until ctx is done, then marks what is left as interrupted.
func (q *Queue) Run(ctx context.Context) {
	poll, sweep := time.NewTicker(pollEvery), time.NewTicker(sweepEvery)
	defer poll.Stop()
	defer sweep.Stop()
	q.sweep(ctx)
	for {
		select {
		case <-ctx.Done():
			q.stop()
			return
		case <-sweep.C:
			q.sweep(ctx)
		case <-poll.C:
			q.Process(ctx)
		case <-q.waker():
			q.Process(ctx)
		}
	}
}

// sweep marks what a server that died left behind as failed.
func (q *Queue) sweep(ctx context.Context) {
	now := q.now()
	n, err := q.Log.FailLostMail(ctx, db.FailLostMailParams{Reason: ReasonInterrupted, At: now, Before: now.Add(-lostAfter)})
	switch {
	case err != nil && ctx.Err() == nil:
		slog.Warn("mail: could not look for messages a stopped server left", "error", err)
	case n > 0:
		slog.Warn("mail: messages a stopped server left are marked failed", "count", n)
	}
}

func (q *Queue) stop() {
	q.mu.Lock()
	left := q.waiting
	q.waiting, q.stopped = nil, true
	q.mu.Unlock()
	for _, it := range left {
		q.finish(it, StatusFailed, &Error{Reason: ReasonInterrupted})
	}
}

// takeDue removes and returns the next message whose time has come.
func (q *Queue) takeDue() *item {
	now := q.now()
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, it := range q.waiting {
		if !it.next.After(now) {
			q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
			return it
		}
	}
	return nil
}

// Process attempts every message that is due.
func (q *Queue) Process(ctx context.Context) {
	for ctx.Err() == nil {
		it := q.takeDue()
		if it == nil {
			return
		}
		q.attempt(ctx, it)
	}
}

func (q *Queue) attempt(ctx context.Context, it *item) {
	err := q.send(ctx, it.out)
	it.attempts++
	if err == nil {
		q.finish(it, StatusSent, nil)
		return
	}
	e, now := asError(err), q.now()
	switch {
	case ctx.Err() != nil:
		q.finish(it, StatusFailed, &Error{Reason: ReasonInterrupted})
	case !e.Temporary() || int(it.attempts) > len(Backoff) || now.Sub(it.made) > maxAge:
		q.finish(it, StatusFailed, e)
	default:
		it.next = now.Add(Backoff[it.attempts-1])
		q.finish(it, StatusQueued, e)
		q.mu.Lock()
		q.waiting = append(q.waiting, it)
		q.mu.Unlock()
	}
}

// send makes one bounded attempt. A panic is a failed attempt: a message must
// not take the API down with it.
func (q *Queue) send(ctx context.Context, m Outgoing) (err error) {
	defer func() {
		if recover() != nil {
			err = &Error{Reason: ReasonBadAnswer, Detail: "panic"}
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	return q.Sender.Send(ctx, m)
}

// finish records how an attempt went, in the log and in one line. The line
// names the message by its id: no address, no content.
func (q *Queue) finish(it *item, status string, e *Error) {
	args := []any{"mail_id", it.id, "template", it.template, "attempts", it.attempts}
	reason := ""
	if e != nil {
		reason = e.Reason
		args = append(args, "reason", e.Reason, "detail", e.Detail)
	}
	// Its own time limit, not the caller's: how it ended is recorded although
	// the server is stopping.
	ctx, cancel := context.WithTimeout(context.Background(), logTimeout)
	defer cancel()
	if _, err := q.Log.UpdateMail(ctx, db.UpdateMailParams{MailID: it.id, Status: status, Reason: reason, Attempts: it.attempts, At: q.now()}); err != nil {
		slog.Warn("mail: could not record how a message went", "mail_id", it.id, "status", status, "error", err)
	}
	switch status {
	case StatusSent:
		slog.Info("mail sent", args...)
	case StatusQueued:
		slog.Warn("mail not sent yet; it is tried again", args...)
	default:
		slog.Warn("mail not sent", args...)
	}
}

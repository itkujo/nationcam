// Package mail sends NationCam's own mail (DAN-593): what a message is, the
// templates it is written from, the queue that sends it in the background and
// the log of what became of it. A Sender delivers one written message; jmap.go
// is the only file that knows how (JMAP, to NationCam's Stalwart server) and
// fake.go stands in for it in tests.
//
// A feature that sends mail adds a template (template.go), calls Queue.Reserve
// inside its transaction and Queue.Dispatch after it. It never touches a
// Sender.
package mail

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"strings"
	"unicode"
)

// Outgoing is a message as it goes to the mail server. It can hold a secret
// (an invitation's link), so it is kept in memory only: never log or store it.
type Outgoing struct {
	To      string
	Subject string
	Text    string
	HTML    string
	// MessageID is the same on every attempt, so a message that was accepted
	// although the answer got lost is one message to a mail program, not two.
	MessageID string
}

// Sender delivers one message to the mail server. An error it returns is an
// *Error.
type Sender interface {
	Send(ctx context.Context, m Outgoing) error
}

// Why a message was not sent: the fixed words the log stores and staff see.
// Nothing else is ever stored, so a reason cannot carry a secret.
const (
	ReasonUnreachable   = "unreachable"       // no answer from the mail server, or a server error
	ReasonBusy          = "busy"              // the mail server asked to be left alone for now
	ReasonBadAnswer     = "bad_answer"        // an answer that is not JMAP
	ReasonSignIn        = "sign_in_refused"   // the credential was refused
	ReasonMisconfigured = "misconfigured"     // the mail account cannot send as MAIL_FROM
	ReasonSender        = "sender_refused"    // the server does not allow this sender
	ReasonRecipient     = "recipient_refused" // the server does not accept the recipient
	ReasonMessage       = "message_refused"   // the server does not accept the message
	ReasonQueueFull     = "queue_full"        // too many messages were waiting
	ReasonInterrupted   = "interrupted"       // the API stopped before it was sent
)

// Error is a message that was not sent. Detail is for the log line only: a
// status or an error's name, never an answer's text, an address or a secret.
type Error struct {
	Reason string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return "mail: " + e.Reason
	}
	return "mail: " + e.Reason + " (" + e.Detail + ")"
}

// Temporary reports whether trying again later can help.
func (e *Error) Temporary() bool {
	return e.Reason == ReasonUnreachable || e.Reason == ReasonBusy || e.Reason == ReasonBadAnswer
}

// asError is err as an *Error. Anything else a Sender let through is an
// answer nobody understood, and its text is not kept.
func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Reason: ReasonBadAnswer}
}

// ErrBadAddress is an address mail cannot be sent to.
var ErrBadAddress = errors.New("is not an email address")

// maxAddress is the longest an address may be (RFC 5321).
const maxAddress = 254

// ParseAddress tidies a typed address: one plain address at a named domain,
// with nothing around it.
func ParseAddress(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	odd := func(r rune) bool { return r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r) }
	if len(s) > maxAddress || strings.ContainsFunc(s, odd) {
		return "", ErrBadAddress
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return "", ErrBadAddress
	}
	at := strings.LastIndexByte(s, '@')
	domain := s[at+1:]
	if at < 1 || !strings.Contains(domain, ".") || strings.ContainsAny(domain, "[]") {
		return "", ErrBadAddress
	}
	return s[:at] + "@" + strings.ToLower(domain), nil
}

// recipientKey is an address as the per-recipient limit counts it: lower case
// and without a "+tag", so one mailbox is one mailbox however it is spelled.
func recipientKey(address string) string {
	s := strings.ToLower(address)
	at := strings.LastIndexByte(s, '@')
	if at < 0 {
		return s
	}
	local, _, _ := strings.Cut(s[:at], "+")
	if local == "" {
		return s
	}
	return local + s[at:]
}

// secureURL parses an address of ours from the settings: https, or http on
// this machine only, with no user name or password in it. Its errors never
// quote the value.
func secureURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("is not a web address")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	switch {
	case u.Host == "":
		return nil, errors.New("must be a web address that names a host")
	case u.User != nil:
		return nil, errors.New("must not contain a user name or password")
	case u.Scheme != "https" && !(u.Scheme == "http" && local):
		return nil, errors.New("must start with https://")
	case u.RawQuery != "" || u.Fragment != "":
		return nil, errors.New("must not have anything after the path")
	}
	return u, nil
}

// ParseOrigin checks the website's origin that links in mail start with.
func ParseOrigin(raw string) (string, error) {
	u, err := secureURL(raw)
	if err != nil {
		return "", err
	}
	if strings.Trim(u.Path, "/") != "" {
		return "", errors.New("must not have a path")
	}
	return u.Scheme + "://" + u.Host, nil
}

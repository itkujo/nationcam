package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sending over JMAP: RFC 8620 (the protocol) and RFC 8621 (mail). One message
// is one request holding two calls: Email/set makes it, EmailSubmission/set
// sends it and, once it is accepted, has the server destroy its copy, since a
// message can hold a link that lets someone in. The session, the identity to
// send as and the mailbox a message is made in are read first and kept.
const (
	capCore       = "urn:ietf:params:jmap:core"
	capMail       = "urn:ietf:params:jmap:mail"
	capSubmission = "urn:ietf:params:jmap:submission"

	jmapTimeout = 15 * time.Second
	jmapMaxBody = 4 << 20
	// jmapKeep is how long what was read about the mail account is used
	// before it is read again. Any failure drops it at once.
	jmapKeep = time.Hour
	// jmapRedirects bounds the redirects followed, all within the one host
	// (/.well-known/jmap is meant to redirect).
	jmapRedirects = 3
)

// JMAPOptions is the mail account to send from.
type JMAPOptions struct {
	// URL is the mail server's address (MAIL_JMAP_URL), or its session
	// resource's when that is not at /.well-known/jmap. Nothing is ever sent
	// to another host.
	URL string
	// User and Password (Basic), or Token (Bearer), which wins.
	User, Password, Token string
	// From is the sender, "NationCam <hello@example.com>".
	From string
}

// JMAP implements Sender.
type JMAP struct {
	session *url.URL // where the session resource is
	auth    string   // the Authorization header; never logged
	from    mail.Address
	hc      *http.Client
	now     func() time.Time

	mu      sync.Mutex
	account *jmapAccount
	readAt  time.Time
}

// jmapAccount is what sending needs to know about the mail account.
type jmapAccount struct {
	api, id, identity, mailbox string
}

// OptionError names a setting that cannot be used, never its value.
type OptionError struct{ Setting, Problem string }

func (e *OptionError) Error() string { return e.Setting + " " + e.Problem }

// NewJMAP checks the settings and makes no call.
func NewJMAP(o JMAPOptions) (*JMAP, error) {
	u, err := secureURL(o.URL)
	if err != nil {
		return nil, &OptionError{"MAIL_JMAP_URL", err.Error()}
	}
	if strings.Trim(u.Path, "/") == "" {
		u.Path = "/.well-known/jmap"
	}
	from, err := mail.ParseAddress(strings.TrimSpace(o.From))
	if err != nil {
		return nil, &OptionError{"MAIL_FROM", "must be an address, or a name and an address: NationCam <hello@example.com>"}
	}
	if from.Address, err = ParseAddress(from.Address); err != nil {
		return nil, &OptionError{"MAIL_FROM", "must hold an ordinary email address"}
	}
	if from.Name == "" {
		from.Name = "NationCam"
	}
	if strings.ContainsAny(o.Token, " \t\r\n") {
		return nil, &OptionError{"MAIL_JMAP_TOKEN", "must not contain spaces or line breaks"}
	}
	j := &JMAP{session: u, from: *from, now: time.Now, auth: "Bearer " + o.Token}
	if o.Token == "" {
		r := http.Request{Header: http.Header{}}
		r.SetBasicAuth(o.User, o.Password)
		j.auth = r.Header.Get("Authorization")
	}
	j.hc = &http.Client{
		Timeout: jmapTimeout,
		// The credential goes to the configured host and nowhere else, so a
		// redirect that leaves it is not followed.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > jmapRedirects || req.URL.Host != u.Host || req.URL.Scheme != u.Scheme {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return j, nil
}

// errorName is an error's name as JMAP writes one: only something that looks
// like one gets into an Error.
var errorName = regexp.MustCompile(`^[A-Za-z]{1,40}$`)

func named(reason, typ string) *Error {
	typ = strings.TrimPrefix(typ, "urn:ietf:params:jmap:error:")
	if !errorName.MatchString(typ) {
		typ = "unnamed error"
	}
	return &Error{Reason: reason, Detail: typ}
}

// call makes one HTTP request and reads its JSON answer into out.
func (j *JMAP) call(ctx context.Context, method, address string, body []byte, out any) *Error {
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return &Error{Reason: ReasonMisconfigured, Detail: "address"}
	}
	req.Header.Set("Authorization", j.auth)
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := j.hc.Do(req)
	if err != nil {
		return &Error{Reason: ReasonUnreachable, Detail: transportWord(err)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, jmapMaxBody))
	if err != nil {
		return &Error{Reason: ReasonUnreachable, Detail: transportWord(err)}
	}
	status := "HTTP " + strconv.Itoa(resp.StatusCode)
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &Error{Reason: ReasonSignIn, Detail: status}
	case resp.StatusCode == http.StatusTooManyRequests:
		return &Error{Reason: ReasonBusy, Detail: status}
	case resp.StatusCode >= 500:
		return &Error{Reason: ReasonUnreachable, Detail: status}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return &Error{Reason: ReasonMisconfigured, Detail: "redirect not followed"}
	default:
		// A request-level error (RFC 8620, 3.6.1) says which it is.
		var p struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &p)
		switch p.Type {
		case "":
			return &Error{Reason: ReasonBadAnswer, Detail: status}
		case "urn:ietf:params:jmap:error:limit":
			return named(ReasonBusy, p.Type)
		}
		return named(ReasonMessage, p.Type)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Error{Reason: ReasonBadAnswer, Detail: "not JSON"}
	}
	return nil
}

// transportWord says what kind of failure it was without quoting the error,
// which names the address asked.
func transportWord(err error) string {
	var ne net.Error
	var dns *net.DNSError
	switch {
	case errors.Is(err, context.Canceled):
		return "stopped"
	case errors.As(err, &dns):
		return "name lookup failed"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	}
	return "connection failed"
}

// jmapCall is one method call: [name, arguments, call id].
type jmapCall struct {
	Name string
	Args any
	ID   string
}

func (c jmapCall) MarshalJSON() ([]byte, error) { return json.Marshal([]any{c.Name, c.Args, c.ID}) }

// jmapAnswer is one method response, the same three things.
type jmapAnswer struct {
	Name string
	Args json.RawMessage
	ID   string
}

func (a *jmapAnswer) UnmarshalJSON(b []byte) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	if len(parts) != 3 {
		return errors.New("not a method response")
	}
	a.Args = parts[1]
	return errors.Join(json.Unmarshal(parts[0], &a.Name), json.Unmarshal(parts[2], &a.ID))
}

// post makes the method calls in one request.
func (j *JMAP) post(ctx context.Context, api string, calls ...jmapCall) ([]jmapAnswer, *Error) {
	body, err := json.Marshal(map[string]any{"using": []string{capCore, capMail, capSubmission}, "methodCalls": calls})
	if err != nil {
		return nil, &Error{Reason: ReasonMessage, Detail: "encoding"}
	}
	var out struct {
		Answers []jmapAnswer `json:"methodResponses"`
	}
	if e := j.call(ctx, http.MethodPost, api, body, &out); e != nil {
		return nil, e
	}
	return out.Answers, nil
}

// answerTo reads the answer to one call into out. A method-level error
// (RFC 8620, 3.6.2) becomes an *Error.
func answerTo(answers []jmapAnswer, name, id string, out any) *Error {
	for _, a := range answers {
		if a.ID != id {
			continue
		}
		if a.Name == "error" {
			var e struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(a.Args, &e)
			switch e.Type {
			case "serverUnavailable", "serverFail", "serverPartialFail":
				return named(ReasonUnreachable, e.Type)
			case "forbidden", "accountNotFound", "accountNotSupportedByMethod", "accountReadOnly", "unknownMethod":
				return named(ReasonMisconfigured, e.Type)
			}
			return named(ReasonMessage, e.Type)
		}
		if a.Name != name {
			continue
		}
		if json.Unmarshal(a.Args, out) != nil {
			break
		}
		return nil
	}
	return &Error{Reason: ReasonBadAnswer, Detail: "no answer to " + name}
}

// read finds out where and as whom to send: the session, then the account's
// identities and mailboxes.
func (j *JMAP) read(ctx context.Context) (*jmapAccount, *Error) {
	var s struct {
		API     string            `json:"apiUrl"`
		Primary map[string]string `json:"primaryAccounts"`
	}
	if e := j.call(ctx, http.MethodGet, j.session.String(), nil, &s); e != nil {
		return nil, e
	}
	api, err := j.session.Parse(s.API)
	if err != nil || s.API == "" {
		return nil, &Error{Reason: ReasonBadAnswer, Detail: "no apiUrl"}
	}
	// The server names its API by its public address, which can differ from
	// the one configured (an internal name). Only the path is taken from it:
	// the credential and the mail go to the configured host.
	api.Scheme, api.Host, api.User = j.session.Scheme, j.session.Host, nil
	a := &jmapAccount{api: api.String(), id: s.Primary[capSubmission]}
	if a.id == "" || s.Primary[capMail] != a.id {
		return nil, &Error{Reason: ReasonMisconfigured, Detail: "the account cannot send mail"}
	}

	answers, e := j.post(ctx, a.api,
		jmapCall{"Identity/get", map[string]any{"accountId": a.id, "ids": nil}, "i"},
		jmapCall{"Mailbox/get", map[string]any{"accountId": a.id, "ids": nil, "properties": []string{"id", "role"}}, "m"})
	if e != nil {
		return nil, e
	}
	var identities struct {
		List []struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"list"`
	}
	if e := answerTo(answers, "Identity/get", "i", &identities); e != nil {
		return nil, e
	}
	// "*@example.com" is an identity for the whole domain (RFC 8621, 6); one
	// for the address itself is better.
	anyone := "*" + j.from.Address[strings.LastIndexByte(j.from.Address, '@'):]
	for _, i := range identities.List {
		if strings.EqualFold(i.Email, j.from.Address) {
			a.identity = i.ID
			break
		}
		if strings.EqualFold(i.Email, anyone) {
			a.identity = i.ID
		}
	}
	if a.identity == "" {
		return nil, &Error{Reason: ReasonMisconfigured, Detail: "the account has no identity for MAIL_FROM"}
	}
	var mailboxes struct {
		List []struct {
			ID   string  `json:"id"`
			Role *string `json:"role"`
		} `json:"list"`
	}
	if e := answerTo(answers, "Mailbox/get", "m", &mailboxes); e != nil {
		return nil, e
	}
	// A message has to be in a mailbox while it exists: the drafts if there
	// are any, else whichever there is.
	for _, m := range mailboxes.List {
		if a.mailbox == "" || (m.Role != nil && *m.Role == "drafts") {
			a.mailbox = m.ID
		}
	}
	if a.mailbox == "" {
		return nil, &Error{Reason: ReasonMisconfigured, Detail: "the account has no mailbox"}
	}
	return a, nil
}

// setAnswer is the answer to a /set call.
type setAnswer struct {
	Created map[string]struct {
		ID string `json:"id"`
	} `json:"created"`
	NotCreated map[string]struct {
		Type string `json:"type"`
	} `json:"notCreated"`
}

// made is the id of the object created under a creation id, or why there is
// none (a SetError: RFC 8620, 5.3 and RFC 8621, 7.5).
func (s setAnswer) made(creation string) (string, *Error) {
	if c, ok := s.Created[creation]; ok && c.ID != "" {
		return c.ID, nil
	}
	refused, ok := s.NotCreated[creation]
	if !ok {
		return "", &Error{Reason: ReasonBadAnswer, Detail: "neither created nor refused"}
	}
	switch refused.Type {
	case "rateLimit", "overQuota":
		// Stalwart also answers overQuota for too many kept submissions,
		// which it clears by itself.
		return "", named(ReasonBusy, refused.Type)
	case "forbiddenFrom", "forbiddenMailFrom", "forbiddenToSend":
		return "", named(ReasonSender, refused.Type)
	case "invalidRecipients", "noRecipients", "tooManyRecipients":
		return "", named(ReasonRecipient, refused.Type)
	case "forbidden":
		return "", named(ReasonMisconfigured, refused.Type)
	}
	return "", named(ReasonMessage, refused.Type)
}

// Send makes one attempt.
func (j *JMAP) Send(ctx context.Context, m Outgoing) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.send(ctx, m); err != nil {
		j.account = nil // read it again: it may be what was wrong
		return err
	}
	return nil
}

func (j *JMAP) send(ctx context.Context, m Outgoing) *Error {
	if j.account == nil || j.now().Sub(j.readAt) > jmapKeep {
		a, e := j.read(ctx)
		if e != nil {
			return e
		}
		j.account, j.readAt = a, j.now()
	}
	a := j.account

	email := map[string]any{
		"mailboxIds": map[string]bool{a.mailbox: true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]string{{"name": j.from.Name, "email": j.from.Address}},
		"to":         []map[string]string{{"email": m.To}},
		"subject":    m.Subject,
		"textBody":   []map[string]string{{"partId": "text", "type": "text/plain"}},
		"htmlBody":   []map[string]string{{"partId": "html", "type": "text/html"}},
		"bodyValues": map[string]any{"text": map[string]string{"value": m.Text}, "html": map[string]string{"value": m.HTML}},
		// RFC 3834: a machine wrote this, so no out-of-office answer.
		"header:Auto-Submitted:asText": "auto-generated",
	}
	if m.MessageID != "" {
		email["messageId"] = []string{m.MessageID}
	}
	answers, e := j.post(ctx, a.api,
		jmapCall{"Email/set", map[string]any{"accountId": a.id, "create": map[string]any{"mail": email}}, "e"},
		jmapCall{"EmailSubmission/set", map[string]any{
			"accountId":             a.id,
			"create":                map[string]any{"send": map[string]string{"identityId": a.identity, "emailId": "#mail"}},
			"onSuccessDestroyEmail": []string{"#send"},
		}, "s"})
	if e != nil {
		return e
	}
	var written, submitted setAnswer
	if e := answerTo(answers, "Email/set", "e", &written); e != nil {
		return e
	}
	id, e := written.made("mail")
	if e != nil {
		return e
	}
	if e = answerTo(answers, "EmailSubmission/set", "s", &submitted); e == nil {
		_, e = submitted.made("send")
	}
	if e != nil {
		// Not sent, so the server still has the message: take it away.
		_, _ = j.post(ctx, a.api, jmapCall{"Email/set", map[string]any{"accountId": a.id, "destroy": []string{id}}, "d"})
		return e
	}
	return nil
}

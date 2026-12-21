package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// server is a JMAP server as RFC 8620 and RFC 8621 describe one, with the
// answers a test replaces.
type server struct {
	*httptest.Server
	session  string // the session resource; "" for the usual one
	read     string // the answer to Identity/get and Mailbox/get
	set      string // the answer to Email/set and EmailSubmission/set
	status   int    // the API's status; 0 is 200
	headers  []http.Header
	requests []map[string]any // the API requests' bodies
	paths    []string
}

const (
	sessionDoc = `{"capabilities":{"urn:ietf:params:jmap:core":{},"urn:ietf:params:jmap:mail":{},"urn:ietf:params:jmap:submission":{}},
		"accounts":{"c":{"name":"mail","isPersonal":true}},
		"primaryAccounts":{"urn:ietf:params:jmap:mail":"c","urn:ietf:params:jmap:submission":"c"},
		"username":"mail","apiUrl":"https://public.example/jmap/","state":"s1"}`
	readDoc = `{"sessionState":"s1","methodResponses":[
		["Identity/get",{"accountId":"c","state":"1","list":[{"id":"i1","name":"Other","email":"other@example.com"},{"id":"i2","name":"NationCam","email":"Hello@example.com"}],"notFound":[]},"i"],
		["Mailbox/get",{"accountId":"c","state":"1","list":[{"id":"a","role":"inbox"},{"id":"d","role":"drafts"},{"id":"x","role":null}],"notFound":[]},"m"]]}`
	sentDoc = `{"sessionState":"s1","methodResponses":[
		["Email/set",{"accountId":"c","newState":"2","created":{"mail":{"id":"e1","blobId":"b1","threadId":"t1","size":900}}},"e"],
		["EmailSubmission/set",{"accountId":"c","newState":"2","created":{"send":{"id":"s1"}}},"s"],
		["Email/set",{"accountId":"c","newState":"3","destroyed":["e1"]},"s"]]}`
	secretWord = "s3cret-app-password"
	linkWord   = "tok-in-the-link"
)

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{session: sessionDoc, read: readDoc, set: sentDoc}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		s.headers = append(s.headers, r.Header.Clone())
		switch r.URL.Path {
		case "/.well-known/jmap": // Stalwart redirects to its own path
			http.Redirect(w, r, "/jmap/session", http.StatusTemporaryRedirect)
		case "/jmap/session":
			fmt.Fprint(w, s.session)
		case "/jmap/":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("request is not JSON: %v", err)
			}
			s.requests = append(s.requests, body)
			if s.status != 0 {
				w.WriteHeader(s.status)
			}
			if strings.Contains(string(raw), "Identity/get") {
				fmt.Fprint(w, s.read)
			} else {
				fmt.Fprint(w, s.set)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func client(t *testing.T, url string) *JMAP {
	t.Helper()
	j, err := NewJMAP(JMAPOptions{URL: url, User: "mail", Password: secretWord, From: "NationCam <hello@example.com>"})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

var letter = Outgoing{To: "dana@example.net", Subject: "Hi", Text: "go to " + linkWord, HTML: "<p>" + linkWord + "</p>", MessageID: "abc@nationcam.com"}

func TestJMAPSends(t *testing.T) {
	s := newServer(t)
	j := client(t, s.URL)
	if err := j.Send(context.Background(), letter); err != nil {
		t.Fatal(err)
	}
	// The session, then who and where, then the message. The API is asked at
	// the configured host although the session names another one.
	if got := strings.Join(s.paths, ", "); got != "GET /.well-known/jmap, GET /jmap/session, POST /jmap/, POST /jmap/" {
		t.Fatalf("calls = %s", got)
	}
	for i, h := range s.headers {
		r := http.Request{Header: h}
		if u, p, ok := r.BasicAuth(); !ok || u != "mail" || p != secretWord {
			t.Errorf("call %d is not signed in", i)
		}
	}
	raw, _ := json.Marshal(s.requests[1])
	var req struct {
		Using []string            `json:"using"`
		Calls [][]json.RawMessage `json:"methodCalls"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || len(req.Using) != 3 || len(req.Calls) != 2 {
		t.Fatalf("request = %s", raw)
	}
	var email struct {
		AccountID string                    `json:"accountId"`
		Create    map[string]map[string]any `json:"create"`
	}
	if err := json.Unmarshal(req.Calls[0][1], &email); err != nil {
		t.Fatal(err)
	}
	m, _ := json.Marshal(email.Create["mail"])
	want := `{"bodyValues":{"html":{"value":"\u003cp\u003etok-in-the-link\u003c/p\u003e"},"text":{"value":"go to tok-in-the-link"}},` +
		`"from":[{"email":"hello@example.com","name":"NationCam"}],"header:Auto-Submitted:asText":"auto-generated",` +
		`"htmlBody":[{"partId":"html","type":"text/html"}],"keywords":{"$draft":true,"$seen":true},"mailboxIds":{"d":true},` +
		`"messageId":["abc@nationcam.com"],"subject":"Hi","textBody":[{"partId":"text","type":"text/plain"}],"to":[{"email":"dana@example.net"}]}`
	if string(m) != want || email.AccountID != "c" {
		t.Errorf("email = %s\nwant    %s", m, want)
	}
	if got := string(req.Calls[1][1]); got != `{"accountId":"c","create":{"send":{"emailId":"#mail","identityId":"i2"}},"onSuccessDestroyEmail":["#send"]}` {
		t.Errorf("submission = %s", got)
	}

	// The next one reuses what was read; an hour later it is read again.
	if err := j.Send(context.Background(), letter); err != nil || len(s.requests) != 3 {
		t.Fatalf("second: %v, %d requests", err, len(s.requests))
	}
	j.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if err := j.Send(context.Background(), letter); err != nil || len(s.requests) != 5 {
		t.Fatalf("later: %v, %d requests", err, len(s.requests))
	}
}

func TestJMAPToken(t *testing.T) {
	s := newServer(t)
	j, err := NewJMAP(JMAPOptions{URL: s.URL + "/jmap/session", Token: "API_abc", User: "ignored", From: "hello@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Send(context.Background(), letter); err != nil {
		t.Fatal(err)
	}
	if got := s.headers[0].Get("Authorization"); got != "Bearer API_abc" || s.paths[0] != "GET /jmap/session" {
		t.Errorf("signed in with %q at %s", got, s.paths[0])
	}
}

// Each way it can go wrong: the fixed word, whether it is tried again, and no
// secret in the error.
func TestJMAPFailures(t *testing.T) {
	notMade := func(typ string) string {
		return `{"methodResponses":[["Email/set",{"notCreated":{"mail":{"type":"` + typ + `","description":"` + linkWord + `"}}},"e"],
			["EmailSubmission/set",{"notCreated":{"send":{"type":"invalidResultReference"}}},"s"]]}`
	}
	notSent := func(typ string) string {
		return `{"methodResponses":[["Email/set",{"created":{"mail":{"id":"e1"}}},"e"],
			["EmailSubmission/set",{"notCreated":{"send":{"type":"` + typ + `","description":"` + linkWord + `"}}},"s"]]}`
	}
	for name, tc := range map[string]struct {
		change  func(*server)
		reason  string
		detail  string
		again   bool
		cleanup bool // the message was made, so it is destroyed
	}{
		"credential refused": {func(s *server) { s.status = 401 }, ReasonSignIn, "HTTP 401", false, false},
		"not permitted":      {func(s *server) { s.status = 403 }, ReasonSignIn, "HTTP 403", false, false},
		"too many calls":     {func(s *server) { s.status = 429 }, ReasonBusy, "HTTP 429", true, false},
		"server down":        {func(s *server) { s.status = 503 }, ReasonUnreachable, "HTTP 503", true, false},
		"not JSON":           {func(s *server) { s.read = "<html>" + linkWord }, ReasonBadAnswer, "not JSON", true, false},
		"no apiUrl":          {func(s *server) { s.session = `{}` }, ReasonBadAnswer, "no apiUrl", true, false},
		"no mail account":    {func(s *server) { s.session = `{"apiUrl":"/jmap/","primaryAccounts":{}}` }, ReasonMisconfigured, "the account cannot send mail", false, false},
		"no identity":        {func(s *server) { s.read = strings.ReplaceAll(readDoc, "Hello@", "nope@") }, ReasonMisconfigured, "the account has no identity for MAIL_FROM", false, false},
		"no mailbox":         {func(s *server) { s.read = readDoc[:strings.Index(readDoc, `"list":[{"id":"a"`)] + `"list":[]},"m"]]}` }, ReasonMisconfigured, "the account has no mailbox", false, false},
		"request limit":      {func(s *server) { s.status = 400; s.read = `{"type":"urn:ietf:params:jmap:error:limit","status":400}` }, ReasonBusy, "limit", true, false},
		"request refused":    {func(s *server) { s.status = 400; s.read = `{"type":"urn:ietf:params:jmap:error:notRequest"}` }, ReasonMessage, "notRequest", false, false},
		"method unavailable": {func(s *server) { s.set = `{"methodResponses":[["error",{"type":"serverUnavailable"},"e"]]}` }, ReasonUnreachable, "serverUnavailable", true, false},
		"method forbidden":   {func(s *server) { s.set = `{"methodResponses":[["error",{"type":"forbidden"},"e"]]}` }, ReasonMisconfigured, "forbidden", false, false},
		"no answer":          {func(s *server) { s.set = `{"methodResponses":[]}` }, ReasonBadAnswer, "no answer to Email/set", true, false},
		"message too large":  {func(s *server) { s.set = notMade("tooLarge") }, ReasonMessage, "tooLarge", false, false},
		"mailbox full":       {func(s *server) { s.set = notMade("overQuota") }, ReasonBusy, "overQuota", true, false},
		"an odd error name":  {func(s *server) { s.set = notMade(linkWord + "!") }, ReasonMessage, "unnamed error", false, false},
		"rate limit":         {func(s *server) { s.set = notSent("rateLimit") }, ReasonBusy, "rateLimit", true, true},
		"sender refused":     {func(s *server) { s.set = notSent("forbiddenFrom") }, ReasonSender, "forbiddenFrom", false, true},
		"recipient refused":  {func(s *server) { s.set = notSent("invalidRecipients") }, ReasonRecipient, "invalidRecipients", false, true},
		"submission rejected": {func(s *server) {
			s.set = `{"methodResponses":[["Email/set",{"created":{"mail":{"id":"e1"}}},"e"],["error",{"type":"unknownMethod"},"s"]]}`
		}, ReasonMisconfigured, "unknownMethod", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			tc.change(s)
			j := client(t, s.URL)
			err := j.Send(context.Background(), letter)
			var e *Error
			if !errors.As(err, &e) || e.Reason != tc.reason || e.Detail != tc.detail || e.Temporary() != tc.again {
				t.Fatalf("got %#v", err)
			}
			for _, secret := range []string{secretWord, linkWord, "dana@", s.URL} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error says %q: %v", secret, err)
				}
			}
			if j.account != nil {
				t.Error("what was read about the account is kept after a failure")
			}
			last, _ := json.Marshal(s.requests)
			if got := strings.Contains(string(last), `"destroy":["e1"]`); got != tc.cleanup {
				t.Errorf("message taken away = %v, want %v", got, tc.cleanup)
			}
		})
	}
}

func TestJMAPGoesNowhereElse(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL+"/jmap/session", http.StatusFound))
	defer s.Close()
	err := client(t, s.URL).Send(context.Background(), letter)
	if e := asError(err); asked || e.Reason != ReasonMisconfigured || e.Detail != "redirect not followed" {
		t.Errorf("other host asked = %v, %v", asked, err)
	}

	s.Close()
	err = client(t, s.URL).Send(context.Background(), letter)
	if e := asError(err); e.Reason != ReasonUnreachable || e.Detail != "connection failed" {
		t.Errorf("nothing listening: %v", err)
	}
}

func TestJMAPSettings(t *testing.T) {
	ok := JMAPOptions{URL: "https://mail.example.com", User: "u", Password: secretWord, From: "NationCam <hello@example.com>"}
	if _, err := NewJMAP(ok); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change  func(*JMAPOptions)
		setting string
	}{
		"plain http":        {func(o *JMAPOptions) { o.URL = "http://mail.example.com" }, "MAIL_JMAP_URL"},
		"password in url":   {func(o *JMAPOptions) { o.URL = "https://u:" + secretWord + "@mail.example.com" }, "MAIL_JMAP_URL"},
		"not a url":         {func(o *JMAPOptions) { o.URL = "https://" + secretWord + "\x7f" }, "MAIL_JMAP_URL"},
		"no host":           {func(o *JMAPOptions) { o.URL = "mail.example.com" }, "MAIL_JMAP_URL"},
		"from is no mail":   {func(o *JMAPOptions) { o.From = "NationCam" }, "MAIL_FROM"},
		"from has no dot":   {func(o *JMAPOptions) { o.From = "a@localhost" }, "MAIL_FROM"},
		"token on two rows": {func(o *JMAPOptions) { o.Token = secretWord + "\r\nX: y" }, "MAIL_JMAP_TOKEN"},
	} {
		o := ok
		tc.change(&o)
		_, err := NewJMAP(o)
		var oe *OptionError
		if !errors.As(err, &oe) || oe.Setting != tc.setting || strings.Contains(err.Error(), secretWord) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for raw, want := range map[string]string{"https://nationcam.com/": "https://nationcam.com", "http://localhost:3000": "http://localhost:3000",
		"http://nationcam.com": "", "https://nationcam.com/x": "", "nationcam.com": "", "https://a@b.com": ""} {
		if got, err := ParseOrigin(raw); got != want || (err == nil) != (want != "") {
			t.Errorf("ParseOrigin(%q) = %q, %v", raw, got, err)
		}
	}
}

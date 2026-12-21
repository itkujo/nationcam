package mail

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"
	"time"
	"unicode"
)

// The templates are files in templates/: NAME.txt, whose first line is the
// subject, and NAME.html, which fills the "content" of layout.html.
//
//go:embed templates
var templateFiles embed.FS

// Limits bounds how many messages of one template may be asked for in any 24
// hours. 0 is no bound. They are what stops a form that takes an address
// being used to fill a stranger's mailbox.
type Limits struct {
	PerAccount   int32 // set off in one account
	PerActor     int32 // set off by one person or token, in any account
	PerRecipient int32 // to one mailbox, whoever set them off
}

// Template is one kind of message.
type Template struct {
	Name   string // what the log calls it, and its files
	Limits Limits

	text *texttemplate.Template
	html *htmltemplate.Template
}

// Invite asks someone to join an account. Its data is InviteData.
var Invite = newTemplate("invite", Limits{PerAccount: 20, PerActor: 20, PerRecipient: 3})

// InviteData is what Invite prints. Link lets whoever has it join the
// account.
type InviteData struct {
	Account string
	Admin   bool
	Link    string
	Expires time.Time
}

var templateFuncs = map[string]any{
	"plain": plain,
	"day":   func(t time.Time) string { return t.UTC().Format("Monday, January 2, 2006") },
}

func newTemplate(name string, l Limits) *Template {
	return &Template{Name: name, Limits: l,
		text: texttemplate.Must(texttemplate.New(name+".txt").Funcs(templateFuncs).
			ParseFS(templateFiles, "templates/"+name+".txt")),
		html: htmltemplate.Must(htmltemplate.New("layout.html").Funcs(templateFuncs).
			ParseFS(templateFiles, "templates/layout.html", "templates/"+name+".html")),
	}
}

// maxPlain is how much of something a customer typed goes into a message.
const maxPlain = 80

// plain makes something a customer typed (an account's name) safe to print to
// a stranger: one line, not long, and with a zero-width space after every
// dot, slash, colon and @, so a mail program does not turn "win.example/prize"
// into a link in a message from NationCam.
func plain(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}), " ")
	if r := []rune(s); len(r) > maxPlain {
		s = string(r[:maxPlain]) + "…"
	}
	return strings.NewReplacer(".", ".\u200b", "/", "/\u200b", ":", ":\u200b", "@", "@\u200b").Replace(s)
}

func (t *Template) render(to string, data any) (Outgoing, error) {
	var text, html bytes.Buffer
	if err := t.text.Execute(&text, data); err != nil {
		return Outgoing{}, fmt.Errorf("mail template %s: %w", t.Name, err)
	}
	if err := t.html.Execute(&html, data); err != nil {
		return Outgoing{}, fmt.Errorf("mail template %s: %w", t.Name, err)
	}
	// The files may be checked out with either line ending.
	lines := strings.ReplaceAll(text.String(), "\r\n", "\n")
	subject, body, _ := strings.Cut(lines, "\n")
	return Outgoing{To: to, Subject: strings.TrimSpace(subject), Text: strings.TrimSpace(body) + "\n", HTML: html.String()}, nil
}

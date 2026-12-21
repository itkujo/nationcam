package main

import (
	"log/slog"
	"strings"

	"github.com/brandon-relentnet/nationcam/api/internal/config"
	"github.com/brandon-relentnet/nationcam/api/internal/mail"
)

// defaultMailOrigin is where links in mail go when MAIL_PUBLIC_ORIGIN is not
// set.
const defaultMailOrigin = "https://nationcam.com"

// newMail builds the mail queue from the environment. It returns nil, after
// one log line naming what is missing (never a value), unless there is a
// server, a sender and a credential: "mail is not set up" is the state the
// server ships in, and nothing else about it changes.
func newMail(cfg *config.Config, log mail.LogStore) *mail.Queue {
	var missing []string
	if cfg.MailJMAPURL == "" {
		missing = append(missing, "MAIL_JMAP_URL")
	}
	if cfg.MailFrom == "" {
		missing = append(missing, "MAIL_FROM")
	}
	if cfg.MailJMAPToken == "" && (cfg.MailJMAPUser == "" || cfg.MailJMAPPassword == "") {
		missing = append(missing, "MAIL_JMAP_TOKEN (or MAIL_JMAP_USER and MAIL_JMAP_PASSWORD)")
	}
	if len(missing) > 0 {
		slog.Info("mail is not set up: invitations are links to copy", "unset", strings.Join(missing, ", "))
		return nil
	}
	sender, err := mail.NewJMAP(mail.JMAPOptions{URL: cfg.MailJMAPURL, From: cfg.MailFrom,
		User: cfg.MailJMAPUser, Password: cfg.MailJMAPPassword, Token: cfg.MailJMAPToken})
	if err != nil {
		slog.Error("mail is not set up: a MAIL_* setting cannot be used", "error", err)
		return nil
	}
	origin := defaultMailOrigin
	if cfg.MailPublicOrigin != "" {
		if o, err := mail.ParseOrigin(cfg.MailPublicOrigin); err != nil {
			slog.Warn("MAIL_PUBLIC_ORIGIN "+err.Error()+"; using the default", "default", origin)
		} else {
			origin = o
		}
	}
	slog.Info("mail is on", "links_to", origin)
	return &mail.Queue{Sender: sender, Log: log, Origin: origin}
}

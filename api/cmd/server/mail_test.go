package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/brandon-relentnet/nationcam/api/internal/config"
)

// What the server does with the MAIL_* settings at boot: one line saying what
// is missing or wrong by name, never a value.
func TestNewMail(t *testing.T) {
	const secret = "s3cret-value"
	full := config.Config{MailJMAPURL: "https://mail.example.com", MailJMAPUser: "nationcam", MailJMAPPassword: secret, MailFrom: "NationCam <hello@example.com>"}
	for name, tc := range map[string]struct {
		change func(*config.Config)
		on     bool
		says   []string
		origin string
	}{
		"nothing set":       {func(c *config.Config) { *c = config.Config{} }, false, []string{"INFO", "MAIL_JMAP_URL, MAIL_FROM, MAIL_JMAP_TOKEN"}, ""},
		"no password":       {func(c *config.Config) { c.MailJMAPPassword = "" }, false, []string{"INFO", "MAIL_JMAP_PASSWORD"}, ""},
		"no sender":         {func(c *config.Config) { c.MailFrom = "" }, false, []string{"INFO", `"unset":"MAIL_FROM"`}, ""},
		"user and password": {func(*config.Config) {}, true, []string{"mail is on"}, defaultMailOrigin},
		"a token":           {func(c *config.Config) { c.MailJMAPUser, c.MailJMAPPassword, c.MailJMAPToken = "", "", secret }, true, []string{"mail is on"}, defaultMailOrigin},
		"plain http":        {func(c *config.Config) { c.MailJMAPURL = "http://" + secret }, false, []string{"ERROR", "MAIL_JMAP_URL must start with https://"}, ""},
		"another origin":    {func(c *config.Config) { c.MailPublicOrigin = "https://staging.example.com/" }, true, nil, "https://staging.example.com"},
		"a bad origin":      {func(c *config.Config) { c.MailPublicOrigin = "http://" + secret }, true, []string{"WARN", "MAIL_PUBLIC_ORIGIN"}, defaultMailOrigin},
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			was := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
			defer slog.SetDefault(was)
			cfg := full
			tc.change(&cfg)
			q := newMail(&cfg, nil)
			if q.Ready() != tc.on || (tc.on && q.Origin != tc.origin) {
				t.Fatalf("ready = %v, queue %+v", q.Ready(), q)
			}
			if strings.Contains(logged.String(), secret) {
				t.Errorf("a value is logged: %s", logged.String())
			}
			for _, s := range tc.says {
				if !strings.Contains(logged.String(), s) {
					t.Errorf("logged %s, want %q", logged.String(), s)
				}
			}
		})
	}
}

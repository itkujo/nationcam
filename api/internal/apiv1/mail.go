package apiv1

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/mail"
	mw "github.com/brandon-relentnet/nationcam/api/internal/middleware"
)

// Mail and member names (DAN-593). The package mail sends; here are the two
// things an operation needs to have something sent (mailTo and a reserve
// function), whether mail is on, and the log staff read.

const (
	msgMailNotSetUp = "this server is not set up to send mail; leave email out and share the link instead"
	shareInstead    = "; or leave email out and share the link instead"
)

// mailTo checks an address given to have something sent to it. "" when none
// was given. 503 when this server cannot send mail.
func (d Deps) mailTo(ctx context.Context, field, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !d.Mail.Ready() {
		return "", fail(ctx, http.StatusServiceUnavailable, msgMailNotSetUp)
	}
	to, err := mail.ParseAddress(raw)
	if err != nil {
		return "", invalid(ctx, field, err.Error())
	}
	return to, nil
}

// reserveInvite writes the invitation email inside the transaction that makes
// the invitation; hand the result to d.Mail.Dispatch once it has committed.
func (d Deps) reserveInvite(ctx context.Context, q Store, accountID int32, to, role, token string, expires time.Time) (*mail.Reserved, error) {
	a, err := q.GetAccountV1(ctx, accountID)
	if err != nil {
		return nil, fail(ctx, http.StatusInternalServerError, "account lookup failed", err)
	}
	name := a.Name
	if a.Personal {
		name = "a personal account"
	}
	r, err := d.Mail.Reserve(ctx, q, mail.Message{
		Template: mail.Invite, To: to, AccountID: &accountID, TriggeredBy: actor(caller(ctx)),
		// The token is in the fragment, which a browser sends to no server.
		Data: mail.InviteData{Account: name, Admin: role == "admin", Link: d.Mail.Origin + "/invite#t=" + token, Expires: expires},
	})
	var over *mail.LimitError
	if errors.As(err, &over) {
		return nil, fail(ctx, http.StatusTooManyRequests, over.Message+shareInstead)
	}
	if err != nil {
		return nil, fail(ctx, http.StatusInternalServerError, "invitation email could not be queued", err)
	}
	return r, nil
}

// addNames fills in what an account's members are called. Call it only for
// someone allowed to see the member list. Not knowing is no reason to fail:
// the ids are the answer, the names a help.
func addNames(ctx context.Context, q Store, accountID int32, members []Member) {
	rows, err := q.ListAccountPeople(ctx, accountID)
	if err != nil {
		slog.Warn("member names could not be read", "request_id", mw.RequestIDFrom(ctx), "account_id", accountID, "error", err)
		return
	}
	known := make(map[string]db.ListAccountPeopleRow, len(rows))
	for _, r := range rows {
		known[r.UserID] = r
	}
	for i := range members {
		p := known[members[i].UserID]
		members[i].Name, members[i].Email = p.Name, p.Email
	}
}

type mailConfigOutput struct {
	Body struct {
		Enabled bool `json:"enabled" doc:"Whether this server can send mail, so whether an invitation can be emailed"`
	}
}

// SentMail is one message in the log. What it said is not kept.
type SentMail struct {
	ID          int64      `json:"id"`
	Template    string     `json:"template" doc:"Which message it was, for example invite"`
	Recipient   string     `json:"recipient"`
	AccountID   *int32     `json:"account_id,omitempty" doc:"The account it was about; absent when there was none or it has been deleted"`
	TriggeredBy string     `json:"triggered_by,omitempty" doc:"The person who set it off, or api-token:{id}; absent when the server itself did"`
	Status      string     `json:"status" enum:"queued,sent,failed" doc:"queued: waiting, or waiting to be tried again. sent: NationCam's mail server accepted it, which does not say it was delivered. failed: it will not be sent"`
	Reason      string     `json:"reason,omitempty" enum:"unreachable,busy,bad_answer,sign_in_refused,misconfigured,sender_refused,recipient_refused,message_refused,queue_full,interrupted" doc:"Why the last attempt did not work. unreachable, busy, bad_answer: the mail server did not answer, asked to wait, or answered with something else (these are tried again, four attempts in all). sign_in_refused: its credential was refused. misconfigured: its account cannot send as MAIL_FROM. sender_refused, recipient_refused, message_refused: it does not accept the sender, the address or the message. queue_full: too many were waiting. interrupted: this server stopped first"`
	Attempts    int32      `json:"attempts"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
}

type sentMailInput struct {
	Limit     int    `query:"limit" minimum:"1" maximum:"200" default:"50" doc:"How many to return"`
	Cursor    string `query:"cursor" doc:"The next_cursor of the previous page; leave out for the first page"`
	Status    string `query:"status" enum:"queued,sent,failed" doc:"Only messages in this status"`
	AccountID int32  `query:"account_id" minimum:"1" doc:"Only messages about this account"`
}

type sentMailOutput struct {
	Body struct {
		Data       []SentMail `json:"data"`
		NextCursor string     `json:"next_cursor,omitempty" doc:"Pass as cursor to get the next page; absent on the last page"`
	}
}

func registerMail(api huma.API, d Deps) {
	huma.Register(api, huma.Operation{
		OperationID: "get-mail-config", Method: http.MethodGet, Path: "/mail/config",
		Summary:     "See whether this server sends mail",
		Description: "While `enabled` is false, create-account-invite answers 503 when it is given an `email`; an invitation is then a link to pass on. Needs a credential but no particular scope.",
		Tags:        []string{"Members"},
		Security:    requires(),
	}, func(context.Context, *struct{}) (*mailConfigOutput, error) {
		out := &mailConfigOutput{}
		out.Body.Enabled = d.Mail.Ready()
		return out, nil
	})

	huma.Register(api, staffOp("list-sent-mail", http.MethodGet, "/staff/mail", "List the mail this server sent",
		"Every message, newest first: which one, to whom, about which account, who set it off and what became of it. What a message said is never kept, and an invitation's link is not here. `status=failed` shows what did not go out, with the reason."),
		func(ctx context.Context, in *sentMailInput) (*sentMailOutput, error) {
			before, err := decodeCursor64(ctx, in.Cursor)
			if err != nil {
				return nil, err
			}
			limit := in.Limit
			if limit == 0 {
				limit = defaultPageSize
			}
			arg := db.ListMailParams{BeforeID: before, Status: in.Status, RowLimit: int32(limit) + 1}
			if in.AccountID != 0 {
				arg.AccountID = &in.AccountID
			}
			rows, err := d.Store.ListMail(ctx, arg)
			if err != nil {
				return nil, fail(ctx, http.StatusInternalServerError, "mail list failed", err)
			}
			out := &sentMailOutput{}
			if len(rows) > limit {
				rows = rows[:limit]
				out.Body.NextCursor = encodeCursor64(rows[limit-1].MailID)
			}
			out.Body.Data = make([]SentMail, len(rows))
			for i, r := range rows {
				out.Body.Data[i] = SentMail{ID: r.MailID, Template: r.Template, Recipient: r.Recipient, AccountID: r.AccountID,
					TriggeredBy: r.TriggeredBy, Status: r.Status, Reason: r.Reason, Attempts: r.Attempts,
					CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(), SentAt: timePtr(r.SentAt)}
			}
			return out, nil
		})
}

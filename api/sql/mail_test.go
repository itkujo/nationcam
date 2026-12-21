package sql

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

// TestMail runs the mail log and people queries (DAN-593) against a real
// database. Set TEST_DATABASE_URL to run it; everything is rolled back.
func TestMail(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	for range 2 { // it runs at every start
		if _, err := tx.Exec(ctx, Schema); err != nil {
			t.Fatal(err)
		}
	}
	q := db.New(tx)
	account := func(name string) int32 {
		id, err := q.CreateAccount(ctx, db.CreateAccountParams{Name: name, CreatedBy: "mail-test"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := account("Mail Test A"), account("Mail Test B")
	now := time.Now().Truncate(time.Microsecond)

	if err := q.LockMail(ctx, "to:dana@example.net"); err != nil {
		t.Fatal(err)
	}
	insert := func(acct *int32, by, key string, at time.Time) int64 {
		id, err := q.InsertMail(ctx, db.InsertMailParams{Template: "mail-test", Recipient: key, RecipientKey: key, AccountID: acct, TriggeredBy: by, At: at})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := insert(&a, "alice", "dana@example.net", now.Add(-3*time.Hour))
	second := insert(&b, "alice", "dana@example.net", now)
	third := insert(nil, "", "omar@example.net", now)
	insert(&a, "alice", "dana@example.net", now.Add(-25*time.Hour))
	n, err := q.CountMailSince(ctx, db.CountMailSinceParams{AccountID: &a, Template: "mail-test", Since: now.Add(-24 * time.Hour), TriggeredBy: "alice", RecipientKey: "dana@example.net"})
	if err != nil || n != (db.CountMailSinceRow{ByAccount: 1, ByActor: 2, ByRecipient: 2}) {
		t.Fatalf("count = %+v, %v", n, err)
	}

	// Sent once, and then it does not change.
	if n, err := q.UpdateMail(ctx, db.UpdateMailParams{MailID: second, Status: "sent", Attempts: 1, At: now}); n != 1 || err != nil {
		t.Fatalf("sent: %d, %v", n, err)
	}
	if n, err := q.UpdateMail(ctx, db.UpdateMailParams{MailID: second, Status: "failed", Reason: "interrupted", At: now}); n != 0 || err != nil {
		t.Fatalf("after it was sent: %d, %v", n, err)
	}
	if n, err := q.FailLostMail(ctx, db.FailLostMailParams{Reason: "interrupted", At: now, Before: now.Add(-2 * time.Hour)}); n < 2 || err != nil {
		t.Fatalf("lost: %d, %v", n, err)
	}

	rows, err := q.ListMail(ctx, db.ListMailParams{AccountID: &a, Status: "failed", RowLimit: 10})
	if err != nil || len(rows) != 2 || rows[1].MailID != first || rows[1].Reason != "interrupted" || rows[1].SentAt.Valid {
		t.Fatalf("failed of a = %+v, %v", rows, err)
	}
	rows, err = q.ListMail(ctx, db.ListMailParams{BeforeID: third, RowLimit: 1})
	if err != nil || len(rows) != 1 || rows[0].MailID != second || !rows[0].SentAt.Valid {
		t.Fatalf("page = %+v, %v", rows, err)
	}

	// The log outlives the account.
	if _, err := tx.Exec(ctx, `DELETE FROM accounts WHERE account_id = $1`, b); err != nil {
		t.Fatal(err)
	}
	if rows, err = q.ListMail(ctx, db.ListMailParams{BeforeID: third, RowLimit: 1}); err != nil || rows[0].MailID != second || rows[0].AccountID != nil {
		t.Fatalf("after its account went = %+v, %v", rows, err)
	}

	// People: a value not given this time stays; only members are answered.
	for _, p := range []db.SavePersonParams{{UserID: "mt-dana", Name: "Dana", Email: "dana@example.net"}, {UserID: "mt-dana", Name: "Dana R"}, {UserID: "mt-eve", Name: "Eve"}} {
		if err := q.SavePerson(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.AddAccountMember(ctx, db.AddAccountMemberParams{AccountID: a, UserID: "mt-dana", Role: "admin", AllCameras: true}); err != nil {
		t.Fatal(err)
	}
	people, err := q.ListAccountPeople(ctx, a)
	if err != nil || len(people) != 1 || people[0] != (db.ListAccountPeopleRow{UserID: "mt-dana", Name: "Dana R", Email: "dana@example.net"}) {
		t.Fatalf("people = %+v, %v", people, err)
	}
}

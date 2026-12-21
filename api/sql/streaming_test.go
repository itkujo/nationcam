package sql

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/seal"
)

// TestStreaming applies the schema twice and checks the streaming tables
// (DAN-642): sealed values through the driver, what a camera's row must hold,
// what a delete takes with it, and that a camera's own row is not touched.
//
// Set TEST_DATABASE_URL to run it. Everything runs in one transaction that is
// rolled back.
func TestStreaming(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := tx.Exec(ctx, sql, args...)
		must(err)
	}
	// refused runs one statement that must fail, without ending the transaction.
	refused := func(what, constraint string, fn func(q *db.Queries) error) {
		t.Helper()
		sp, err := tx.Begin(ctx)
		must(err)
		err = fn(db.New(sp))
		must(sp.Rollback(ctx))
		if err == nil || !strings.Contains(err.Error(), constraint) {
			t.Errorf("%s: %v, want a failure on %s", what, err, constraint)
		}
	}

	exec(Schema)
	const src, streamID = "https://streamer.example/memfs/abc.m3u8", "abc"
	var state, account, pulled, pushed int32
	must(tx.QueryRow(ctx, `INSERT INTO states (name) VALUES ('Streaming State') RETURNING state_id`).Scan(&state))
	must(tx.QueryRow(ctx, `INSERT INTO accounts (name) VALUES ('Streaming Co') RETURNING account_id`).Scan(&account))
	insert := `INSERT INTO videos (title, src, stream_id, state_id, status) VALUES ($1, $2, $3, $4, 'active') RETURNING video_id`
	must(tx.QueryRow(ctx, insert, "Pulled", src, streamID, state).Scan(&pulled))
	must(tx.QueryRow(ctx, insert, "Pushed", src, streamID, state).Scan(&pushed))

	q := db.New(tx)
	sealer, err := seal.New(strings.Repeat("ab", 32))
	must(err)

	server, err := q.NextStreamServerID(ctx)
	must(err)
	secret, err := sealer.Seal(seal.AgentSecret(server), "agent secret")
	must(err)
	must(q.CreateStreamServer(ctx, db.CreateStreamServerParams{StreamServerID: server, Name: "One", AgentUrl: "http://10.0.0.2:8080",
		AgentSecretSealed: secret, IngestHost: "ingest.example.com", AccessSecretHash: "hash", Enabled: true}))
	got, err := q.GetStreamServer(ctx, server)
	must(err)
	if plain, err := sealer.Open(seal.AgentSecret(server), got.AgentSecretSealed); err != nil || plain != "agent secret" {
		t.Errorf("agent secret after a round trip: %q, %v", plain, err)
	}
	n, err := q.UpdateStreamServer(ctx, db.UpdateStreamServerParams{StreamServerID: server, Name: "Two", AgentUrl: got.AgentUrl,
		AgentSecretSealed: got.AgentSecretSealed, IngestHost: got.IngestHost, AccessSecretHash: got.AccessSecretHash, Enabled: false})
	if err != nil || n != 1 {
		t.Errorf("update server: %d, %v", n, err)
	}

	// A pulled and a pushing camera.
	const address = "rtsp://viewer:hunter2@camera.example.com/stream1"
	sealed, err := sealer.Seal(seal.PullURL(pulled), address)
	must(err)
	pull := db.UpsertCameraIngestParams{VideoID: pulled, StreamServerID: server, Mode: "pull", PullUrlSealed: sealed, PullHost: "camera.example.com"}
	push := db.UpsertCameraIngestParams{VideoID: pushed, StreamServerID: server, Mode: "push",
		PushKeyHash: pgtype.Text{String: "key hash", Valid: true}, PushKeyHint: "9f3c", PushKeyCreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}}
	must(q.UpsertCameraIngest(ctx, pull))
	must(q.UpsertCameraIngest(ctx, push))
	list, err := q.ListStreamServerIngests(ctx, server)
	must(err)
	if len(list) != 2 || list[0].VideoID != pulled || list[0].Status != "active" || list[1].PullUrlSealed != nil {
		t.Fatalf("ingests of the server: %+v", list)
	}
	if plain, err := sealer.Open(seal.PullURL(pulled), list[0].PullUrlSealed); err != nil || plain != address {
		t.Errorf("address after a round trip: %v", err)
	}
	if _, err := sealer.Open(seal.PullURL(pushed), list[0].PullUrlSealed); err != seal.ErrOpen {
		t.Errorf("an address opened for another camera: %v", err)
	}
	var readable bool
	must(tx.QueryRow(ctx, `SELECT position('hunter2'::bytea IN pull_url_sealed) > 0 FROM camera_ingests WHERE video_id = $1`, pulled).Scan(&readable))
	if readable {
		t.Error("the password is readable in the table")
	}
	if k, err := q.GetPushIngest(ctx, db.GetPushIngestParams{StreamServerID: server, VideoID: pushed}); err != nil || k.PushKeyHash != "key hash" {
		t.Errorf("push camera for the access check: %+v, %v", k, err)
	}
	if _, err := q.GetPushIngest(ctx, db.GetPushIngestParams{StreamServerID: server, VideoID: pulled}); err != pgx.ErrNoRows {
		t.Errorf("a pulled camera is offered to the access check: %v", err)
	}
	if _, err := q.GetPushIngest(ctx, db.GetPushIngestParams{StreamServerID: server + 1, VideoID: pushed}); err != pgx.ErrNoRows {
		t.Errorf("another server's camera is offered to the access check: %v", err)
	}

	// Switching the mode drops the old credential and the error, not serving.
	exec(`UPDATE camera_ingests SET serving = TRUE WHERE video_id = $1`, pulled)
	must(q.SetCameraIngestError(ctx, db.SetCameraIngestErrorParams{VideoID: pulled, LastError: "The camera does not answer."}))
	if i, err := q.GetCameraIngest(ctx, pulled); err != nil || i.LastError == "" {
		t.Errorf("last error: %+v, %v", i, err)
	}
	switched := push
	switched.VideoID = pulled
	must(q.UpsertCameraIngest(ctx, switched))
	if i, err := q.GetCameraIngest(ctx, pulled); err != nil || i.Mode != "push" || i.PullUrlSealed != nil || i.PullHost != "" || i.LastError != "" || !i.Serving {
		t.Errorf("after the switch to push: %+v, %v", i, err)
	}

	refused("a pull without an address", "camera_ingests_credential", func(q *db.Queries) error {
		p := pull
		p.PullUrlSealed = nil
		return q.UpsertCameraIngest(ctx, p)
	})
	refused("a push that keeps an address", "camera_ingests_credential", func(q *db.Queries) error {
		p := push
		p.PullUrlSealed = sealed
		return q.UpsertCameraIngest(ctx, p)
	})
	refused("a server that is not there", "camera_ingests_stream_server_id_fkey", func(q *db.Queries) error {
		p := pull
		p.StreamServerID = server + 1000
		return q.UpsertCameraIngest(ctx, p)
	})

	exec(`INSERT INTO camera_restreams (video_id, name, server_url_sealed, stream_key_sealed) VALUES ($1, 'YouTube', $2, $2)`, pulled, sealed)

	// The schema again, as every boot does, over rows.
	exec(Schema)
	servers, err := q.ListStreamServers(ctx)
	must(err)
	if len(servers) != 1 || servers[0].Name != "Two" || servers[0].Enabled || servers[0].CameraCount != 2 {
		t.Errorf("servers after the second run: %+v", servers)
	}
	var slots int32
	must(tx.QueryRow(ctx, `SELECT restream_slots FROM accounts WHERE account_id = $1`, account).Scan(&slots))
	if slots != 0 {
		t.Errorf("restream_slots of an account = %d, want 0", slots)
	}
	var gotSrc, gotStream string
	must(tx.QueryRow(ctx, `SELECT src, stream_id FROM videos WHERE video_id = $1`, pulled).Scan(&gotSrc, &gotStream))
	if gotSrc != src || gotStream != streamID {
		t.Errorf("the way back to Restreamer changed: %s, %s", gotSrc, gotStream)
	}

	// Deleting a camera takes its rows along; taking one off a server does not
	// touch the camera.
	exec(`DELETE FROM videos WHERE video_id = $1`, pulled)
	must(q.DeleteCameraIngest(ctx, pushed))
	var ingests, restreams, cameras int
	must(tx.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM camera_ingests), (SELECT COUNT(*) FROM camera_restreams), (SELECT COUNT(*) FROM videos WHERE video_id = $1)`, pushed).
		Scan(&ingests, &restreams, &cameras))
	if ingests != 0 || restreams != 0 || cameras != 1 {
		t.Errorf("after the deletes: %d ingests, %d restreams, %d cameras", ingests, restreams, cameras)
	}
}

-- Streaming on MediaMTX (DAN-642, docs/streaming-mediamtx.md): the servers and
-- which camera is on which. Nothing calls these yet; the control loop and the
-- access check (the next feature) do. Restreams get theirs with their feature.

-- NextStreamServerID reserves an id: the agent's secret is sealed for the row
-- it goes into, so the id comes first.
-- name: NextStreamServerID :one
SELECT nextval(pg_get_serial_sequence('stream_servers', 'stream_server_id'))::int AS stream_server_id;

-- name: CreateStreamServer :exec
INSERT INTO stream_servers (stream_server_id, name, agent_url, agent_secret_sealed, ingest_host, access_secret_hash, enabled)
VALUES (sqlc.arg(stream_server_id), sqlc.arg(name), sqlc.arg(agent_url), sqlc.arg(agent_secret_sealed),
        sqlc.arg(ingest_host), sqlc.arg(access_secret_hash), sqlc.arg(enabled));

-- name: UpdateStreamServer :execrows
UPDATE stream_servers SET name = sqlc.arg(name), agent_url = sqlc.arg(agent_url),
       agent_secret_sealed = sqlc.arg(agent_secret_sealed), ingest_host = sqlc.arg(ingest_host),
       access_secret_hash = sqlc.arg(access_secret_hash), enabled = sqlc.arg(enabled)
WHERE stream_server_id = sqlc.arg(stream_server_id);

-- Whole rows, secrets included: for the control loop and the access check.
-- name: GetStreamServer :one
SELECT * FROM stream_servers WHERE stream_server_id = $1;

-- What staff may read of every server. No secret, sealed or hashed.
-- name: ListStreamServers :many
SELECT s.stream_server_id, s.name, s.agent_url, s.ingest_host, s.enabled, s.created_at, s.updated_at,
       (SELECT COUNT(*) FROM camera_ingests i WHERE i.stream_server_id = s.stream_server_id)::int AS camera_count
FROM stream_servers s
ORDER BY s.stream_server_id;

-- name: GetCameraIngest :one
SELECT * FROM camera_ingests WHERE video_id = $1;

-- UpsertCameraIngest stores how a camera's video arrives, whole: switching
-- between pull and push drops the other mode's credential. serving is not
-- touched, and a new setting has no error yet.
-- name: UpsertCameraIngest :exec
INSERT INTO camera_ingests (video_id, stream_server_id, mode, pull_url_sealed, pull_host,
                            push_key_hash, push_key_hint, push_key_created_at)
VALUES (sqlc.arg(video_id), sqlc.arg(stream_server_id), sqlc.arg(mode), sqlc.narg(pull_url_sealed), sqlc.arg(pull_host),
        sqlc.narg(push_key_hash), sqlc.arg(push_key_hint), sqlc.narg(push_key_created_at))
ON CONFLICT (video_id) DO UPDATE SET
  stream_server_id = EXCLUDED.stream_server_id, mode = EXCLUDED.mode,
  pull_url_sealed = EXCLUDED.pull_url_sealed, pull_host = EXCLUDED.pull_host,
  push_key_hash = EXCLUDED.push_key_hash, push_key_hint = EXCLUDED.push_key_hint,
  push_key_created_at = EXCLUDED.push_key_created_at, last_error = '';

-- name: DeleteCameraIngest :exec
DELETE FROM camera_ingests WHERE video_id = $1;

-- Every camera a server should know about, with what says whether it should
-- run now: the control loop's list. A camera not in it has no path there.
-- name: ListStreamServerIngests :many
SELECT i.video_id, i.mode, i.pull_url_sealed, i.last_error, v.status, v.billing_stopped_at
FROM camera_ingests i
JOIN videos v ON v.video_id = i.video_id
WHERE i.stream_server_id = $1
ORDER BY i.video_id;

-- One pushing camera of one server, for the access check. No row for a camera
-- that is not there or that we pull.
-- name: GetPushIngest :one
SELECT i.push_key_hash::text AS push_key_hash, v.status, v.billing_stopped_at
FROM camera_ingests i
JOIN videos v ON v.video_id = i.video_id
WHERE i.stream_server_id = sqlc.arg(stream_server_id) AND i.video_id = sqlc.arg(video_id) AND i.mode = 'push';

-- Written only when it changes.
-- name: SetCameraIngestError :exec
UPDATE camera_ingests SET last_error = sqlc.arg(last_error)
WHERE video_id = sqlc.arg(video_id) AND last_error <> sqlc.arg(last_error);

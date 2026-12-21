# Streaming on stock MediaMTX: what was measured, and the design

DAN-638, 20 December 2026. The decision this builds on is made: NationCam's own
control service, with stock MediaMTX as the engine. Nothing here is deployed.
The agent, its image and the finished stack came with DAN-640, the tables, the
sealing and `streamOf` with DAN-642.
[Part 1](#part-1-what-was-measured) is evidence, [part 2](#part-2-the-design) is
the design, [part 3](#part-3-the-remaining-features) the rest of the build.

## In short

- Stock MediaMTX v1.22.1 does what the design needs: pull and push,
  passthrough, HLS our signed proxy can front, forwarding, recording, and a
  per-camera access check. Nothing found threatens the decision.
- **It remembers nothing we add.** A restart, or an edit of its settings file,
  empties it. Our database owns the list and a loop puts it back.
- **Never change a path with its `PATCH`.** A refused patch silently blocks
  changes to *every* camera until that one path is replaced. `replace` is safe
  and does everything we need.
- **It makes no JPEG.** A small agent of ours beside it decodes the newest HLS
  segment on demand: about 0.2 s, good for every capture interval we sell.
- **"Live" is `available`, not `online`.** `online` is true for a dead camera.
- **Recordings are deleted after one day unless told otherwise.**
- A forward to a destination that hangs still reads `forwarding`: health is
  "bytes are growing".
- One new duty for us: camera addresses with their passwords, which only
  Restreamer holds today, must be stored in our database, encrypted.

# Part 1. What was measured

**Setup.** MediaMTX v1.22.1 (3 December 2026), official Windows amd64 binary,
unmodified. `mediamtx_v1.22.1_windows_amd64.zip`, SHA-256
`6e089bab90e6bc95ac1493665935c27c6f0c317df085785f14ed704c366b80a2`, equal to the
release's `checksums.sha256`. ffmpeg 9.0.2 (gyan.dev full build, already on the
machine). AMD Ryzen 9 3900X (24 logical CPUs), 32 GB, Windows 11 Pro. All on
127.0.0.1.

**The test camera** is a second MediaMTX serving a looped clip over RTSP:
1080p25 H.264, steady 4 Mbit/s, silent AAC, a keyframe every 2 s. ffmpeg pushes
the same clip for RTMP and SRT, never re-encoding. (Forwarding, the access
check, recording and HLS names were tried with an earlier cut of the clip that
had more keyframes.)

**Limits of all of it.** Loopback has no loss, jitter or real latency. Windows,
not the Linux container production will run. No real camera, no real YouTube.
Statements marked *(source)* or *(docs)* were read in the v1.22.1 source or
documentation, not observed. Scripts and settings:
[streamer](../streamer/README.md).

## Restart

`q1_restart.py`, `q1b_disruption.py`, `q1c_poisoned.py`

**Do paths added through the control API survive a restart? No.**

| Done | Seen |
| --- | --- |
| `POST /v3/config/paths/add/cam-1` | 200 `{"status":"ok"}`; again: 400 `path already exists` |
| Restart | the list is `[]`; the path: 404 |
| Edit the settings file while it runs | reloaded at once, **and every path added by the API is gone**, no restart needed |
| `POST …/replace/cam-1` on a missing path | 200: it adds. The way to put paths back |
| 200 paths put back, one call each | 12.6 s, about 60 ms each |
| Read a path whose source has a password | `rtsp://<redacted>:<redacted>@…`: what is read cannot be compared or written back |

**Which changes interrupt a running camera?** Two pulled cameras, one change at
a time:

| Change to camera 1 | Camera 1 | Camera 2 |
| --- | --- | --- |
| Add or delete another path; a global HLS setting | kept | kept |
| `replace` with the same settings | kept | kept |
| `replace` that adds or drops a forward, or turns recording on or off | kept | kept |
| `source`, `sourceOnDemand`, `maxReaders` | **restarted** | kept |

**A refused `PATCH` poisons the server.** After a patch of `cam-1` was refused
(400), an unrelated `add` of `cam-2` was refused too, *with cam-1's error*:

```text
patch  forward, unsupported scheme -> 400; then add another path -> 400 invalid 'forward': entry 0: unsupported scheme 'http'…
patch  source, unsupported scheme  -> 400; then add another path -> 400 'source': unsupported source type
patch  recordPath without a time   -> 400; then add another path -> 400 'recordPath' must contain %path
```

Every kind of write to the other paths was refused the same way: `add`,
`replace`, `patch`, and `delete`, so not even a pause would work. `cam-1` still
reads as if nothing happened. A good `replace` of `cam-1`, or removing it, cures
it. `PatchPath` appears to write into settings shared with the running copy
before it validates them *(source: `internal/conf/conf.go`)*. A refused `add`
or `replace` left the server healthy in all eight cases tried, and so did a
patch with a value that does not parse.

**So our service must own** every path and its complete settings, pulled
addresses with their passwords, and the global settings. It applies them with
`replace` only, and re-applies them whenever the server's list is not ours.

**Coming back** (`q8_reconnect.py`): a pulled camera that went away was
unavailable within 0.1 s, and available again 2.0 s (down 3 s) and 5.1 s (down
20 s) after it returned. Removing a path disconnected its RTMP publisher in
0.1 s, and the next attempt was refused.

## Forwarding

`q2_forward.py`

**Yes, per path, through the API, while the camera runs:**
`{"forward":[{"dest":"rtmp://host/app#streamKey"}]}`.

| The destination | State shown | What happens |
| --- | --- | --- |
| Is down | `error`, `dial tcp …: refused` | retried every 5 s for ever; no back-off |
| Comes up | `forwarding` | received after 2.2 to 2.3 s |
| Is killed and returns | `error`, then `forwarding` | received again after 3.9 to 4.1 s |
| Refuses the stream key | `error`, `EOF` | retried every 5 s; the other destination is not affected |
| Accepts and never answers | **stays `forwarding`** | 0 bytes out after 13 s; no timeout seen |

The source was untouched throughout: same session, about 4 Mbit/s in, no
damaged frames.

- Judge a destination by `outboundBytes` growing, not by its state.
- **Stream keys come back in clear** from `/v3/paths/forward-dests/list` and
  `/v3/config/paths/get`. Neither answer may be logged or passed on.
- YouTube turns away video without audio *(docs)*. A camera without audio needs
  a silent track, which passthrough does not add.
- *Not verified:* YouTube or any real service, RTMPS.

## CPU and memory

`q3_load.py`, one run at a time. CPU is the MediaMTX process's own CPU time over
10 s, as a share of **one** core. Memory is its working set. No frame was
damaged in any run.

| Cameras | 0 | 1 | 5 | 20 |
| --- | --- | --- | --- | --- |
| Pulled, RTSP | 0.2 %, 33 MB | 0.3 %, 42 MB | 5.8 %, 46 MB | 20.0 %, 57 MB |
| Pushed, RTMP | 0.0 %, 32 MB | 1.1 %, 41 MB | 3.4 %, 45 MB | 24.5 %, 54 MB |
| Pushed, SRT | 0.0 %, 31 MB | 5.5 %, 43 MB | 13.1 %, 49 MB | 40.9 %, 60 MB |
| Pulled, HLS made all the time | 0.0 %, 33 MB | 2.2 %, 53 MB | 7.7 %, 108 MB | 30.5 %, 372 MB |
| Pulled, each forwarded over RTMP | 0.0 %, 32 MB | 2.8 %, 43 MB | 4.5 %, 48 MB | 45.2 %, 57 MB |

Roughly, per camera at 4 Mbit/s: 1 % of a core pulled or pushed by RTMP, 2 % by
SRT, half a percent and 16 MB more for HLS, 1 % more for a forward. For
today's 54 cameras with HLS that extrapolates to about one core and 1 GB, so
the network decides the size of the host: 216 Mbit/s in, and 4 Mbit/s out per
viewer.

*Limits:* one 10 s window per cell, so small numbers are rough (1 and 5 cameras
do not line up with 20), and Windows counts CPU in 15.6 ms steps. Viewers were
not part of it. Measure again on the real host with the first cameras.

## Access check

`q4_auth.py` with `auth_server.py`

With `authMethod: http` MediaMTX posts to our address before it lets anyone in.
Any 20x answer allows. It sends:

```json
{"ip":"127.0.0.1","user":"","password":"","token":"key-one","action":"publish",
 "path":"cam-1","protocol":"rtmp","id":"…","query":"token=key-one","userAgent":"…"}
```

| Tried | Seen |
| --- | --- |
| RTMP `rtmp://host/cam-1?token=<key>`, also `?user=&pass=` | right key in; a wrong key, another camera's key, or none, refused |
| RTMP as cameras ask for it: server `rtmp://host/live`, stream key `cam-3?token=<key>` | in, as path `live/cam-3` |
| SRT `streamid=publish:cam-2:x:<key>` | right key in, wrong key refused |
| A path nobody added | refused, **our address is not even asked** |
| Private playback, RTSP and HLS, without a credential | refused (HLS: 401) |
| The same with one, as password or `Authorization: Bearer` | plays |
| Answer `{"expireAt": …}` 8 s ahead | the HLS session ends then |
| HLS | asked once per session, not per segment |
| A shared secret in the address, `http://mediamtx:<secret>@…` | arrives as HTTP Basic; masked in the log |
| The access server is down | running cameras go on; **new ones are refused, and so is the control API** unless it is left out with `authHTTPExclude` |

- Taking a key away does not end a running session. Removing the path does;
  so does `POST /v3/rtmp/conns/kick/{id}` with the `id` from the check.
- RTSP readers ask several times, the first time without a credential: that
  one must get 401.
- A refusal is held back 0 to 4 s, at random *(source)*.
- `query` holds the key, and the connection lists show it too. The log shows
  path names, so a key must never be part of a path. No key was found in the
  tested server's log.

## Stills

`q5_stills.py`, 1080p, a keyframe every 2 s, 10 tries each at random moments

MediaMTX makes no JPEG. The ways tried:

| Way | Worked | Time: min / median / max | CPU |
| --- | --- | --- | --- |
| **On demand: newest HLS segment into ffmpeg** | 10 of 10 | 0.28 / 0.32 / 0.34 s | 0.34 s each |
| On demand: ffmpeg opens RTSP, takes one frame | 10 of 10 | 1.43 / 2.79 / 3.43 s | 0.72 s each |
| The same, told not to analyse the stream | 10 of 10, but 7 of 8 in an earlier run | 0.42 / 1.72 / 2.27 s | 0.40 s each |
| ffmpeg always on per camera, keyframes only | yes | ready | 3.9 % of a core and 130 MB, always |
| ffmpeg always on per camera, every frame | yes | ready | 13.5 % of a core and 215 MB, always |

Sample pictures were checked against the clip's keyframes (PSNR 51 dB or
better). With the camera gone, both on-demand ways fail within 0.1 s: **a dead
camera never yields an old picture.**

**Recommendation: the newest segment, on demand, for 15, 5 and 1 minute
alike.** Even at one a minute it costs 0.6 % of a core per camera, a seventh of
the cheapest always-on way. Fall back to RTSP when there is no segment. It
needs `hlsAlwaysRemux`. The picture is the segment's first frame, so it is a
few seconds old.

*Not verified:* 4K, and cameras with a keyframe every 10 s or so, whose stills
would be that much older.

### Through the agent (DAN-640)

`check_agent.py`: the finished agent in front of the same MediaMTX binary with
the stack's own settings, same machine and clip, 20 tries each at random
moments. Time is the whole HTTP answer; CPU is ffmpeg's own.

| Way | Worked | Time: min / median / max | CPU |
| --- | --- | --- | --- |
| Newest segment | 20 of 20 | 0.14 / 0.16 / 0.19 s | 0.11 s each |
| RTSP, with an H.265 camera, which has no HLS | 20 of 20 | 2.21 / 3.13 / 4.16 s | 0.12 s each |

- Half the time and a third of the CPU of the trial's own command, because the
  agent tells ffmpeg to use one thread and decode keyframes only. One still a
  minute is 0.2 % of a core per camera.
- 20 cameras asked at once, with 4 workers: all answered in 1.5 s, the slowest
  in 0.8 s. A dead camera asked 10 times beside them: 503 within 0.5 s.
- Alone, a dead camera, or a stopped MediaMTX, is answered in about 0.05 s.
- A camera that has only just come up: 3.2 s, since MediaMTX holds the playlist
  back until it has a first segment.
- HLS passed on, one request after another: 41 MB in 3.7 s for 0.30 s of the
  agent's CPU. The agent used 60 MB of memory.
- Refused as they should be: every address without the secret or with a wrong
  one (401), every control call not on the list (403), a setting that runs a
  command (400). None reached MediaMTX. No secret was in the agent's log.

## Recording

`q6_record.py`

**Confirmed**, per path, through the API: fragmented MP4 files, playback by
time.

```json
{"record": true, "recordFormat": "fmp4", "recordPartDuration": "1s",
 "recordPath": "recordings/%path/%Y-%m-%d_%H-%M-%S-%f", "recordDeleteAfter": "0s"}
```

- Files are `recordings/cam-1/2026-12-20_22-26-51-524388.mp4`. About 1.8 GB an
  hour at 4 Mbit/s.
- MediaMTX killed in the middle of a file: that file still plays.
- `GET :9996/list?path=cam-1` gives the spans, the gap included.
  `GET :9996/get?path=&start=&duration=` across two files gave 5.04 s, 125
  frames, in about 0.1 s. A request reaching past a gap stops at the gap.
- **`recordDeleteAfter` is one day by default.** Set `0s` to keep everything;
  it reads back as an empty string.
- Removing the path keeps the files, but playback then answers `path 'cam-1' is
  not configured`.
- File names use the server's own clock: run it in UTC.

## HLS

`q7_hls.py`, `q7b_play.py`

The address is `http://host:8888/{path}/index.m3u8`.

| | `mpegts` | `fmp4` | `lowLatency` |
| --- | --- | --- | --- |
| Playlists | `main_stream.m3u8` | `video1_stream.m3u8`, `audio2_stream.m3u8` | as `fmp4` |
| Segments | `d09e4710c140_main_seg0.ts` | `…_video1_init.mp4`, `…_video1_seg0.mp4` | also `…_part51.mp4`, `gap.mp4` |
| H.265 | **500, no HLS at all** | works | works |

The prefix is random for each run of a stream. The variant is one setting for
the whole server. The first request after a quiet time took 2.2 to 4.4 s;
`hlsAlwaysRemux` avoids that.

**What our signed proxy needs.** Asked the ordinary way, MediaMTX answers with
a redirect (`?cookieCheck=1`) and a session; our proxy follows no redirects and
answers 502. With `hlsCDNSecret` set and `Authorization: Bearer <secret>` sent,
it answers 200 at once: no redirect, no session, no access check. So:

1. send that header upstream, and take the upstream address from the camera's
   record, not from the `/memfs/` pattern;
2. nothing else for ordinary HLS. The names pass the proxy's filter, and its
   real code (`serveHLSUpstream`, `rewriteHLSManifest`), given a transport that
   adds the header, played all three variants in ffmpeg, signed and unsigned
   (a throwaway Go test, not kept);
3. for *true* low latency only: pass `_HLS_msn` and `_HLS_part` through. The
   proxy drops them today.

**Recommendation:** `mpegts`, 2 s segments, always on: the same shape as today,
so players do not change along with the server. Its price is that a camera
sending H.265 has no HLS; such a camera is set to H.264 before it moves. Apple
devices also need HTTPS for low latency *(docs)*, which our proxy gives.

*Not verified:* hls.js in a browser, Safari.

## The ncstreamer camera app: not tested

It runs on the camera (AXIS M1145) and there was none at hand. Its own tests
run against MediaMTX, but no package has been confirmed on a camera. When one
is available, against a server with the settings of the draft stack:

1. It installs on the M1145's firmware (6.50 LTS), and starts by itself after a
   power cut.
2. RTMP with server `rtmp://host/live` and stream key `cam-N?token=<key>`: are
   `?` and `=` accepted in its key field?
3. SRT with `streamid=publish:live/cam-N:x:<key>`.
4. Whether it can do RTMPS, or SRT with a passphrase. Otherwise its key crosses
   the internet in clear.
5. A wrong key: it says so, and pauses between tries.
6. The network cable out for 10 s, 5 minutes and an hour: back without help, how
   soon, and with a right clock.
7. MediaMTX restarted; path removed and added again: back by itself.
8. H.264 profile, keyframe interval (2 s wanted) and frame rate as set, and its
   silent audio track, read from `/v3/paths/get/{path}`.
9. A still, HLS in Chrome and Safari, and a forward to an unlisted YouTube
   stream, for an hour.
10. The camera's CPU and temperature over 24 hours, with its own RTSP and web
    page still working.

# Part 2. The design

```text
 cameras ──RTMP / SRT push──▶ ┌─ streaming host (Portainer) ─────────┐
 cameras ◀──RTSP pull──────── │  MediaMTX ◀──▶ agent (ours)          │
 YouTube … ◀──forward──────── └───┬──────────────▲────────────────────┘
                                  │ "may this    │ private network:
                                  │  camera      │ control, HLS, stills
                                  ▼  publish?"   │
 browsers ◀─ web-next ◀───── API and its control service (Coolify host)
```

- **MediaMTX** moves video. Stock, pinned, replaceable.
- **The agent** is one small Go program of ours on the same host. It makes
  stills, passes HLS and the few control calls on to MediaMTX, and keeps things
  going while the API is away. It decides nothing.
- **The control service** is part of the API, not a new deployment. Everything a
  person or a program does goes through `/api/v1`; the website only wraps it.

## API operations

They follow [api-v1-conventions.md](api-v1-conventions.md): numeric ids,
`snake_case`, the error envelope, partial `PATCH`, write-only secrets, 404 for
a camera the caller may not see. "Account admin" includes a token of the
account with the scope, and NationCam staff.

**Ingest** (tag Cameras)

| Operation | Path | Who |
| --- | --- | --- |
| Add a camera (exists; its body grows) | `POST /accounts/{account_id}/cameras` | account admin, `write:cameras` |
| `get-camera-ingest` | `GET /cameras/{camera_id}/ingest` | account admin, `read:cameras` |
| `set-camera-ingest` | `PUT /cameras/{camera_id}/ingest` | account admin, `write:cameras` |
| `rotate-camera-stream-key` | `POST /cameras/{camera_id}/ingest/key` | account admin, `write:cameras` |
| Whether it is live (exists; its answer grows) | `GET /cameras/{camera_id}/status` | who may see the camera |

```jsonc
// POST /accounts/7/cameras and PUT /cameras/42/ingest: how the video arrives
{ "ingest": { "mode": "pull", "rtsp_url": "rtsp://user:pass@camera.example.com/stream1" } }
{ "ingest": { "mode": "push" } }
// "rtsp_url" at the top of a create stays, and means a pull. Both at once: 422.

// "ingest" in the answer of a create with push, of a switch to push, and of a
// key rotation. The key is shown this once.
{ "camera_id": 42, "mode": "push",
  "key": { "hint": "…9f3c", "created_at": "2027-01-10T15:00:00Z" },
  "publish": {
    "rtmp": { "server_url": "rtmp://ingest.nationcam.com/live", "stream_key": "cam-42?token=…" },
    "srt":  { "url": "srt://ingest.nationcam.com:8890?streamid=publish:live/cam-42:x:…" } } }

// GET /cameras/42/ingest: never a key, a password or a full source address
{ "camera_id": 42, "mode": "pull", "source_host": "camera.example.com", "applied": true }

// GET /cameras/42/status: "state" keeps its five values, the rest is new
{ "camera_id": 42, "state": "live", "since": "2027-01-10T15:02:11Z",
  "codecs": ["H264", "MPEG-4 Audio"], "warning": null }
```

- A rotated key ends the old one **at once**, and the camera using it is
  disconnected (the path is removed and put back).
- `applied: false` means the change is stored and the streaming server does not
  have it yet. Storing never waits for the streaming host.
- `warning` is a fixed sentence, such as "This camera sends H.265, which cannot
  be played here. Set it to H.264."

**Restreams: a paid add-on that only staff set** (tags Cameras and Staff)

| Operation | Path | Who |
| --- | --- | --- |
| `list-camera-restreams` | `GET /cameras/{camera_id}/restreams` | who may see the camera, `read:cameras` |
| `create-camera-restream` | `POST /staff/cameras/{camera_id}/restreams` | staff |
| `update-restream`, `delete-restream` | `PATCH`, `DELETE /staff/restreams/{restream_id}` | staff |

```jsonc
// POST. stream_key is write-only.
{ "name": "Company YouTube", "server_url": "rtmps://…/live2", "stream_key": "…", "enabled": true }
// in lists
{ "restream_id": 3, "name": "Company YouTube", "enabled": true, "state": "sending", "since": "…" }
```

- `state` is `sending`, `connecting`, `failing` or `off`. `sending` needs bytes
  that grew between two looks, because MediaMTX's own state is not enough.
- **The gate is the existing one**, `Deps.entitled`, with a new
  `plans.Need{Restreams: n}`. How many an account may have is
  `accounts.restream_slots`, set by staff with the account's plan and fed into
  `plans.Resolve`, which gives `Spec.Restreams`: 0 for a free, unpaid, frozen or
  ended account. Staff do not bypass it. The control loop asks `Resolve` again
  each time, so a freeze takes the forwards off with no code of its own.
- A restream makes the picture public. Creating one for a private camera needs
  `confirm_public: true`, else 422.
- Destinations are `rtmp`, `rtmps` or `srt` on public hosts only, by the host
  rule webhook addresses already have.

**Staff** (tag Staff, sign-in only)

| Operation | Path |
| --- | --- |
| `list-`, `create-`, `update-stream-server` | `GET`, `POST /staff/stream-servers`, `PATCH /staff/stream-servers/{stream_server_id}` |
| `list-stream-server-cameras` | `GET /staff/stream-servers/{stream_server_id}/cameras`: wanted against found, last error, codecs |
| `check-camera-ingest` | `POST /staff/cameras/{camera_id}/ingest/check`: a still and the state from the new server, whichever serves |
| `set-camera-serving` | `PUT /staff/cameras/{camera_id}/serving` `{ "engine": "restreamer" \| "mediamtx" }` |

**The access check**: `POST /stream-servers/{stream_server_id}/access`, called by
MediaMTX and nobody else.

- It is a v1 operation with a credential, not a second open one: HTTP Basic
  with that server's own secret makes a principal of a new kind, as the
  website's credential does, and that kind may call nothing else. It is not in
  the AI connector.
- `publish` is allowed when the path is one of ours on that server, the camera
  is a push camera that should be running, and SHA-256 of the key (`token`, or
  else `password`) equals the stored one, compared in constant time. `read` is
  allowed to the agent only, which needs it for one thing: the RTSP way to a
  still. It comes as protocol `rtsp`, user `agent`, and as password the
  HMAC-SHA256 of the text `mediamtx-read` under that server's agent secret, in
  hex (`readPassword` in `streamer/agent/stills.go`, with a test vector). Not
  the secret itself, because ffmpeg shows its command line to the host.
  Everything else is 401 with an **empty body**, since MediaMTX logs what we
  say.
- The request body holds a key: it is never logged, nor sent to error
  reporting. Every request comes from one address, so the limit on wrong keys
  is per path, and never locks out the right key.

## What is stored

Our PostgreSQL is the source of truth. MediaMTX's own list is a copy that may
vanish at any time.

| Where | What |
| --- | --- |
| `stream_servers` | id, name, agent address, public ingest host, enabled; the agent's secret (sealed) and the hash of its access-check secret |
| `camera_ingests`, one row per camera | `video_id` (key), `stream_server_id` (**which server holds it**), `mode`, the pull address (sealed) and its host in clear, the push key's SHA-256, last four characters and time of making, `serving` (does the site read it from here), last error |
| `camera_restreams` | id, `video_id`, name, address and key (sealed), enabled, who made it |
| `accounts.restream_slots` | how many restreams the account has paid for |
| `videos.src`, `videos.stream_id` | unchanged until Restreamer is gone: **that is the rollback** |

- *Sealed* is AES-256-GCM with a new key, `STREAM_SECRETS_KEY`, on the API only,
  bound to the row's id. Push keys are 32 random bytes, so a plain SHA-256 is
  enough. Losing the sealing key means entering every address again, so it is
  backed up with the database password.
- The path is `live/cam-{video_id}`: derived, not stored, and no secret.
- Whether a camera *should run* is not stored either. It is worked out from
  what we already have: `videos.status` is `pending` or `active`, and
  `billing_stopped_at` is empty.

What was settled when it was built (DAN-642), the simpler way each time:

- **The key** is 64 hexadecimal characters (`openssl rand -hex 32`), nothing else.
  Unset: one info line at boot. Not usable: one error line naming the variable.
  Either way the API starts and the tables are not used.
- **A sealed value** is a version byte, the nonce, then the ciphertext. It is
  bound to its table and column as well as its row, so an agent secret cannot
  pass for a camera address. A second key would be version 2.
- **A row's id comes before the row** (`NextStreamServerID`), because the value is
  sealed for it. No secret column is ever empty for a moment.
- **A restream's address and key are two sealed values**: a new key can be stored
  without reading the address, and an SRT address can itself hold a key.
- **Only the credential of the mode in use is kept.** The table refuses a pull
  without an address and a push that still has one. A way back to pull needs the
  address again.
- **A server that holds a camera cannot be deleted**; deleting a camera takes its
  ingest and restreams along.
- **`last_error` is a sentence of ours**, never the server's words, which can
  carry an address.
- **`streamOf` is `camstream.StreamOf`**, a package of its own because `handler`,
  `apiv1` and `billing` all ask it. It does not read `camera_ingests` yet: every
  answer is Restreamer or outside. Feature 4 adds the `serving` row to what it
  is given and the agent's header to what it gives.
- **Billing's list of an account's streams** (`ListAccountStreams`) still picks its
  cameras by `stream_id IS NOT NULL` in SQL, before `streamOf` is asked for each.
  Feature 3 widens it to cameras with an ingest.

**The control loop**, one per streaming server, holding a PostgreSQL advisory
lock so that only one API process runs it:

1. Work out every path that should exist, complete.
2. Every 15 s ask the server for its start time, path list and live states.
3. `replace` each path that is missing or whose settings changed since they
   were last sent (a hash in memory; after an API start, all of them, which
   interrupts nothing). Remove paths that are not ours. Never `PATCH`.
4. An operation that changes a camera wakes the loop for that camera instead of
   waiting. Commands from billing keep the account's lock, as today.

A restarted MediaMTX is noticed within 15 s, and at 60 ms each 54 cameras go
back in about 4 s. Pushing cameras are refused meanwhile and try again.

## What replaces what

| Restreamer today | Then |
| --- | --- |
| `createIngestStream` (`handler/stream.go`), behind `apiv1.Streams.Create` | The camera's row and its `camera_ingests` row are written in one transaction, then the loop is woken. A failure of the streaming host no longer fails, or half-makes, a camera |
| `Command(stop)`, `Command(start)`: pause and resume, billing freeze, seats, review reject | Path removed (a publisher is cut off in 0.1 s) or put back. The same interface, so `billing.Syncer` keeps its rules. While a camera is on both servers, both get the command |
| `Delete` | Path removed with the row; archived photos are not touched |
| `/me/videos/status` and the v1 status: one call per camera | One `ListPaths` per server, kept 15 s. `available` is live, not `available` is offline, no answer is `unknown` |
| `memfs/{id}.jpg` behind `StillFor` | `GET {agent}/stills/live/cam-{id}.jpg`. Dewarp, watermark and resizing stay where they are |
| `HasStill`, `hlsPublicSrc`, `stream-token`, `stream.m3u8`, all keyed on the `/memfs/` pattern | One function, `streamOf(row)`, says which engine serves a camera and gives the HLS base, still address and header. It replaces every use of `memfsHLS` |
| The HLS proxy's upstream | `{agent}/hls/live/cam-{id}/…` with the agent's secret. Signing, visibility and Referer rules do not change |
| `first_src` on locations and states | `/api/hls/{id}/index.m3u8` for a camera served by MediaMTX. `streamPoster` in `web-next` already turns that into `poster.jpg` |
| `GET /streams` and the admin Streams tab | `list-stream-server-cameras` |

Cameras on an outside stream (`still_src`) have nothing to do with either
engine and stay as they are.

## Deployment

MediaMTX runs on a Portainer-managed server that is **not** the Coolify host of
the API. The stack is
[streamer/portainer-stack.yml](../streamer/portainer-stack.yml): MediaMTX, the
agent, their settings, and secrets as Portainer variables. The steps for the
owner are in [streamer/README.md](../streamer/README.md). `check_stack.py` and
`check_agent.py` ran its MediaMTX settings on the real binary; CI builds the
agent's image and starts the stack file itself in Docker with a test camera
(`check_containers.sh`). **It has not run on the real host**: that needs the
host, the tunnel and the DNS name.

**Ports**

| Port | Public | Why |
| --- | --- | --- |
| 1935/tcp RTMP, 8890/udp SRT | **yes** | cameras push from addresses we do not know |
| 8080/tcp agent | private network only | the API's one way in |
| 9997 control API, 9998 metrics | never published | inside the stack, for the agent |
| 8888 HLS | never published | viewers go through our signed proxy |
| 8554 RTSP | not published | pulls go outwards; the agent reads inside the stack |
| 9996 playback | off | until recordings are a feature |
| WebRTC | off | not used; it would need public ports of its own |

**The control API is never on the internet.** Whoever reaches it owns every
camera on the server: it shows stream keys, redirects cameras, and has settings
that run commands on the host (`runOnInit` and its kin). Ways across the two
hosts:

| Way | For | Against |
| --- | --- | --- |
| **A private network between the hosts (WireGuard)** | Nothing can be reached from outside; one thing to set up; carries HLS and stills too | Needs access to both hosts; if the tunnel is down, so is the link |
| An authenticated reverse proxy with TLS | No tunnel | A public door to the most sensitive part; a leaked secret is enough |
| A tunnel service | Easy | Another company carries all our video |

**Recommendation: WireGuard, and the agent behind it.** The agent listens on
the tunnel's address only, wants its own secret as well, and passes on only
`/v3/info`, `/v3/paths/*` and `/v3/config/paths/{list,get,replace,delete}`,
refusing any body with a setting outside the short list we use. One leaked
secret then opens nothing from outside.

What was settled when it was built (DAN-640), the simpler way each time:

- **`/v3/paths/*` is four reads by name:** `list`, `get`, `static-sources/get`
  (why a pull fails) and `forward-dests/list` (whether bytes grow).
- **The short list of settings** is `source`, `sourceOnDemand`, `rtspTransport`,
  `maxReaders` and `forward`, checked and written anew. `source` is required, as
  its default would quietly turn a pulled camera into a pushing one. The
  recording settings join when recording is a feature with a volume.
- **A path is `live/cam-{number}`** in every request, nothing else.
- **A call that is not passed on answers 403**, not 404: the API's client reads a
  404 as "no such path".
- **One still per camera at a time**, shared by all who ask meanwhile. 4 workers
  for segments and 2 more for RTSP, so slow cameras never hold up the others;
  18 s at most, inside the API's 20 s for a capture.
- **HLS queries are dropped.** True low latency would need two of them; we do not
  use it.
- **No volume yet.** The agent keeps nothing until feature 5.
- **The image is not in a registry.** The owner builds it on the host from the
  merged commit. Publishing it is a decision of its own.

If the owner cannot install WireGuard,
the second way with client certificates is the fallback; the agent does not
change.

To settle on the hosts, *not verified*: that containers on the Coolify host
reach the tunnel's address; that Docker starts after WireGuard (it cannot bind
an address that is not there yet); that MediaMTX sees cameras' real addresses
through Docker; the link's speed, since every viewer costs 4 Mbit/s across it.

**The access check goes the other way over the public address**,
`https://…/api/v1/stream-servers/1/access`, with the shared secret as HTTP
Basic, which MediaMTX sends when it is in the address. TLS protects the keys
inside, and it works without the tunnel.

**Stills are made on the streaming host** by the agent, next to the video: a
JPEG of about 300 KB crosses the link instead of a 1 MB segment, and ffmpeg
stays out of the API. The API **pulls** them on its present schedule. The
archive's layout, the watermark and retention do not change.

**When the link between the hosts is down**

| | What happens | Kept safe by |
| --- | --- | --- |
| Cameras | Stay connected; pulls and forwards go on | MediaMTX needs nothing from us while it runs |
| Playback | Stops. The player retries | nothing: the site is on the other host |
| Status | `unknown`, not `offline` | the table above |
| **Capture** | The API gets no stills | **The agent's store.** For each camera of a paying account the agent takes the photo itself, at the camera's interval, and keeps 72 hours on disk. When the link is back the archive fetches the minutes it lacks and files each under its own minute. It only adds: a frame that exists is never replaced |
| A pushing camera that connects | Not affected if only the tunnel is down. If the API itself is down: refused | The agent answers the check itself then, for keys it saw accepted within 7 days |
| MediaMTX restarts meanwhile | It comes back empty | The agent keeps the last list it was given (readable by it alone) and puts it back |

The last three are feature 5, and **no paying customer's camera moves before
it is done**. Without them an outage would be a hole in an archive.

## Migration

One camera at a time. **Two rules hold at every step:** the camera's Restreamer
process keeps running until its archive has come from the new server for a
week; and a capture that fails on one server is tried on the other in the same
minute.

| Step | What | Way back |
| --- | --- | --- |
| 0 | Features 1 to 6 are live. The streaming host's address is allowed wherever a customer's firewall lists Restreamer's. The camera allows two RTSP sessions, and its uplink carries a second stream | nothing has changed yet |
| 1 | Read the camera's address from Restreamer's process, store it sealed, and add the path. `serving` stays off: site and archive still read Restreamer | remove the row |
| 2 | 24 hours side by side. `check-camera-ingest` is good, the codec is H.264, and the agent has made a still for every capture minute | remove the row |
| 3 | `set-camera-serving mediamtx`. Playback, stills and archive read the new server; a failed still falls back to Restreamer | `set-camera-serving restreamer`: one column, seconds. Even redeploying an older API works, since `videos.src` never changed |
| 4 | After 7 days with every photo present, **stop** the Restreamer process. Do not delete it | start it, see its still, then switch back. In that order |
| 5 | When every camera has been on step 4 for 30 days: delete the processes, retire Restreamer | none; the owner says when |

- **Which first:** a test camera of our own; then NationCam's own public cameras
  (no account); then accounts not on a plan; then paying accounts at 15
  minutes, then at 5 and 1. One a day at first, then in small groups.
- **A camera that allows one RTSP session** cannot run side by side. It moves in
  the minutes between two captures: stop Restreamer, start here, compare the
  still, or go back before the next capture is due. A camera at 1 minute cannot
  do that without a gap: it keeps Restreamer until someone has made it accept
  two sessions, or it pushes instead.
- A freeze, a pause or a rejection during steps 1 to 4 acts on both servers.
- No step touches the archive's files.
- *Not verified:* that Restreamer gives the stored address back with its
  password. If it does not, the addresses must come from whoever has them.

# Part 3. The remaining features

One pull request each, in this order. 1 and 2 can go side by side.

1. **The agent and its image.** Built (DAN-640): the agent, the image, the
   stack, the steps for the owner, all proven locally and in CI. *Left, and it
   needs the owner:* the host, the DNS name `ingest.nationcam.com` and both ends
   of the tunnel; then the stack started there, and a still and HLS of a test
   camera fetched over the tunnel. TLS for the public ports is not decided.
2. **What is stored, and one place that says where a camera streams.** Built
   (DAN-642): `streamOf` replaces every `/memfs/` test in the API; the tables,
   the sealing and `STREAM_SECRETS_KEY` exist, and nothing writes them. *Left:*
   the owner sets the key on the `api` service before feature 3 is used.
3. **The control loop and the access check.** *Outcome:* a camera's row becomes
   a working path within seconds, survives a MediaMTX restart, and pause,
   freeze, reject and delete act on it. *Scope:* the loop on
   `api/internal/mediamtx`, `Streams` for both engines, the access operation and
   its credential, the stream-server operations. Needs 1 and 2.
4. **Playback, stills and status from MediaMTX.** *Outcome:* a camera with
   `serving` on plays through the signed proxy, public and private, has stills
   and an archive with the fallback to Restreamer, and a right badge; checked in
   Chrome and Safari. *Scope:* proxy upstream, `StillFor`, status, `first_src`,
   `set-camera-serving`. Needs 3.
5. **No hole in the archive when the link breaks.** *Outcome:* with the tunnel
   cut for an hour, and MediaMTX restarted in that hour, every photo of a paying
   camera is there afterwards. *Scope:* the agent's store and saved list, the
   access check's fallback, filling in missing minutes in `archive`. Needs 4.
6. **Migration tools.** *Outcome:* staff move a camera through steps 1 to 4, and
   back, from the API. *Scope:* reading the address from Restreamer,
   `check-camera-ingest`, the side-by-side count of stills, the step each camera
   is on. Needs 4.
7. **Push, in the API.** *Outcome:* a customer makes a push camera, gets its key
   once, and rotates it. *Scope:* the ingest operations and the growing status;
   the conventions document. The ncstreamer list above is run here. Needs 4.
8. **The screens.** *Outcome:* pull or push in the add-camera form, the key shown
   once, stream servers and moves for staff. *Scope:* `web-next` only. Needs 6
   and 7.
9. **The move itself.** *Outcome:* every camera is on step 4, and new cameras are
   made on MediaMTX only. No code but fixes. Needs 5 and 6, and the owner's word
   before the first paying account.
10. **Restreams.** *Outcome:* staff put a paying camera on YouTube, and a freeze
    takes it off. *Scope:* table, operations, the gate, state from byte counts,
    a small staff screen; proven on a real YouTube stream over RTMPS. Needs 4.
11. **Restreamer retired.** *Outcome:* its client, its settings and the use of
    `videos.stream_id` are gone. Needs step 5 of the migration.

Later, not part of this build: recording and playback by time, low latency, a
second streaming server (the tables already allow one).

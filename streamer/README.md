# streamer

Everything for the streaming host that will replace Restreamer with stock
MediaMTX. The findings and the design are in
[docs/streaming-mediamtx.md](../docs/streaming-mediamtx.md). Nothing here runs
in production yet, and no camera uses it.

- `agent/`: our small program beside MediaMTX (Go, standard library only).
- `portainer-stack.yml`: the stack, MediaMTX's settings included.
- `trial/`: the scripts behind every number in the document, and the checks.

[Set up the host](#set-up-the-streaming-host) · [The agent](#the-agent) ·
[Run the checks](#run-the-checks)

# Set up the streaming host

For the owner. You need a Linux server managed by Portainer (standalone
Docker, 64-bit Intel or AMD), root access to it **and** to the Coolify host, and
the DNS of nationcam.com. **None of this has been tried on the real hosts
yet**; the stack itself is started by CI on every pull request.

The addresses below are proposals. Anything unused will do.

| | Coolify host (the API) | Streaming host |
| --- | --- | --- |
| Address in the tunnel | `10.77.0.1` | `10.77.0.2` |
| Tunnel port | none | 51820/udp |

## 1. The tunnel (WireGuard)

Everything between the API and the streaming host goes through it. On **both**
hosts (Debian or Ubuntu), as root:

```bash
apt install wireguard curl
umask 077; wg genkey | tee /etc/wireguard/private.key | wg pubkey
```

That prints the host's *public* key. It goes into the **other** host's file. The
private key never leaves its host.

`/etc/wireguard/wg0.conf` on the **streaming host**:

```ini
[Interface]
Address = 10.77.0.2/24
ListenPort = 51820
PrivateKey = <this host's private key>

[Peer]
# the Coolify host
PublicKey = <the Coolify host's public key>
AllowedIPs = 10.77.0.1/32
```

`/etc/wireguard/wg0.conf` on the **Coolify host**:

```ini
[Interface]
Address = 10.77.0.1/24
PrivateKey = <this host's private key>

[Peer]
# the streaming host
PublicKey = <the streaming host's public key>
Endpoint = <the streaming host's public address>:51820
AllowedIPs = 10.77.0.2/32
PersistentKeepalive = 25
```

Then on both, `chmod 600 /etc/wireguard/wg0.conf`, and start it, now and at
every boot: `systemctl enable --now wg-quick@wg0`. Check from the Coolify host: `ping -c 3 10.77.0.2`.

**On the streaming host only**, make Docker wait for the tunnel, because the
agent cannot listen on an address that is not there yet:

```bash
mkdir -p /etc/systemd/system/docker.service.d
printf '[Unit]\nWants=wg-quick@wg0.service\nAfter=wg-quick@wg0.service\n' \
  > /etc/systemd/system/docker.service.d/after-wireguard.conf
systemctl daemon-reload
```

## 2. DNS

An `A` record `ingest.nationcam.com` with the streaming host's public address.
`*.nationcam.com` already points at the Coolify host, so without this record the
name leads to the wrong server. If the DNS provider offers to proxy the record
(Cloudflare's orange cloud), turn that off: it does not carry RTMP or SRT.

## 3. Ports

In the server's own firewall *and* in the hosting provider's:

| Port | Open to | Why |
| --- | --- | --- |
| 1935/tcp | everyone | cameras push here by RTMP |
| 8890/udp | everyone | cameras push here by SRT |
| 51820/udp | the Coolify host's address only | the tunnel |
| SSH, and Portainer's own port | you | administration |

**These stay closed:** 8080 (the agent), 9997 (MediaMTX's control API: whoever
reaches it owns every camera), 9998, 8888, 8554, 9996. The stack publishes none
of them except 8080, and that on the tunnel's address only. Do not add them to
its `ports`. Docker's published ports go around `ufw`, so a firewall rule would
not save you.

Outgoing, the host must reach the cameras (RTSP, usually 554/tcp) and
`https://nationcam.com`.

## 4. The agent's image

It is not published anywhere. Build it on the streaming host, from the merged
commit (the short id shown on GitHub):

```bash
docker build -t nationcam-agent:<commit> \
  "https://github.com/itkujo/nationcam.git#<full commit id>:streamer/agent"
```

`nationcam-agent:<commit>` is then `AGENT_IMAGE`. For a later version, build
under the new commit and change the variable.

## 5. The stack

Portainer → Stacks → Add stack → name it `streaming` → paste
[portainer-stack.yml](portainer-stack.yml) → fill in the variables → Deploy.
Leave "Re-pull image" off: the agent's image exists on this host only. If
Portainer does not know `content` under `configs`, it is too old: update it.

| Variable | Value |
| --- | --- |
| `PRIVATE_ADDRESS` | `10.77.0.2` |
| `AGENT_IMAGE` | `nationcam-agent:<commit>` from step 4 |
| `AGENT_SECRET` | a new `openssl rand -hex 32` |
| `HLS_SECRET` | another one |
| `API_ACCESS_URL` | `https://mediamtx:<a third one>@nationcam.com/api/v1/stream-servers/1/access` |
| `STILL_WORKERS` | leave it out |

Keep `AGENT_SECRET` and the secret inside `API_ACCESS_URL` in the password
manager: the API needs both when it is connected. Do not send them by mail or
chat.

There is no volume and nothing to back up: neither program keeps anything.

## 6. Is it up?

On the streaming host, `docker ps` shows two containers and the agent as
`healthy`. Then **from the Coolify host**:

```bash
read -rs AGENT_SECRET    # paste it, Enter; nothing is shown
ask() { curl -sS -H "Authorization: Bearer $AGENT_SECRET" "$@"; echo; }

ask http://10.77.0.2:8080/health
#   {"mediamtx":{"version":"v1.22.1",…},"status":"ok"}
curl -sS http://10.77.0.2:8080/health
#   {"error":"wrong or missing secret","status":"error"}
```

The same from inside a container on the Coolify host, which is where the API
will ask from: `docker run --rm curlimages/curl -sS http://10.77.0.2:8080/health`
must answer "wrong or missing secret" too. If it does not answer, the
containers cannot reach the tunnel; that has to be solved first.

**From anywhere else** (your own computer), only the camera port answers:

```bash
nc -vz -w 3 ingest.nationcam.com 1935      # succeeds
for p in 8080 9997 9998 8888 8554; do nc -vz -w 3 ingest.nationcam.com $p; done   # every one fails
```

With a test camera that speaks RTSP (not a customer's), a still:

```bash
P=http://10.77.0.2:8080
ask -d '{"source":"rtsp://user:pass@camera-address/stream"}' $P/v3/config/paths/replace/live/cam-1
sleep 10; ask -o still.jpg $P/stills/live/cam-1.jpg; file still.jpg
ask $P/v3/paths/static-sources/get/live/cam-1     # when it fails: "lastError" says why
ask -X DELETE $P/v3/config/paths/delete/live/cam-1
```

A camera that *pushes* is refused until the API has the access check (feature 3
of the build). That is right, not a fault.

| Seen | Likely |
| --- | --- |
| the agent does not start: `cannot assign requested address` | the tunnel was not up; `wg show`, then start the stack again |
| the agent restarts all the time | its log names the variable that is missing or too short |
| health: `MediaMTX does not answer` | the log of the `mediamtx` container |

**Not there yet:** TLS on the public ports. A key a camera sends by plain RTMP
can be read on the way. It needs a certificate for `ingest.nationcam.com` and a
decision about which cameras can do RTMPS; see the document, "The ncstreamer
camera app".

# The agent

Every request carries `AGENT_SECRET`, as `Authorization: Bearer …` or as the
password of HTTP Basic (which `api/internal/mediamtx` sends). Without it the
answer is 401, for `/health` too. A path is always `live/cam-{number}`.

| Request | Answer |
| --- | --- |
| `GET /health` | 200 with MediaMTX's version, or 503 when it does not answer |
| `GET /stills/live/cam-42.jpg` | a JPEG made now; `X-Still-From` says `segment` or `rtsp` |
| `GET /hls/live/cam-42/{file}` | MediaMTX's file, for the API's signed proxy |
| `GET /v3/info`, `/v3/paths/list`, `/v3/paths/get/{path}`, `/v3/paths/static-sources/get/{path}`, `/v3/paths/forward-dests/list?path=` | passed on |
| `GET /v3/config/paths/list`, `/v3/config/paths/get/{path}`, `POST /v3/config/paths/replace/{path}`, `DELETE /v3/config/paths/delete/{path}` | passed on |
| anything else under `/v3/` | 403, and MediaMTX is not asked |

- `replace` takes `source` (required: `publisher`, `rtsp://` or `rtsps://`),
  `sourceOnDemand`, `rtspTransport`, `maxReaders` and `forward` (`rtmp://`,
  `rtmps://`, `srt://`). Any other setting is 400.
- A still answers 404 for a camera MediaMTX does not have, 503 "the camera sends
  no video" for one that is down, 503 with `Retry-After` when every worker is
  taken for 18 s, and 502 when no picture could be made.
- Errors are `{"status":"error","error":"…"}`, MediaMTX's own shape.
- `/v3/paths/forward-dests/list` and `/v3/config/paths/get` answer stream keys in
  clear. Never log or pass those on.

# Run the checks

```bash
cd streamer/agent && go test ./...
```

`trial/check_containers.sh <image>` starts the stack in Docker with a test
camera (Linux; CI runs it).

The rest needs Python 3.11 or later (standard library only), `ffmpeg` and
`ffprobe` on `PATH`, and MediaMTX **v1.22.1** from its
[release page](https://github.com/bluenviron/mediamtx/releases/tag/v1.22.1);
check the archive against the release's `checksums.sha256`. The scripts use
127.0.0.1 only and stop what they started. Logs and recordings go to `LAB`: an
empty folder outside the repository, which you delete afterwards. The
trial ran on Windows; `proc.py` has a Linux half that nobody has run yet.

```bash
export MTX=/path/to/mediamtx LAB=/path/to/empty/folder
cd streamer/trial
python check_agent.py      # the agent before the stack's MediaMTX; also needs Go
python q1_restart.py       # what survives a restart
python q1b_disruption.py   # which changes interrupt a running camera
python q1c_poisoned.py     # what a refused change does to the other cameras
python q2_forward.py       # sending a camera on over RTMP
python q3_load.py pull     # CPU and memory; also rtmp, srt, and "hls", "forward"
python q4_auth.py          # the access check
python q5_stills.py        # ways to get a JPEG
python q6_record.py        # recording and playback by time
python q7_hls.py           # HLS addresses, names, variants
python q8_reconnect.py     # a camera coming back; removing a path
python check_stack.py      # the settings in portainer-stack.yml
```

`q3_load.py` measures CPU: run nothing else beside it. `q7b_play.py` keeps a
camera up while another command runs against its HLS.

The Go client's test payloads, and the client against a real server (start
MediaMTX with `trial/mediamtx.trial.yml` for the second):

```bash
python capture_payloads.py ../../api/internal/mediamtx/testdata
MEDIAMTX_TEST_URL=http://127.0.0.1:9997 go test ./internal/mediamtx   # in api/
```

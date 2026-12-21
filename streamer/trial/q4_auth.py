"""Per-camera publish keys and private playback through MediaMTX's HTTP auth."""
import json
import subprocess
import sys
import lab

LOG = lab.LAB / "auth.jsonl"
LOG.unlink(missing_ok=True)
AUTH = {"MTX_AUTHMETHOD": "http",
        "MTX_AUTHHTTPADDRESS": "http://mediamtx:sharedsecret@127.0.0.1:9000/mediamtx/auth"}
BASIC = {"Authorization": "Basic bmF0aW9uY2FtOmFwaXNlY3JldA=="}  # nationcam:apisecret


def api(method, path, body=None):
    st, _, raw = lab.http(method, lab.API + path, body, BASIC)
    return st, (json.loads(raw) if raw else None)


def online(p):
    st, r = api("GET", f"/v3/paths/get/{p}")
    return r if st == 200 and r["available"] else None


def seen(clear=True):
    rows = [json.loads(x) for x in LOG.read_text().splitlines()] if LOG.exists() else []
    if clear:
        LOG.write_text("")
    return [r for r in rows if r["action"] != "api"]


def tries(what, name, url, path, secs=6):
    """Publish for a while; did the path come online?"""
    seen()
    p = lab.publish(name, url)
    end = lab.time.time() + secs
    up = None
    while lab.time.time() < end and not up and p.poll() is None:
        up = online(path)
        lab.time.sleep(0.2)
    got = seen()
    print(f"{what:58} {'PUBLISHING' if up else 'refused'}   callback answers {[g['answer'] for g in got]}")
    return p, got


lab.make_clip()
auth = lab.start("auth", [sys.executable, lab.HERE / "auth_server.py"], {"VIEWER_SECS": "8"})
lab.start("server", [lab.MTX, lab.HERE / "mediamtx.trial.yml"], AUTH)
lab.wait("server", lambda: api("GET", "/v3/info")[0] == 200)
lab.show("control API without credentials", lab.api("GET", "/v3/paths/list"))
for n in ("cam-1", "cam-2", "live/cam-3"):
    api("POST", f"/v3/config/paths/add/{n}", {"source": "publisher"})
print()

R, S = "rtmp://127.0.0.1:1935", "srt://127.0.0.1:8890"
p, got = tries("RTMP, cam-1 with its key (?token=)", "p1", f"{R}/cam-1?token=key-one", "cam-1")
lab.show("what the callback received (RTMP publish)", got[-1])
src = online("cam-1")["source"]
lab.show("the path's source is the callback's id", src["id"] == got[-1]["id"])
print()
tries("RTMP, cam-2 with cam-1's key", "p2", f"{R}/cam-2?token=key-one", "cam-2")
tries("RTMP, cam-2 without a key", "p2", f"{R}/cam-2", "cam-2")
tries("RTMP, a path nobody added, with a key", "p2", f"{R}/cam-404?token=key-one", "cam-404")
p3, _ = tries("RTMP, user= and pass= form", "p2", f"{R}/cam-2?user=x&pass=key-two", "cam-2")
lab.stop(p3)
lab.wait("cam-2 gone", lambda: not online("cam-2"))
p3, _ = tries("RTMP, server URL /live and stream key cam-3?token=...", "p3", f"{R}/live/cam-3?token=key-three", "live/cam-3")
lab.stop(p3)
p2, got = tries("SRT, cam-2 with its key in the stream id", "p2", f"{S}?streamid=publish:cam-2:x:key-two&pkt_size=1316", "cam-2")
lab.show("what the callback received (SRT publish)", got[-1])
print()
lab.stop(p2)
lab.wait("cam-2 gone", lambda: not online("cam-2"))
tries("SRT, cam-2 with a wrong key", "p2", f"{S}?streamid=publish:cam-2:x:nope&pkt_size=1316", "cam-2")

# A key that is taken away does not end a session that is already open; the
# session has to be closed through the control API.
st, _ = api("POST", f"/v3/rtmp/conns/kick/{src['id']}")
lab.time.sleep(1)
lab.show("kick the publisher by the id the callback saw: status, still online", [st, bool(online("cam-1"))])
p, _ = tries("RTMP, cam-1 again", "p1", f"{R}/cam-1?token=key-one", "cam-1")


def read(url):
    r = subprocess.run(["ffprobe", "-v", "error", "-rtsp_transport", "tcp", "-show_entries",
                        "stream=codec_name", "-of", "csv=p=0", url], capture_output=True, text=True, timeout=30)
    return r.returncode == 0


print()
seen()
print("RTSP read, no credential:   ", "played" if read("rtsp://127.0.0.1:8554/cam-1") else "refused")
print("RTSP read, viewer:          ", "played" if read("rtsp://x:viewer@127.0.0.1:8554/cam-1") else "refused")
lab.show("callbacks", [{k: g[k] for k in ("answer", "action", "protocol", "path", "user", "password", "id", "userAgent")} for g in seen()])

H = "http://127.0.0.1:8888/cam-1/index.m3u8?cookieCheck=1"
lab.show("HLS, no credential", lab.http("GET", H)[0])
st, _, body = lab.http("GET", H, headers={"Authorization": "Bearer viewer"})
lab.show("HLS with 'Authorization: Bearer viewer'", [st, body.decode()])
variant = next(x for x in body.decode().splitlines() if x and not x.startswith("#"))
seen()
out = []
t0 = lab.time.time()
while lab.time.time() - t0 < 11:
    out.append((round(lab.time.time() - t0), lab.http("GET", "http://127.0.0.1:8888/cam-1/" + variant)[0]))
    lab.time.sleep(2)
lab.show("media playlist over time (second, status); expireAt was 8 s", str(out))
lab.show("callbacks made by those requests", len(seen()))

lab.stop(auth)
lab.time.sleep(4)
b = lambda: [x for x in (lab.LAB / "server.log").read_text(errors="replace").splitlines() if "closed" in x or "WAR" in x][-3:]
q = lab.publish("p9", f"{R}/cam-2?token=key-two")
lab.time.sleep(6)
lab.show("a new publisher while it is down", ["exited" if q.poll() is not None else "running", *b()])
auth = lab.start("auth", [sys.executable, lab.HERE / "auth_server.py"])
lab.wait("api", lambda: api("GET", "/v3/info")[0] == 200)
o = online("cam-1")
lab.show("cam-1 after the callback server came back: available since", o and o["availableTime"])

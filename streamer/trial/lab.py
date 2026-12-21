"""Shared helpers for the MediaMTX trial (standard library only).

Set MTX to the mediamtx binary and LAB to an empty scratch folder outside the
repository. ffmpeg and ffprobe must be on PATH. Everything listens on
127.0.0.1.
"""
import atexit
import contextlib
import json
import os
import pathlib
import subprocess
import sys
import time
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
MTX = os.environ.get("MTX", "mediamtx")
LAB = pathlib.Path(os.environ["LAB"]).resolve()
API = "http://127.0.0.1:9997"
CLIP = LAB / "clip.mp4"
_procs = []


def start(name, args, env=None):
    """Start a program, its output in LAB/<name>.log; stopped at exit."""
    log = open(LAB / f"{name}.log", "ab")
    p = subprocess.Popen([str(a) for a in args], cwd=LAB, stdin=subprocess.DEVNULL,
                         stdout=log, stderr=log, env={**os.environ, **(env or {})})
    _procs.append(p)
    return p


def stop(p):
    if p.poll() is None:
        p.terminate()
        with contextlib.suppress(subprocess.TimeoutExpired):
            p.wait(10)
    if p.poll() is None:
        p.kill()
        p.wait(10)


@atexit.register
def stop_all():
    for p in reversed(_procs):
        stop(p)


def http(method, url, body=None, headers=None, timeout=20):
    """(status, headers, bytes); an HTTP error is an answer, not an exception.
    Redirects are not followed."""
    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *a, **k):
            return None
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method,
                                 headers={"Content-Type": "application/json", **(headers or {})})
    try:
        with urllib.request.build_opener(NoRedirect).open(req, timeout=timeout) as r:
            return r.status, r.headers, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.headers, e.read()


def api(method, path, body=None, base=API):
    st, _, raw = http(method, base + path, body)
    return st, (json.loads(raw) if raw else None)


def wait(what, fn, timeout=30):
    end = time.time() + timeout
    while time.time() < end:
        try:
            v = fn()
            if v:
                return v
        except OSError:
            pass
        time.sleep(0.1)
    sys.exit(f"timed out waiting for {what}")


def server(name="server", conf=None, extra=None):
    """Start the server under test. extra: MTX_* environment overrides."""
    p = start(name, [MTX, conf or HERE / "mediamtx.trial.yml"], extra)
    wait("control API", lambda: api("GET", "/v3/info")[0])
    return p


def ready(path, base=API):
    """The path when it has video. Not "online": for a pulled source that is
    true even while the camera cannot be reached."""
    st, p = api("GET", f"/v3/paths/get/{path}", base=base)
    return p if st == 200 and p["available"] else None


def make_clip():
    """20 s of 1080p25 H.264 at a steady 4 Mbit/s, keyframe every 2 s, with a
    silent AAC track: about what a camera on our sites sends."""
    if CLIP.exists():
        return
    subprocess.run(["ffmpeg", "-v", "error", "-y",
                    "-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=25,noise=alls=12:allf=t",
                    "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
                    "-t", "20", "-c:v", "libx264", "-preset", "veryfast", "-profile:v", "main",
                    "-pix_fmt", "yuv420p", "-b:v", "4M", "-minrate", "4M", "-maxrate", "4M",
                    "-bufsize", "4M", "-x264-params", "nal-hrd=cbr:force-cfr=1", "-g", "50", "-keyint_min", "50", "-sc_threshold", "0",
                    "-bf", "0", "-c:a", "aac", "-b:a", "64k", str(CLIP)], check=True)


def publish(name, url):
    """Loop the clip to url without re-encoding, at its own speed."""
    if url.startswith("rtsp"):
        fmt = ["-f", "rtsp", "-rtsp_transport", "tcp"]
    elif url.startswith("rtmp"):
        fmt = ["-f", "flv"]
    else:
        fmt = ["-f", "mpegts"]
    return start(name, ["ffmpeg", "-v", "warning", "-re", "-stream_loop", "-1", "-i", CLIP,
                        "-c", "copy", *fmt, url])


def camera():
    """The second MediaMTX with the clip on rtsp://127.0.0.1:18554/cam."""
    make_clip()
    p = start("camera", [MTX, HERE / "camera.yml"])
    wait("camera", lambda: api("GET", "/v3/info", base="http://127.0.0.1:19997")[0])
    publish("camera-clip", "rtsp://127.0.0.1:18554/cam")
    wait("camera clip", lambda: ready("cam", base="http://127.0.0.1:19997"))
    return p


CAMERA_URL = "rtsp://127.0.0.1:18554/cam"


def show(title, value):
    print(f"\n## {title}")
    print(value if isinstance(value, str) else json.dumps(value, indent=2))

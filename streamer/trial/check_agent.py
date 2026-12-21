"""The agent in front of the real MediaMTX with the settings of
../portainer-stack.yml, on 127.0.0.1: what it serves, what it refuses, and what
a still costs. Builds ../agent, so it also needs Go."""
import concurrent.futures
import hashlib
import hmac
import json
import os
import random
import re
import statistics
import subprocess
import sys
import textwrap
import time
import lab
import proc

AGENT = "http://127.0.0.1:18080"
SECRET, HLS_SECRET = "agent-" + "a1" * 32, "hls-" + "b2" * 32
AUTH = {"Authorization": "Bearer " + SECRET}
READ = hmac.new(SECRET.encode(), b"mediamtx-read", hashlib.sha256).hexdigest()
bad = []


def check(what, ok, more=""):
    print("ok  " if ok else "FAIL", what, more, flush=True)
    if not ok:
        bad.append(what)


def ask(method, path, body=None, headers=AUTH):
    t = time.perf_counter()
    st, h, raw = lab.http(method, AGENT + path, body, headers, timeout=30)
    return st, h, raw, time.perf_counter() - t


def still(n):
    return ask("GET", f"/stills/live/cam-{n}.jpg")


def log():
    return (lab.LAB / "agent.log").read_text(encoding="utf-8")


def bench(what, n, came_from, times=int(os.environ.get("TRIES", "10"))):
    wall, before = [], len(re.findall("ffmpeg_cpu_ms", log()))
    for _ in range(times):
        st, h, jpeg, t = still(n)
        if st == 200 and jpeg[:2] == b"\xff\xd8" and h["X-Still-From"] == came_from:
            wall.append(t)
        time.sleep(random.uniform(0, 2))  # a random point between two keyframes
    cpu = [int(x) / 1000 for x in re.findall(r'"ffmpeg_cpu_ms":(\d+)', log())[before:]]
    check(f"still from {what}: {len(wall)} of {times}", len(wall) == times,
          f"min {min(wall):.2f}, median {statistics.median(wall):.2f}, max {max(wall):.2f} s;"
          f" ffmpeg CPU median {statistics.median(cpu):.2f} s; {len(jpeg) // 1024} KB" if wall and cpu else "")
    return jpeg


# MediaMTX as in the stack, the throwaway access check, a camera, the agent.
exe = lab.LAB / ("agent.exe" if sys.platform == "win32" else "agent")
subprocess.run(["go", "build", "-o", str(exe), "."], cwd=lab.HERE.parent / "agent", check=True)
conf = lab.LAB / "stack-mediamtx.yml"
conf.write_text(textwrap.dedent((lab.HERE.parent / "portainer-stack.yml").read_text(encoding="utf-8")
                                .split("    content: |\n", 1)[1]))
lab.start("auth", [sys.executable, lab.HERE / "auth_server.py"], {"AGENT_READ_PASSWORD": READ})
env = {"MTX_AUTHHTTPADDRESS": "http://mediamtx:sharedsecret@127.0.0.1:9000/mediamtx/auth", "MTX_HLSCDNSECRET": HLS_SECRET}
env |= {f"MTX_{k}ADDRESS": f"127.0.0.1:{p}" for k, p in
        {"API": 9997, "METRICS": 9998, "RTSP": 8554, "RTMP": 1935, "SRT": 8890, "HLS": 8888}.items()}
cam = lab.camera()
mtx = lab.server("stack", conf, env)
agent_env = {"AGENT_LISTEN": "127.0.0.1:18080", "AGENT_SECRET": SECRET, "HLS_SECRET": HLS_SECRET,
             "MEDIAMTX_API": "http://127.0.0.1:9997", "MEDIAMTX_HLS": "http://127.0.0.1:8888",
             "MEDIAMTX_RTSP": "127.0.0.1:8554"}
agent = lab.start("agent", [exe], agent_env)
lab.wait("the agent", lambda: ask("GET", "/health")[0] == 200)

print("\n## The door")
check("health", b"v1.22.1" in ask("GET", "/health")[2])
check("agent health, as the container runs it",
      subprocess.run([exe, "health"], env={**os.environ, **agent_env}, capture_output=True).returncode == 0)
for path in ("/health", "/v3/info", "/stills/live/cam-1.jpg", "/hls/live/cam-1/index.m3u8"):
    check(f"{path} without the secret, and with a wrong one: 401",
          [ask("GET", path, headers=h)[0] for h in ({}, {"Authorization": "Bearer wrong"})] == [401, 401])
for method, path in (("GET", "/v3/config/global/get"), ("PATCH", "/v3/config/global/patch"),
                     ("PATCH", "/v3/config/paths/patch/live/cam-1"), ("POST", "/v3/config/paths/add/live/cam-1"),
                     ("GET", "/v3/rtmp/conns/list")):
    check(f"{method} {path}: 403", ask(method, path, {} if method != "GET" else None)[0] == 403)
check("a setting that runs a command: 400",
      ask("POST", "/v3/config/paths/replace/live/cam-1", {"source": "publisher", "runOnInit": "calc"})[0] == 400)
check("none of it reached MediaMTX", json.loads(ask("GET", "/v3/config/paths/list")[2])["itemCount"] == 0)

print("\n## A camera")
check("not added: 404", still(1)[0] == 404)
check("replace adds a pulled camera",
      ask("POST", "/v3/config/paths/replace/live/cam-1", {"source": lab.CAMERA_URL, "rtspTransport": "tcp"})[0] == 200)
lab.wait("cam-1", lambda: lab.ready("live/cam-1"))
st, h, _, t = still(1)
check("a still in the first second, before HLS has a segment", st == 200, f"{h['X-Still-From']}, {t:.2f} s")
lab.time.sleep(5)
(lab.LAB / "agent_segment.jpg").write_bytes(bench("the newest segment", 1, "segment"))
p = subprocess.run(["ffprobe", "-v", "error", "-headers", f"Authorization: Bearer {SECRET}\r\n", "-count_frames",
                    "-read_intervals", "%+4", "-select_streams", "v", "-show_entries", "stream=codec_name,width,nb_read_frames",
                    "-of", "csv=p=0", AGENT + "/hls/live/cam-1/index.m3u8"], capture_output=True, text=True, timeout=60)
check("HLS plays through the agent", p.stdout.startswith("h264,1920"), p.stdout.strip() + p.stderr.strip()[:200])
c0, t0 = proc.cpu(agent), time.time()
moved = 0
for _ in range(40):
    names = re.findall(rb"^\w+\.ts", ask("GET", "/hls/live/cam-1/main_stream.m3u8")[2], re.M)
    moved += len(ask("GET", "/hls/live/cam-1/" + names[-1].decode())[2])
print(f"     HLS passed on: {moved / 1e6:.0f} MB in {time.time() - t0:.1f} s, {proc.cpu(agent) - c0:.2f} s of the agent's CPU,"
      f" {proc.mem_mb(agent):.0f} MB memory")

print("\n## H.265, which has no HLS")
hevc = lab.LAB / "hevc.mp4"
subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", lab.CLIP, "-an", "-c:v", "libx265", "-preset", "ultrafast", "-b:v", "3M",
                "-x265-params", "keyint=50:min-keyint=50:log-level=error", str(hevc)], check=True)
ask("POST", "/v3/config/paths/replace/live/cam-4", {"source": "publisher"})
lab.start("hevc", ["ffmpeg", "-v", "warning", "-re", "-stream_loop", "-1", "-i", hevc, "-c", "copy", "-f", "rtsp",
                   "-rtsp_transport", "tcp", "rtsp://cam:key-four@127.0.0.1:8554/live/cam-4"])
lab.wait("cam-4", lambda: lab.ready("live/cam-4"))
check("its HLS: 502", ask("GET", "/hls/live/cam-4/index.m3u8")[0] == 502)
(lab.LAB / "agent_rtsp.jpg").write_bytes(bench("RTSP", 4, "rtsp"))

print("\n## Many at once")
for n in range(101, 121):
    ask("POST", f"/v3/config/paths/replace/live/cam-{n}", {"source": lab.CAMERA_URL})
ask("POST", "/v3/config/paths/replace/live/cam-200", {"source": "rtsp://127.0.0.1:18999/dead"})
lab.wait("20 cameras", lambda: all(lab.ready(f"live/cam-{n}") for n in range(101, 121)))
lab.time.sleep(5)
with concurrent.futures.ThreadPoolExecutor(40) as pool:
    t = time.perf_counter()
    dead = [pool.submit(still, 200) for _ in range(10)]
    got = [f.result() for f in [pool.submit(still, n) for n in range(101, 121)]]
    check("20 cameras asked at once, beside a dead one", all(g[0] == 200 and g[1]["X-Still-From"] == "segment" for g in got),
          f"all in {time.perf_counter() - t:.1f} s, the slowest {max(g[3] for g in got):.1f} s")
    check("the dead one: 503 at once", all(d.result()[0] == 503 for d in dead), f"slowest {max(d.result()[3] for d in dead):.2f} s")

print("\n## Going away")
lab.stop(cam)
t = time.time()
lab.wait("cam-1 to be unavailable", lambda: not lab.ready("live/cam-1"))
st, _, raw, took = still(1)
check("the camera is gone: 503, no old picture", st == 503, f"{took:.2f} s: {raw.decode().strip()}")
check("its HLS: 404", ask("GET", "/hls/live/cam-1/index.m3u8")[0] == 404)
check("delete", ask("DELETE", "/v3/config/paths/delete/live/cam-1")[0] == 200 and still(1)[0] == 404)
lab.stop(mtx)
for path, want in (("/health", 503), ("/stills/live/cam-4.jpg", 502), ("/hls/live/cam-4/index.m3u8", 502), ("/v3/info", 502)):
    st, _, _, took = ask("GET", path)
    check(f"MediaMTX is gone, {path}: {want}", st == want, f"{took:.2f} s")
text = log()
check("no secret in the agent's log", not any(s in text for s in (SECRET, HLS_SECRET, READ)))
print("\nFAILED: " + "; ".join(bad) if bad else "\nall good")
sys.exit(1 if bad else 0)

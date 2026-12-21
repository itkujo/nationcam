"""Run the MediaMTX settings of ../portainer-stack.yml on the real binary, on
127.0.0.1, with the throwaway access check, and look at every door."""
import json
import os
import subprocess
import sys
import textwrap
import lab

text = (lab.HERE.parent / "portainer-stack.yml").read_text(encoding="utf-8")
conf = lab.LAB / "stack-mediamtx.yml"
conf.write_text(textwrap.dedent(text.split("    content: |\n", 1)[1]))
lab.start("auth", [sys.executable, lab.HERE / "auth_server.py"])
extra = {"MTX_AUTHHTTPADDRESS": "http://mediamtx:sharedsecret@127.0.0.1:9000/mediamtx/auth",
         "MTX_HLSCDNSECRET": "hls-secret"}
extra |= {f"MTX_{k}ADDRESS": f"127.0.0.1:{p}" for k, p in
          {"API": 9997, "METRICS": 9998, "RTSP": 8554, "RTMP": 1935, "SRT": 8890, "HLS": 8888}.items()}
lab.make_clip()
lab.server("stack", conf, extra)
bad = []


def check(what, ok):
    print("ok  " if ok else "FAIL", what, flush=True)
    if not ok:
        bad.append(what)


def ffprobe(url):
    return subprocess.run(["ffprobe", "-v", "error", "-rtsp_transport", "tcp", url], capture_output=True,
                          timeout=30).returncode == 0


def refused(name, url):
    p = lab.publish(name, url)
    lab.wait(f"{name} to be turned away", lambda: p.poll() is not None, 20)
    return p.returncode != 0


g = lab.api("GET", "/v3/config/global/get")[1]
check("the control API answers without asking the access check", g["authMethod"] == "http")
check("no camera is let in by default", lab.api("GET", "/v3/config/paths/list")[1]["itemCount"] == 0)
check("recordings are never deleted by default", lab.api("GET", "/v3/config/pathdefaults/get")[1]["recordDeleteAfter"] in ("", "0s"))
RTMP = "rtmp://127.0.0.1:1935/live/cam-3?token="
check("a camera that was not added is refused", refused("early", RTMP + "key-three"))
lab.api("POST", "/v3/config/paths/replace/live/cam-3", {"source": "publisher"})
check("a wrong key is refused", refused("wrong", RTMP + "nope"))
lab.publish("right", RTMP + "key-three")
check("the camera's own key is let in", bool(lab.wait("live/cam-3", lambda: lab.ready("live/cam-3"))))
check("RTSP without a credential is refused", not ffprobe("rtsp://127.0.0.1:8554/live/cam-3"))
HLS = "http://127.0.0.1:8888/live/cam-3/index.m3u8"
check("HLS without the secret is refused", lab.http("GET", HLS + "?cookieCheck=1")[0] == 401)
st, _, body = lab.http("GET", HLS, headers={"Authorization": "Bearer hls-secret"})
check("HLS with the secret is served", st == 200 and b"main_stream.m3u8" in body)
sys.exit(1 if bad else 0)

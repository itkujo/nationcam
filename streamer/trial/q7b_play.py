"""Start the server with one variant and keep it up while a command runs:
python q7b_play.py <variant> <command...>. The upstream is in TRIAL_UPSTREAM."""
import os
import subprocess
import sys
import lab

variant, cmd = sys.argv[1], sys.argv[2:]
lab.camera()
lab.server("q7b", extra={"MTX_HLSVARIANT": variant, "MTX_HLSCDNSECRET": "cdnsecret",
                         "MTX_HLSSEGMENTDURATION": "2s"})
lab.api("POST", "/v3/config/paths/add/cam-1", {"source": lab.CAMERA_URL})
lab.api("POST", "/v3/config/paths/add/cam-dead", {"source": "rtsp://127.0.0.1:1/none"})
lab.wait("cam-1", lambda: lab.ready("cam-1"))
t = lab.time.time()
r = lab.http("GET", "http://127.0.0.1:8888/cam-dead/index.m3u8", headers={"Authorization": "Bearer cdnsecret"})
lab.show("a camera that is down", f"{r[0]} {r[2].decode()} after {lab.time.time() - t:.1f} s")
lab.show("its static source", lab.api("GET", "/v3/paths/static-sources/get/cam-dead")[1])
lab.show("its path", lab.api("GET", "/v3/paths/get/cam-dead")[1])

# An H.265 camera without audio.
hevc = lab.LAB / "hevc.mp4"
if not hevc.exists():
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=15", "-t", "8",
                    "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error:keyint=30",
                    str(hevc)], check=True)
lab.api("POST", "/v3/config/paths/add/cam-265", {"source": "publisher"})
lab.start("hevc", ["ffmpeg", "-v", "warning", "-re", "-stream_loop", "-1", "-i", hevc, "-c", "copy", "-f", "rtsp",
                   "-rtsp_transport", "tcp", "rtsp://127.0.0.1:8554/cam-265"])
lab.wait("cam-265", lambda: lab.ready("cam-265"))
r = lab.http("GET", "http://127.0.0.1:8888/cam-265/index.m3u8", headers={"Authorization": "Bearer cdnsecret"})
lab.show("an H.265 camera", f"{r[0]} {r[2].decode()}")
if cmd:
    print(flush=True)
    subprocess.run(cmd, env={**os.environ, "TRIAL_UPSTREAM": "http://127.0.0.1:8888/cam-1/"},
                   cwd=lab.HERE.parent.parent / "api")

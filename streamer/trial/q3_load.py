"""CPU and memory of the MediaMTX process per camera, passthrough only.

python q3_load.py pull|rtmp|srt [hls] [forward] [counts...]
  pull     the server pulls n RTSP sessions from the "camera" (a second process)
  rtmp/srt n ffmpeg processes push the clip
  hls      HLS is made for every camera all the time (hlsAlwaysRemux, mpegts)
  forward  each camera is also forwarded over RTMP to a third process
Only the server's own process is counted. Run nothing else meanwhile.
"""
import os
import sys
import lab
import proc

args = sys.argv[1:]
mode = args[0]
hls, forward = "hls" in args, "forward" in args
counts = [int(a) for a in args if a.isdigit()] or [1, 5, 20]
SECS = 10

lab.make_clip()
if mode == "pull":
    lab.camera()
if forward:
    lab.start("dest", [lab.MTX, lab.HERE / "dest.yml"], {"MTX_PATHS_ALL_OTHERS_SOURCE": "publisher"})
s = lab.server("q3", extra={"MTX_HLSVARIANT": "mpegts", "MTX_HLSSEGMENTDURATION": "2s",
                            "MTX_HLSALWAYSREMUX": "yes" if hls else "no"})


def measure(n):
    items = lab.api("GET", "/v3/paths/list")[1]["items"]
    assert n == sum(p["available"] for p in items), "a camera dropped out"
    c, t = proc.cpu(s), lab.time.time()
    b = sum(p["inboundBytes"] for p in items)
    lab.time.sleep(SECS)
    c, t = proc.cpu(s) - c, lab.time.time() - t
    items = lab.api("GET", "/v3/paths/list")[1]["items"]
    mbit = (sum(p["inboundBytes"] for p in items) - b) * 8 / t / 1e6
    lost = sum(p["inboundFramesInError"] for p in items)
    print(f"{mode:5}{' hls' if hls else ''}{' forward' if forward else ''}  cameras {n:3}  CPU {100 * c / t:5.1f} % of one core"
          f"  memory {proc.mem_mb(s):4.0f} MB  in {mbit:5.1f} Mbit/s  frames in error {lost}", flush=True)


lab.time.sleep(1)
measure(0)
have = 0
for n in counts:
    for i in range(have, n):
        body = {"source": lab.CAMERA_URL if mode == "pull" else "publisher"}
        if forward:
            body["forward"] = [{"dest": f"rtmp://127.0.0.1:11935/fwd-{i}"}]
        assert lab.api("POST", f"/v3/config/paths/add/cam-{i}", body)[0] == 200
        if mode == "rtmp":
            lab.publish(f"push-{i}", f"rtmp://127.0.0.1:1935/cam-{i}")
        elif mode == "srt":
            lab.publish(f"push-{i}", f"srt://127.0.0.1:8890?streamid=publish:cam-{i}&pkt_size=1316")
    have = n
    lab.wait("cameras", lambda: all(lab.ready(f"cam-{i}") for i in range(n)), 40)
    lab.time.sleep(4)
    measure(n)
print("logical CPUs:", os.cpu_count())

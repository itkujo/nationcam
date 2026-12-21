"""A current JPEG per camera: what each way costs."""
import random
import statistics
import subprocess
import lab
import proc

RTSP = "rtsp://127.0.0.1:8554/cam-1"
HLS = "http://127.0.0.1:8888/cam-1/"
CDN = {"Authorization": "Bearer cdnsecret"}
JPEG = ["-frames:v", "1", "-q:v", "2", "-f", "image2pipe", "-c:v", "mjpeg", "-"]
N = 10


def ff(args, data=None):
    p = subprocess.Popen(["ffmpeg", "-v", "error", *args], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                         stderr=subprocess.PIPE)
    try:
        out, err = p.communicate(data, timeout=20)
    except subprocess.TimeoutExpired:
        p.kill()
        out, err = p.communicate()
    return out, err.decode(errors="replace"), proc.cpu(p)


def rtsp():
    return ff(["-rtsp_transport", "tcp", "-i", RTSP, "-an", *JPEG])


def rtsp_quick():
    # Does not spend time guessing the stream: the RTSP answer already says it.
    return ff(["-rtsp_transport", "tcp", "-analyzeduration", "0", "-probesize", "32", "-fflags", "nobuffer",
               "-i", RTSP, "-an", *JPEG])


def segment():
    # The newest complete HLS segment starts with a keyframe: decode only that.
    st, _, pl = lab.http("GET", HLS + "main_stream.m3u8", headers=CDN)
    if st != 200:
        return b"", f"playlist {st}", 0
    st, _, ts = lab.http("GET", HLS + pl.decode().split()[-1], headers=CDN)
    return ff(["-f", "mpegts", "-i", "pipe:0", "-an", *JPEG], ts)


def bench(name, fn):
    wall, cpu, size, errs = [], [], 0, []
    for i in range(N):
        t = lab.time.time()
        out, err, c = fn()
        if out[:2] != b"\xff\xd8":
            errs.append(err.strip()[:120])
            continue
        wall.append(lab.time.time() - t)
        cpu.append(c)
        size = len(out)
        (lab.LAB / f"still_{name}.jpg").write_bytes(out)
        lab.time.sleep(random.uniform(0, 2))  # a random point between two keyframes
    if wall:
        print(f"{name:12} ok {len(wall)}/{N}  wall min {min(wall):.2f}, median {statistics.median(wall):.2f} s, max {max(wall):.2f} s"
              f"     ffmpeg CPU median {statistics.median(cpu):.2f} s   JPEG {size // 1024} KB", *errs[:1])
    else:
        print(name, "failed", errs[:1])


cam = lab.camera()
lab.server("q5", extra={"MTX_HLSVARIANT": "mpegts", "MTX_HLSALWAYSREMUX": "yes", "MTX_HLSCDNSECRET": "cdnsecret",
                        "MTX_HLSSEGMENTDURATION": "2s"})
lab.api("POST", "/v3/config/paths/add/cam-1", {"source": lab.CAMERA_URL})
lab.wait("cam-1", lambda: lab.ready("cam-1"))
lab.time.sleep(5)
for f in (rtsp, rtsp_quick, segment):
    bench(f.__name__, f)

# One ffmpeg left running per camera, decoding keyframes only.
for what, skip in (("keyframes only", ["-skip_frame", "nokey"]), ("every frame", [])):
    p = lab.start("loop", ["ffmpeg", "-v", "error", *skip, "-rtsp_transport", "tcp", "-i", RTSP, "-an",
                           "-vf", "fps=1/2", "-q:v", "2", "-update", "1", "-y", "loop.jpg"])
    lab.time.sleep(4)
    a, t = proc.cpu(p), lab.time.time()
    lab.time.sleep(8)
    print(f"always-on ffmpeg, {what:15} {100 * (proc.cpu(p) - a) / (lab.time.time() - t):.1f} % of a core all the time,"
          f" {proc.mem_mb(p):.0f} MB")
    lab.stop(p)

# The camera goes away.
lab.stop(cam)
t = lab.time.time()
lab.wait("cam-1 unavailable", lambda: not lab.ready("cam-1"))
print(f"camera killed: path unavailable after {lab.time.time() - t:.1f} s")
for f in (rtsp, segment):
    t = lab.time.time()
    out, err, _ = f()
    print(f"{f.__name__:12} with the camera down: {len(out)} bytes after {lab.time.time() - t:.1f} s: {err.strip()[:140]}")

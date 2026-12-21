"""Recording to disk and playback by time range, including a hard kill."""
import datetime
import json
import subprocess
import urllib.parse
import lab

REC = lab.LAB / "recordings"
PLAY = "http://127.0.0.1:9996"
CONF = {"source": lab.CAMERA_URL, "record": True, "recordFormat": "fmp4",
        "recordPath": "recordings/%path/%Y-%m-%d_%H-%M-%S-%f",
        "recordPartDuration": "1s", "recordSegmentDuration": "6s", "recordDeleteAfter": "0s"}


def spans(q=""):
    st, _, raw = lab.http("GET", f"{PLAY}/list?path=cam-1{q}")
    return st, json.loads(raw)


def probe(raw, name):
    f = lab.LAB / name
    f.write_bytes(raw)
    r = subprocess.run(["ffprobe", "-v", "error", "-count_packets", "-select_streams", "v", "-show_entries",
                        "format=format_name,duration:stream=codec_name,nb_read_packets", "-of", "json", str(f)],
                       capture_output=True, text=True)
    j = json.loads(r.stdout)
    return {**j["format"], "video_packets": j["streams"][0]["nb_read_packets"], "errors": r.stderr.strip()}


lab.camera()
s = lab.server("q6")
lab.api("POST", "/v3/config/paths/add/cam-1", CONF)
lab.wait("cam-1", lambda: lab.ready("cam-1"))
lab.time.sleep(17)
lab.show("path says recording", lab.ready("cam-1")["recording"])
lab.show("on disk", [[str(f.relative_to(lab.LAB)), f.stat().st_size] for f in sorted(REC.rglob("*.mp4"))])
s.kill()  # no clean shutdown
s.wait()
lab.show("last file after a hard kill",
         probe(sorted(REC.rglob("*.mp4"))[-1].read_bytes(), "killed.mp4"))
lab.time.sleep(4)
s = lab.server("q6")
lab.api("POST", "/v3/config/paths/add/cam-1", CONF)
lab.wait("cam-1", lambda: lab.ready("cam-1"))
lab.time.sleep(9)
st, all_ = spans()
lab.show("GET /list?path=cam-1 (a gap where the server was dead)", all_)

start = datetime.datetime.fromisoformat(all_[0]["start"]) + datetime.timedelta(seconds=4.5)
q = urllib.parse.urlencode({"path": "cam-1", "start": start.isoformat(), "duration": 5})
for fmt in ("", "&format=mp4"):
    t = lab.time.time()
    st, h, raw = lab.http("GET", f"{PLAY}/get?{q}{fmt}")
    lab.show(f"GET /get start+4.5 s, 5 s, crossing a segment boundary {fmt or '(fmp4)'}",
             {"status": st, "type": h["Content-Type"], "bytes": len(raw), "ms": round((lab.time.time() - t) * 1000),
              **probe(raw, "range.mp4")})
q = urllib.parse.urlencode({"path": "cam-1", "start": start.isoformat(), "duration": 600})
st, h, raw = lab.http("GET", f"{PLAY}/get?{q}")
lab.show("GET /get asking for 10 minutes across the gap", {"status": st, **probe(raw, "gap.mp4")})
lab.show("a time with no recording", lab.http("GET", f"{PLAY}/get?path=cam-1&start=2020-01-01T00:00:00Z&duration=5")[::2][1].decode())
lab.show("GET /v3/recordings/list", lab.api("GET", "/v3/recordings/list")[1])
lab.api("DELETE", "/v3/config/paths/delete/cam-1")
lab.show("files after the path is removed", len(list(REC.rglob("*.mp4"))))
lab.show("playback list after the path is removed", spans())

"""Which control-API writes interrupt a camera that is running?"""
import lab

URL = {"source": lab.CAMERA_URL}


def ident(p):
    r = lab.ready(p)
    return (r["source"]["id"], r["availableTime"]) if r else None


lab.camera()
lab.server("q1b")
for p in ("cam-1", "cam-2"):
    lab.api("POST", f"/v3/config/paths/add/{p}", URL)
    lab.wait(p, lambda: lab.ready(p))


def check(what, method, path, body):
    a = ident("cam-1"), ident("cam-2")
    t = lab.time.time()
    st, _ = lab.api(method, path, body)
    ms = (lab.time.time() - t) * 1000
    lab.time.sleep(1.5)
    b = ident("cam-1"), ident("cam-2")
    print(f"{what:52} {st}  {ms:4.0f} ms  cam-1 {'kept' if a[0] == b[0] else 'RESTARTED'}"
          f"  cam-2 {'kept' if a[1] == b[1] else 'RESTARTED'}")


R, P = "/v3/config/paths/replace/cam-1", "/v3/config/paths/patch/cam-1"
check("add another path", "POST", "/v3/config/paths/add/cam-9", {"source": "publisher"})
check("replace cam-1 with the same settings", "POST", R, URL)
check("patch: record on", "PATCH", P, {"record": True, "recordPath": "rec/%path/%Y-%m-%d_%H-%M-%S-%f"})
check("patch: record off", "PATCH", P, {"record": False})
check("patch: forward added", "PATCH", P, {"forward": [{"dest": "rtmp://127.0.0.1:1/a#b"}]})
check("replace cam-1 (drops the forward)", "POST", R, URL)
FWD = {**URL, "forward": [{"dest": "rtmp://127.0.0.1:1/a#b"}]}
check("replace: forward added", "POST", R, FWD)
check("replace: record on as well", "POST", R, {**FWD, "record": True, "recordPath": "rec/%path/%Y-%m-%d_%H-%M-%S-%f"})
check("replace: back to the plain camera", "POST", R, URL)
check("patch: maxReaders", "PATCH", P, {"maxReaders": 5})
check("patch: source changed", "PATCH", P, {"source": lab.CAMERA_URL + "?x=1"})
check("patch: sourceOnDemand on", "PATCH", P, {"sourceOnDemand": True})
check("global patch: hlsSegmentDuration", "PATCH", "/v3/config/global/patch", {"hlsSegmentDuration": "2s"})
check("delete cam-9", "DELETE", "/v3/config/paths/delete/cam-9", None)

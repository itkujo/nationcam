"""Save the control API's real answers as the Go client's test payloads.

python capture_payloads.py ../../api/internal/mediamtx/testdata
Only made-up credentials are used. testdata/<name>.json is the body,
testdata/status.json the HTTP status of each.
"""
import json
import pathlib
import sys
import lab

out = pathlib.Path(sys.argv[1]).resolve()
out.mkdir(parents=True, exist_ok=True)
status = {}


def keep(name, method, path, body=None):
    st, _, raw = lab.http(method, lab.API + path, body)
    status[name] = st
    # The scratch folder is no one's business, and only the layout is changed.
    (out / f"{name}.json").write_bytes(json.dumps(json.loads(raw), indent=2).encode() + b"\n")
    print(name, st, raw[:200])


lab.camera()
lab.server("capture")
CONF, LIVE = "/v3/config/paths", "/v3/paths"
pull = {"source": "rtsp://viewer:s3cret@127.0.0.1:18554/cam", "rtspTransport": "tcp",
        "forward": [{"dest": "rtmp://127.0.0.1:11935/live2#stream-key"}]}
keep("ok", "POST", f"{CONF}/add/cam-1", pull)
keep("add_exists", "POST", f"{CONF}/add/cam-1", pull)
keep("replace_new", "POST", f"{CONF}/replace/live/cam-2", {"source": "publisher"})
keep("patch_ok", "PATCH", f"{CONF}/patch/cam-1", {"maxReaders": 5})
keep("bad_source", "POST", f"{CONF}/add/cam-9", {"source": "nonsense://viewer:s3cret@host/x"})
keep("bad_source_url", "POST", f"{CONF}/add/cam-9", {"source": "rtsp://viewer:s3cret@ho st/x"})
keep("bad_forward", "PATCH", f"{CONF}/patch/cam-1", {"forward": [{"dest": "http://host/live#stream-key"}]})
keep("bad_duration", "PATCH", f"{CONF}/patch/cam-1", {"recordDeleteAfter": "soon"})
# A refused patch blocks every later write until the path is replaced.
keep("add_after_refused_patch", "POST", f"{CONF}/add/cam-8", {"source": "publisher"})
keep("replace_ok", "POST", f"{CONF}/replace/cam-1", pull)
keep("not_found", "GET", f"{CONF}/get/nobody")
keep("patch_not_found", "PATCH", f"{CONF}/patch/nobody", {"maxReaders": 5})
keep("remove_not_found", "DELETE", f"{CONF}/delete/nobody")
keep("path_not_found", "GET", f"{LIVE}/get/nobody")
keep("add_dead", "POST", f"{CONF}/add/cam-3", {"source": "rtsp://127.0.0.1:18999/dead"})
lab.publish("push", "rtmp://127.0.0.1:1935/live/cam-2")
lab.wait("cameras", lambda: lab.ready("cam-1") and lab.ready("live/cam-2"))
lab.time.sleep(2)
keep("config_list", "GET", f"{CONF}/list")
keep("config_get", "GET", f"{CONF}/get/cam-1")
keep("paths_list", "GET", f"{LIVE}/list")
keep("paths_list_page1", "GET", f"{LIVE}/list?itemsPerPage=2&page=0")
keep("paths_list_page2", "GET", f"{LIVE}/list?itemsPerPage=2&page=1")
keep("path_get_push", "GET", f"{LIVE}/get/live/cam-2")
keep("path_get_dead_pull", "GET", f"{LIVE}/get/cam-3")
keep("remove_ok", "DELETE", f"{CONF}/delete/cam-1")
(out / "status.json").write_bytes(json.dumps(status, indent=2).encode() + b"\n")

"""Forward destinations: set per path through the API, and what a failure does."""
import socket
import threading
import lab

DEST = "http://127.0.0.1:29997"
GOOD = "rtmp://127.0.0.1:11935/live2#goodkey"


def fwd(*dests):
    st, body = lab.api("PATCH", "/v3/config/paths/patch/cam-1", {"forward": [{"dest": d} for d in dests]})
    assert st == 200, body


def dests():
    return lab.api("GET", "/v3/paths/forward-dests/list?path=cam-1")[1]["items"]


def brief():
    return [{k: d[k] for k in ("pos", "type", "state", "lastError", "outboundBytes")} for d in dests()]


def source():
    p = lab.api("GET", "/v3/paths/get/cam-1")[1]
    return p["source"]["id"], p["availableTime"], p["inboundBytes"], p["inboundFramesInError"]


def rate(secs=4):
    a, t = source()[2], lab.time.time()
    lab.time.sleep(secs)
    return round((source()[2] - a) * 8 / (lab.time.time() - t) / 1e6, 2)


lab.camera()
lab.server("q2")
lab.api("POST", "/v3/config/paths/add/cam-1", {"source": lab.CAMERA_URL})
lab.wait("cam-1", lambda: lab.ready("cam-1"))
lab.time.sleep(1)
first = source()
lab.show("source before any forward (id, available since, Mbit/s in)", [first[0], first[1], rate()])

fwd(GOOD)
lab.time.sleep(3)
lab.show("destination is down (nothing listens)", brief())
d = lab.start("dest", [lab.MTX, lab.HERE / "dest.yml"])
t0 = lab.time.time()
lab.wait("dest", lambda: lab.ready("live2/goodkey", DEST))
lab.show("destination came up: seconds until it received the stream", round(lab.time.time() - t0, 1))
lab.show("forward state", brief())
full = dests()[0]
lab.show("one destination in full (as the API returns it)", full)
lab.show("the stream key in the path's configuration",
         lab.api("GET", "/v3/config/paths/get/cam-1")[1]["forward"])

lab.stop(d)
lab.time.sleep(2)
lab.show("destination killed while receiving", brief())
lab.show("source Mbit/s while the destination is down", rate())
d = lab.start("dest", [lab.MTX, lab.HERE / "dest.yml"])
t0 = lab.time.time()
lab.wait("dest", lambda: lab.ready("live2/goodkey", DEST))
lab.show("destination back: seconds until it received the stream again", round(lab.time.time() - t0, 1))

fwd(GOOD, "rtmp://127.0.0.1:11935/live2#wrongkey")
lab.time.sleep(3)
lab.show("second destination added, wrong stream key", brief())

# A destination that accepts the connection and then never reads or answers.
s = socket.create_server(("127.0.0.1", 11936))
held = []
threading.Thread(target=lambda: [held.append(s.accept()) for _ in range(9)], daemon=True).start()
fwd(GOOD, "rtmp://127.0.0.1:11936/live2#k")
lab.time.sleep(4)
lab.show("second destination hangs after connect (4 s)", brief())
lab.show("source Mbit/s meanwhile", rate())
lab.time.sleep(5)
lab.show("second destination after 13 s", brief())

lab.show("not a supported scheme",
         lab.api("PATCH", "/v3/config/paths/patch/cam-1", {"forward": [{"dest": "https://example.com/x"}]}))
fwd()
lab.time.sleep(1)
lab.show("all forwards removed", brief())
last = source()
lab.show("same source connection from first to last", first[0] == last[0] and first[1] == last[1])
lab.show("frames in error", last[3])

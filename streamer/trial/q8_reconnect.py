"""How fast a pulled camera comes back, and what removing a path does to a
camera that is pushing (this is how pause and reject would work)."""
import lab

T = lab.time.time


def since(what, t, fn, timeout=60):
    lab.wait(what, fn, timeout)
    print(f"{what}: {T() - t:.1f} s", flush=True)


cam = lab.camera()
lab.server("q8")
lab.api("POST", "/v3/config/paths/add/pulled", {"source": lab.CAMERA_URL})
lab.wait("pulled", lambda: lab.ready("pulled"))
for down in (3, 20):
    t = T()
    lab.stop(cam)
    since("camera gone -> not available", t, lambda: not lab.ready("pulled"))
    lab.time.sleep(down)
    t = T()
    cam = lab.camera()
    print(f"camera itself back after {T() - t:.1f} s")
    since(f"camera was down {down} s, back -> available", t, lambda: lab.ready("pulled"))

lab.api("POST", "/v3/config/paths/add/pushed", {"source": "publisher"})
p = lab.publish("push", "rtmp://127.0.0.1:1935/pushed")
lab.wait("pushed", lambda: lab.ready("pushed"))
t = T()
print("remove the path:", lab.api("DELETE", "/v3/config/paths/delete/pushed"))
since("path removed -> publisher disconnected", t, lambda: p.poll() is not None)
print("rtmp connections left:", lab.api("GET", "/v3/rtmp/conns/list")[1]["itemCount"])
p = lab.publish("push2", "rtmp://127.0.0.1:1935/pushed")
since("publishing to the removed path is refused", T(), lambda: p.poll() is not None)
print("add it again:", lab.api("POST", "/v3/config/paths/add/pushed", {"source": "publisher"}))
lab.publish("push3", "rtmp://127.0.0.1:1935/pushed")
since("added again -> available", T(), lambda: lab.ready("pushed"))

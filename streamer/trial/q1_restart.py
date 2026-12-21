"""Do paths added through the control API survive a restart? A config reload?"""
import shutil
import lab

conf = lab.LAB / "q1.yml"
shutil.copy(lab.HERE / "mediamtx.trial.yml", conf)
before = conf.read_bytes()

lab.camera()
s = lab.server("q1", conf)
lab.show("add cam-1", lab.api("POST", "/v3/config/paths/add/cam-1", {"source": lab.CAMERA_URL}))
lab.wait("cam-1", lambda: lab.ready("cam-1"))
lab.show("configured paths", [p["name"] for p in lab.api("GET", "/v3/config/paths/list")[1]["items"]])
lab.show("add the same path again", lab.api("POST", "/v3/config/paths/add/cam-1", {"source": lab.CAMERA_URL}))
lab.show("replace a path that does not exist",
         lab.api("POST", "/v3/config/paths/replace/cam-2", {"source": lab.CAMERA_URL}))
lab.show("a source with a password reads back as",
         lab.api("PATCH", "/v3/config/paths/patch/cam-2", {"source": "rtsp://user:secret@127.0.0.1:1/x"}))
lab.show("cam-2 source", lab.api("GET", "/v3/config/paths/get/cam-2")[1]["source"])

lab.show("config file changed on disk by the API", str(conf.read_bytes() != before))

# The file is watched: does an edit to it drop what the API added?
conf.write_bytes(before + b"\n# touched\n")
lab.time.sleep(3)
lab.show("configured paths after the config file is edited (hot reload)",
         [p["name"] for p in lab.api("GET", "/v3/config/paths/list")[1]["items"]])

lab.api("POST", "/v3/config/paths/replace/cam-1", {"source": lab.CAMERA_URL})
lab.stop(s)
s = lab.server("q1", conf)
lab.show("configured paths after a restart",
         [p["name"] for p in lab.api("GET", "/v3/config/paths/list")[1]["items"]])
lab.show("GET cam-1 after a restart", lab.api("GET", "/v3/paths/get/cam-1"))

# What re-applying costs: 200 paths, one call each.
t = lab.time.time()
for i in range(200):
    st, body = lab.api("POST", f"/v3/config/paths/replace/bulk-{i}", {"source": "publisher"})
    assert st == 200, body
lab.show("re-applying 200 paths took", f"{lab.time.time() - t:.2f} s")

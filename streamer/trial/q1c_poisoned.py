"""Does a refused change to one path leave the server usable for the others?"""
import lab

BAD = {
    "forward, unsupported scheme": {"forward": [{"dest": "http://host/live"}]},
    "source, unsupported scheme": {"source": "nonsense://host/x"},
    "duration that does not parse": {"recordDeleteAfter": "soon"},
    "recordPath without a time": {"record": True, "recordPath": "x"},
}
CONF = "/v3/config/paths"
for verb, method in (("patch", "PATCH"), ("replace", "POST"), ("add", "POST")):
    for what, bad in BAD.items():
        s = lab.server("q1c")
        lab.api("POST", f"{CONF}/add/cam-1", {"source": "publisher", "forward": [{"dest": "rtmp://127.0.0.1:11935/a"}]})
        name = "cam-9" if verb == "add" else "cam-1"
        st, _ = lab.api(method, f"{CONF}/{verb}/{name}", bad)
        other = lab.api("POST", f"{CONF}/add/cam-2", {"source": "publisher"})
        kept = lab.api("GET", f"{CONF}/get/cam-1")[1]
        fix = lab.api("POST", f"{CONF}/replace/{name}", {"source": "publisher"})[0]
        again = lab.api("POST", f"{CONF}/replace/cam-2", {"source": "publisher"})[0]
        print(f"{verb:7} {what:30} -> {st}; then add another path -> {other[0]} {other[1].get('error', '')[:60]}"
              f"; cam-1 reads source={kept['source']} forward={[d['dest'] for d in kept['forward']]}"
              f"; good replace of {name} -> {fix}, other path -> {again}", flush=True)
        lab.stop(s)

# After a refused patch: every kind of write to other paths, then the cure by removal.
lab.server("q1c")
P = {"source": "publisher"}
for n in ("cam-1", "cam-2", "cam-3"):
    lab.api("POST", f"{CONF}/add/{n}", P)
print("\npatch cam-1, refused:", lab.api("PATCH", f"{CONF}/patch/cam-1", BAD["source, unsupported scheme"])[0])
for verb, method, n, body in (("add", "POST", "cam-4", P), ("replace", "POST", "cam-2", P),
                              ("patch", "PATCH", "cam-2", {"maxReaders": 5}), ("delete", "DELETE", "cam-3", None),
                              ("delete", "DELETE", "cam-1", None), ("add", "POST", "cam-4", P)):
    print(f"{verb} {n}:", *lab.api(method, f"{CONF}/{verb}/{n}", body))

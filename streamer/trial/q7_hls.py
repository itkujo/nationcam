"""HLS output: URLs, names, variants, and the CDN secret our proxy would use."""
import sys
import lab

HLS = "http://127.0.0.1:8888/cam-1/"
CDN = {"Authorization": "Bearer cdnsecret"}
OUT = lab.LAB / "hls"
OUT.mkdir(exist_ok=True)
lab.camera()


def lines(raw):
    return [x for x in raw.decode().splitlines() if x]


for variant in (sys.argv[1:] or ["mpegts", "fmp4", "lowLatency"]):
    s = lab.server("q7", extra={"MTX_HLSVARIANT": variant, "MTX_HLSCDNSECRET": "cdnsecret",
                                "MTX_HLSSEGMENTDURATION": "2s"})
    lab.api("POST", "/v3/config/paths/add/cam-1", {"source": lab.CAMERA_URL})
    print(f"\n# hlsVariant: {variant}")
    lab.show("before the camera is up", [lab.http("GET", HLS + "index.m3u8", headers=CDN)[i] for i in (0, 2)].__repr__())
    lab.wait("cam-1", lambda: lab.ready("cam-1"))
    st, h, _ = lab.http("GET", HLS + "index.m3u8")
    lab.show("a plain GET of index.m3u8 (no secret)", f"{st} Location: {h['Location']}")
    t = lab.time.time()
    st, h, raw = lab.http("GET", HLS + "index.m3u8", headers=CDN)
    lab.show(f"with the CDN secret: {st} after {lab.time.time() - t:.1f} s (HLS is made on first request)",
             "\n".join(lines(raw)))
    (OUT / f"{variant}_index.m3u8").write_bytes(raw)
    media = next(x for x in lines(raw) if not x.startswith("#"))
    lab.time.sleep(8)
    t = lab.time.time()
    st, h, raw = lab.http("GET", HLS + media, headers=CDN)
    lab.show(f"{media}: {st}, {h['Content-Type']}, Cache-Control {h['Cache-Control']}, {1000 * (lab.time.time() - t):.0f} ms",
             "\n".join(lines(raw)[:14] + ["..."] + lines(raw)[-8:]))
    (OUT / f"{variant}_media.m3u8").write_bytes(raw)
    for x in [x for x in lines(raw) if not x.startswith("#")][-1:]:
        st, h, seg = lab.http("GET", HLS + x, headers=CDN)
        lab.show(f"segment {x}", f"{st} {h['Content-Type']} {len(seg)} bytes, Cache-Control {h['Cache-Control']}")
        lab.show("the same segment without the secret", lab.http("GET", HLS + x)[0])
    lab.show("muxers", lab.api("GET", "/v3/hls/muxers/list")[1]["items"])
    lab.stop(s)

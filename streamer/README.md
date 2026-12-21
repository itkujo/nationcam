# streamer

Everything for the streaming host that will replace Restreamer with stock
MediaMTX (DAN-638). Nothing here is deployed. The findings and the design are
in [docs/streaming-mediamtx.md](../docs/streaming-mediamtx.md).

- `portainer-stack.yml`: the **draft** stack for the streaming host, MediaMTX's
  settings included. It names an agent image that does not exist yet.
- `trial/`: the scripts behind every number in the document.

## Repeat the trial

Needs Python 3.11 or later (standard library only), `ffmpeg` and `ffprobe` on
`PATH`, and MediaMTX **v1.22.1** from its
[release page](https://github.com/bluenviron/mediamtx/releases/tag/v1.22.1);
check the archive against the release's `checksums.sha256`. The scripts use
127.0.0.1 only and stop what they started. Logs and recordings go to `LAB`: an
empty folder outside the repository, which you delete afterwards. The
trial ran on Windows; `proc.py` has a Linux half that nobody has run yet.

```bash
export MTX=/path/to/mediamtx LAB=/path/to/empty/folder
cd streamer/trial
python q1_restart.py       # what survives a restart
python q1b_disruption.py   # which changes interrupt a running camera
python q1c_poisoned.py     # what a refused change does to the other cameras
python q2_forward.py       # sending a camera on over RTMP
python q3_load.py pull     # CPU and memory; also rtmp, srt, and "hls", "forward"
python q4_auth.py          # the access check
python q5_stills.py        # ways to get a JPEG
python q6_record.py        # recording and playback by time
python q7_hls.py           # HLS addresses, names, variants
python q8_reconnect.py     # a camera coming back; removing a path
python check_stack.py      # the settings in portainer-stack.yml
```

`q3_load.py` measures CPU: run nothing else beside it. `q7b_play.py` keeps a
camera up while another command runs against its HLS.

The Go client's test payloads, and the client against a real server (start
MediaMTX with `trial/mediamtx.trial.yml` for the second):

```bash
python capture_payloads.py ../../api/internal/mediamtx/testdata
MEDIAMTX_TEST_URL=http://127.0.0.1:9997 go test ./internal/mediamtx   # in api/
```

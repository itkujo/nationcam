"""Throwaway answer to MediaMTX's HTTP authentication, for the trial only.

Appends every request it gets to LAB/auth.jsonl. Rules:
  publish   the camera's own key, as password or token
  read      any protocol: token "viewer", good for VIEWER_SECS seconds, or the
            agent's own password over RTSP (AGENT_READ_PASSWORD)
  playback  the same token
  api       user nationcam, password apisecret
Everything also needs the shared secret MediaMTX was given in the callback
address (HTTP Basic), or the answer is 403.
"""
import base64
import datetime
import json
import os
import pathlib
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOG = pathlib.Path(os.environ["LAB"]) / "auth.jsonl"
KEYS = {"cam-1": "key-one", "cam-2": "key-two", "live/cam-3": "key-three", "live/cam-4": "key-four"}
VIEWER_SECS = int(os.environ.get("VIEWER_SECS", "3600"))
SECRET = "Basic " + base64.b64encode(b"mediamtx:sharedsecret").decode()


def decide(q):
    cred = q["token"] or q["password"]
    if q["action"] == "publish":
        return 200 if KEYS.get(q["path"]) == cred else 401
    if (q["action"], q["protocol"], q["user"]) == ("read", "rtsp", "agent"):
        return 200 if cred == os.environ.get("AGENT_READ_PASSWORD") else 401
    if q["action"] in ("read", "playback"):
        return 200 if cred == "viewer" else 401
    if q["action"] == "api":
        return 200 if (q["user"], q["password"]) == ("nationcam", "apisecret") else 401
    return 401


class H(BaseHTTPRequestHandler):
    def do_POST(self):
        q = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        secret_ok = self.headers.get("Authorization") == SECRET
        code = decide(q) if secret_ok else 403
        with LOG.open("a") as f:
            f.write(json.dumps({"t": round(time.time(), 2), "answer": code,
                                "shared_secret_ok": secret_ok, **q}) + "\n")
        body = b""
        if code == 200 and q["action"] == "read":
            end = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=VIEWER_SECS)
            body = json.dumps({"expireAt": end.strftime("%Y-%m-%dT%H:%M:%SZ")}).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1]) if len(sys.argv) > 1 else 9000), H).serve_forever()

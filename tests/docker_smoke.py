"""Smoke-test a local VAC image using only disposable volumes and synthetic video."""

import hashlib
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time
import urllib.request


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True).strip()


def check(container, root):
    port = docker("port", container, "8080/tcp").split(":")[-1]
    url = f"http://127.0.0.1:{port}/api/"
    # Only HTTP on loopback. Skip proxy and redirect handling.
    client = urllib.request.OpenerDirector()
    client.add_handler(urllib.request.HTTPHandler())
    client.add_handler(urllib.request.HTTPDefaultErrorHandler())
    client.add_handler(urllib.request.HTTPErrorProcessor())
    client.add_handler(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def request(path, body=None):
        req = urllib.request.Request(url + path, headers={"X-VAC": "1", "Content-Type": "application/json"})
        if body is not None:
            req.data = json.dumps(body).encode()
        with client.open(req, timeout=10) as response:
            return json.loads(response.read() or "null")

    def wait_until(predicate):
        for _ in range(200):
            state = request("state")
            if predicate(state):
                return state
            if any(j["Status"] == "failed" for j in state["jobs"]):
                raise RuntimeError(state["jobs"])
            time.sleep(0.25)
        raise RuntimeError(state)

    # The mounted media directory is unique to this run. Output is a different filesystem.
    docker("exec", container, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i",
           "testsrc2=size=640x360:rate=25", "-f", "lavfi", "-i", "sine", "-t", "3",
           "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "/videos/测试 1.mkv")
    src = root / "videos" / "测试 1.mkv"
    before = hashlib.sha256(src.read_bytes()).digest()
    assert request("auth")["setup"]
    request("auth", {"Setup": True, "Password": secrets.token_hex(16)})
    cfg = request("state")["config"]
    cfg.update(Threshold=0.001, Stable=0, Output="/output/rendered")
    request("config", cfg)
    state = wait_until(lambda s: len(s["videos"]) == 1)
    assert not state["hardware"]["H264"]
    video = state["videos"][0]
    request("jobs", {"IDs": [video["ID"]], "Options": dict(
        Codec="h264", Format="mp4", Mode="size", Target=0.3, Height=360,
        Device="auto", Speed="fast", Audio=96,
    )})

    def wait_job(status):
        return wait_until(lambda s: s["jobs"][0]["Status"] == status)["jobs"][0]

    j = wait_job("ready")
    assert j["Encoder"] == "libx264" and j["Result"]["Path"] == "/output/rendered/测试 1.mp4"
    assert hashlib.sha256(src.read_bytes()).digest() == before
    with client.open(urllib.request.Request(
        url + "media/" + j["ID"] + "/result", headers={"Range": "bytes=0-63"}
    )) as response:
        assert response.status == 206 and len(response.read()) == 64
    path = "job/" + j["ID"]
    request(path + "/replace", {"Confirm": True, "AllowLarger": True})
    wait_job("replaced")
    assert not src.exists() and src.with_suffix(".mp4").exists()
    request(path + "/clean", {"Confirm": True})
    request(path + "/restore", {"Confirm": True})
    wait_job("restored")
    assert hashlib.sha256(src.read_bytes()).digest() == before and not src.with_suffix(".mp4").exists()
    print("PASS: scan, CPU encode, preview range, cross-volume replacement, cleanup and recovery")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="vac-smoke-") as folder:
        root = Path(folder)
        for name in ("videos", "config"):
            (root / name).mkdir()
        container = docker(
            "run", "-d", "--pull=never", "--rm", "--user", f"{os.getuid()}:{os.getgid()}",
            "-v", f"{root}/videos:/videos", "-v", f"{root}/config:/config",
            "--tmpfs", "/output:mode=1777", "-p", "127.0.0.1::8080",
            "video-auto-compressor:local",
        )
        try:
            check(container, root)
        finally:
            docker("rm", "-f", container)

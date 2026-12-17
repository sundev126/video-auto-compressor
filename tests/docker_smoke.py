"""Smoke-test a local VAC image using only disposable volumes and synthetic video."""

import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import urllib.error
import urllib.request


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True).strip()


def check_identity(uid, gid, groups, *args):
    container = docker(
        "run", "-d", "--pull=never", "--tmpfs", "/config:mode=1777",
        "--tmpfs", "/output:mode=1777", "--tmpfs", "/videos:mode=1777", *args,
    )
    try:
        for _ in range(30):
            lines = docker("exec", container, "cat", "/proc/1/status").splitlines()
            status = dict(line.split(":", 1) for line in lines if ":" in line)
            if status["Name"].strip() == "vac":
                break
            time.sleep(0.1)
        else:
            raise AssertionError("VAC did not become PID 1")
        assert status["Uid"].split() == [str(uid)] * 4, status
        assert status["Gid"].split() == [str(gid)] * 4, status
        # Some Docker runtimes also list the primary GID in supplementary groups.
        extra = [int(g) for g in status["Groups"].split() if int(g) != gid]
        assert sorted(extra) == sorted(groups), extra
        if uid == 0:
            assert status["NoNewPrivs"].strip() == "1", status
            assert int(status["CapEff"], 16) & 1, status  # CAP_CHOWN
        else:
            assert int(status["CapEff"], 16) == 0, status
    finally:
        docker("rm", "-f", container)


def check_entrypoint():
    image = "video-auto-compressor:local"
    check_identity(1000, 1000, [], image)
    check_identity(0, 0, [], "-e", "PUID=0", "-e", "PGID=0", image)
    check_identity(1234, 2345, [3456], "--user", "1234:2345", "--group-add", "3456", image)
    # Use the container's private pseudo-terminal as a character device, without a GPU.
    check_identity(1001, 2001, [105, 106], "-t", "-e", "PUID=1001", "-e", "PGID=2001",
                   "--group-add", "106", "--entrypoint", "/bin/sh", image, "-ec", """
        mkdir -p /dev/dri
        chgrp 105 /dev/pts/0
        ln -s /dev/pts/0 /dev/dri/renderD128
        ln -s /dev/pts/0 /dev/dri/renderD129
        ln -s /dev/null /dev/dri/renderD130
        touch /dev/dri/renderD131
        chgrp 107 /dev/dri/renderD131
        exec /usr/local/bin/vac-entrypoint
    """)
    for invalid in ("PUID=0", "PGID=0", "PGID=abc", "PUID=4294967295"):
        result = subprocess.run(["docker", "run", "--rm", "--pull=never", "-e", invalid, image],
                                capture_output=True, text=True, timeout=10)
        assert result.returncode == 1 and "PUID and PGID" in result.stderr, result
    print("PASS: render group discovery, credential drop, non-root override and invalid IDs")


def check(container, root):
    port = docker("port", container, "8080/tcp").split(":")[-1]
    url = f"http://127.0.0.1:{port}/api/"
    # Only HTTP on loopback. Skip proxy and redirect handling.
    client = urllib.request.OpenerDirector()
    client.add_handler(urllib.request.HTTPHandler())
    client.add_handler(urllib.request.HTTPDefaultErrorHandler())
    client.add_handler(urllib.request.HTTPErrorProcessor())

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
    cfg = request("state")["config"]
    cfg.update(Threshold=0.001, Stable=0, Output="/output/rendered")
    request("config", cfg)
    state = wait_until(lambda s: len(s["videos"]) == 1)
    assert not state["hardware"]["H264"]
    video = state["videos"][0]
    source = url + "media/" + video["ID"]
    with client.open(urllib.request.Request(source + "/source", headers={"Range": "bytes=0-63"})) as response:
        assert response.status == 206 and response.read() == src.read_bytes()[:64]
    with client.open(source + "/preview", timeout=20) as response:
        assert response.headers.get_content_type() == "video/mp4"
        preview = response.read()
        assert preview[4:8] == b"ftyp" and b"avc1" in preview and b"moof" in preview
    assert not request("state")["jobs"]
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
    j = wait_job("replaced")
    backup = f"/output/.vac-backup/{j['ID']}.mkv"
    assert j["Backup"] == backup
    assert docker("exec", container, "sha256sum", backup).split()[0] == before.hex()
    docker("exec", container, "test", "!", "-e", "/videos/.vac-backup")
    assert not src.exists() and src.with_suffix(".mp4").exists()
    request(path + "/clean", {"Confirm": True})
    docker("exec", container, "test", "-f", backup)
    request(path + "/restore", {"Confirm": True})
    wait_job("restored")
    docker("exec", container, "test", "!", "-e", backup)
    assert hashlib.sha256(src.read_bytes()).digest() == before and not src.with_suffix(".mp4").exists()
    print("PASS: scan, CPU encode, preview range, cross-volume replacement, cleanup and recovery")

    second = src.with_name("测试 2.mkv")
    second.write_bytes(src.read_bytes())
    request("scan", {})
    videos = wait_until(lambda s: len(s["videos"]) == 2)["videos"]
    request("videos/delete", {"IDs": [v["ID"] for v in videos], "Confirm": True})

    def source_deletions(state):
        return [job for job in state["jobs"] if job.get("SourceDeletion")]

    state = wait_until(lambda s: sum(j["Status"] == "source-deleted" for j in source_deletions(s)) == 2)
    deletions = source_deletions(state)
    assert not src.exists() and not second.exists()
    for job in deletions:
        assert job["Backup"] == f"/output/.vac-backup/{job['ID']}.mkv"
        assert docker("exec", container, "sha256sum", job["Backup"]).split()[0] == before.hex()
        request("job/" + job["ID"] + "/restore", {"Confirm": True})
    wait_until(lambda s: sum(j["Status"] == "restored" for j in source_deletions(s)) == 2)
    for path in (src, second):
        assert hashlib.sha256(path.read_bytes()).digest() == before
    for job in deletions:
        docker("exec", container, "test", "!", "-e", job["Backup"])
    print("PASS: batch source deletion and original restoration across filesystems")

    video = wait_until(lambda s: len(s["videos"]) == 2)["videos"][0]
    request("jobs", {"IDs": [video["ID"]], "Options": dict(
        Codec="h264", Format="mp4", Mode="auto", Height=240,
        Device="cpu", Speed="fast", Audio=96,
    )})
    state = wait_until(lambda s: any(j["Options"]["Mode"] == "auto" and j["Status"] == "ready" for j in s["jobs"]))
    automated = next(j for j in state["jobs"] if j["Options"]["Mode"] == "auto")
    assert automated["Rate"] == 198 and automated["Result"]["Height"] == 240
    assert automated["Estimate"] == int((198 + 96) * 125 * video["Duration"] * 1.01)
    print("PASS: automatic estimate and encoding use the same video bitrate")

    other = wait_until(lambda s: len(s["videos"]) == 1)["videos"][0]
    request("videos/delete-permanently", {"ID": other["ID"], "Confirm": True})
    state = wait_until(lambda s: any(j.get("PermanentDeletion") and j["Status"] == "source-deleted" for j in s["jobs"]))
    permanent = next(j for j in state["jobs"] if j.get("PermanentDeletion"))
    assert not permanent["Backup"] and permanent["Expires"] == 0
    removed = root / "videos" / other["Name"]
    assert not removed.exists()
    assert not docker("exec", container, "ls", "-A", "/output/.vac-backup")
    try:
        request("job/" + permanent["ID"] + "/restore", {"Confirm": True})
        raise AssertionError("permanently deleted source was restorable")
    except urllib.error.HTTPError as error:
        assert error.code == 400
    print("PASS: direct deletion frees the source without a backup or restore action")


if __name__ == "__main__":
    check_entrypoint()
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

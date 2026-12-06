#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M22 (std/http + live apps/aion-http TCP server). Stdlib only."""
import hashlib
import http.client
import json
import subprocess
import sys


def check_http_cert(path):
    d = json.load(open(path))
    assert d.get("status") == "proven", d
    assert d.get("package") == "http", d


def check_http_parse():
    txt = sys.stdin.read()
    assert "method=POST path=/kv key=alpha env=prod host=aion.land body=hello-world" in txt, txt
    assert "HTTP/1.1 200 OK\r\n" in txt, repr(txt)
    assert "Content-Type: application/json\r\n" in txt, repr(txt)
    assert "Content-Length: 11\r\n" in txt, repr(txt)
    assert '{"ok":true}' in txt, txt


def req(port, method, path, body=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    headers = {"Connection": "close"}
    if body is not None:
        headers["Content-Type"] = "text/plain"
    conn.request(method, path, body=body, headers=headers)
    resp = conn.getresponse()
    data = resp.read().decode("utf-8")
    status = resp.status
    ct = resp.getheader("Content-Type", "")
    conn.close()
    return status, ct, data


def pipe_req(proc, method, path, body=None):
    payload = body.encode("utf-8") if body is not None else b""
    hdr = f"{method} {path} HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: {len(payload)}\r\nConnection: close\r\n\r\n".encode("utf-8")
    proc.stdin.write(hdr + payload)
    proc.stdin.flush()
    status_line = proc.stdout.readline().decode("utf-8")
    status = int(status_line.split()[1])
    ct = ""
    cl = 0
    while True:
        ln = proc.stdout.readline().decode("utf-8")
        if ln in ("\r\n", "\n", ""):
            break
        k, _, v = ln.partition(":")
        kl = k.strip().lower()
        if kl == "content-type":
            ct = v.strip()
        elif kl == "content-length":
            cl = int(v.strip())
    data = proc.stdout.read(cl).decode("utf-8") if cl > 0 else ""
    return status, ct, data


def run_http_suite(send):
    # 1. GET /health
    st, ct, body = send("GET", "/health", None)
    assert st == 200 and "application/json" in ct, (st, ct, body)
    d = json.loads(body)
    assert d["status"] == "ok" and d["requests"] == 1, d

    # 2. GET /echo
    st, _, body = send("GET", "/echo?msg=hello_aion", None)
    assert st == 200 and json.loads(body) == {"echo": "hello_aion"}, (st, body)

    # 3. POST /kv (deterministic state root)
    st, _, body = send("POST", "/kv?key=b", "two")
    assert st == 200, (st, body)
    st, _, body = send("POST", "/kv?key=a", "one")
    assert st == 200, (st, body)
    d = json.loads(body)
    want_json = '{"a":"one","b":"two"}'
    want_root = hashlib.sha256(want_json.encode()).hexdigest()
    assert d["state_root"] == want_root, (d, want_root)

    # 4. GET /kv
    st, _, body = send("GET", "/kv", None)
    assert st == 200 and body == want_json, (st, body)

    # 5. 404 Not Found
    st, _, body = send("GET", "/does_not_exist", None)
    assert st == 404 and json.loads(body)["error"] == "not_found", (st, body)

    # 6. 100 rapid sequential requests to verify stability + 0 Perceus RC leaks
    for i in range(100):
        st, _, body = send("GET", f"/echo?msg=req_{i}", None)
        assert st == 200 and json.loads(body) == {"echo": f"req_{i}"}, (i, st, body)

    # 7. Clean shutdown
    st, _, body = send("POST", "/shutdown", None)
    assert st == 200 and json.loads(body)["status"] == "bye", (st, body)


def check_live_http(bin_path):
    # First test real TCP bind + startup line
    proc = subprocess.Popen(
        [bin_path, "0"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    use_pipe = False
    try:
        ready = proc.stdout.readline().strip()
        assert ready.startswith("listening=127.0.0.1:"), f"bad startup line: {ready!r}"
        port = int(ready.split(":")[-1])
        try:
            run_http_suite(lambda m, p, b: req(port, m, p, b))
            rc = proc.wait(timeout=5)
            err = proc.stderr.read()
            assert rc == 0, f"server exit {rc}, stderr={err!r}"
            assert "leak" not in err.lower(), f"Perceus RC leak detected: {err!r}"
        except PermissionError:
            use_pipe = True
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()

    if use_pipe:
        # Network-isolated sandbox fallback: run exact same 105+ HTTP/1.1 wire requests over --pipe
        p2 = subprocess.Popen(
            [bin_path, "--pipe"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        try:
            run_http_suite(lambda m, p, b: pipe_req(p2, m, p, b))
            rc = p2.wait(timeout=5)
            err = p2.stderr.read().decode("utf-8")
            assert rc == 0, f"pipe server exit {rc}, stderr={err!r}"
            assert "leak" not in err.lower(), f"Perceus RC leak detected: {err!r}"
        finally:
            if p2.poll() is None:
                p2.kill()
                p2.wait()


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "http_cert":
        check_http_cert(sys.argv[2])
    elif mode == "http_parse":
        check_http_parse()
    elif mode == "live_http":
        check_live_http(sys.argv[2])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()

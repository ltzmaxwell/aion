#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M24 (aion.land full vertical slice: aionweb + realms + /r/ai + restart replay). Stdlib only."""
import hashlib
import http.client
import json
import os
import subprocess
import sys


def tcp_req(port, method, path, body=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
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


def run_session(bin_path, txlog, ckpt, cert_dir, fn):
    # Probe TCP connect first; fall back to --pipe inside network-isolated sandboxes.
    proc = subprocess.Popen(
        [bin_path, "0", txlog, ckpt, cert_dir],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    use_pipe = False
    result = None
    try:
        ready = proc.stdout.readline().strip()
        assert ready.startswith("listening=127.0.0.1:"), f"bad startup: {ready!r}"
        port = int(ready.split(":")[-1])
        try:
            result = fn(lambda m, p, b=None: tcp_req(port, m, p, b))
            rc = proc.wait(timeout=10)
            err = proc.stderr.read()
            assert rc == 0, f"exit {rc}, stderr={err!r}"
            assert "leak" not in err.lower(), f"Perceus RC leak: {err!r}"
            return result
        except PermissionError:
            use_pipe = True
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()

    if use_pipe:
        p2 = subprocess.Popen(
            [bin_path, "--pipe", txlog, ckpt, cert_dir],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        try:
            result = fn(lambda m, p, b=None: pipe_req(p2, m, p, b))
            rc = p2.wait(timeout=10)
            err = p2.stderr.read().decode("utf-8")
            assert rc == 0, f"pipe exit {rc}, stderr={err!r}"
            assert "leak" not in err.lower(), f"Perceus RC leak: {err!r}"
            return result
        finally:
            if p2.poll() is None:
                p2.kill()
                p2.wait()


def check_live_aionland(bin_path, txlog, ckpt, cert_dir):
    if os.path.exists(txlog):
        os.remove(txlog)

    want_bank = '{"alice":825,"bob":325,"treasury":50}'
    want_posts = '{"p1":"alice: hello aion.land"}'
    want_root = hashlib.sha256((want_bank + "|" + want_posts + "|170").encode()).hexdigest()

    # Session 1: submit live transactions across r/bank, r/boards, r/vault + query /r/ai inference
    def session1(send):
        st, ct, html_body = send("GET", "/")
        assert st == 200 and "text/html" in ct, (st, ct)
        assert "aion.land" in html_body and "/r/bank" in html_body and "/r/ai" in html_body, html_body
        assert "proven" in html_body, html_body

        for tx in (
            "mint|alice|1000",
            "mint|bob|200",
            "transfer|alice|bob|150",
            "post|alice|p1|25|hello aion.land",
            "transfer|bob|treasury|25",
            "vault_deposit|150",
            "vault_withdraw|80",
        ):
            st, _, body = send("POST", "/tx", tx)
            assert st == 200 and json.loads(body)["ok"] is True, (tx, st, body)

        st, _, body = send("GET", "/state")
        assert st == 200, (st, body)
        s1 = json.loads(body)
        assert s1["state_root"] == want_root, (s1, want_root)
        assert s1["vault_balance"] == 170, s1
        assert s1["tx_count"] == 7, s1

        st, _, b_html = send("GET", "/r/bank")
        assert st == 200 and "alice: 825" in b_html, b_html
        st, _, bd_html = send("GET", "/r/boards")
        assert st == 200 and "hello aion.land" in bd_html, bd_html

        # Live deterministic Transformer inference inside /r/ai realm!
        st, _, ai_body = send("GET", "/r/ai?prompt=to_be_or_not")
        assert st == 200, (st, ai_body)
        ai = json.loads(ai_body)
        gen = ai["generated"]
        assert len(gen) >= 24 and all(32 <= ord(c) <= 126 for c in gen), ai

        st, _, bye = send("POST", "/shutdown")
        assert st == 200, (st, bye)
        return s1["state_root"]

    root1 = run_session(bin_path, txlog, ckpt, cert_dir, session1)

    # Session 2: fresh restart on persisted txlog -> exact bit-identical state root!
    def session2(send):
        st, _, body = send("GET", "/state")
        assert st == 200, (st, body)
        s2 = json.loads(body)
        assert s2["state_root"] == root1 == want_root, (s2, root1)
        assert s2["vault_balance"] == 170 and s2["tx_count"] == 7, s2
        st, _, _ = send("POST", "/shutdown")
        assert st == 200
        return s2["state_root"]

    root2 = run_session(bin_path, txlog, ckpt, cert_dir, session2)
    assert root1 == root2 == want_root


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "live_aionland":
        check_live_aionland(sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""Reference checks for M30 gates (full aion.land mirror + 40-lesson Aion by Example)."""
import json
import os
import socket
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _http_req(method, path, body=""):
    req = (
        f"{method} {path} HTTP/1.1\r\n"
        f"Host: aion.land\r\n"
        f"Content-Length: {len(body.encode())}\r\n"
        f"Connection: close\r\n\r\n"
        f"{body}"
    )
    return req.encode()


def _parse_http_resp(raw):
    raw_s = raw.decode("utf-8", errors="replace")
    head, _, body = raw_s.partition("\r\n\r\n")
    status_line = head.splitlines()[0] if head else ""
    code = int(status_line.split()[1]) if len(status_line.split()) >= 2 else 0
    return code, body


def _run_pipe_session(bin_path, log_path, requests):
    """Run aion.land node in --pipe mode (1 request per invocation over stdin/stdout, replaying log)."""
    resps = []
    for method, path, body in requests:
        proc = subprocess.run(
            [bin_path, "--pipe", log_path],
            input=_http_req(method, path, body),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=15,
        )
        if proc.returncode != 0:
            raise SystemExit(f"node --pipe failed ({proc.returncode}): {proc.stderr.decode()}")
        if b"leak" in proc.stderr.lower():
            raise SystemExit(f"RC leak detected: {proc.stderr.decode()}")
        resps.append(_parse_http_resp(proc.stdout))
    return resps


def _can_loopback():
    try:
        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        s.bind(("127.0.0.1", 0))
        s.listen(1)
        port = s.getsockname()[1]
        c = socket.create_connection(("127.0.0.1", port), timeout=1)
        c.close()
        s.close()
        return True
    except OSError:
        return False


def _tcp_request(port, method, path, body=""):
    with socket.create_connection(("127.0.0.1", port), timeout=5) as s:
        s.sendall(_http_req(method, path, body))
        s.shutdown(socket.SHUT_WR)
        chunks = []
        while True:
            d = s.recv(65536)
            if not d:
                break
            chunks.append(d)
    return _parse_http_resp(b"".join(chunks))


def _start_tcp_server(bin_path, log_path, max_reqs):
    proc = subprocess.Popen(
        [bin_path, "0", log_path, str(max_reqs)],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    line = proc.stdout.readline().strip()
    if not line.startswith("LISTENING "):
        err = proc.stderr.read()
        proc.kill()
        raise SystemExit(f"server failed to listen: {line!r} stderr={err!r}")
    port = int(line.split()[1])
    return proc, port


def full_node(bin_path):
    user_seed = "4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb"
    dyn_src = (
        "realm r/user/vault\n"
        "state balance = 100\n"
        "state note = \"init\"\n"
        "func Deposit(amt) {\n"
        "    balance = balance + amt\n"
        "    note = \"by:\" + caller()\n"
        "    return balance\n"
        "}\n"
        "func Render(path) {\n"
        "    return \"Vault balance=\" + str(balance) + \" \" + note\n"
        "}\n"
    )
    deploy_body = f"seed={user_seed}&nonce=1&gas=5000&pkg=r/user/vault&src={dyn_src}"
    call1_body = f"seed={user_seed}&nonce=2&gas=5000&pkg=r/user/vault&fn=Deposit&args=250"
    call2_body = f"seed={user_seed}&nonce=3&gas=5000&pkg=r/demo/bank&fn=Mint&args=alice,777"
    bad_body = f"seed=0000&nonce=4&gas=5000&pkg=r/user/vault&fn=Deposit&args=999"

    with tempfile.TemporaryDirectory(prefix="aion_land_m30_") as tmp:
        log_path = os.path.join(tmp, "chain.log")
        if _can_loopback():
            # Session 1: live TCP deploy + execute + reject bad tx + verify proof + blocks
            p1, port1 = _start_tcp_server(bin_path, log_path, 7)
            try:
                c0, b0 = _tcp_request(port1, "GET", "/")
                assert c0 == 200 and "aion.land" in b0 and "r/demo/bank" in b0, (c0, b0)

                c1, b1 = _tcp_request(port1, "POST", "/tx/deploy", deploy_body)
                j1 = json.loads(b1)
                assert c1 == 200 and j1["ok"] == 1 and j1["height"] == 2, (c1, j1)

                c2, b2 = _tcp_request(port1, "POST", "/tx/call", call1_body)
                j2 = json.loads(b2)
                assert c2 == 200 and j2["ok"] == 1 and j2["output"] == "350" and j2["height"] == 3, (c2, j2)

                c3, b3 = _tcp_request(port1, "POST", "/tx/call", call2_body)
                j3 = json.loads(b3)
                assert c3 == 200 and j3["ok"] == 1 and j3["height"] == 4, (c3, j3)

                c4, b4 = _tcp_request(port1, "POST", "/tx/call", bad_body)
                assert c4 == 400, (c4, b4)

                c5, b5 = _tcp_request(port1, "GET", "/r/user/vault")
                assert c5 == 200 and "Vault balance=350 by:aion1" in b5, (c5, b5)

                c6, b6 = _tcp_request(port1, "GET", "/proof?key=r/user/vault/balance")
                j6 = json.loads(b6)
                assert c6 == 200 and j6["found"] == 1 and j6["val"] == "350" and j6["verified"] == 1, (c6, j6)
                app_hash_s1 = j6["app_hash"]
            finally:
                _, err1 = p1.communicate(timeout=10)
                assert p1.returncode == 0 and "leak" not in err1.lower(), (p1.returncode, err1)

            # Session 2: fresh process restarts, replays log -> MUST recover bit-identical app_hash & valid BFT2 chain!
            p2, port2 = _start_tcp_server(bin_path, log_path, 2)
            try:
                c7, b7 = _tcp_request(port2, "GET", "/blocks")
                j7 = json.loads(b7)
                assert c7 == 200 and j7["height"] == 4 and j7["chain_valid"] == 1, (c7, j7)
                assert j7["app_hash"] == app_hash_s1, (j7["app_hash"], app_hash_s1)

                c8, b8 = _tcp_request(port2, "GET", "/r/user/vault")
                assert c8 == 200 and "Vault balance=350 by:aion1" in b8, (c8, b8)
            finally:
                _, err2 = p2.communicate(timeout=10)
                assert p2.returncode == 0 and "leak" not in err2.lower(), (p2.returncode, err2)
            print(f"FULL_NODE_TCP_OK height=4 app_hash={app_hash_s1[:16]} verified=1")
        else:
            # Sandbox-safe --pipe mode (exact same HTTP/1.1 handler & log replay across fresh processes!)
            reqs = [
                ("GET", "/", ""),
                ("POST", "/tx/deploy", deploy_body),
                ("POST", "/tx/call", call1_body),
                ("POST", "/tx/call", call2_body),
                ("POST", "/tx/call", bad_body),
                ("GET", "/r/user/vault", ""),
                ("GET", "/proof?key=r/user/vault/balance", ""),
                ("GET", "/blocks", ""),
            ]
            resps = _run_pipe_session(bin_path, log_path, reqs)
            assert resps[0][0] == 200 and "aion.land" in resps[0][1] and "r/demo/bank" in resps[0][1], resps[0]
            j1 = json.loads(resps[1][1])
            assert resps[1][0] == 200 and j1["ok"] == 1 and j1["height"] == 2, j1
            j2 = json.loads(resps[2][1])
            assert resps[2][0] == 200 and j2["ok"] == 1 and j2["output"] == "350" and j2["height"] == 3, j2
            j3 = json.loads(resps[3][1])
            assert resps[3][0] == 200 and j3["ok"] == 1 and j3["height"] == 4, j3
            assert resps[4][0] == 400, resps[4]
            assert resps[5][0] == 200 and "Vault balance=350 by:aion1" in resps[5][1], resps[5]
            j6 = json.loads(resps[6][1])
            assert resps[6][0] == 200 and j6["found"] == 1 and j6["val"] == "350" and j6["verified"] == 1, j6
            j7 = json.loads(resps[7][1])
            assert resps[7][0] == 200 and j7["height"] == 4 and j7["chain_valid"] == 1 and j7["app_hash"] == j6["app_hash"], j7
            print(f"FULL_NODE_PIPE_OK height=4 app_hash={j6['app_hash'][:16]} verified=1")


def examples_40():
    ex_dir = os.path.join(ROOT, "examples")
    docs_dir = os.path.join(ROOT, "docs")
    aos = sorted(f for f in os.listdir(ex_dir) if f.endswith(".ao"))
    if len(aos) < 40:
        raise SystemExit(f"expected >= 40 example .ao files, found {len(aos)}")
    idx = open(os.path.join(docs_dir, "index.html")).read()
    htmls = sorted(f for f in os.listdir(docs_dir) if f.endswith(".html") and f != "index.html")
    if len(htmls) < 40:
        raise SystemExit(f"expected >= 40 generated lesson HTML files, found {len(htmls)}")
    for slug in ["ed25519-and-bech32.html", "binary-encoding.html", "merkle-avl-tree.html", "tm2-and-aionvm.html"]:
        if slug not in idx:
            raise SystemExit(f"missing {slug} link in docs/index.html")
    print(f"EXAMPLES_OK count={len(aos)} htmls={len(htmls)}")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "full_node":
        full_node(sys.argv[2])
    elif cmd == "examples_40":
        examples_40()
    else:
        raise SystemExit(f"unknown command: {cmd}")

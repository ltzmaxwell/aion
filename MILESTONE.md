# Active Milestone: M22 — POSIX TCP Sockets, Certified `std/http` & Zero-GC HTTP/1.1 Webserver (`apps/aion-http`)

**Status:** DONE (`77/77` green, `COMPILE_MS=43828`)
**Do not modify this file during an autoresearch run.**

## Goal
Ship **Track 2** of Phase 6 — a real zero-GC HTTP/1.1 webserver written in pure Aion v0.2:
1. **Minimal POSIX TCP Socket Runtime (`src/runtime_net.go`):**
   - Builtins: `tcp_listen(port i64) i64`, `tcp_port(fd i64) i64`, `tcp_accept(fd i64) i64`, `tcp_read(fd, max_bytes i64) str`, `tcp_write(fd i64, data str) i64`, `tcp_close(fd i64) i64`, `flush_stdout() i64`.
2. **Certified `src/stdlib/http/` (`import "std/http"`):**
   - Pure-Aion v0.2 HTTP/1.1 request parser (`parse_method`, `parse_target`, `parse_path`, `parse_query`, `parse_headers`, `parse_body`) and response formatter (`response`) using deterministic `Map[str, str]`.
3. **Real Pure-Aion HTTP/1.1 Server (`apps/aion-http/main.ao`):**
   - Binds real `127.0.0.1` TCP socket, serves `GET /health`, `GET /echo?msg=...`, `POST /kv?key=...`, `GET /kv`, `404`, and `POST /shutdown` with each request scoped in `region req_arena { ... }`.
   - Handles 100+ live TCP HTTP/1.1 requests and exits cleanly with **`0` Perceus RC leaks**.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 75 M1–M21 gates remain green.
3. **M22 gates (`PASSED == TOTAL`, `TOTAL >= 77`):**
   - **Gate 76:** `src/stdlib/http` emits a `"proven"` cert and `eval/tests/pass_51_http_parse.ao` matches `eval/ref_m22.py http_parse` with `0` RC leaks.
   - **Gate 77:** `apps/aion-http/main.ao` emits a `"proven"` cert pinned to `std/http` + `std/encoding`, builds cleanly, and passes `eval/ref_m22.py live_http` (105+ live HTTP/1.1 requests over `127.0.0.1` TCP, exact JSON/status/SHA-256 checks, clean shutdown, **`0` Perceus RC leaks**).
4. Full evaluation completes in `<= 95000 ms` (`COMPILE_MS <= 95000`).

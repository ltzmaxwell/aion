package main

import (
	"runtime"
	"testing"
)

func TestHttpServeConcurrentLoadAndKeepaliveParking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("concurrent poller HTTP test requires Unix")
	}
	src := `package main

import "std/errors"
import "std/http"
import "std/net"

func read_http_response(n Net, fd i64) str {
    var out str = ""
    var loops i64 = 0
    for loops < 100 {
        chunk := n.read_bytes(fd, 4096)
        if len(chunk) == 0 {
            break
        }
        out = out + bytes_to_str(chunk)
        sep := str_find(out, "\r\n\r\n")
        if sep >= 0 {
            // Parse Content-Length from headers to know when full response arrived on keep-alive conn
            head := str_slice(out, 0, sep)
            body_start := sep + 4
            cl_idx := str_find(head, "Content-Length: ")
            if cl_idx >= 0 {
                rest := str_slice(head, cl_idx + 16, len(head))
                eol := str_find(rest, "\r\n")
                var cl_str str = rest
                if eol >= 0 {
                    cl_str = str_slice(rest, 0, eol)
                }
                // Parse non-negative integer
                var cl i64 = 0
                var k i64 = 0
                for k < len(cl_str) {
                    b := str_byte(cl_str, k)
                    if b >= 48 && b <= 57 {
                        cl = cl * 10 + (b - 48)
                    }
                    k++
                }
                if len(out) - body_start >= cl {
                    return out
                }
            } else {
                return out
            }
        }
        loops++
    }
    return out
}

func run_concurrent_test(n Net, sp Spawn, clk Clock, io IO) Result[Unit, errors.Error] {
    var r http.Router = http.RouterNew()
    http.RouterHandle(mut r, "GET", "/ping/:id", func(req http.Request) http.Response {
        return http.TextResponse(200, "pong:" + http.RouteParam(req, "id"))
    })
    http.RouterHandle(mut r, "POST", "/echo", func(req http.Request) http.Response {
        return http.TextResponse(200, "echo:" + req.Body)
    })

    // Configure ONLY 2 worker threads, then park 6 simultaneous idle keep-alive connections!
    // If idle connections occupied worker threads, connections 3..6 and new requests would deadlock.
    var cfg http.ServeConfig = http.DefaultServeConfig()
    cfg.MaxWorkers = 2
    cfg.MaxConns = 64
    cfg.HeaderTimeoutMs = 3000
    cfg.BodyTimeoutMs = 3000
    cfg.IdleTimeoutMs = 5000

    inject_ch := make(Chan[i64], 32)
    stop_ch := make(Chan[i64], 1)

    srv_tid := sp.run(func() i64 {
        return http.ServeConcurrentWithChannel(n, sp, clk, -1, inject_ch, r, cfg, stop_ch)
    })

    // 1. Open 6 keep-alive connections and send 1st request on each, leaving all 6 IDLE & PARKED in poller
    var idle_clients []i64 = make([]i64, 0)
    var i i64 = 0
    for i < 6 {
        pair := net.SocketPair(n)?
        _ = chan_send(inject_ch, pair[0])
        cfd := pair[1]
        _ = n.set_timeout(cfd, 3000)
        req1 := "GET /ping/k" + i64_to_str(i) + " HTTP/1.1\r\nHost: local\r\nConnection: keep-alive\r\n\r\n"
        assert(n.write(cfd, req1) == len(req1), "write req1")
        resp1 := read_http_response(n, cfd)
        assert(str_find(resp1, "200 OK") >= 0 && str_find(resp1, "pong:k" + i64_to_str(i)) >= 0, "keepalive req1 ok: " + resp1)
        push(mut idle_clients, cfd)
        i++
    }

    // 2. While all 6 idle keep-alive connections remain open & parked (> MaxWorkers=2),
    //    launch 4 concurrent client threads doing POST /echo requests!
    var ctids []i64 = make([]i64, 0)
    var c i64 = 0
    for c < 4 {
        cid := c
        pair := net.SocketPair(n)?
        _ = chan_send(inject_ch, pair[0])
        cfd := pair[1]
        tid := sp.run(func() i64 {
            _ = n.set_timeout(cfd, 3000)
            body := "payload-" + i64_to_str(cid)
            req := "POST /echo HTTP/1.1\r\nHost: local\r\nContent-Length: " + i64_to_str(len(body)) + "\r\nConnection: close\r\n\r\n" + body
            assert(n.write(cfd, req) == len(req), "write concurrent POST")
            resp := read_http_response(n, cfd)
            assert(str_find(resp, "200 OK") >= 0 && str_find(resp, "echo:" + body) >= 0, "concurrent POST response ok")
            _ = n.close(cfd)
            return 1
        })
        push(mut ctids, tid)
        c++
    }
    var j i64 = 0
    for j < len(ctids) {
        assert(sp.join(ctids[j]) == 1, "concurrent client joined")
        j++
    }

    // 3. Reuse all 6 parked idle keep-alive connections for a 2nd request (Connection: close)
    var k i64 = 0
    for k < len(idle_clients) {
        cfd := idle_clients[k]
        req2 := "GET /ping/r" + i64_to_str(k) + " HTTP/1.1\r\nHost: local\r\nConnection: close\r\n\r\n"
        assert(n.write(cfd, req2) == len(req2), "write req2 on parked conn")
        resp2 := read_http_response(n, cfd)
        assert(str_find(resp2, "200 OK") >= 0 && str_find(resp2, "pong:r" + i64_to_str(k)) >= 0, "keepalive req2 ok: " + resp2)
        _ = n.close(cfd)
        k++
    }

    _ = chan_close(stop_ch)
    served := sp.join(srv_tid)
    assert(served == 16, "expected 6 + 4 + 6 = 16 requests served, got " + i64_to_str(served))
    _ = io.println("HTTP_CONCURRENT_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_concurrent_test(os.net(), os.spawn(), os.clock(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_concurrent_test failed: " + e.Msg)
            return 1
        }
    }
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "HTTP_CONCURRENT_OK" {
			t.Fatalf("ASan+UBSan: want HTTP_CONCURRENT_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "HTTP_CONCURRENT_OK" {
			t.Fatalf("TSan: want HTTP_CONCURRENT_OK, got %q", got)
		}
	})
}

func TestHttpServeConcurrentSmugglingAndTimeouts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("concurrent poller HTTP test requires Unix")
	}
	src := `package main

import "std/errors"
import "std/http"
import "std/net"

func read_all_until_close(n Net, fd i64) str {
    var out str = ""
    var loops i64 = 0
    for loops < 64 {
        chunk := n.read_bytes(fd, 4096)
        if len(chunk) == 0 {
            break
        }
        out = out + bytes_to_str(chunk)
        loops++
    }
    return out
}

func run_security_test(n Net, sp Spawn, clk Clock, io IO) Result[Unit, errors.Error] {
    var r http.Router = http.RouterNew()
    http.RouterHandle(mut r, "POST", "/submit", func(req http.Request) http.Response {
        return http.TextResponse(200, "ok:" + req.Body)
    })

    var cfg http.ServeConfig = http.DefaultServeConfig()
    cfg.MaxWorkers = 2
    cfg.HeaderTimeoutMs = 100
    cfg.BodyTimeoutMs = 100
    cfg.IdleTimeoutMs = 100
    cfg.MaxHeaderBytes = 256
    cfg.MaxBodyBytes = 32

    inject_ch := make(Chan[i64], 16)
    stop_ch := make(Chan[i64], 1)

    srv_tid := sp.run(func() i64 {
        return http.ServeConcurrentWithChannel(n, sp, clk, -1, inject_ch, r, cfg, stop_ch)
    })

    // 1. Request smuggling defense: BOTH Transfer-Encoding: chunked AND Content-Length -> 400 + Connection: close
    p1 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p1[0])
    _ = n.set_timeout(p1[1], 2000)
    smuggle1 := "POST /submit HTTP/1.1\r\nHost: local\r\nTransfer-Encoding: chunked\r\nContent-Length: 4\r\n\r\n0\r\n\r\n"
    _ = n.write(p1[1], smuggle1)
    r1 := read_all_until_close(n, p1[1])
    assert(str_find(r1, "400 Bad Request") >= 0 && str_find(r1, "Connection: close") >= 0, "CL+TE smuggling rejected with 400 + Connection: close, got: " + r1)
    _ = n.close(p1[1])

    // 2. Conflicting duplicate Content-Length -> 400 + Connection: close
    p2 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p2[0])
    _ = n.set_timeout(p2[1], 2000)
    smuggle2 := "POST /submit HTTP/1.1\r\nHost: local\r\nContent-Length: 4\r\nContent-Length: 8\r\n\r\nabcd"
    _ = n.write(p2[1], smuggle2)
    r2 := read_all_until_close(n, p2[1])
    assert(str_find(r2, "400 Bad Request") >= 0 && str_find(r2, "Connection: close") >= 0, "dual CL rejected with 400, got: " + r2)
    _ = n.close(p2[1])

    // 3. Slowloris partial header timeout -> 408 Request Timeout + Connection: close
    p3 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p3[0])
    _ = n.set_timeout(p3[1], 2000)
    _ = n.write(p3[1], "POST /submit HTTP/1.1\r\nHost: slow\r\n")
    r3 := read_all_until_close(n, p3[1])
    assert(str_find(r3, "408 Request Timeout") >= 0 && str_find(r3, "Connection: close") >= 0, "slow header timed out with 408, got: " + r3)
    _ = n.close(p3[1])

    // 4. Oversized header -> 431
    p4 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p4[0])
    _ = n.set_timeout(p4[1], 2000)
    var big_hdr str = "POST /submit HTTP/1.1\r\nHost: x\r\nX-Pad: "
    var bi i64 = 0
    for bi < 300 {
        big_hdr = big_hdr + "a"
        bi++
    }
    big_hdr = big_hdr + "\r\n\r\n"
    _ = n.write(p4[1], big_hdr)
    r4 := read_all_until_close(n, p4[1])
    assert(str_find(r4, "431") >= 0 && str_find(r4, "Connection: close") >= 0, "oversized header rejected with 431, got: " + r4)
    _ = n.close(p4[1])

    // 5. Oversized body -> 413
    p5 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p5[0])
    _ = n.set_timeout(p5[1], 2000)
    big_body := "POST /submit HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n0123456789012345678901234567890123456789"
    _ = n.write(p5[1], big_body)
    r5 := read_all_until_close(n, p5[1])
    assert(str_find(r5, "413") >= 0 && str_find(r5, "Connection: close") >= 0, "oversized body rejected with 413, got: " + r5)
    _ = n.close(p5[1])

    // 6. Idle keep-alive connection with zero bytes -> evicted silently after IdleTimeoutMs
    p6 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p6[0])
    _ = n.set_timeout(p6[1], 2000)
    r6 := read_all_until_close(n, p6[1])
    assert(len(r6) == 0, "idle connection closed cleanly after IdleTimeoutMs")
    _ = n.close(p6[1])

    // 7. Extra smuggling/malformed cases: xchunked (501), Content-Length: +5 (400), space before colon (400)
    p7 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p7[0])
    _ = n.set_timeout(p7[1], 2000)
    _ = n.write(p7[1], "POST /submit HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: xchunked\r\n\r\n0\r\n\r\n")
    r7 := read_all_until_close(n, p7[1])
    assert(str_find(r7, "501") >= 0 && str_find(r7, "Connection: close") >= 0, "xchunked rejected 501, got: " + r7)
    _ = n.close(p7[1])

    p8 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p8[0])
    _ = n.set_timeout(p8[1], 2000)
    _ = n.write(p8[1], "POST /submit HTTP/1.1\r\nHost: x\r\nContent-Length: +5\r\n\r\nhello")
    r8 := read_all_until_close(n, p8[1])
    assert(str_find(r8, "400") >= 0 && str_find(r8, "Connection: close") >= 0, "signed CL rejected 400, got: " + r8)
    _ = n.close(p8[1])

    p9 := net.SocketPair(n)?
    _ = chan_send(inject_ch, p9[0])
    _ = n.set_timeout(p9[1], 2000)
    _ = n.write(p9[1], "POST /submit HTTP/1.1\r\nHost : x\r\n\r\n")
    r9 := read_all_until_close(n, p9[1])
    assert(str_find(r9, "400") >= 0 && str_find(r9, "Connection: close") >= 0, "space before colon rejected 400, got: " + r9)
    _ = n.close(p9[1])

    _ = chan_close(stop_ch)
    served := sp.join(srv_tid)
    assert(served == 0, "no malicious/timed-out request reached router")
    _ = io.println("HTTP_SECURITY_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_security_test(os.net(), os.spawn(), os.clock(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_security_test failed: " + e.Msg)
            return 1
        }
    }
}
`
	got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
	if got != "HTTP_SECURITY_OK" {
		t.Fatalf("ASan+UBSan: want HTTP_SECURITY_OK, got %q", got)
	}
}

func TestHttpStreamingReaderWriter(t *testing.T) {
	src := `package main

import "std/bytes"
import "std/http"

func main(os OS) i64 {
    io := os.io()
    src_buf := bytes.NewBufferString("hello streaming world 1234567890!")
    wire_buf := bytes.NewBufferString("")

    var hdrs Map[str, str] = make(Map[str, str])
    map_set(mut hdrs, "Content-Type", "text/plain")
    match http.WriteStreamingResponse(wire_buf, 200, hdrs, src_buf, 8) {
        Ok(total) => { assert(total == 33, "streamed 33 body bytes") }
        Err(e) => { assert(false, "WriteStreamingResponse failed: " + e.Msg) }
    }
    wire := wire_buf.ToStr()
    assert(str_find(wire, "HTTP/1.1 200 OK\r\n") == 0, "status line")
    assert(str_find(wire, "Transfer-Encoding: chunked\r\n") >= 0, "chunked header")
    assert(str_find(wire, "\r\n0\r\n\r\n") >= 0, "terminating 0-chunk")

    // Decode chunked body back into a destination io.Writer
    sep := str_find(wire, "\r\n\r\n")
    assert(sep >= 0, "wire header separator")
    body_wire := bytes.NewBufferString(str_slice(wire, sep + 4, len(wire)))
    dst_buf := bytes.NewBufferString("")
    match http.ReadChunkedBodyToWriter(body_wire, dst_buf, 1024) {
        Ok(n) => { assert(n == 33, "decoded 33 body bytes") }
        Err(e) => { assert(false, "ReadChunkedBodyToWriter failed: " + e.Msg) }
    }
    assert(dst_buf.ToStr() == "hello streaming world 1234567890!", "exact roundtrip")

    // Enforce max_bytes limit during streaming decode
    body_wire2 := bytes.NewBufferString(str_slice(wire, sep + 4, len(wire)))
    dst_small := bytes.NewBufferString("")
    match http.ReadChunkedBodyToWriter(body_wire2, dst_small, 10) {
        Ok(_) => { assert(false, "should reject body exceeding max_bytes") }
        Err(_) => {}
    }

    // CP3d C4: 204 No Content omits Transfer-Encoding and body
    wire_204 := bytes.NewBufferString("")
    src_204 := bytes.NewBufferString("ignored")
    match http.WriteStreamingResponse(wire_204, 204, hdrs, src_204, 8) {
        Ok(n) => { assert(n == 0, "204 wrote 0 body bytes") }
        Err(e) => { assert(false, "204 failed: " + e.Msg) }
    }
    w204 := wire_204.ToStr()
    assert(str_find(w204, "HTTP/1.1 204") == 0 && str_find(w204, "Transfer-Encoding") < 0, "204 omits Transfer-Encoding: " + w204)

    _ = io.println("HTTP_STREAM_OK")
    return 0
}
`
	got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
	if got != "HTTP_STREAM_OK" {
		t.Fatalf("ASan+UBSan: want HTTP_STREAM_OK, got %q", got)
	}
}

func TestHttpServeConcurrentBackpressureAndMaxConns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("concurrent poller HTTP test requires Unix")
	}
	// Exercises CP3d C1 (non-blocking dispatch returns 503 when workers+queue full without stalling
	// 408/stop) and C3 (MaxConns counts both in-flight worker connections and parked connections).
	src := `package main

import "std/errors"
import "std/http"
import "std/net"

func read_to_eof(n Net, fd i64) str {
    var out str = ""
    var i i64 = 0
    for i < 64 {
        b := n.read_bytes(fd, 4096)
        if len(b) == 0 {
            break
        }
        out = out + bytes_to_str(b)
        i++
    }
    return out
}

func run_bp(n Net, sp Spawn, clk Clock, io IO) Result[Unit, errors.Error] {
    started := make(Chan[i64], 4)
    release := make(Chan[i64], 1)

    var r http.Router = http.RouterNew()
    http.RouterHandle(mut r, "GET", "/hold", func(req http.Request) http.Response {
        _ = chan_try_send(started, 1)
        _, _ = chan_recv(release)
        return http.TextResponse(200, "released")
    })

    // Part A (C1): MaxWorkers=1 (work_ch cap=4), MaxConns=32.
    // 1 request occupies worker + 4 fill work_ch -> 6th gets 503 immediately AND slowloris gets 408!
    var cfg http.ServeConfig = http.DefaultServeConfig()
    cfg.MaxWorkers = 1
    cfg.MaxConns = 32
    cfg.HeaderTimeoutMs = 80
    cfg.BodyTimeoutMs = 1000
    cfg.IdleTimeoutMs = 2000

    inj := make(Chan[i64], 32)
    stop := make(Chan[i64], 1)
    srv := sp.run(func() i64 {
        return http.ServeConcurrentWithChannel(n, sp, clk, -1, inj, r, cfg, stop)
    })

    var held []i64 = make([]i64, 0)
    var i i64 = 0
    for i < 5 {
        p := net.SocketPair(n)?
        _ = chan_send(inj, p[0])
        _ = n.set_timeout(p[1], 2000)
        _ = n.write(p[1], "GET /hold HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
        push(mut held, p[1])
        i++
    }
    _, _ = chan_recv(started)
    _ = clk.sleep_ms(30)

    // 6th request while worker+queue are full -> must immediately return 503 (event loop not blocked!)
    p6 := net.SocketPair(n)?
    _ = chan_send(inj, p6[0])
    _ = n.set_timeout(p6[1], 2000)
    _ = n.write(p6[1], "GET /hold HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
    r6 := read_to_eof(n, p6[1])
    assert(str_find(r6, "503") >= 0, "saturated queue returns 503 immediately, got: " + r6)
    _ = n.close(p6[1])

    // Slowloris while worker is still held -> event loop STILL fires 408 timeout!
    pslow := net.SocketPair(n)?
    _ = chan_send(inj, pslow[0])
    _ = n.set_timeout(pslow[1], 2000)
    _ = n.write(pslow[1], "GET /hold HTTP/1.1\r\nHost: slow\r\n")
    rslow := read_to_eof(n, pslow[1])
    assert(str_find(rslow, "408") >= 0, "408 still fires while worker is blocked, got: " + rslow)
    _ = n.close(pslow[1])

    // Release blocked workers & drain held clients
    _ = chan_close(release)
    var j i64 = 0
    for j < len(held) {
        resp := read_to_eof(n, held[j])
        assert(str_find(resp, "200 OK") >= 0, "held req finished 200 OK")
        _ = n.close(held[j])
        j++
    }
    _ = chan_close(stop)
    _ = sp.join(srv)

    // Part B (C3): MaxConns=2 counts in-flight worker connections + parked connections
    release2 := make(Chan[i64], 1)
    started2 := make(Chan[i64], 2)
    var r2 http.Router = http.RouterNew()
    http.RouterHandle(mut r2, "GET", "/hold", func(req http.Request) http.Response {
        _ = chan_try_send(started2, 1)
        _, _ = chan_recv(release2)
        return http.TextResponse(200, "ok")
    })
    var cfg2 http.ServeConfig = http.DefaultServeConfig()
    cfg2.MaxWorkers = 2
    cfg2.MaxConns = 2
    cfg2.IdleTimeoutMs = 2000
    inj2 := make(Chan[i64], 8)
    stop2 := make(Chan[i64], 1)
    srv2 := sp.run(func() i64 {
        return http.ServeConcurrentWithChannel(n, sp, clk, -1, inj2, r2, cfg2, stop2)
    })
    a1 := net.SocketPair(n)?
    a2 := net.SocketPair(n)?
    _ = chan_send(inj2, a1[0])
    _ = chan_send(inj2, a2[0])
    _ = n.set_timeout(a1[1], 2000)
    _ = n.set_timeout(a2[1], 2000)
    _ = n.write(a1[1], "GET /hold HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
    _ = n.write(a2[1], "GET /hold HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
    _, _ = chan_recv(started2)
    _, _ = chan_recv(started2)

    // Both connections are now in-flight in workers (NOT in parked conns map) — 3rd MUST get 503!
    a3 := net.SocketPair(n)?
    _ = chan_send(inj2, a3[0])
    _ = n.set_timeout(a3[1], 2000)
    _ = n.write(a3[1], "GET /hold HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
    ra3 := read_to_eof(n, a3[1])
    assert(str_find(ra3, "503") >= 0, "3rd conn rejected 503 while 2 in-flight in workers, got: " + ra3)
    _ = n.close(a3[1])

    _ = chan_close(release2)
    _ = read_to_eof(n, a1[1])
    _ = read_to_eof(n, a2[1])
    _ = n.close(a1[1])
    _ = n.close(a2[1])
    _ = chan_close(stop2)
    _ = sp.join(srv2)

    _ = io.println("HTTP_BP_MAXCONNS_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_bp(os.net(), os.spawn(), os.clock(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_bp failed: " + e.Msg)
            return 1
        }
    }
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "HTTP_BP_MAXCONNS_OK" {
			t.Fatalf("ASan+UBSan: want HTTP_BP_MAXCONNS_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "HTTP_BP_MAXCONNS_OK" {
			t.Fatalf("TSan: want HTTP_BP_MAXCONNS_OK, got %q", got)
		}
	})
}

use std::env;

fn parse_http_len(buf: &[u8]) -> i64 {
    let n = buf.len();
    let mut i = 0usize;
    let mut m_hash: i64 = 0;
    while i < n {
        let b = buf[i];
        if b == 32 {
            i += 1;
            break;
        }
        m_hash = m_hash.wrapping_mul(31).wrapping_add(b as i64);
        i += 1;
    }
    let mut p_len: i64 = 0;
    while i < n {
        let b = buf[i];
        if b == 32 {
            i += 1;
            break;
        }
        p_len += 1;
        i += 1;
    }
    while i < n {
        let b = buf[i];
        i += 1;
        if b == 10 {
            break;
        }
    }
    let mut hdrs: i64 = 0;
    let mut clen: i64 = 0;
    while i < n {
        let line_start = i;
        let mut colon: isize = -1;
        while i < n {
            let b = buf[i];
            if b == 58 && colon < 0 {
                colon = i as isize;
            }
            i += 1;
            if b == 10 {
                break;
            }
        }
        if i - line_start <= 2 {
            break;
        }
        hdrs += 1;
        if colon >= line_start as isize && (colon as usize) - line_start == 14 {
            if buf[line_start] == 67 && buf[line_start + 13] == 104 {
                let mut j = (colon as usize) + 1;
                while j < i {
                    let d = buf[j] as i64;
                    if d >= 48 && d <= 57 {
                        clen = clen.wrapping_mul(10).wrapping_add(d - 48);
                    }
                    j += 1;
                }
            }
        }
    }
    m_hash
        .wrapping_add(p_len * 17)
        .wrapping_add(hdrs * 131 + clen)
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let mut iters: usize = 500_000;
    if args.len() >= 2 && args[1] == "--smoke" {
        iters = 5_000;
    }
    let req1 = b"POST /v1/clearing/settle?batch=42 HTTP/1.1\r\nHost: api.aion.local\r\nUser-Agent: bench/1.0\r\nContent-Type: application/json\r\nContent-Length: 2048\r\nX-Request-Id: req-998877\r\n\r\n";
    let req2 = b"GET /v1/accounts/alice/balance HTTP/1.1\r\nHost: api.aion.local\r\nAccept: */*\r\nContent-Length: 0\r\n\r\n";
    let mut acc: i64 = 0;
    for i in 0..iters {
        if (i & 1) == 0 {
            acc = acc.wrapping_add(parse_http_len(req1));
        } else {
            acc = acc.wrapping_add(parse_http_len(req2));
        }
    }
    println!("CHECKSUM={}", acc);
}

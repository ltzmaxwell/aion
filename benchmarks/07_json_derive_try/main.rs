use std::env;
use std::fmt::Write;

struct Order {
    id: i64,
    symbol: String,
    qty: i64,
    price_cents: i64,
    urgent: bool,
}

fn push_escaped(out: &mut String, s: &str) {
    out.push('"');
    for b in s.bytes() {
        match b {
            b'"' => out.push_str("\\\""),
            b'\\' => out.push_str("\\\\"),
            b'\n' => out.push_str("\\n"),
            b'\r' => out.push_str("\\r"),
            b'\t' => out.push_str("\\t"),
            _ => out.push(b as char),
        }
    }
    out.push('"');
}

fn encode_order(o: &Order) -> String {
    let mut out = String::with_capacity(96);
    let _ = write!(out, "{{\"id\":{},\"symbol\":", o.id);
    push_escaped(&mut out, &o.symbol);
    let _ = write!(
        out,
        ",\"qty\":{},\"price_cents\":{},\"urgent\":{}}}",
        o.qty,
        o.price_cents,
        if o.urgent { "true" } else { "false" }
    );
    out
}

fn skip_ws(b: &[u8], mut p: usize) -> usize {
    while p < b.len() && matches!(b[p], b' ' | b'\t' | b'\n' | b'\r') {
        p += 1;
    }
    p
}

fn parse_str(s: &str, mut p: usize) -> Result<(String, usize), &'static str> {
    let b = s.as_bytes();
    if p >= b.len() || b[p] != b'"' {
        return Err("expected string");
    }
    p += 1;
    let start = p;
    while p < b.len() {
        let c = b[p];
        if c == b'"' {
            return Ok((s[start..p].to_string(), p + 1));
        }
        if c < 0x20 {
            return Err("control char");
        }
        if c == b'\\' {
            let mut out = Vec::with_capacity(p - start + 16);
            out.extend_from_slice(&b[start..p]);
            while p < b.len() {
                let ch = b[p];
                if ch == b'"' {
                    let st = String::from_utf8(out).map_err(|_| "utf8")?;
                    return Ok((st, p + 1));
                }
                if ch < 0x20 {
                    return Err("control char");
                }
                if ch == b'\\' {
                    p += 1;
                    if p >= b.len() {
                        return Err("eof escape");
                    }
                    match b[p] {
                        b'"' | b'\\' | b'/' => out.push(b[p]),
                        b'b' => out.push(0x08),
                        b'f' => out.push(0x0c),
                        b'n' => out.push(b'\n'),
                        b'r' => out.push(b'\r'),
                        b't' => out.push(b'\t'),
                        _ => return Err("bad escape"),
                    }
                    p += 1;
                    continue;
                }
                out.push(ch);
                p += 1;
            }
            return Err("unterminated string");
        }
        p += 1;
    }
    Err("unterminated string")
}

fn parse_i64(s: &str, mut p: usize) -> Result<(i64, usize), &'static str> {
    let b = s.as_bytes();
    let start = p;
    if p < b.len() && b[p] == b'-' {
        p += 1;
    }
    if p >= b.len() || !b[p].is_ascii_digit() {
        return Err("expected int");
    }
    if b[p] == b'0' && p + 1 < b.len() && b[p + 1].is_ascii_digit() {
        return Err("leading zero");
    }
    while p < b.len() && b[p].is_ascii_digit() {
        p += 1;
    }
    let v = s[start..p].parse::<i64>().map_err(|_| "int overflow")?;
    Ok((v, p))
}

fn parse_bool(s: &str, p: usize) -> Result<(bool, usize), &'static str> {
    if s[p..].starts_with("true") {
        return Ok((true, p + 4));
    }
    if s[p..].starts_with("false") {
        return Ok((false, p + 5));
    }
    Err("expected bool")
}

fn decode_order(s: &str) -> Result<Order, &'static str> {
    let b = s.as_bytes();
    let mut p = skip_ws(b, 0);
    if p >= b.len() || b[p] != b'{' {
        return Err("expected {");
    }
    p += 1;
    let mut id = 0i64;
    let mut symbol = String::new();
    let mut qty = 0i64;
    let mut price_cents = 0i64;
    let mut urgent = false;
    let mut seen = 0u8;
    loop {
        p = skip_ws(b, p);
        if p >= b.len() {
            return Err("eof");
        }
        if b[p] == b'}' {
            p += 1;
            break;
        }
        if seen != 0 {
            if b[p] != b',' {
                return Err("expected ,");
            }
            p = skip_ws(b, p + 1);
        }
        let (key, np) = parse_str(s, p)?;
        p = skip_ws(b, np);
        if p >= b.len() || b[p] != b':' {
            return Err("expected :");
        }
        p = skip_ws(b, p + 1);
        match key.as_str() {
            "id" => {
                if seen & 1 != 0 { return Err("dup"); }
                let (v, np2) = parse_i64(s, p)?;
                id = v; p = np2; seen |= 1;
            }
            "symbol" => {
                if seen & 2 != 0 { return Err("dup"); }
                let (v, np2) = parse_str(s, p)?;
                symbol = v; p = np2; seen |= 2;
            }
            "qty" => {
                if seen & 4 != 0 { return Err("dup"); }
                let (v, np2) = parse_i64(s, p)?;
                qty = v; p = np2; seen |= 4;
            }
            "price_cents" => {
                if seen & 8 != 0 { return Err("dup"); }
                let (v, np2) = parse_i64(s, p)?;
                price_cents = v; p = np2; seen |= 8;
            }
            "urgent" => {
                if seen & 16 != 0 { return Err("dup"); }
                let (v, np2) = parse_bool(s, p)?;
                urgent = v; p = np2; seen |= 16;
            }
            _ => return Err("unknown key"),
        }
    }
    p = skip_ws(b, p);
    if p != b.len() || seen != 31 {
        return Err("trailing or missing");
    }
    if !(qty > 0 && price_cents >= 0) {
        return Err("invariant");
    }
    Ok(Order { id, symbol, qty, price_cents, urgent })
}

fn roundtrip_valid(ord: &Order) -> Result<i64, &'static str> {
    let raw = encode_order(ord);
    let dec = decode_order(&raw)?;
    let u = if dec.urgent { 1i64 } else { 0i64 };
    Ok(dec.id
        .wrapping_add(dec.qty.wrapping_mul(31))
        .wrapping_add(dec.price_cents.wrapping_mul(7))
        .wrapping_add((raw.len() as i64).wrapping_mul(13))
        .wrapping_add((dec.symbol.len() as i64).wrapping_mul(5))
        .wrapping_add(u))
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let rounds: i64 = if args.len() >= 2 && args[1] == "--smoke" { 2000 } else { 100000 };
    let syms = ["BTC/USD", "ETH\"X", "SOL\\1", "AION-V1"];
    let bad = [
        "{\"id\":1,\"symbol\":\"A\",\"qty\":0,\"price_cents\":100,\"urgent\":true}",
        "{\"id\":1,\"symbol\":\"A\",\"qty\":2,\"price_cents\":-5,\"urgent\":false}",
        "{\"id\":1,\"symbol\":\"A\",\"qty\":2,\"price_cents\":10,\"urgent\":true,\"extra\":1}",
        "{\"id\":1,\"id\":2,\"symbol\":\"A\",\"qty\":2,\"price_cents\":10,\"urgent\":true}",
        "{\"id\":1,\"symbol\":\"A\",\"qty\":2,\"price_cents\":10,\"urgent\":true} trailing",
    ];
    let mut checksum: i64 = 0;
    let mut err_count: i64 = 0;
    for r in 0..rounds {
        if r % 10 == 9 {
            let bidx = ((r / 10) % 5) as usize;
            match decode_order(bad[bidx]) {
                Ok(dec) => checksum = checksum.wrapping_add(dec.id),
                Err(_) => {
                    err_count += 1;
                    checksum = checksum.wrapping_add(17 + bidx as i64);
                }
            }
        } else {
            let ord = Order {
                id: r + 1,
                symbol: syms[(r & 3) as usize].to_string(),
                qty: (r % 97) + 1,
                price_cents: (r * 37) % 100000,
                urgent: (r & 1) == 0,
            };
            match roundtrip_valid(&ord) {
                Ok(v) => checksum = checksum.wrapping_add(v),
                Err(_) => err_count += 1,
            }
        }
    }
    checksum = checksum.wrapping_add(err_count.wrapping_mul(1009));
    println!("CHECKSUM={}", checksum);
}

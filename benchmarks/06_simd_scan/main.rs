use std::env;

fn find_json_special(buf: &[u8], start: usize) -> usize {
    let mut i = start;
    let n = buf.len();
    while i < n {
        let b = buf[i];
        if b == 34 || b == 92 || b < 32 {
            return i;
        }
        i += 1;
    }
    n
}

fn scan_all_json_specials(buf: &[u8]) -> i64 {
    let n = buf.len();
    let mut pos = 0usize;
    let mut acc: i64 = 0;
    while pos < n {
        let hit = find_json_special(buf, pos);
        if hit < n {
            acc = acc.wrapping_add((hit + 1) as i64);
            pos = hit + 1;
        } else {
            pos = n;
        }
    }
    acc
}

fn count_byte(buf: &[u8], target: u8) -> i64 {
    let mut total: i64 = 0;
    for &b in buf {
        if b == target {
            total += 1;
        }
    }
    total
}

fn xor_and_sum(dst: &mut [u8], a: &[u8], b: &[u8]) -> i64 {
    let mut total: i64 = 0;
    for ((d, &x), &y) in dst.iter_mut().zip(a.iter()).zip(b.iter()) {
        let v = x ^ y;
        *d = v;
        total += v as i64;
    }
    total
}

fn main() {
    let n: usize = 65536;
    let mut rounds: usize = 4000;
    let args: Vec<String> = env::args().collect();
    if args.len() >= 2 && args[1] == "--smoke" {
        rounds = 100;
    }
    let mut buf = vec![0u8; n];
    let mut mask = vec![0u8; n];
    let mut dst = vec![0u8; n];
    for i in 0..n {
        buf[i] = (65 + (i % 26)) as u8;
        mask[i] = ((i * 37 + 11) & 255) as u8;
    }
    let mut j = 211;
    while j < n {
        buf[j] = 34;
        j += 251;
    }
    j = 509;
    while j < n {
        buf[j] = 92;
        j += 769;
    }
    j = 1021;
    while j < n {
        buf[j] = 10;
        j += 1543;
    }

    let mut checksum: i64 = 0;
    for r in 0..rounds {
        let idx = (r * 997) & 65535;
        let old = buf[idx];
        buf[idx] = 34;

        let mut acc = scan_all_json_specials(&buf);
        acc = acc.wrapping_add(count_byte(&buf, 34));
        acc = acc.wrapping_add(xor_and_sum(&mut dst, &buf, &mask));

        buf[idx] = old;
        checksum = checksum.wrapping_mul(31).wrapping_add(acc);
    }
    println!("CHECKSUM={}", checksum);
}

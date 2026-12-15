use std::collections::BTreeMap;
use std::env;
use std::fmt::Write;

fn fnv1a_str(s: &str) -> i64 {
    let mut h: u64 = 1469598103934665603;
    for &b in s.as_bytes() {
        h = (h ^ (b as u64)).wrapping_mul(1099511628211);
    }
    h as i64
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let mut rounds: usize = 12_000;
    if args.len() >= 2 && args[1] == "--smoke" {
        rounds = 300;
    }
    let keys = [
        "acct_09", "acct_02", "acct_15", "acct_00", "acct_11", "acct_04", "acct_13", "acct_06",
        "acct_01", "acct_14", "acct_07", "acct_03", "acct_12", "acct_05", "acct_10", "acct_08",
    ];
    let mut m: BTreeMap<&str, i64> = BTreeMap::new();
    for (i, &k) in keys.iter().enumerate() {
        m.insert(k, ((i as i64) + 1) * 100);
    }
    let mut checksum: i64 = 0;
    for r in 0..rounds {
        let k = keys[r & 15];
        if let Some(v) = m.get_mut(k) {
            *v += ((r & 31) as i64) + 1;
        }
        if (r & 15) == 15 {
            let mut s = String::with_capacity(256);
            s.push('{');
            for (j, (kj, vj)) in m.iter().enumerate() {
                if j > 0 {
                    s.push(',');
                }
                let _ = write!(&mut s, "\"{}\":{}", kj, vj);
            }
            s.push('}');
            checksum = checksum.wrapping_add(fnv1a_str(&s));
        }
    }
    println!("CHECKSUM={}", checksum);
}

use std::env;

#[inline(never)]
fn weighted_sum(data: &[u8], n: usize) -> i64 {
    let mut acc: i64 = 0;
    for i in 0..n {
        acc += (data[i] as i64) * 3;
    }
    acc
}

fn main() {
    let args: Vec<String> = env::args().collect();
    const N: usize = 8192;
    let mut passes: usize = 20_000;
    if args.len() >= 2 && args[1] == "--smoke" {
        passes = 200;
    }
    let mut data = vec![0u8; N];
    for i in 0..N {
        data[i] = ((i * 131 + 17) & 255) as u8;
    }
    let mut total: i64 = 0;
    for p in 0..passes {
        let idx = p & 8191;
        data[idx] = data[idx].wrapping_add(1);
        total = total.wrapping_add(weighted_sum(&data, N));
    }
    println!("CHECKSUM={}", total);
}

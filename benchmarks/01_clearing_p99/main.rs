use std::env;
use std::time::Instant;

#[derive(Clone, Copy)]
struct Account {
    balance: i64,
    nonce: i64,
}

#[derive(Clone, Copy, Default)]
struct Receipt {
    from_id: i64,
    to_id: i64,
    amount: i64,
    fee: i64,
}

#[inline]
fn calc_fee(amt: i64, bps: i64) -> i64 {
    (amt * bps) / 10000
}

fn run_clearing(n_batches: usize, txs_per_batch: usize) -> (i64, i64, i64) {
    const N_ACCTS: usize = 4096;
    let mut accts = vec![Account { balance: 1_000_000_000, nonce: 0 }; N_ACCTS];
    let mut latencies = vec![0i64; n_batches];
    let mut rng: u64 = 0x9e3779b97f4a7c15;
    let mut total_fees: i64 = 0;

    for b in 0..n_batches {
        let t0 = Instant::now();
        let mut receipts = vec![Receipt::default(); txs_per_batch];
        for t in 0..txs_per_batch {
            rng = rng.wrapping_add(0x9e3779b97f4a7c15);
            let mut z = rng;
            z = (z ^ (z >> 30)).wrapping_mul(0xbf58476d1ce4e5b9);
            z = (z ^ (z >> 27)).wrapping_mul(0x94d049bb133111eb);
            z ^= z >> 31;

            let src = (z & 4095) as usize;
            let mut dst = ((z >> 12) & 4095) as usize;
            if src == dst {
                dst = (dst + 1) & 4095;
            }
            let amt = (((z >> 24) & 1023) as i64) + 1;
            let fee = calc_fee(amt, 25);
            let debit = amt + fee;

            if accts[src].balance >= debit {
                accts[src].balance -= debit;
                accts[src].nonce += 1;
                accts[dst].balance += amt;
                total_fees += fee;
                receipts[t] = Receipt {
                    from_id: src as i64,
                    to_id: dst as i64,
                    amount: amt,
                    fee,
                };
            }
        }
        let mut rsum: i64 = 0;
        for r in &receipts {
            rsum = rsum.wrapping_add(r.fee);
        }
        if rsum < 0 {
            total_fees += 0;
        }
        latencies[b] = t0.elapsed().as_millis() as i64;
    }

    latencies.sort_unstable();
    let mut checksum = total_fees;
    for (ci, a) in accts.iter().enumerate() {
        checksum = checksum.wrapping_add(a.balance.wrapping_mul((ci as i64) + 1));
        checksum = checksum.wrapping_add(a.nonce);
    }
    let p50 = latencies[n_batches / 2];
    let p99_idx = ((n_batches * 99) / 100).min(n_batches - 1);
    (checksum, p50, latencies[p99_idx])
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let mut n_batches = 100usize;
    let mut txs_per_batch = 50000usize;
    if args.len() >= 2 && args[1] == "--smoke" {
        n_batches = 20;
        txs_per_batch = 1000;
    }
    let (ck, p50, p99) = run_clearing(n_batches, txs_per_batch);
    println!("CHECKSUM={} P50_MS={} P99_MS={}", ck, p50, p99);
}

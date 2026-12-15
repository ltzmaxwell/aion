use std::env;
use std::time::Instant;

const NUM_ACCOUNTS: usize = 64;
const TREASURY_IDX: usize = 63;
const MAX_BALANCE: i64 = 100_000_000_000;

#[derive(Clone, Copy)]
struct Account {
    #[allow(dead_code)]
    id: i64,
    balance: i64,
    daily_limit: i64,
    daily_used: i64,
    tier: i64,
    frozen: i64,
}

#[derive(Clone, Copy, Default)]
struct TransferReceipt {
    #[allow(dead_code)]
    accepted: i64,
    settled_amount: i64,
    fee_paid: i64,
    #[allow(dead_code)]
    total_after: i64,
}

struct BatchSummary {
    accepted: i64,
    rejected: i64,
    rebates_paid: i64,
    #[allow(dead_code)]
    total_volume: i64,
    total_fees: i64,
    checksum: i64,
}

fn clamp_fee(raw_fee: i64, min_fee: i64, amount: i64) -> i64 {
    if raw_fee >= min_fee {
        return raw_fee;
    }
    if amount < min_fee {
        return amount;
    }
    min_fee
}

fn compute_fee(amount: i64, tier: i64) -> i64 {
    match tier {
        0 => clamp_fee(amount / 400, 5, amount),
        1 => clamp_fee(amount / 1000, 2, amount),
        _ => clamp_fee(amount / 2500, 1, amount),
    }
}

// Note: Safe Rust prevents `&mut a, &mut a` aliasing at compile time (like Aion's
// `mut` alias checker), but has no built-in SMT contract prover for conservation
// of funds (`sum_after == sum_before`) and grants ambient `std::net` / `std::fs`.
fn settle_pair(
    src: &mut Account,
    dst: &mut Account,
    treasury: &mut Account,
    receipt: &mut TransferReceipt,
    amount: i64,
    tier: i64,
) -> i64 {
    let fee = compute_fee(amount, tier);
    let net = amount - fee;
    let total_before = src.balance + dst.balance + treasury.balance;
    if src.frozen != 0
        || dst.frozen != 0
        || src.balance < amount
        || src.daily_limit - src.daily_used < amount
        || MAX_BALANCE - dst.balance < net
        || MAX_BALANCE - treasury.balance < fee
    {
        *receipt = TransferReceipt {
            accepted: 0,
            settled_amount: 0,
            fee_paid: 0,
            total_after: total_before,
        };
        return 0;
    }
    src.balance -= amount;
    dst.balance += net;
    treasury.balance += fee;
    src.daily_used += amount;
    *receipt = TransferReceipt {
        accepted: 1,
        settled_amount: net,
        fee_paid: fee,
        total_after: src.balance + dst.balance + treasury.balance,
    };
    1
}

fn apply_rebate(acct: &mut Account, treasury: &mut Account, rebate: i64) -> i64 {
    if acct.frozen != 0
        || rebate == 0
        || treasury.balance < rebate
        || MAX_BALANCE - acct.balance < rebate
    {
        return 0;
    }
    treasury.balance -= rebate;
    acct.balance += rebate;
    1
}

fn ledger_total(balances: &[i64]) -> i64 {
    let mut sum: i64 = 0;
    for &b in balances.iter().take(NUM_ACCOUNTS) {
        sum = sum.wrapping_add(b);
    }
    sum
}

fn init_ledger(
    balances: &mut [i64],
    limits: &mut [i64],
    used: &mut [i64],
    tiers: &mut [i64],
    frozen: &mut [i64],
) {
    for i in 0..NUM_ACCOUNTS {
        let ii = i as i64;
        if i == TREASURY_IDX {
            balances[i] = 50_000_000;
            limits[i] = MAX_BALANCE;
            used[i] = 0;
            tiers[i] = 2;
            frozen[i] = 0;
        } else {
            let tier = ii % 3;
            let limit = match tier {
                1 => 200_000_000,
                2 => 1_000_000_000,
                _ => 50_000_000,
            };
            let frz = if i == 17 || i == 41 { 1 } else { 0 };
            balances[i] = 10_000_000 + ii * 250_000;
            limits[i] = limit;
            used[i] = 0;
            tiers[i] = tier;
            frozen[i] = frz;
        }
    }
}

#[inline]
fn lcg_next(state: i64) -> i64 {
    let u = (state as u64)
        .wrapping_mul(6364136223846793005u64)
        .wrapping_add(1442695040888963407u64)
        & 9223372036854775807u64;
    u as i64
}

#[allow(clippy::too_many_arguments)]
fn settle_batch(
    balances: &mut [i64],
    limits: &[i64],
    used: &mut [i64],
    tiers: &[i64],
    frozen: &[i64],
    seed: i64,
    batch_size: i64,
    reset_epoch: i64,
) -> (BatchSummary, i64) {
    if reset_epoch != 0 {
        for u in used.iter_mut().take(TREASURY_IDX) {
            *u = 0;
        }
    }
    let mut accepted: i64 = 0;
    let mut rejected: i64 = 0;
    let mut rebates_paid: i64 = 0;
    let mut total_volume: i64 = 0;
    let mut total_fees: i64 = 0;
    let mut checksum: i64 = 0;
    let mut rng = seed;

    for t in 0..batch_size {
        rng = lcg_next(rng);
        let si = ((rng >> 16) % 63) as usize;
        rng = lcg_next(rng);
        let mut di = ((rng >> 16) % 63) as usize;
        if di == si {
            di = (di + 1) % 63;
        }
        rng = lcg_next(rng);
        let raw_amt = ((rng >> 12) % 250_000) + 1;

        let mut src = Account {
            id: si as i64,
            balance: balances[si],
            daily_limit: limits[si],
            daily_used: used[si],
            tier: tiers[si],
            frozen: frozen[si],
        };
        let mut dst = Account {
            id: di as i64,
            balance: balances[di],
            daily_limit: limits[di],
            daily_used: used[di],
            tier: tiers[di],
            frozen: frozen[di],
        };
        let mut tr = Account {
            id: TREASURY_IDX as i64,
            balance: balances[TREASURY_IDX],
            daily_limit: MAX_BALANCE,
            daily_used: 0,
            tier: 2,
            frozen: 0,
        };
        let mut rec = TransferReceipt::default();

        let src_tier = src.tier;
        let ok = settle_pair(&mut src, &mut dst, &mut tr, &mut rec, raw_amt, src_tier);
        if ok == 1 {
            accepted += 1;
            total_volume = total_volume.wrapping_add(rec.settled_amount);
            total_fees = total_fees.wrapping_add(rec.fee_paid);
            checksum = checksum.wrapping_mul(31).wrapping_add(
                rec.settled_amount
                    .wrapping_add(rec.fee_paid * 7 + (si as i64) * 13 + (di as i64)),
            );
            if src.tier == 2 && (t & 15) == 0 && rec.fee_paid >= 2 {
                if apply_rebate(&mut src, &mut tr, 1) == 1 {
                    rebates_paid += 1;
                    checksum = checksum.wrapping_add(97);
                }
            }
        } else {
            rejected += 1;
            checksum = checksum.wrapping_add((si as i64) + (di as i64) + 1);
        }
        balances[si] = src.balance;
        used[si] = src.daily_used;
        balances[di] = dst.balance;
        balances[TREASURY_IDX] = tr.balance;
    }

    (
        BatchSummary {
            accepted,
            rejected,
            rebates_paid,
            total_volume,
            total_fees,
            checksum,
        },
        rng,
    )
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let smoke = args.len() >= 2 && args[1] == "--smoke";
    let batches: usize = if smoke { 10 } else { 200 };
    let batch_size: i64 = if smoke { 2_000 } else { 10_000 };

    let mut balances = vec![0i64; NUM_ACCOUNTS];
    let mut limits = vec![0i64; NUM_ACCOUNTS];
    let mut used = vec![0i64; NUM_ACCOUNTS];
    let mut tiers = vec![0i64; NUM_ACCOUNTS];
    let mut frozen = vec![0i64; NUM_ACCOUNTS];
    init_ledger(&mut balances, &mut limits, &mut used, &mut tiers, &mut frozen);
    let initial_supply = ledger_total(&balances);

    let mut latencies = vec![0i64; batches];
    let mut total_accepted: i64 = 0;
    let mut total_rejected: i64 = 0;
    let mut total_rebates: i64 = 0;
    let mut total_fees: i64 = 0;
    let mut final_checksum: i64 = 0;
    let mut rng: i64 = 123456789;
    let mut conserved: i64 = 1;

    for (b, lat_slot) in latencies.iter_mut().enumerate() {
        let t0 = Instant::now();
        let reset_ep = if b % 5 == 0 { 1 } else { 0 };
        let (summary, next_rng) = settle_batch(
            &mut balances,
            &limits,
            &mut used,
            &tiers,
            &frozen,
            rng,
            batch_size,
            reset_ep,
        );
        rng = next_rng;
        *lat_slot = t0.elapsed().as_millis() as i64;

        total_accepted += summary.accepted;
        total_rejected += summary.rejected;
        total_rebates += summary.rebates_paid;
        total_fees = total_fees.wrapping_add(summary.total_fees);
        final_checksum = final_checksum.wrapping_mul(131).wrapping_add(summary.checksum);
        if ledger_total(&balances) != initial_supply {
            conserved = 0;
        }
    }

    let final_supply = ledger_total(&balances);
    if final_supply != initial_supply {
        conserved = 0;
    }
    for &bal in &balances {
        final_checksum = final_checksum.wrapping_mul(17).wrapping_add(bal);
    }

    latencies.sort_unstable();
    let p50 = latencies[(batches * 50) / 100];
    let p99_idx = ((batches * 99) / 100).min(batches - 1);
    let p99 = latencies[p99_idx];

    println!(
        "CHECKSUM={} ACCEPTED={} REJECTED={} REBATES={} FEES={} TOTAL_SUPPLY={} CONSERVED={} P50_MS={} P99_MS={}",
        final_checksum, total_accepted, total_rejected, total_rebates, total_fees, final_supply, conserved, p50, p99
    );
}

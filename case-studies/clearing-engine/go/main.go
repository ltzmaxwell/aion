package main

import (
	"fmt"
	"os"
	"sort"
	"time"
)

const (
	numAccounts  = 64
	maxBalance   = int64(100000000000)
	maxTxAmount  = int64(1000000000)
	treasuryIdx  = 63
	lcgMul       = uint64(6364136223846793005)
	lcgInc       = uint64(1442695040888963407)
	lcgMask      = uint64(9223372036854775807)
)

type Account struct {
	ID         int64
	Balance    int64
	DailyLimit int64
	DailyUsed  int64
	Tier       int64
	Frozen     int64
}

type TransferReceipt struct {
	Accepted      int64
	SettledAmount int64
	FeePaid       int64
	TotalAfter    int64
}

type BatchSummary struct {
	Accepted    int64
	Rejected    int64
	RebatesPaid int64
	TotalVolume int64
	TotalFees   int64
	Checksum    int64
}

func clampFee(rawFee, minFee, amount int64) int64 {
	if rawFee >= minFee {
		return rawFee
	}
	if amount < minFee {
		return amount
	}
	return minFee
}

func computeFee(amount, tier int64) int64 {
	switch tier {
	case 0:
		return clampFee(amount/400, 5, amount)
	case 1:
		return clampFee(amount/1000, 2, amount)
	default:
		return clampFee(amount/2500, 1, amount)
	}
}

// Note: Go has no static precondition/postcondition prover, no `mut` alias
// check (passing &a, &a compiles silently), and no capability isolation.
func settlePair(src, dst, treasury *Account, receipt *TransferReceipt, amount, tier int64) int64 {
	fee := computeFee(amount, tier)
	net := amount - fee
	totalBefore := src.Balance + dst.Balance + treasury.Balance
	if src.Frozen != 0 || dst.Frozen != 0 ||
		src.Balance < amount ||
		src.DailyLimit-src.DailyUsed < amount ||
		maxBalance-dst.Balance < net ||
		maxBalance-treasury.Balance < fee {
		*receipt = TransferReceipt{Accepted: 0, SettledAmount: 0, FeePaid: 0, TotalAfter: totalBefore}
		return 0
	}
	src.Balance -= amount
	dst.Balance += net
	treasury.Balance += fee
	src.DailyUsed += amount
	*receipt = TransferReceipt{
		Accepted:      1,
		SettledAmount: net,
		FeePaid:       fee,
		TotalAfter:    src.Balance + dst.Balance + treasury.Balance,
	}
	return 1
}

func applyRebate(acct, treasury *Account, rebate int64) int64 {
	if acct.Frozen != 0 || rebate == 0 || treasury.Balance < rebate || maxBalance-acct.Balance < rebate {
		return 0
	}
	treasury.Balance -= rebate
	acct.Balance += rebate
	return 1
}

func ledgerTotal(balances []int64) int64 {
	var sum uint64
	for i := 0; i < numAccounts; i++ {
		sum += uint64(balances[i])
	}
	return int64(sum)
}

func initLedger(balances, limits, used, tiers, frozen []int64) {
	for i := int64(0); i < numAccounts; i++ {
		if i == treasuryIdx {
			balances[i] = 50000000
			limits[i] = maxBalance
			used[i] = 0
			tiers[i] = 2
			frozen[i] = 0
		} else {
			tier := i % 3
			limit := int64(50000000)
			if tier == 1 {
				limit = 200000000
			} else if tier == 2 {
				limit = 1000000000
			}
			frz := int64(0)
			if i == 17 || i == 41 {
				frz = 1
			}
			balances[i] = 10000000 + i*250000
			limits[i] = limit
			used[i] = 0
			tiers[i] = tier
			frozen[i] = frz
		}
	}
}

func lcgNext(state int64) int64 {
	return int64((uint64(state)*lcgMul + lcgInc) & lcgMask)
}

func settleBatch(balances, limits, used, tiers, frozen []int64, seed, batchSize, resetEpoch int64) (BatchSummary, int64) {
	if resetEpoch != 0 {
		for k := 0; k < treasuryIdx; k++ {
			used[k] = 0
		}
	}
	var accepted, rejected, rebatesPaid int64
	var totalVolume, totalFees, checksum uint64
	rng := seed

	for t := int64(0); t < batchSize; t++ {
		rng = lcgNext(rng)
		si := (rng >> 16) % 63
		rng = lcgNext(rng)
		di := (rng >> 16) % 63
		if di == si {
			di = (di + 1) % 63
		}
		rng = lcgNext(rng)
		rawAmt := ((rng >> 12) % 250000) + 1

		src := Account{ID: si, Balance: balances[si], DailyLimit: limits[si], DailyUsed: used[si], Tier: tiers[si], Frozen: frozen[si]}
		dst := Account{ID: di, Balance: balances[di], DailyLimit: limits[di], DailyUsed: used[di], Tier: tiers[di], Frozen: frozen[di]}
		tr := Account{ID: treasuryIdx, Balance: balances[treasuryIdx], DailyLimit: maxBalance, DailyUsed: 0, Tier: 2, Frozen: 0}
		var rec TransferReceipt

		ok := settlePair(&src, &dst, &tr, &rec, rawAmt, src.Tier)
		if ok == 1 {
			accepted++
			totalVolume += uint64(rec.SettledAmount)
			totalFees += uint64(rec.FeePaid)
			checksum = checksum*31 + uint64(rec.SettledAmount) + uint64(rec.FeePaid*7+si*13+di)
			if src.Tier == 2 && (t&15) == 0 && rec.FeePaid >= 2 {
				if applyRebate(&src, &tr, 1) == 1 {
					rebatesPaid++
					checksum += 97
				}
			}
		} else {
			rejected++
			checksum += uint64(si + di + 1)
		}
		balances[si] = src.Balance
		used[si] = src.DailyUsed
		balances[di] = dst.Balance
		balances[treasuryIdx] = tr.Balance
	}

	return BatchSummary{
		Accepted:    accepted,
		Rejected:    rejected,
		RebatesPaid: rebatesPaid,
		TotalVolume: int64(totalVolume),
		TotalFees:   int64(totalFees),
		Checksum:    int64(checksum),
	}, rng
}

func main() {
	batches := int64(200)
	batchSize := int64(10000)
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		batches = 10
		batchSize = 2000
	}

	balances := make([]int64, numAccounts)
	limits := make([]int64, numAccounts)
	used := make([]int64, numAccounts)
	tiers := make([]int64, numAccounts)
	frozen := make([]int64, numAccounts)
	initLedger(balances, limits, used, tiers, frozen)
	initialSupply := ledgerTotal(balances)

	latencies := make([]int64, batches)
	var totalAccepted, totalRejected, totalRebates int64
	var totalFees, finalChecksum uint64
	rng := int64(123456789)
	conserved := int64(1)

	for b := int64(0); b < batches; b++ {
		t0 := time.Now()
		resetEp := int64(0)
		if b%5 == 0 {
			resetEp = 1
		}
		var summary BatchSummary
		summary, rng = settleBatch(balances, limits, used, tiers, frozen, rng, batchSize, resetEp)
		latencies[b] = time.Since(t0).Milliseconds()

		totalAccepted += summary.Accepted
		totalRejected += summary.Rejected
		totalRebates += summary.RebatesPaid
		totalFees += uint64(summary.TotalFees)
		finalChecksum = finalChecksum*131 + uint64(summary.Checksum)
		if ledgerTotal(balances) != initialSupply {
			conserved = 0
		}
	}

	finalSupply := ledgerTotal(balances)
	if finalSupply != initialSupply {
		conserved = 0
	}
	for i := 0; i < numAccounts; i++ {
		finalChecksum = finalChecksum*17 + uint64(balances[i])
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[(batches*50)/100]
	p99Idx := (batches * 99) / 100
	if p99Idx >= batches {
		p99Idx = batches - 1
	}
	p99 := latencies[p99Idx]

	fmt.Printf("CHECKSUM=%d ACCEPTED=%d REJECTED=%d REBATES=%d FEES=%d TOTAL_SUPPLY=%d CONSERVED=%d P50_MS=%d P99_MS=%d\n",
		int64(finalChecksum), totalAccepted, totalRejected, totalRebates, int64(totalFees), finalSupply, conserved, p50, p99)
}

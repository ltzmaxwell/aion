package main

import (
	"fmt"
	"os"
	"sort"
	"time"
)

type Account struct {
	balance int64
	nonce   int64
}

type Receipt struct {
	fromID int64
	toID   int64
	amount int64
	fee    int64
}

func calcFee(amt, bps int64) int64 {
	return (amt * bps) / 10000
}

func runClearing(nBatches, txsPerBatch int) (int64, int64, int64) {
	const nAccts = 4096
	accts := make([]Account, nAccts)
	for i := 0; i < nAccts; i++ {
		accts[i] = Account{balance: 1000000000, nonce: 0}
	}

	latencies := make([]int64, nBatches)
	rng := uint64(0x9e3779b97f4a7c15)
	var totalFees int64

	for b := 0; b < nBatches; b++ {
		t0 := time.Now()
		receipts := make([]Receipt, txsPerBatch)
		for t := 0; t < txsPerBatch; t++ {
			rng += 0x9e3779b97f4a7c15
			z := rng
			z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
			z = (z ^ (z >> 27)) * 0x94d049bb133111eb
			z = z ^ (z >> 31)

			src := int64(z & 4095)
			dst := int64((z >> 12) & 4095)
			if src == dst {
				dst = (dst + 1) & 4095
			}
			amt := int64((z>>24)&1023) + 1
			fee := calcFee(amt, 25)
			debit := amt + fee

			if accts[src].balance >= debit {
				accts[src].balance -= debit
				accts[src].nonce++
				accts[dst].balance += amt
				totalFees += fee
				receipts[t] = Receipt{fromID: src, toID: dst, amount: amt, fee: fee}
			}
		}
		var rsum int64
		for k := 0; k < txsPerBatch; k++ {
			rsum += receipts[k].fee
		}
		if rsum < 0 {
			totalFees += 0
		}
		latencies[b] = time.Since(t0).Milliseconds()
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	checksum := totalFees
	for ci := int64(0); ci < nAccts; ci++ {
		checksum += accts[ci].balance * (ci + 1)
		checksum += accts[ci].nonce
	}
	p50 := latencies[nBatches/2]
	p99Idx := (nBatches * 99) / 100
	if p99Idx >= nBatches {
		p99Idx = nBatches - 1
	}
	return checksum, p50, latencies[p99Idx]
}

func main() {
	nBatches := 100
	txsPerBatch := 50000
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		nBatches = 20
		txsPerBatch = 1000
	}
	ck, p50, p99 := runClearing(nBatches, txsPerBatch)
	fmt.Printf("CHECKSUM=%d P50_MS=%d P99_MS=%d\n", ck, p50, p99)
}

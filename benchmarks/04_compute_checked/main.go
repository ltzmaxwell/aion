package main

import (
	"fmt"
	"os"
)

func weightedSum(data []byte, n int) int64 {
	var acc int64
	for i := 0; i < n; i++ {
		acc += int64(data[i]) * 3
	}
	return acc
}

func main() {
	const n = 8192
	passes := 20000
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		passes = 200
	}
	data := make([]byte, n)
	for i := 0; i < n; i++ {
		data[i] = byte((i*131 + 17) & 255)
	}
	var total int64
	for p := 0; p < passes; p++ {
		idx := p & 8191
		data[idx] = byte((int(data[idx]) + 1) & 255)
		total += weightedSum(data, n)
	}
	fmt.Printf("CHECKSUM=%d\n", total)
}

package main

import (
	"bytes"
	"fmt"
	"os"
)

func findJSONSpecial(buf []byte, start int) int {
	n := len(buf)
	for i := start; i < n; i++ {
		b := buf[i]
		if b == 34 || b == 92 || b < 32 {
			return i
		}
	}
	return n
}

func scanAllJSONSpecials(buf []byte) int64 {
	n := len(buf)
	pos := 0
	var acc int64
	for pos < n {
		hit := findJSONSpecial(buf, pos)
		if hit < n {
			acc += int64(hit + 1)
			pos = hit + 1
		} else {
			pos = n
		}
	}
	return acc
}

func xorAndSum(dst, a, b []byte) int64 {
	n := len(dst)
	var total int64
	for i := 0; i < n; i++ {
		x := a[i] ^ b[i]
		dst[i] = x
		total += int64(x)
	}
	return total
}

func main() {
	const n = 65536
	rounds := 4000
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		rounds = 100
	}
	buf := make([]byte, n)
	mask := make([]byte, n)
	dst := make([]byte, n)
	for i := 0; i < n; i++ {
		buf[i] = byte(65 + (i % 26))
		mask[i] = byte((i*37 + 11) & 255)
	}
	for j := 211; j < n; j += 251 {
		buf[j] = 34
	}
	for j := 509; j < n; j += 769 {
		buf[j] = 92
	}
	for j := 1021; j < n; j += 1543 {
		buf[j] = 10
	}

	needle := []byte{34}
	var checksum int64
	for r := 0; r < rounds; r++ {
		idx := (r * 997) & 65535
		old := buf[idx]
		buf[idx] = 34

		acc := scanAllJSONSpecials(buf)
		acc += int64(bytes.Count(buf, needle))
		acc += xorAndSum(dst, buf, mask)

		buf[idx] = old
		checksum = checksum*31 + acc
	}
	fmt.Printf("CHECKSUM=%d\n", checksum)
}

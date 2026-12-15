package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

func fnv1aStr(s string) int64 {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * 1099511628211
	}
	return int64(h)
}

func main() {
	rounds := 12000
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		rounds = 300
	}
	keys := []string{
		"acct_09", "acct_02", "acct_15", "acct_00",
		"acct_11", "acct_04", "acct_13", "acct_06",
		"acct_01", "acct_14", "acct_07", "acct_03",
		"acct_12", "acct_05", "acct_10", "acct_08",
	}
	m := make(map[string]int64, 16)
	for i := 0; i < 16; i++ {
		m[keys[i]] = int64((i + 1) * 100)
	}
	var checksum int64
	for r := 0; r < rounds; r++ {
		k := keys[r&15]
		m[k] = m[k] + int64(r&31) + 1
		if (r & 15) == 15 {
			ks := make([]string, 0, len(m))
			for mk := range m {
				ks = append(ks, mk)
			}
			sort.Strings(ks)
			var b strings.Builder
			b.WriteByte('{')
			for j, kj := range ks {
				if j > 0 {
					b.WriteByte(',')
				}
				b.WriteByte('"')
				b.WriteString(kj)
				b.WriteString(`":`)
				b.WriteString(strconv.FormatInt(m[kj], 10))
			}
			b.WriteByte('}')
			checksum += fnv1aStr(b.String())
		}
	}
	fmt.Printf("CHECKSUM=%d\n", checksum)
}

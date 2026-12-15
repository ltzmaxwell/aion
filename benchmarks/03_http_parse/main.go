package main

import (
	"fmt"
	"os"
)

func parseHTTPLen(buf []byte) int64 {
	n := len(buf)
	i := 0
	var mHash int64
	for i < n {
		b := buf[i]
		if b == 32 {
			i++
			break
		}
		mHash = mHash*31 + int64(b)
		i++
	}
	var pLen int64
	for i < n {
		b := buf[i]
		if b == 32 {
			i++
			break
		}
		pLen++
		i++
	}
	for i < n {
		b := buf[i]
		i++
		if b == 10 {
			break
		}
	}
	var hdrs int64
	var clen int64
	for i < n {
		lineStart := i
		colon := -1
		for i < n {
			b := buf[i]
			if b == 58 && colon < 0 {
				colon = i
			}
			i++
			if b == 10 {
				break
			}
		}
		if i-lineStart <= 2 {
			break
		}
		hdrs++
		if colon >= lineStart && colon-lineStart == 14 {
			if buf[lineStart] == 67 && buf[lineStart+13] == 104 {
				for j := colon + 1; j < i; j++ {
					d := int64(buf[j])
					if d >= 48 && d <= 57 {
						clen = clen*10 + (d - 48)
					}
				}
			}
		}
	}
	return mHash + pLen*17 + hdrs*131 + clen
}

func main() {
	iters := 500000
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		iters = 5000
	}
	req1 := []byte("POST /v1/clearing/settle?batch=42 HTTP/1.1\r\nHost: api.aion.local\r\nUser-Agent: bench/1.0\r\nContent-Type: application/json\r\nContent-Length: 2048\r\nX-Request-Id: req-998877\r\n\r\n")
	req2 := []byte("GET /v1/accounts/alice/balance HTTP/1.1\r\nHost: api.aion.local\r\nAccept: */*\r\nContent-Length: 0\r\n\r\n")
	var acc int64
	for i := 0; i < iters; i++ {
		if (i & 1) == 0 {
			acc += parseHTTPLen(req1)
		} else {
			acc += parseHTTPLen(req2)
		}
	}
	fmt.Printf("CHECKSUM=%d\n", acc)
}

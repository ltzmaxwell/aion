package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

type Order struct {
	ID         int64
	Symbol     string
	Qty        int64
	PriceCents int64
	Urgent     bool
}

var errBadJSON = errors.New("invalid json")

func appendEscapedJSON(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b = append(b, '\\', '"')
		case '\\':
			b = append(b, '\\', '\\')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\t':
			b = append(b, '\\', 't')
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

func encodeOrder(o Order) string {
	b := make([]byte, 0, 96)
	b = append(b, `{"id":`...)
	b = strconv.AppendInt(b, o.ID, 10)
	b = append(b, `,"symbol":`...)
	b = appendEscapedJSON(b, o.Symbol)
	b = append(b, `,"qty":`...)
	b = strconv.AppendInt(b, o.Qty, 10)
	b = append(b, `,"price_cents":`...)
	b = strconv.AppendInt(b, o.PriceCents, 10)
	b = append(b, `,"urgent":`...)
	if o.Urgent {
		b = append(b, "true"...)
	} else {
		b = append(b, "false"...)
	}
	b = append(b, '}')
	return string(b)
}

func skipWS(s string, p int) int {
	for p < len(s) && (s[p] == ' ' || s[p] == '\t' || s[p] == '\n' || s[p] == '\r') {
		p++
	}
	return p
}

func parseStr(s string, p int) (string, int, error) {
	if p >= len(s) || s[p] != '"' {
		return "", p, errBadJSON
	}
	p++
	start := p
	for p < len(s) {
		c := s[p]
		if c == '"' {
			return s[start:p], p + 1, nil
		}
		if c < 0x20 {
			return "", p, errBadJSON
		}
		if c == '\\' {
			out := make([]byte, 0, p-start+16)
			out = append(out, s[start:p]...)
			for p < len(s) {
				ch := s[p]
				if ch == '"' {
					return string(out), p + 1, nil
				}
				if ch < 0x20 {
					return "", p, errBadJSON
				}
				if ch == '\\' {
					p++
					if p >= len(s) {
						return "", p, errBadJSON
					}
					switch s[p] {
					case '"', '\\', '/':
						out = append(out, s[p])
					case 'b':
						out = append(out, '\b')
					case 'f':
						out = append(out, '\f')
					case 'n':
						out = append(out, '\n')
					case 'r':
						out = append(out, '\r')
					case 't':
						out = append(out, '\t')
					default:
						return "", p, errBadJSON
					}
					p++
					continue
				}
				out = append(out, ch)
				p++
			}
			return "", p, errBadJSON
		}
		p++
	}
	return "", p, errBadJSON
}

func parseInt64(s string, p int) (int64, int, error) {
	start := p
	if p < len(s) && s[p] == '-' {
		p++
	}
	if p >= len(s) || s[p] < '0' || s[p] > '9' {
		return 0, p, errBadJSON
	}
	if s[p] == '0' && p+1 < len(s) && s[p+1] >= '0' && s[p+1] <= '9' {
		return 0, p, errBadJSON
	}
	for p < len(s) && s[p] >= '0' && s[p] <= '9' {
		p++
	}
	v, err := strconv.ParseInt(s[start:p], 10, 64)
	if err != nil {
		return 0, p, errBadJSON
	}
	return v, p, nil
}

func parseBool(s string, p int) (bool, int, error) {
	if p+4 <= len(s) && s[p:p+4] == "true" {
		return true, p + 4, nil
	}
	if p+5 <= len(s) && s[p:p+5] == "false" {
		return false, p + 5, nil
	}
	return false, p, errBadJSON
}

func decodeOrder(s string) (Order, error) {
	var o Order
	p := skipWS(s, 0)
	if p >= len(s) || s[p] != '{' {
		return o, errBadJSON
	}
	p++
	var seen uint8
	for {
		p = skipWS(s, p)
		if p >= len(s) {
			return o, errBadJSON
		}
		if s[p] == '}' {
			p++
			break
		}
		if seen != 0 {
			if s[p] != ',' {
				return o, errBadJSON
			}
			p = skipWS(s, p+1)
		}
		key, np, err := parseStr(s, p)
		if err != nil {
			return o, err
		}
		p = skipWS(s, np)
		if p >= len(s) || s[p] != ':' {
			return o, errBadJSON
		}
		p = skipWS(s, p+1)
		switch key {
		case "id":
			if seen&1 != 0 {
				return o, errBadJSON
			}
			v, np2, err := parseInt64(s, p)
			if err != nil {
				return o, err
			}
			o.ID, p, seen = v, np2, seen|1
		case "symbol":
			if seen&2 != 0 {
				return o, errBadJSON
			}
			v, np2, err := parseStr(s, p)
			if err != nil {
				return o, err
			}
			o.Symbol, p, seen = v, np2, seen|2
		case "qty":
			if seen&4 != 0 {
				return o, errBadJSON
			}
			v, np2, err := parseInt64(s, p)
			if err != nil {
				return o, err
			}
			o.Qty, p, seen = v, np2, seen|4
		case "price_cents":
			if seen&8 != 0 {
				return o, errBadJSON
			}
			v, np2, err := parseInt64(s, p)
			if err != nil {
				return o, err
			}
			o.PriceCents, p, seen = v, np2, seen|8
		case "urgent":
			if seen&16 != 0 {
				return o, errBadJSON
			}
			v, np2, err := parseBool(s, p)
			if err != nil {
				return o, err
			}
			o.Urgent, p, seen = v, np2, seen|16
		default:
			return o, errBadJSON
		}
	}
	p = skipWS(s, p)
	if p != len(s) || seen != 31 {
		return o, errBadJSON
	}
	if !(o.Qty > 0 && o.PriceCents >= 0) {
		return o, errBadJSON
	}
	return o, nil
}

func roundtripValid(ord Order) (int64, error) {
	raw := encodeOrder(ord)
	dec, err := decodeOrder(raw)
	if err != nil {
		return 0, err
	}
	var u int64
	if dec.Urgent {
		u = 1
	}
	return dec.ID + dec.Qty*31 + dec.PriceCents*7 + int64(len(raw))*13 + int64(len(dec.Symbol))*5 + u, nil
}

func main() {
	rounds := int64(100000)
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		rounds = 2000
	}
	syms := [4]string{"BTC/USD", `ETH"X`, `SOL\1`, "AION-V1"}
	bad := [5]string{
		`{"id":1,"symbol":"A","qty":0,"price_cents":100,"urgent":true}`,
		`{"id":1,"symbol":"A","qty":2,"price_cents":-5,"urgent":false}`,
		`{"id":1,"symbol":"A","qty":2,"price_cents":10,"urgent":true,"extra":1}`,
		`{"id":1,"id":2,"symbol":"A","qty":2,"price_cents":10,"urgent":true}`,
		`{"id":1,"symbol":"A","qty":2,"price_cents":10,"urgent":true} trailing`,
	}
	var checksum int64
	var errCount int64
	for r := int64(0); r < rounds; r++ {
		if r%10 == 9 {
			bidx := (r / 10) % 5
			if dec, err := decodeOrder(bad[bidx]); err == nil {
				checksum += dec.ID
			} else {
				errCount++
				checksum += 17 + bidx
			}
		} else {
			ord := Order{
				ID:         r + 1,
				Symbol:     syms[r&3],
				Qty:        (r % 97) + 1,
				PriceCents: (r * 37) % 100000,
				Urgent:     (r & 1) == 0,
			}
			if v, err := roundtripValid(ord); err == nil {
				checksum += v
			} else {
				errCount++
			}
		}
	}
	checksum += errCount * 1009
	fmt.Printf("CHECKSUM=%d\n", checksum)
}

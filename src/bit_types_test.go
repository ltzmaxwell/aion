package main

import (
	"strings"
	"testing"
)

// Bit operations give the type of their operands, as in Go (SPEC §3.1, §3.4).
func TestBitOperationsKeepTheType(t *testing.T) {
	runsWith(t, `package main

const N u8 = 200
const K = N | 2
const S = N >> 1

type E struct { b u8 }

func shl(a u8, n i64) u8
    requires n >= 0
    requires n < 64
{
    return a << n
}

func same(a i32, b i32) i32 { return (a & b) | (a ^ b) }

func show(name str, v i64) { print_str(name + "=" + i64_to_str(v) + " ") }

func main() i64 {
    a := u8(200)
    b := u8(100)
    e := E{b: a & b}
    show("or", a | b)
    show("field", e.b)
    show("shl", a << 1)
    show("gone", shl(a, 9))
    show("wide", i64(a) << 1)
    show("shr", a >> 3)
    show("lit", a ^ 255)
    show("big", a | 256)
    show("const", i64(K) + i64(S))
    d := i32(-5)
    show("neg", d >> 40)
    show("top", d << 30)
    show("i32", same(d, 12))
    w := u16(65535)
    show("u16", w << 1)
    var h u8 = 1
    h = h << 7
    show("last", h)
    return 0
}
`, "or=236 field=64 shl=144 gone=0 wide=400 shr=25 lit=55 big=456 const=302 neg=-1 top=-1073741824 i32=-1 u16=65534 last=128")
	for _, src := range []string{"const S = u8(200) << 1\nfunc main() i64 { return 0 }", "func main() i64 { return i64(u8(200) << 1) }"} {
		if d := r3Diag("package main\n" + src); d == nil || !strings.Contains(d.Message, "constant 400 overflows u8") {
			t.Errorf("%s: %v", src, d)
		}
	}
}

package go2ao

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
)

// Functions of Go's library that Aion has too, or that a few lines of Aion give exactly.
var mathCalls = map[string]string{
	"math.Sqrt": "sqrt(#)", "math.Sin": "sin(#)", "math.Cos": "cos(#)", "math.Exp": "exp(#)", "math.Log": "log(#)", "math.Pow": "pow(#)",
	"math.NaN": "f64_from_bits(9221120237041090561)", "math.IsNaN": "f64_is_nan(#)",
	"math.Float64bits": "u64(f64_to_bits(#))", "math.Float64frombits": "f64_from_bits(i64(#))",
	"math.Float32bits": "u32(f32_to_bits(#))", "math.Float32frombits": "f32_from_bits(i64(#))",
	"math.Signbit": "(f64_to_bits(#) < 0)", "math.Abs": "go_abs(#)", "math.Copysign": "go_copysign(#)", "math.Trunc": "go_trunc(#)", "math.Inf": "f64_inf(#)",
	"strings.Contains": "(str_find(#) >= 0)", "strings.Index": "str_find(#)", "strings.Repeat": "go_repeat(#)",
	"strings.HasPrefix": "go_has_prefix(#)", "strings.HasSuffix": "go_has_suffix(#)", "strings.IndexByte": "go_index_byte(#)",
	"bytes.Equal": "go_bytes_equal(#)", "bytes.IndexByte": "go_bytes_index(#)", "strconv.Itoa": "i64_to_str(#)",
}

var mathHelpers = map[string]string{
	"go_abs":         "func go_abs(x f64) f64 {\n    return f64_from_bits(f64_to_bits(x) & 9223372036854775807)\n}",
	"go_copysign":    "func go_copysign(x f64, sign f64) f64 {\n    var bits i64 = f64_to_bits(x) & 9223372036854775807\n    if f64_to_bits(sign) < 0 {\n        return -f64_from_bits(bits)\n    }\n    return f64_from_bits(bits)\n}",
	"go_trunc":       "func go_trunc(x f64) f64 {\n    if x > -4503599627370496.0 && x < 4503599627370496.0 && x != 0.0 {\n        var n i64 = i64(x)\n        if n == 0 && x < 0.0 {\n            return -0.0\n        }\n        return f64(n)\n    }\n    return x\n}",
	"go_repeat":      "func go_repeat(s str, n i64) str {\n    assert(n >= 0, \"panic: strings: negative Repeat count\")\n    var r str = \"\"\n    var i i64 = 0\n    for i < n {\n        r = r + s\n        i += 1\n    }\n    return r\n}",
	"go_has_prefix":  "func go_has_prefix(s str, p str) bool {\n    return len(p) <= len(s) && s[:len(p)] == p\n}",
	"go_has_suffix":  "func go_has_suffix(s str, p str) bool {\n    return len(p) <= len(s) && s[len(s) - len(p):] == p\n}",
	"go_index_byte":  "func go_index_byte(s str, b u8) i64 {\n    return go_bytes_index(str_to_bytes(s), b)\n}",
	"go_bytes_index": "func go_bytes_index(s []u8, b u8) i64 {\n    for i, x := range s {\n        if x == b {\n            return i\n        }\n    }\n    return -1\n}",
	"go_bytes_equal": "func go_bytes_equal(a []u8, b []u8) bool {\n    if len(a) != len(b) {\n        return false\n    }\n    for i, x := range a {\n        if x != b[i] {\n            return false\n        }\n    }\n    return true\n}",
	// The numbers differ from Go's, which differ in each run too.
	"go_rand": "func go_rand(mut seed u64) i64 {\n    seed = seed ^ (seed << 13)\n    seed = seed ^ (seed >> 7)\n    seed = seed ^ (seed << 17)\n    return i64(seed >> 1)\n}",
}

// mathCall writes a call of a function in mathCalls or of math/rand, or returns "".
func (t *translator) mathCall(c *ast.CallExpr, p string) string {
	if s := mathCalls[p]; s != "" {
		out := strings.Replace(s, "#", t.exprs(c.Args), 1)
		if name, _, _ := strings.Cut(out, "("); mathHelpers[name] != "" {
			t.helpers[name] = mathHelpers[name]
			if name == "go_index_byte" {
				t.helpers["go_bytes_index"] = mathHelpers["go_bytes_index"]
			}
		}
		return out
	}
	r := ""
	switch p {
	case "math/rand.Int63", "math/rand.Int":
		r = "go_rand(#)"
	case "math/rand.Uint32":
		r = "u32(go_rand(#) >> 31)"
	case "math/rand.Uint64":
		r = "(u64(go_rand(#)) << 1)"
	case "math/rand.Intn", "math/rand.Int63n":
		if v := t.info.Types[c.Args[0]].Value; v == nil || constant.Sign(v) <= 0 {
			return "" // Go stops when it is not positive
		}
		r = "(go_rand(#) % " + t.expr(c.Args[0]) + ")"
	default:
		return ""
	}
	t.helpers["go_rand"] = mathHelpers["go_rand"]
	return strings.Replace(r, "#", "mut "+t.name(t.seed), 1)
}

// usesSeed reports whether o is a function of math/rand. Its hidden state is one more package variable.
func (t *translator) usesSeed(o *types.Func) bool {
	if o.Pkg() == nil || o.Pkg().Path() != "math/rand" || t.loose {
		return false
	}
	if t.seed == nil {
		t.seed = types.NewVar(token.NoPos, t.pkg, "go_seed", types.Typ[types.Uint64])
	}
	return true
}

// funcValue writes function f, used as a value, as a function that calls it: Aion has no values for
// f[int], and package variables that f needs are arguments of the call.
func (t *translator) funcValue(e ast.Expr, id *ast.Ident) string {
	fn := t.info.Uses[id].(*types.Func)
	sig := t.info.TypeOf(e).(*types.Signature)
	if sig.TypeParams().Len() > 0 || sig.Results().Len() > 1 || sig.Variadic() {
		return t.no(e, "generic function used as a value")
	}
	var ps, args []string
	for i := 0; i < sig.Params().Len(); i++ {
		if t.through[fn.Origin().Type().(*types.Signature).Params().At(i)] {
			t.no(e, "function value that writes through a pointer")
		}
		n := t.temp()
		ps = append(ps, n+" "+t.typ(e, sig.Params().At(i).Type()))
		args = append(args, n)
	}
	if vs := t.varArgs(fn); vs != "" {
		args = append(args, vs)
	}
	call := t.name(fn) + t.typeArgs(e, t.info.Instances[id].TypeArgs) + "(" + strings.Join(args, ", ") + ")"
	return t.wrapper(e, sig, ps, call)
}

func (t *translator) wrapper(e ast.Node, sig *types.Signature, ps []string, call string) string {
	in := strings.Repeat("    ", t.depth+1)
	if sig.Results().Len() > 0 {
		call = "return " + call
	}
	return "func(" + strings.Join(ps, ", ") + ") " + spaced(t.resultType(e, sig.Results())) + "{\n" + in + call + "\n" + in[4:] + "}"
}

func (t *translator) isMethodValue(e ast.Expr) bool {
	sel, ok := unparen(e).(*ast.SelectorExpr)
	return ok && t.info.Selections[sel] != nil && t.info.Selections[sel].Kind() != types.FieldVal
}

// clearStmt writes clear(x): a new map, or zeros.
func (t *translator) clearStmt(c *ast.CallExpr) {
	ty := t.info.TypeOf(c.Args[0])
	x := unparen(c.Args[0])
	switch x.(type) {
	case *ast.CompositeLit: // nothing can see the result
		t.line("_ = %s", t.expr(x))
		return
	case *ast.Ident:
	default:
		t.no(c, "clear of a value without a name")
	}
	switch u := ty.Underlying().(type) {
	case *types.Map:
		t.line("%s = make(%s)", t.expr(x), t.typ(c, ty))
	case *types.Slice:
		t.line("%s = %s", t.expr(x), t.makeSlice(c, u.Elem(), "len("+t.expr(x)+")"))
	default:
		t.no(c, "clear of a type parameter")
	}
}

// waits writes the calls that only let others run, or do nothing in Aion.
func (t *translator) waits(c *ast.CallExpr, p string) bool {
	switch p {
	case "runtime.GC":
	case "runtime.GOMAXPROCS":
		if t.info.Types[c.Args[0]].Value == nil {
			return false
		}
	case "runtime.KeepAlive":
		t.line("_ = %s", t.expr(c.Args[0]))
	case "runtime.Gosched":
		t.line("sleep_ms(1)")
	case "time.Sleep":
		v, ok := constant.Int64Val(constant.ToInt(t.info.Types[c.Args[0]].Value))
		if !ok {
			return false
		}
		t.line("sleep_ms(%d)", max(v/1000000, 1))
	default:
		return false
	}
	return true
}

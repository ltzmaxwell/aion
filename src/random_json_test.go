package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// jtype is a type that @derive(Json, Debug) can write and read.
type jtype struct {
	kind   string // i8 … u64, f32, f64, bool, str, Unit, opt, slice, struct
	text   string // as the program writes it
	name   string // as debug() writes it
	elem   *jtype
	fields []*jfield
	rules  [][]jrule // every line must hold; a line holds when one part does
}

type jfield struct {
	name string
	t    *jtype
}

// jrule compares field f, or its length, with n; a bool field must be n != 0.
type jrule struct {
	f  int
	op string
	n  int64
}

func (r jrule) holds(v int64) bool {
	return map[string]bool{"==": v == r.n, "!=": v != r.n, "<": v < r.n, "<=": v <= r.n, ">": v > r.n, ">=": v >= r.n}[r.op]
}

type jgen struct {
	r       *rand.Rand
	structs []*jtype
	decls   strings.Builder
}

func (g *jgen) pick(n int) int { return g.r.Intn(n) }

func (g *jgen) typ(depth int) *jtype {
	base := strings.Fields("i8 i16 i32 i64 u8 u16 u32 u64 f32 f64 bool str Unit i64 str")
	switch k := g.pick(10); {
	case k < 2 && depth > 0:
		e := g.typ(depth - 1)
		return &jtype{kind: "slice", text: "[]" + e.text, elem: e}
	case k < 4 && depth > 0:
		for {
			if e := g.typ(depth - 1); e.kind != "opt" && e.kind != "f32" && e.kind != "f64" {
				return &jtype{kind: "opt", text: "Option[" + e.text + "]", elem: e}
			}
		}
	case k < 6 && len(g.structs) > 0:
		return g.structs[g.pick(len(g.structs))]
	}
	b := base[g.pick(len(base))]
	return &jtype{kind: b, text: b, name: b}
}

func (g *jgen) structType(i int) {
	names := g.r.Perm(8)
	st := &jtype{kind: "struct", name: fmt.Sprintf("S%d", i)}
	n := g.pick(6)
	for j := 0; j < n; j++ {
		nm := []string{"A", "Ab", "aB", "a_b", "X1", "Null", "T", "é"}[names[j]]
		if nm == "é" {
			nm = "a"
		}
		st.fields = append(st.fields, &jfield{nm, g.typ(2)})
	}
	if g.pick(4) == 0 {
		st.fields = append(st.fields, &jfield{"Kids", &jtype{kind: "slice", text: "[]" + st.name, elem: st}})
	}
	var lines []string
	for k := g.pick(4); k > 0 && n > 0; k-- {
		var parts []jrule
		var texts []string
		for p := 1 + g.pick(2); p > 0; p-- {
			f := g.pick(n)
			r := jrule{f: f, op: []string{"==", "!=", "<", "<=", ">", ">="}[g.pick(6)], n: int64(g.pick(5))}
			t, x := st.fields[f].t, "s."+st.fields[f].name
			switch {
			case t.kind == "bool":
				r.op = "!="
				r.n = int64(g.pick(2))
				if r.n == 1 {
					x = "!" + x
				}
				texts = append(texts, x)
			case t.kind == "str" || t.kind == "slice":
				texts = append(texts, fmt.Sprintf("len(%s) %s %d", x, r.op, r.n))
			case t.kind[0] == 'i' || t.kind[0] == 'u':
				texts = append(texts, fmt.Sprintf("%s %s %d", x, r.op, r.n))
			default:
				continue
			}
			parts = append(parts, r)
		}
		if len(parts) > 0 {
			st.rules = append(st.rules, parts)
			lines = append(lines, strings.Join(texts, " || "))
		}
	}
	// A type with one type argument: X stands for the type of field 0.
	st.text = st.name
	param := ""
	if n > 0 && st.fields[0].t.kind != "bool" && len(st.rules) == 0 && g.pick(3) == 0 {
		param = st.fields[0].t.text
		st.text += "[" + param + "]"
		if k := st.fields[len(st.fields)-1]; k.t.elem == st {
			k.t.text = "[]" + st.text
		}
	}
	fmt.Fprintf(&g.decls, "@derive(Json, Debug)\ntype %s", st.name)
	if param != "" {
		g.decls.WriteString("[X]")
	}
	g.decls.WriteString(" struct {\n")
	for j, f := range st.fields {
		t := f.t.text
		if param != "" && j == 0 {
			t = "X"
		} else if param != "" && f.t.elem == st {
			t = "[]" + st.name + "[X]"
		}
		fmt.Fprintf(&g.decls, "    %s %s\n", f.name, t)
	}
	g.decls.WriteString("}")
	for _, l := range lines {
		fmt.Fprintf(&g.decls, " invariant (s) %s", l)
	}
	g.decls.WriteString("\n\n")
	g.structs = append(g.structs, st)
}

func (g *jgen) ws() string {
	if g.pick(8) > 0 {
		return ""
	}
	return []string{" ", "\n", "\t", "\r", "  "}[g.pick(5)]
}

func (g *jgen) str() string {
	var b strings.Builder
	b.WriteByte('"')
	for n := g.pick(4); n > 0; n-- {
		b.WriteString([]string{"a", "é", "漢", "😀", `\"`, `\\`, `\/`, `\b`, `\f`, `\n`, `\r`, `\t`, `\u0000`, `\u001f`,
			`\u007F`, `\u00e9`, `\u6f22`, `\ud83d\ude00`, `\udbff\udfff`, "/", "\x7f", "null", " "}[g.pick(23)])
	}
	b.WriteByte('"')
	return b.String()
}

// value writes a JSON text for t. Rules are not looked at, so some values break one.
func (g *jgen) value(t *jtype, depth int) string {
	switch t.kind {
	case "bool":
		return []string{"true", "false"}[g.pick(2)]
	case "str":
		return g.str()
	case "Unit":
		return "{" + g.ws() + "}"
	case "f32", "f64":
		return []string{"0", "-0", "0.0", "1.5", "-2.25e2", "1E+2", "1e-7", "0.1", "16777217", "3.4028235e38", "-3.4028236e38", "5e-324", "1e-400",
			"1.7976931348623157e308", "123456789.125", "100000000000000000000000", "0.30000000000000004"}[g.pick(17)]
	case "opt":
		if g.pick(3) == 0 || depth <= 0 {
			return "null"
		}
		return g.value(t.elem, depth-1)
	case "slice":
		var es []string
		for n := g.pick(4); n > 0 && depth > 0; n-- {
			es = append(es, g.ws()+g.value(t.elem, depth-1)+g.ws())
		}
		return "[" + g.ws() + strings.Join(es, ",") + "]"
	case "struct":
		var es []string
		for _, i := range g.r.Perm(len(t.fields)) {
			f := t.fields[i]
			if f.t.kind == "opt" && g.pick(3) == 0 {
				continue
			}
			key := f.name
			if g.pick(10) == 0 {
				key = fmt.Sprintf(`\u%04x`, key[0]) + key[1:]
			}
			es = append(es, g.ws()+`"`+key+`"`+g.ws()+":"+g.ws()+g.value(f.t, depth-1)+g.ws())
		}
		return "{" + g.ws() + strings.Join(es, ",") + "}"
	}
	lo, hi := intRange(t.kind)
	v := new(big.Int)
	switch g.pick(6) {
	case 0:
		v.Set(lo)
	case 1:
		v.Set(hi)
	default:
		v.SetInt64(int64(g.pick(7)))
	}
	return v.String()
}

func intRange(kind string) (lo, hi *big.Int) {
	bits, _ := strconv.Atoi(kind[1:])
	one := big.NewInt(1)
	if kind[0] == 'u' {
		return new(big.Int), new(big.Int).Sub(new(big.Int).Lsh(one, uint(bits)), one)
	}
	half := new(big.Int).Lsh(one, uint(bits-1))
	return new(big.Int).Neg(half), new(big.Int).Sub(half, one)
}

// spoil makes one small mistake somewhere in s.
func (g *jgen) spoil(s string) string {
	bits := strings.Split(`{|}|[|]|,|:|"|\|0|1|-|+|.|e|null|true|{}|[]|1.0|1e2|256|-129|65536|4294967296|9223372036854775808|18446744073709551616|1e999|1e39|NaN|\ud800|\udc00|\u12|\x| |//|"A":1,|"zz":0,|é|0x1|01`, "|")
	if len(s) == 0 {
		return bits[g.pick(len(bits))]
	}
	i := g.pick(len(s))
	j := i + 1 + g.pick(3)
	if j > len(s) {
		j = len(s)
	}
	switch g.pick(5) {
	case 0:
		return s[:i] + s[j:]
	case 1:
		return s[:i]
	case 2:
		return s[:i] + s[i:j] + s[i:]
	case 3:
		return s[:i] + bits[g.pick(len(bits))] + s[j:]
	}
	return s[:i] + bits[g.pick(len(bits))] + s[i:]
}

var loneHigh = regexp.MustCompile(`(?i)^\\ud[89ab][0-9a-f]{2}`)
var loneLow = regexp.MustCompile(`(?i)^\\ud[c-f][0-9a-f]{2}`)

// halfPair reports a \u escape that is half of a pair; encoding/json lets it pass.
func halfPair(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			continue
		}
		if loneLow.MatchString(s[i:]) {
			return true
		}
		if loneHigh.MatchString(s[i:]) {
			if !loneLow.MatchString(s[i+6:]) {
				return true
			}
			i += 10
		}
		i++
	}
	return false
}

type jobject struct {
	keys []string
	vals []any
}

func readTree(d *json.Decoder, depth int, deepest *int) any {
	if depth > *deepest {
		*deepest = depth
	}
	tok, err := d.Token()
	if err != nil {
		panic(err)
	}
	switch tok {
	case json.Delim('['):
		es := []any{}
		for d.More() {
			es = append(es, readTree(d, depth+1, deepest))
		}
		d.Token()
		if depth+1 > *deepest {
			*deepest = depth + 1
		}
		return es
	case json.Delim('{'):
		o := &jobject{}
		for d.More() {
			k, _ := d.Token()
			o.keys = append(o.keys, k.(string))
			o.vals = append(o.vals, readTree(d, depth+1, deepest))
		}
		d.Token()
		if depth+1 > *deepest {
			*deepest = depth + 1
		}
		return o
	}
	return tok
}

// jvalue is what a text means for a type: what to_json and debug say, and what rules look at.
type jvalue struct {
	js, dbg string
	n       int64 // the number, the length, or 1 for true
}

func cFloat(x float64) string {
	for p := 15; ; p++ {
		s := fmt.Sprintf("%.*g", p, x)
		if y, _ := strconv.ParseFloat(s, 64); y == x || p == 17 {
			return s
		}
	}
}

func jquote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if k := strings.IndexByte("\"\\\b\f\n\r\t", s[i]); k >= 0 {
			b.WriteString(`\` + `"\bfnrt`[k:k+1])
		} else if s[i] < 32 {
			fmt.Fprintf(&b, `\u%04x`, s[i])
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String() + `"`
}

func (t *jtype) read(x any) (v jvalue, ok bool) {
	switch t.kind {
	case "bool":
		b, ok := x.(bool)
		if b {
			v.n = 1
		}
		v.js = strconv.FormatBool(b)
		v.dbg = v.js
		return v, ok
	case "str":
		s, ok := x.(string)
		q := jquote(s)
		return jvalue{q, q, int64(len(s))}, ok
	case "Unit":
		o, ok := x.(*jobject)
		return jvalue{"{}", "Unit{}", 0}, ok && len(o.keys) == 0
	case "f32", "f64":
		n, ok := x.(json.Number)
		f, err := strconv.ParseFloat(string(n), 64)
		if t.kind == "f32" {
			f = float64(float32(f))
		}
		s := cFloat(f)
		return jvalue{s, s, 0}, ok && err == nil && !math.IsInf(f, 0)
	case "opt":
		if x == nil {
			return jvalue{"null", "None", 0}, true
		}
		v, ok := t.elem.read(x)
		return jvalue{v.js, "Some(" + v.dbg + ")", 0}, ok
	case "slice":
		es, ok := x.([]any)
		var js, dbg []string
		for _, e := range es {
			v, good := t.elem.read(e)
			ok = ok && good
			js, dbg = append(js, v.js), append(dbg, v.dbg)
		}
		return jvalue{"[" + strings.Join(js, ",") + "]", "[" + strings.Join(dbg, ", ") + "]", int64(len(es))}, ok
	case "struct":
		o, isObj := x.(*jobject)
		if !isObj {
			return v, false
		}
		at := map[string]any{}
		for i, k := range o.keys {
			if _, twice := at[k]; twice {
				return v, false
			}
			at[k] = o.vals[i]
		}
		var js, dbg []string
		var ns []int64
		for _, f := range t.fields {
			x, has := at[f.name]
			if !has && f.t.kind != "opt" {
				return v, false
			}
			delete(at, f.name)
			fv, ok := f.t.read(x)
			if !ok {
				return v, false
			}
			js, dbg = append(js, `"`+f.name+`":`+fv.js), append(dbg, f.name+": "+fv.dbg)
			ns = append(ns, fv.n)
		}
		for _, line := range t.rules {
			holds := false
			for _, r := range line {
				holds = holds || r.holds(ns[r.f])
			}
			if !holds {
				return v, false
			}
		}
		return jvalue{"{" + strings.Join(js, ",") + "}", t.name + "{" + strings.Join(dbg, ", ") + "}", 0}, len(at) == 0
	}
	n, ok := x.(json.Number)
	if !ok || strings.ContainsAny(string(n), ".eE") {
		return v, false
	}
	b, _ := new(big.Int).SetString(string(n), 10)
	lo, hi := intRange(t.kind)
	v = jvalue{b.String(), b.String(), b.Int64()}
	if b.Cmp(big.NewInt(1<<40)) > 0 {
		v.n = 1 << 40 // only compared with small numbers
	}
	minus := t.kind[0] == 'u' && n[0] == '-' // -0 is no unsigned number, as in encoding/json
	return v, !minus && b.Cmp(lo) >= 0 && b.Cmp(hi) <= 0
}

// jwant is what the program must print for raw read as a t.
func jwant(t *jtype, raw string) string {
	if !json.Valid([]byte(raw)) || halfPair(raw) {
		return "Err"
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	deepest := 0
	tree := readTree(d, 0, &deepest)
	v, ok := t.read(tree)
	if !ok || deepest > 64 {
		return "Err"
	}
	return v.js + " " + v.dbg
}

// TestRandomJson reads random texts with the P_from_json of random types and compares with encoding/json.
func TestRandomJson(t *testing.T) {
	number := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return def
	}
	n, seed := number("AION_RANDOM_N", 4), int64(number("AION_RANDOM_SEED", 1))
	good, bad := 0, 0
	for k := 0; k < n; k++ {
		g := &jgen{r: rand.New(rand.NewSource(seed + int64(k)))}
		for i := 0; i < 5; i++ {
			g.structType(i)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "package main\n\n%sfunc main() i64 {\n    var i i64 = 1\n    for i < args_len() {\n        raw := args_get(i + 1)\n        switch args_get(i) {\n", g.decls.String())
		for i, st := range g.structs {
			call := strings.Replace(st.text, st.name, st.name+"_from_json", 1)
			fmt.Fprintf(&b, `        case "%d":
            match %s(raw) {
                Ok(p) => {
                    js := p.to_json()
                    print_str(js + " " + p.debug())
                    match %s(js) {
                        Ok(q) => { if q.debug() != p.debug() || q.to_json() != js { print_str(" NOT THE SAME") } }
                        Err(e) => { print_str(" NOT READ AGAIN " + e) }
                    }
                }
                Err(_) => { print_str("Err") }
            }
`, i, call, call)
		}
		b.WriteString("        default: print_str(\"?\")\n        }\n        print_str(\"\\n\")\n        i += 2\n    }\n    return 0\n}\n")
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		var args, raws, wants []string
		for len(raws) < 400 {
			i := g.pick(len(g.structs))
			st := g.structs[i]
			raw := g.value(st, 1+g.pick(5))
			if kids := st.fields; len(kids) > 0 && kids[len(kids)-1].t.elem == st && g.pick(4) == 0 {
				raw = g.deep(st, raw)
			}
			if raw = g.ws() + raw + g.ws(); g.pick(2) == 0 {
				raw = g.spoil(raw)
			}
			if !utf8.ValidString(raw) {
				continue
			}
			args, raws, wants = append(args, strconv.Itoa(i), raw), append(raws, raw), append(wants, jwant(st, raw))
		}
		out, errs, code := runAionc(t, dir, append([]string{"run", "p.ao", "--"}, args...)...)
		if strings.Contains(errs, "is always false for this literal") {
			continue // two rules that exclude each other: no text is a value of this type
		}
		got := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if code != 0 || len(got) != len(wants) {
			t.Errorf("seed %d: exit %d, %d answers for %d texts: %.600s\n%s", seed+int64(k), code, len(got), len(wants), errs, b.String())
			continue
		}
		shown := 0
		for i := range wants {
			if wants[i] == "Err" {
				bad++
			} else {
				good++
			}
			if got[i] != wants[i] && shown < 3 {
				shown++
				t.Errorf("seed %d, S%s_from_json(%s)\n got %s\nwant %s", seed+int64(k), args[2*i], raws[i], got[i], wants[i])
			}
		}
	}
	t.Logf("%d texts read, %d refused", good, bad)
}

// deep puts raw, a text for st, inside so many others that the limit of 64 is near.
func (g *jgen) deep(st *jtype, raw string) string {
	var rest []string
	for _, f := range st.fields[:len(st.fields)-1] {
		rest = append(rest, `"`+f.name+`":`+g.value(f.t, 0)+",")
	}
	for n := 28 + g.pick(6); n > 0; n-- {
		raw = "{" + strings.Join(rest, "") + `"Kids":[` + raw + "]}"
	}
	return raw
}

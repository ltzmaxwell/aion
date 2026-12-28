package main

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// stdCall is one function of the standard library, called in Aion and in Go with the same arguments.
type stdCall struct {
	name string
	args string // one letter per argument: s text, w short word, n number, b base, d digits, p path, g pattern, h hex, e base64
	aion string // what Aion prints, with a, b and c for the arguments
	goes func(a, b, c string) string
}

func atoi64(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

func okText(s string, ok bool) string { return fmt.Sprint(s, "|", ok) }

func bigText(s string) *big.Int { n, _ := new(big.Int).SetString(s, 10); return n }

var stdCalls = []stdCall{
	{"strings.HasPrefix", "sw", `bool_text(strings.HasPrefix(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.HasPrefix(a, b)) }},
	{"strings.HasSuffix", "sw", `bool_text(strings.HasSuffix(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.HasSuffix(a, b)) }},
	{"strings.Index", "sw", `i64_to_str(strings.Index(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.Index(a, b)) }},
	{"strings.LastIndex", "sw", `i64_to_str(strings.LastIndex(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.LastIndex(a, b)) }},
	{"strings.IndexAny", "sw", `i64_to_str(strings.IndexAny(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.IndexAny(a, b)) }},
	{"strings.Contains", "sw", `bool_text(strings.Contains(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.Contains(a, b)) }},
	{"strings.Count", "sw", `i64_to_str(strings.Count(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.Count(a, b)) }},
	{"strings.TrimPrefix", "sw", `strings.TrimPrefix(a, b)`, func(a, b, c string) string { return strings.TrimPrefix(a, b) }},
	{"strings.TrimSuffix", "sw", `strings.TrimSuffix(a, b)`, func(a, b, c string) string { return strings.TrimSuffix(a, b) }},
	{"strings.TrimSpace", "s", `strings.TrimSpace(a)`, func(a, b, c string) string { return strings.TrimSpace(a) }},
	{"strings.ToLower", "s", `strings.ToLower(a)`, func(a, b, c string) string { return strings.ToLower(a) }},
	{"strings.ToUpper", "s", `strings.ToUpper(a)`, func(a, b, c string) string { return strings.ToUpper(a) }},
	{"strings.Split", "sw", `list(strings.Split(a, b))`, func(a, b, c string) string { return listText(strings.Split(a, b)) }},
	{"strings.Fields", "s", `list(strings.Fields(a))`, func(a, b, c string) string { return listText(strings.Fields(a)) }},
	{"strings.ReplaceAll", "sww", `strings.ReplaceAll(a, b, c)`, func(a, b, c string) string { return strings.ReplaceAll(a, b, c) }},
	{"strings.Compare", "ww", `i64_to_str(strings.Compare(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.Compare(a, b)) }},
	{"strings.EqualFold", "ww", `bool_text(strings.EqualFold(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.EqualFold(a, b)) }},
	{"strings.Cut", "sw", `cut(a, b)`, func(a, b, c string) string { x, y, ok := strings.Cut(a, b); return fmt.Sprint(x, "|", y, "|", ok) }},
	{"strings.CutPrefix", "sw", `cut_prefix(a, b)`, func(a, b, c string) string { return okText(strings.CutPrefix(a, b)) }},
	{"strings.CutSuffix", "sw", `cut_suffix(a, b)`, func(a, b, c string) string { return okText(strings.CutSuffix(a, b)) }},
	{"bytes.TrimSpace", "s", `bytes_to_str(bytes.TrimSpace(str_bytes(a)))`, func(a, b, c string) string { return strings.TrimSpace(a) }},
	{"bytes.ToLower", "s", `bytes_to_str(bytes.ToLower(str_bytes(a)))`, func(a, b, c string) string { return strings.ToLower(a) }},
	{"bytes.ToUpper", "s", `bytes_to_str(bytes.ToUpper(str_bytes(a)))`, func(a, b, c string) string { return strings.ToUpper(a) }},
	{"bytes.Count", "sw", `i64_to_str(bytes.Count(str_bytes(a), str_bytes(b)))`, func(a, b, c string) string { return fmt.Sprint(strings.Count(a, b)) }},
	{"bytes.Index", "sw", `i64_to_str(bytes.Index(str_bytes(a), str_bytes(b)))`, func(a, b, c string) string { return fmt.Sprint(strings.Index(a, b)) }},
	{"bytes.Compare", "ww", `i64_to_str(bytes.Compare(str_bytes(a), str_bytes(b)))`, func(a, b, c string) string { return fmt.Sprint(strings.Compare(a, b)) }},
	{"bytes.Split", "sw", `chunks(bytes.Split(str_bytes(a), str_bytes(b)))`, func(a, b, c string) string { return listText(strings.Split(a, b)) }},
	{"bytes.ReplaceAll", "sww", `bytes_to_str(bytes.ReplaceAll(str_bytes(a), str_bytes(b), str_bytes(c)))`, func(a, b, c string) string { return strings.ReplaceAll(a, b, c) }},
	{"strconv.ParseFloat", "f", `parse_float(a)`, func(a, b, c string) string {
		v, err := strconv.ParseFloat(a, 64)
		if err != nil {
			return "bad"
		}
		if v != v {
			return "nan"
		}
		return fmt.Sprint(int64(math.Float64bits(v)))
	}},
	{"strconv.Itoa", "n", `strconv.Itoa(num(a))`, func(a, b, c string) string { return strconv.Itoa(int(atoi64(a))) }},
	{"strconv.Atoi", "d", `atoi(a)`, func(a, b, c string) string {
		n, err := strconv.Atoi(a)
		return numText(int64(n), err)
	}},
	{"strconv.ParseBool", "d", `parse_bool(a)`, func(a, b, c string) string {
		v, err := strconv.ParseBool(a)
		return fmt.Sprint(v, "|", err == nil)
	}},
	{"strconv.Quote", "s", `strconv.Quote(a)`, func(a, b, c string) string { return strconv.Quote(a) }},
	{"strconv.Unquote", "q", `unquote(a)`, func(a, b, c string) string {
		if a == "''" {
			return "|false" // Go reads it as an empty text, though a character cannot be empty
		}
		s, err := strconv.Unquote(a)
		return okText(s, err == nil)
	}},
	{"strconv.FormatInt", "nb", `strconv.FormatInt(num(a), num(b))`, func(a, b, c string) string { return strconv.FormatInt(atoi64(a), int(atoi64(b))) }},
	{"strconv.FormatUint", "nb", `strconv.FormatUint(u64_bits(num(a)), num(b))`, func(a, b, c string) string { return strconv.FormatUint(uint64(atoi64(a)), int(atoi64(b))) }},
	{"strconv.ParseInt", "dB", `parse_int(a, num(b))`, func(a, b, c string) string {
		n, err := strconv.ParseInt(a, int(atoi64(b)), 64)
		return numText(n, err)
	}},
	{"path.IsAbs", "p", `bool_text(path.IsAbs(a))`, func(a, b, c string) string { return fmt.Sprint(path.IsAbs(a)) }},
	{"path.Clean", "p", `path.Clean(a)`, func(a, b, c string) string { return path.Clean(a) }},
	{"path.Dir", "p", `path.Dir(a)`, func(a, b, c string) string { return path.Dir(a) }},
	{"path.Base", "p", `path.Base(a)`, func(a, b, c string) string { return path.Base(a) }},
	{"path.Ext", "p", `path.Ext(a)`, func(a, b, c string) string { return path.Ext(a) }},
	{"path.Split", "p", `path_split(a)`, func(a, b, c string) string { d, f := path.Split(a); return d + "|" + f }},
	{"path.Join", "ppp", `path.Join([]str{a, b, c})`, func(a, b, c string) string { return path.Join(a, b, c) }},
	{"path.Match", "gp", `path_match(a, b)`, func(a, b, c string) string {
		ok, err := path.Match(a, b)
		if err != nil {
			return "bad"
		}
		return fmt.Sprint(ok)
	}},
	{"utf8.ValidString", "x", `bool_text(utf8.ValidString(a))`, func(a, b, c string) string { return fmt.Sprint(utf8.ValidString(a)) }},
	{"utf8.RuneCountInString", "x", `i64_to_str(utf8.RuneCountInString(a))`, func(a, b, c string) string { return fmt.Sprint(utf8.RuneCountInString(a)) }},
	{"utf8.DecodeRuneInString", "x", `two(a)`, func(a, b, c string) string { r, n := utf8.DecodeRuneInString(a); return fmt.Sprint(r, "|", n) }},
	{"utf8.DecodeLastRune", "x", `two_last(a)`, func(a, b, c string) string {
		r, n := utf8.DecodeLastRuneInString(a)
		return fmt.Sprint(r, "|", n)
	}},
	{"utf8.FullRune", "x", `bool_text(utf8.FullRune(str_bytes(a)))`, func(a, b, c string) string { return fmt.Sprint(utf8.FullRuneInString(a)) }},
	{"utf8.EncodeRune", "r", `bytes_to_str(utf8.EncodeRune(num(a)))`, func(a, b, c string) string { return string(utf8.AppendRune(nil, rune(atoi64(a)))) }},
	{"utf8.RuneLen", "r", `i64_to_str(utf8.RuneLen(num(a)))`, func(a, b, c string) string { return fmt.Sprint(utf8.RuneLen(rune(atoi64(a)))) }},
	{"utf8.ValidRune", "r", `bool_text(utf8.ValidRune(num(a)))`, func(a, b, c string) string { return fmt.Sprint(utf8.ValidRune(rune(atoi64(a)))) }},
	{"hex.Encode", "x", `hex.Encode(str_bytes(a))`, func(a, b, c string) string { return hex.EncodeToString([]byte(a)) }},
	{"hex.Decode", "h", `hex_decode(a)`, func(a, b, c string) string {
		x, err := hex.DecodeString(a)
		if err != nil {
			return "bad"
		}
		return string(x)
	}},
	{"base64.Encode", "x", `base64.Encode(str_bytes(a))`, func(a, b, c string) string { return base64.StdEncoding.EncodeToString([]byte(a)) }},
	{"base64.Decode", "e", `base64_decode(a)`, func(a, b, c string) string {
		x, err := base64.StdEncoding.DecodeString(a)
		if err != nil {
			return "bad"
		}
		return string(x)
	}},
	{"bigint.FromStr", "d", `big_text(a)`, func(a, b, c string) string {
		if n, ok := new(big.Int).SetString(a, 10); ok {
			return n.String()
		}
		return "bad"
	}},
	{"bigint.Add", "ii", `bigint.ToStr(bigint.Add(big(a), big(b)))`, func(a, b, c string) string { return new(big.Int).Add(bigText(a), bigText(b)).String() }},
	{"bigint.Sub", "ii", `bigint.ToStr(bigint.Sub(big(a), big(b)))`, func(a, b, c string) string { return new(big.Int).Sub(bigText(a), bigText(b)).String() }},
	{"bigint.Mul", "ii", `bigint.ToStr(bigint.Mul(big(a), big(b)))`, func(a, b, c string) string { return new(big.Int).Mul(bigText(a), bigText(b)).String() }},
	{"bigint.Cmp", "ii", `i64_to_str(bigint.Cmp(big(a), big(b)))`, func(a, b, c string) string { return fmt.Sprint(bigText(a).Cmp(bigText(b))) }},
	{"bigint.Gcd", "ii", `bigint.ToStr(bigint.Gcd(big(a), big(b)))`, func(a, b, c string) string {
		x, y := bigText(a), bigText(b)
		return new(big.Int).GCD(nil, nil, x.Abs(x), y.Abs(y)).String()
	}},
	{"bigint.DivMod", "ii", `div_mod(a, b)`, func(a, b, c string) string {
		if bigText(b).Sign() == 0 {
			return "bad"
		}
		q, r := new(big.Int).QuoRem(bigText(a), bigText(b), new(big.Int))
		return q.String() + "|" + r.String()
	}},
	{"math.Mod", "FF", `f_text(math.Mod(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Mod(atof(a), atof(b))) }},
	{"math.Floor", "F", `f_text(math.Floor(fl(a)))`, func(a, b, c string) string { return floatBits(math.Floor(atof(a))) }},
	{"math.Ceil", "F", `f_text(math.Ceil(fl(a)))`, func(a, b, c string) string { return floatBits(math.Ceil(atof(a))) }},
	{"math.Trunc", "F", `f_text(math.Trunc(fl(a)))`, func(a, b, c string) string { return floatBits(math.Trunc(atof(a))) }},
	{"math.Round", "F", `f_text(math.Round(fl(a)))`, func(a, b, c string) string { return floatBits(math.Round(atof(a))) }},
	{"math.Abs", "F", `f_text(math.Abs(fl(a)))`, func(a, b, c string) string { return floatBits(math.Abs(atof(a))) }},
	{"math.SqrtF64", "F", `f_text(math.SqrtF64(fl(a)))`, func(a, b, c string) string { return floatBits(math.Sqrt(atof(a))) }},
	{"math.Min", "FF", `f_text(math.Min(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Min(atof(a), atof(b))) }},
	{"math.Max", "FF", `f_text(math.Max(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Max(atof(a), atof(b))) }},
	{"math.Dim", "FF", `f_text(math.Dim(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Dim(atof(a), atof(b))) }},
	{"math.Copysign", "FF", `f_text(math.Copysign(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Copysign(atof(a), atof(b))) }},
	{"math.Signbit", "F", `bool_text(math.Signbit(fl(a)))`, func(a, b, c string) string { return fmt.Sprint(math.Signbit(atof(a))) }},
	{"math.IsNan", "F", `bool_text(math.IsNan(fl(a)))`, func(a, b, c string) string { return fmt.Sprint(math.IsNaN(atof(a))) }},
	{"math.IsInf", "F", `bool_text(math.IsInf(fl(a), 0))`, func(a, b, c string) string { return fmt.Sprint(math.IsInf(atof(a), 0)) }},
	{"math.Frexp", "F", `frexp(a)`, func(a, b, c string) string { f, e := math.Frexp(atof(a)); return floatBits(f) + "|" + fmt.Sprint(e) }},
	{"math.Ldexp", "Fj", `f_text(math.Ldexp(fl(a), num(b)))`, func(a, b, c string) string { return floatBits(math.Ldexp(atof(a), int(atoi64(b)))) }},
	{"math.Hypot", "FF", `close(math.Hypot(fl(a), fl(b)), c)`, func(a, b, c string) string { return "close" }},
	{"math.PowF64", "FF", `close(math.PowF64(fl(a), fl(b)), c)`, func(a, b, c string) string { return "close" }},
	{"math.ExpF64", "F", `close(math.ExpF64(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.LogF64", "F", `close(math.LogF64(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"sort.Ints", "s", `sort_ints(a)`, func(a, b, c string) string { x := []byte(a); slices.Sort(x); return string(x) }},
	{"sort.Strings", "s", `sort_strings(a)`, func(a, b, c string) string { x := strings.Fields(a); slices.Sort(x); return listText(x) }},
	{"url.QueryEscape", "x", `url.QueryEscape(a)`, func(a, b, c string) string { return url.QueryEscape(a) }},
	{"url.PathEscape", "p", `strings.ReplaceAll(url.PathEscape(a), "/", "%2F")`, func(a, b, c string) string { return url.PathEscape(a) }},
	{"url.QueryUnescape", "u", `result_text(url.QueryUnescape(a))`, func(a, b, c string) string { return textOrBad(url.QueryUnescape(a)) }},
	{"url.PathUnescape", "u", `result_text(url.PathUnescape(a))`, func(a, b, c string) string { return textOrBad(url.PathUnescape(a)) }},
	{"url.Parse", "U", `url_parts(a)`, func(a, b, c string) string {
		u, err := url.Parse(a)
		if err != nil {
			return "bad"
		}
		if u.Opaque != "" { // std/url has no field for it: it is the path
			if u.Path, err = url.PathUnescape(u.Opaque); err != nil {
				return "bad"
			}
		}
		if strings.Contains(u.Hostname(), ":") && !strings.HasPrefix(u.Host, "[") {
			return "bad" // Go takes //a:80a and //a:b: for a host without a port
		}
		user := u.User.Username()
		if pw, ok := u.User.Password(); ok {
			user += ":" + pw
		}
		// std/url keeps the host as it is written
		return strings.Join([]string{u.Scheme, user, strings.Replace(u.Hostname(), "%en0", "%25en0", 1), u.Port(), u.Path, u.RawQuery, u.Fragment}, "|")
	}},
	{"regexp.FindAllIndex", "Rt", `re_all(a, b)`, func(a, b, c string) string {
		re, err := regexp.Compile(a)
		if err != nil {
			return "bad"
		}
		re.Longest() // SPEC of std/regexp: leftmost-longest
		return fmt.Sprint(re.FindAllStringIndex(b, -1))
	}},
	{"regexp.Split", "Rt", `re_split(a, b)`, func(a, b, c string) string {
		re, err := regexp.Compile(a)
		if err != nil {
			return "bad"
		}
		re.Longest()
		return listText(re.Split(b, -1))
	}},
	{"bigint.ToHex", "i", `bigint.ToHex(big(a))`, func(a, b, c string) string { return bigText(a).Text(16) }},
}

func numText(n int64, err error) string {
	if err != nil {
		return "bad"
	}
	return fmt.Sprint(n)
}

func listText(xs []string) string { return fmt.Sprint(len(xs), ":", strings.Join(xs, "|")) }

func textOrBad(s string, err error) string {
	if err != nil {
		return "bad"
	}
	return s
}

// closeTo has the functions whose last digits may differ from Go's.
var closeTo = map[string]func(a, b float64) float64{
	"math.Hypot": math.Hypot, "math.PowF64": goPow,
	"math.ExpF64": func(a, _ float64) float64 { return math.Exp(a) }, "math.LogF64": func(a, _ float64) float64 { return goLog(a) },
}

func atof(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }

func floatBits(v float64) string {
	if v != v {
		return "nan"
	}
	return fmt.Sprint(int64(math.Float64bits(v)))
}

const stdProgram = `package main

import "std/base64"
import "std/bigint"
import "std/bytes"
import "std/errors"
import "std/hex"
import "std/math"
import "std/path"
import "std/regexp"
import "std/sort"
import "std/strconv"
import "std/strings"
import "std/url"
import "std/utf8"

func bool_text(b bool) str {
    if b { return "true" }
    return "false"
}
func num(s str) i64 {
    n, ok := strconv.Atoi(s)
    assert(ok, "number")
    return n
}
func u64_bits(n i64) u64 {
    if n >= 0 { return u64(n) }
    return u64(n + 9223372036854775807 + 1) + 9223372036854775808
}
func num_text(n i64, ok bool) str {
    if ok { return i64_to_str(n) }
    return "bad"
}
func ok_text(s str, ok bool) str { return s + "|" + bool_text(ok) }
func list(xs []str) str { return i64_to_str(len(xs)) + ":" + strings.Join(xs, "|") }
func chunks(xs []bytes.ByteChunk) str {
    var out []str = []str{}
    for _, x := range xs { push(mut out, bytes_to_str(x.Data)) }
    return list(out)
}
func parse_float(a str) str {
    v, ok := strconv.ParseFloat(a)
    if ok && f64_is_nan(v) { return "nan" }
    if ok { return i64_to_str(f64_to_bits(v)) }
    return "bad"
}
func cut(a str, b str) str {
    x, y, ok := strings.Cut(a, b)
    return x + "|" + y + "|" + bool_text(ok)
}
func cut_prefix(a str, b str) str {
    x, ok := strings.CutPrefix(a, b)
    return ok_text(x, ok)
}
func cut_suffix(a str, b str) str {
    x, ok := strings.CutSuffix(a, b)
    return ok_text(x, ok)
}
func atoi(a str) str {
    n, ok := strconv.Atoi(a)
    return num_text(n, ok)
}
func parse_int(a str, b i64) str {
    n, ok := strconv.ParseInt(a, b)
    return num_text(n, ok)
}
func parse_bool(a str) str {
    v, ok := strconv.ParseBool(a)
    return bool_text(v) + "|" + bool_text(ok)
}
func unquote(a str) str {
    s, ok := strconv.Unquote(a)
    return ok_text(s, ok)
}
func path_split(a str) str {
    d, f := path.Split(a)
    return d + "|" + f
}
func path_match(a str, b str) str {
    match path.Match(a, b) {
        Ok(v) => { return bool_text(v) }
        Err(_) => { return "bad" }
    }
}
func str_bytes(s str) []u8 {
    var out []u8 = []u8{}
    for i := range make([]u8, len(s)) { push(mut out, u8(str_byte(s, i))) }
    return out
}
func two(a str) str {
    r, n := utf8.DecodeRuneInString(a)
    return i64_to_str(r) + "|" + i64_to_str(n)
}
func two_last(a str) str {
    r, n := utf8.DecodeLastRune(str_bytes(a))
    return i64_to_str(r) + "|" + i64_to_str(n)
}
func bytes_or_bad(xs []u8, ok bool) str {
    if ok { return bytes_to_str(xs) }
    return "bad"
}
func hex_decode(a str) str {
    xs, ok := hex.Decode(a)
    return bytes_or_bad(xs, ok)
}
func base64_decode(a str) str {
    xs, ok := base64.Decode(a)
    return bytes_or_bad(xs, ok)
}
func big(a str) bigint.BigInt {
    n, ok := bigint.FromStr(a)
    assert(ok, "big number")
    return n
}
func big_text(a str) str {
    n, ok := bigint.FromStr(a)
    if ok { return bigint.ToStr(n) }
    return "bad"
}
func div_mod(a str, b str) str {
    q, r, ok := bigint.DivMod(big(a), big(b))
    if !ok { return "bad" }
    return bigint.ToStr(q) + "|" + bigint.ToStr(r)
}

func fl(s str) f64 {
    v, ok := strconv.ParseFloat(s)
    assert(ok, "float")
    return v
}
func f_text(v f64) str {
    if f64_is_nan(v) { return "nan" }
    return i64_to_str(f64_to_bits(v))
}
func close(v f64, want str) str {
    w := fl(want)
    if f64_is_nan(v) && f64_is_nan(w) || v == w || math.Abs(v - w) <= math.Abs(w) * 0.000000000001 { return "close" }
    return f64_to_str(v) + " and not " + want
}
func frexp(a str) str {
    f, e := math.Frexp(fl(a))
    return f_text(f) + "|" + i64_to_str(e)
}
func sort_ints(a str) str {
    var xs []i64 = []i64{}
    for i := range make([]u8, len(a)) { push(mut xs, str_byte(a, i)) }
    _ = sort.Ints(mut xs)
    var out []u8 = []u8{}
    for _, x := range xs { push(mut out, u8(x)) }
    return bytes_to_str(out)
}
func sort_strings(a str) str {
    var xs []str = strings.Fields(a)
    _ = sort.Strings(mut xs)
    return list(xs)
}
func result_text(r Result[str, errors.Error]) str {
    match r {
        Ok(s) => { return s }
        Err(_) => { return "bad" }
    }
}
func url_parts(a str) str {
    match url.Parse(a) {
        Ok(u) => { return u.Scheme + "|" + result_text(url.PathUnescape(u.User)) + "|" + u.Host + "|" + u.Port + "|" + u.Path + "|" + u.RawQuery + "|" + u.Fragment }
        Err(_) => { return "bad" }
    }
}
func re_all(a str, b str) str {
    match regexp.Compile(a) {
        Ok(re) => {
            var out str = "["
            xs := re.FindAllIndex(b)
            for i, x := range xs {
                if i % 2 == 0 && i > 0 { out = out + " " }
                if i % 2 == 0 { out = out + "[" + i64_to_str(x) } else { out = out + " " + i64_to_str(x) + "]" }
            }
            return out + "]"
        }
        Err(_) => { return "bad" }
    }
}
func re_split(a str, b str) str {
    match regexp.Compile(a) {
        Ok(re) => { return list(re.Split(b)) }
        Err(_) => { return "bad" }
    }
}

func call(k str, a str, b str, c str) str {
    switch k {
CASES    }
    return "?"
}

func main() i64 {
    var i i64 = 1
    for i < args_len() {
        print_str(hex.Encode(str_bytes(call(args_get(i), args_get(i + 1), args_get(i + 2), args_get(i + 3)))) + "\n")
        i += 4
    }
    return 0
}
`

func stdArg(r *rand.Rand, kind byte) string {
	some := func(max int, parts string) string {
		var b strings.Builder
		ps := strings.Split(parts, "~")
		for n := r.Intn(max + 1); n > 0; n-- {
			b.WriteString(ps[r.Intn(len(ps))])
		}
		return b.String()
	}
	switch kind {
	case 's':
		return some(8, "a~b~ab~A~B~z~Z~ ~  ~\t~\n~\r~\v~\f~.~/~\"~\\~é~É~ß~漢~ ~\u00a0~\u0085~\u2003~İ~K~ſ~\x01~\x7f~\xff~\u200b~\ufeff~😀~\u0301~\xc3")
	case 'w':
		return some(2, "a~b~ab~A~B~z~Z~ ~.~/~é~É~漢~K~k~ſ~s~S~\xff~\xc3~ß")
	case 'n':
		return strconv.FormatInt([]int64{0, 1, -1, 9, 10, 35, 36, -36, 1<<63 - 1, -1 << 63, 1 << 32, -255, r.Int63(), -r.Int63n(1 << 40)}[r.Intn(14)], 10)
	case 'b':
		return strconv.Itoa(2 + r.Intn(35))
	case 'B':
		return []string{"0", "0", "10", strconv.Itoa(1 + r.Intn(37))}[r.Intn(4)]
	case 'd':
		return []string{"", "+", "-"}[r.Intn(3)] + some(3, "0~0~1~7~9~a~f~F~z~Z~x~_~ ~-~+~.~0x~0b1~0O7~1_0~true~True~T~t~f~FALSE~false~F~9223372036854775807~9223372036854775808~18446744073709551615~18446744073709551616~00~é")
	case 'f':
		return []string{"", "+", "-"}[r.Intn(3)] + some(4, "0~1~9~12~.~.5~e~E~e5~e-5~e+3~e400~e-400~inf~Inf~infinity~nan~NaN~_~0x~0x1p4~p1~ ~1e23~8.5~4.9e-324~2.2250738585072011e-308~1.7976931348623159e308~123456789012345678901234567890")
	case 'p':
		return some(6, "/~/~.~..~a~b~ab~.txt~//~../~./~é~*~[~-~]")
	case 'g':
		return some(5, `a~b~*~?~[a-c]~[^a]~[a~]~[~-~\~\*~/~.~é~[é-ü]~[]a]~[-]~[a-]~**`)
	case 'x':
		return some(5, "a~\x7f~é~漢~😀~\xff~\xc3~\xe6~\xe6\xbc~\xf0\x9f~\xf0\x9f\x98~\xc0\x80~\xed\xa0\x80~\xf4\x90\x80\x80~\x80~\xe0\x80\x80~\xef\xbf\xbd")
	case 'r':
		return strconv.Itoa([]int{0, 0x41, 0x7f, 0x80, 0x7ff, 0x800, 0xd7ff, 0xd800, 0xdfff, 0xe000, 0xffff, 0x10000, 0x10ffff, 0x110000, -1, r.Intn(0x110000)}[r.Intn(16)])
	case 'h':
		return some(4, "00~ff~FF~a~0~9g~zz~7f~A1~ ~61")
	case 'e':
		return some(3, "YWJj~YQ==~YWI=~YR==~YWJ=~=~====~+/+/~-_-_~\n~ ~YQ~é") // YR== has bits that are thrown away
	case 'F':
		if r.Intn(2) == 0 {
			return strconv.FormatFloat((r.Float64()-0.5)*math.Pow(10, float64(r.Intn(40)-20)), 'g', -1, 64)
		}
		return []string{"0", "-0", "1", "-1", "0.5", "-0.5", "1.5", "2.5", "-2.5", "0.49999999999999994", "4503599627370497.5", "9007199254740993", "inf", "-inf", "nan",
			"5e-324", "-2.2250738585072011e-308", "1.7976931348623157e308", "3", "0.1", "2", "1000"}[r.Intn(22)]
	case 'j':
		return strconv.Itoa([]int{0, 1, -1, 52, -52, 1023, -1074, -1100, 2000, -3000}[r.Intn(10)])
	case 'u':
		return some(4, "a~+~%20~%2B~%~%2~%zz~%C3%A9~%ff~%00~é~ ~&~=~/~%2f")
	case 'U':
		return some(1, "~http:~HTTP:~mailto:~a+b:~1a:~:") + some(1, "~//~//~///~/") + some(1, "~me@~me:pw@~a%40b@") +
			some(1, "~host~h.example~[::1]~[fe80::1%25en0]~1.2.3.4~h%20x~Host") + some(1, "~:80~:~:x~:0") + some(3, "/~a~%2F~%41~é~ ~..~:~%zz~@~;~\x01") + some(1, "~?~?a=b&c~?q?r") + some(1, "~#~#f~#f#g~#%41")
	case 'R':
		p := some(4, `a~b~ab~.~[ab]~[^a]~[a-c]~(a|ab)~(a|b)~(?:ab)~a*~b+~a?~[0-9]+~\d~\w+~\s~\S~\b~\B~^~$~a{2}~b{1,2}~a{0,}~|~()~(b*)~[[:alpha:]]~\.~\x41~\n~[~)~*~{~x{,2}~\A~\z~\D~[\d_]~a**~é`)
		if strings.Contains(p, "[") { // std/regexp refuses other than ASCII between brackets
			p = strings.ReplaceAll(p, "é", "e")
		}
		return p
	case 't':
		return some(8, "a~b~c~ab~ ~1~23~_~.~A~\n~x{,2}~{")
	case 'q':
		in := some(4, `a~é~\n~\t~\\~\"~\'~'~"~\x41~\xff~\u00e9~\U0001F600~\101~\0~\q~\a~\b~\f~\r~\v~\ud800~`+"\n~`~\x01")
		q := []string{`"`, `"`, `"`, "'", "`"}[r.Intn(5)]
		return []string{q + in + q, q + in + q, q + in + q, in, q + in}[r.Intn(5)]
	}
	// 'i': a whole number of any size
	n := new(big.Int).Rand(r, new(big.Int).Lsh(big.NewInt(1), uint(1+r.Intn(400))))
	if r.Intn(4) == 0 {
		n = new(big.Int).Exp(big.NewInt(1000000000), big.NewInt(int64(r.Intn(6))), nil)
		n.Add(n, big.NewInt(int64(r.Intn(3)-1)))
	}
	if r.Intn(2) == 0 {
		n.Neg(n)
	}
	return n.String()
}

// goLog and goPow are math.Log and math.Pow. On amd64 Go has math.Log in assembly, which is wrong for
// numbers below 2.2e-308 (5e-324 gives -709, not -744), so those are scaled first.
func goLog(a float64) float64 {
	if a > 0 && a < 0x1p-1022 {
		return math.Log(a*0x1p52) - 52*math.Ln2
	}
	return math.Log(a)
}

func goPow(a, b float64) float64 {
	if a > 0 && a < 0x1p-1022 && b != math.Trunc(b) && math.Abs(b) < 1000 {
		f, e := math.Frexp(a)
		whole, part := math.Modf(float64(e) * b)
		return math.Ldexp(math.Pow(f, b)*math.Exp2(part), int(whole))
	}
	return math.Pow(a, b)
}

// TestStdlibAsGo calls functions that have the name of a Go function, and wants Go's answer.
func TestStdlibAsGo(t *testing.T) {
	number := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return def
	}
	shown := number("AION_SHOWN", 4)
	r := rand.New(rand.NewSource(int64(number("AION_RANDOM_SEED", 1))))
	var cases strings.Builder
	for _, c := range stdCalls {
		fmt.Fprintf(&cases, "    case %q: return %s\n", c.name, c.aion)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(strings.Replace(stdProgram, "CASES", cases.String(), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runAionc(t, dir, "build", "p.ao", "-o", "p"); code != 0 {
		t.Fatalf("build: %s%s", out, errs)
	}
	for _, c := range stdCalls {
		var args []string
		for i := number("AION_RANDOM_N", 300); i > 0; i-- {
			args = append(args, c.name)
			for k := 0; k < 3; k++ {
				a := ""
				if k < len(c.args) {
					a = stdArg(r, c.args[k])
				}
				args = append(args, a)
			}
			if f := closeTo[c.name]; f != nil {
				k := len(args) - 3
				args[k+2] = strconv.FormatFloat(f(atof(args[k]), atof(args[k+1])), 'g', -1, 64)
			}
		}
		out, err := exec.Command(filepath.Join(dir, "p"), args...).Output()
		lines := strings.Split(string(out), "\n")
		wrong := 0
		for i := 0; i < len(args); i += 4 {
			got := "(stopped)"
			if i/4 < len(lines)-1 {
				b, _ := hex.DecodeString(lines[i/4])
				got = string(b)
			}
			if want := c.goes(args[i+1], args[i+2], args[i+3]); got != want {
				if wrong++; wrong <= shown {
					t.Errorf("%s(%.*q) = %q, Go says %q (%v)", c.name, 60, args[i+1:i+1+len(c.args)], got, want, err)
				}
				if got == "(stopped)" {
					break
				}
			}
		}
		if wrong > shown {
			t.Errorf("%s: %d wrong answers", c.name, wrong)
		}
	}
}

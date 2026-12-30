package main

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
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
	"sort"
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
	{"strings.LastIndexAny", "sw", `i64_to_str(strings.LastIndexAny(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.LastIndexAny(a, b)) }},
	{"strings.IndexRune", "sr", `i64_to_str(strings.IndexRune(a, num(b)))`, func(a, b, c string) string { return fmt.Sprint(strings.IndexRune(a, rune(atoi64(b)))) }},
	{"strings.Contains", "sw", `bool_text(strings.Contains(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.Contains(a, b)) }},
	{"strings.ContainsAny", "sw", `bool_text(strings.ContainsAny(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.ContainsAny(a, b)) }},
	{"strings.ContainsRune", "sr", `bool_text(strings.ContainsRune(a, num(b)))`, func(a, b, c string) string { return fmt.Sprint(strings.ContainsRune(a, rune(atoi64(b)))) }},
	{"strings.Count", "sw", `i64_to_str(strings.Count(a, b))`, func(a, b, c string) string { return fmt.Sprint(strings.Count(a, b)) }},
	{"strings.Trim", "sw", `strings.Trim(a, b)`, func(a, b, c string) string { return strings.Trim(a, b) }},
	{"strings.TrimLeft", "sw", `strings.TrimLeft(a, b)`, func(a, b, c string) string { return strings.TrimLeft(a, b) }},
	{"strings.TrimRight", "sw", `strings.TrimRight(a, b)`, func(a, b, c string) string { return strings.TrimRight(a, b) }},
	{"strings.TrimPrefix", "sw", `strings.TrimPrefix(a, b)`, func(a, b, c string) string { return strings.TrimPrefix(a, b) }},
	{"strings.TrimSuffix", "sw", `strings.TrimSuffix(a, b)`, func(a, b, c string) string { return strings.TrimSuffix(a, b) }},
	{"strings.TrimSpace", "s", `strings.TrimSpace(a)`, func(a, b, c string) string { return strings.TrimSpace(a) }},
	{"strings.ToLower", "s", `strings.ToLower(a)`, func(a, b, c string) string { return strings.ToLower(a) }},
	{"strings.ToUpper", "s", `strings.ToUpper(a)`, func(a, b, c string) string { return strings.ToUpper(a) }},
	{"strings.ToValidUTF8", "xw", `strings.ToValidUTF8(a, b)`, func(a, b, c string) string { return strings.ToValidUTF8(a, b) }},
	{"strings.Split", "sw", `list(strings.Split(a, b))`, func(a, b, c string) string { return listText(strings.Split(a, b)) }},
	{"strings.SplitN", "swk", `list(strings.SplitN(a, b, num(c)))`, func(a, b, c string) string { return listText(strings.SplitN(a, b, int(atoi64(c)))) }},
	{"strings.SplitAfter", "sw", `list(strings.SplitAfter(a, b))`, func(a, b, c string) string { return listText(strings.SplitAfter(a, b)) }},
	{"strings.SplitAfterN", "swk", `list(strings.SplitAfterN(a, b, num(c)))`, func(a, b, c string) string { return listText(strings.SplitAfterN(a, b, int(atoi64(c)))) }},
	{"strings.Fields", "s", `list(strings.Fields(a))`, func(a, b, c string) string { return listText(strings.Fields(a)) }},
	{"strings.ReplaceAll", "sww", `strings.ReplaceAll(a, b, c)`, func(a, b, c string) string { return strings.ReplaceAll(a, b, c) }},
	{"strings.Replace", "swk", `strings.Replace(a, b, "X", num(c))`, func(a, b, c string) string { return strings.Replace(a, b, "X", int(atoi64(c))) }},
	{"strings.Map", "s", `str_map(a)`, func(a, b, c string) string {
		return strings.Map(func(r rune) rune {
			if r == 'a' {
				return -1
			}
			if r >= 'b' && r <= 'z' {
				return r - 32
			}
			return r
		}, a)
	}},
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
	{"utf8.FullRuneInString", "x", `bool_text(utf8.FullRuneInString(a))`, func(a, b, c string) string { return fmt.Sprint(utf8.FullRuneInString(a)) }},
	{"utf8.EncodeRune", "r", `bytes_to_str(utf8.EncodeRune(num(a)))`, func(a, b, c string) string { return string(utf8.AppendRune(nil, rune(atoi64(a)))) }},
	{"utf8.RuneLen", "r", `i64_to_str(utf8.RuneLen(num(a)))`, func(a, b, c string) string { return fmt.Sprint(utf8.RuneLen(rune(atoi64(a)))) }},
	{"utf8.ValidRune", "r", `bool_text(utf8.ValidRune(num(a)))`, func(a, b, c string) string { return fmt.Sprint(utf8.ValidRune(rune(atoi64(a)))) }},
	{"hex.Encode", "x", `hex.Encode(str_bytes(a))`, func(a, b, c string) string { return hex.EncodeToString([]byte(a)) }},
	{"hex.Dump", "X", `hex.Dump(str_bytes(a))`, func(a, b, c string) string { return hex.Dump([]byte(a)) }},
	{"hex.Decode", "h", `hex_decode(a)`, func(a, b, c string) string {
		x, err := hex.DecodeString(a)
		if err != nil {
			return "bad"
		}
		return string(x)
	}},
	{"base64.Encode", "x", `base64.Encode(str_bytes(a))`, func(a, b, c string) string { return base64.StdEncoding.EncodeToString([]byte(a)) }},
	{"base64.EncodeNoPad", "x", `base64.EncodeNoPad(str_bytes(a))`, func(a, b, c string) string { return base64.RawStdEncoding.EncodeToString([]byte(a)) }},
	{"base64.URLEncode", "x", `base64.URLEncode(str_bytes(a))`, func(a, b, c string) string { return base64.URLEncoding.EncodeToString([]byte(a)) }},
	{"base64.URLEncodeNoPad", "x", `base64.URLEncodeNoPad(str_bytes(a))`, func(a, b, c string) string { return base64.RawURLEncoding.EncodeToString([]byte(a)) }},
	{"base64.Decode", "e", `base64_decode(a)`, func(a, b, c string) string {
		x, err := base64.StdEncoding.DecodeString(a)
		if err != nil {
			return "bad"
		}
		return string(x)
	}},
	{"base64.DecodeNoPad", "e", `b64_res(base64.DecodeNoPad(a))`, func(a, b, c string) string {
		x, err := base64.RawStdEncoding.DecodeString(a)
		if err != nil {
			return "bad"
		}
		return string(x)
	}},
	{"base64.URLDecode", "e", `b64_res(base64.URLDecode(a))`, func(a, b, c string) string {
		x, err := base64.URLEncoding.DecodeString(a)
		if err != nil {
			return "bad"
		}
		return string(x)
	}},
	{"base64.URLDecodeNoPad", "e", `b64_res(base64.URLDecodeNoPad(a))`, func(a, b, c string) string {
		x, err := base64.RawURLEncoding.DecodeString(a)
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
	{"math.RoundToEven", "F", `f_text(math.RoundToEven(fl(a)))`, func(a, b, c string) string { return floatBits(math.RoundToEven(atof(a))) }},
	{"math.Modf", "F", `modf(a)`, func(a, b, c string) string { ip, fp := math.Modf(atof(a)); return floatBits(ip) + "|" + floatBits(fp) }},
	{"math.Nextafter", "FF", `f_text(math.Nextafter(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Nextafter(atof(a), atof(b))) }},
	{"math.Remainder", "FF", `f_text(math.Remainder(fl(a), fl(b)))`, func(a, b, c string) string { return floatBits(math.Remainder(atof(a), atof(b))) }},
	{"math.Expm1", "F", `close(math.Expm1(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.Log1p", "F", `close(math.Log1p(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.NaN", "w", `i64_to_str(i64(math.Float64Bits(math.NaN())))`, func(a, b, c string) string { return fmt.Sprint(int64(math.Float64bits(math.NaN()))) }},
	{"math.IsNaN", "F", `bool_text(math.IsNaN(fl(a)))`, func(a, b, c string) string { return fmt.Sprint(math.IsNaN(atof(a))) }},
	{"math.Sqrt", "F", `f_text(math.Sqrt(fl(a)))`, func(a, b, c string) string { return floatBits(math.Sqrt(atof(a))) }},
	{"math.Exp", "F", `close(math.Exp(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.Log", "F", `close(math.Log(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.Sin", "F", `close(math.Sin(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.Cos", "F", `close(math.Cos(fl(a)), c)`, func(a, b, c string) string { return "close" }},
	{"math.Pow", "FF", `close(math.Pow(fl(a), fl(b)), c)`, func(a, b, c string) string { return "close" }},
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
	{"sort.Float64s", "L", `sort_f64s(a)`, func(a, b, c string) string { xs := parseFloats(a); sort.Float64s(xs); return floatsTextSort(xs) }},
	{"sort.Float64s.large", "M", `sort_f64s(a)`, func(a, b, c string) string { xs := parseFloats(a); sort.Float64s(xs); return floatsTextSort(xs) }},
	{"sort.Float64sAreSorted", "L", `bool_text(sort.Float64sAreSorted(parse_f64s(a)))`, func(a, b, c string) string { return fmt.Sprint(sort.Float64sAreSorted(parseFloats(a))) }},
	{"sort.Search", "sk", `sort_search(a, num(b))`, func(a, b, c string) string {
		xs := []byte(a)
		slices.Sort(xs)
		t := byte(atoi64(b) + 60)
		return fmt.Sprint(sort.Search(len(xs), func(i int) bool { return xs[i] >= t }))
	}},
	{"sort.SearchStrings", "sw", `sort_search_strs(a, b)`, func(a, b, c string) string {
		xs := strings.Fields(a)
		sort.Strings(xs)
		return fmt.Sprint(sort.SearchStrings(xs, b))
	}},
	{"sort.SearchFloat64s", "LF", `sort_search_f64s(a, b)`, func(a, b, c string) string {
		xs := parseFloats(a)
		sort.Float64s(xs)
		return fmt.Sprint(sort.SearchFloat64s(xs, atof(b)))
	}},
	{"slices.Equal", "LL", `bool_text(slices.Equal[f64](parse_f64s(a), parse_f64s(b)))`, func(a, b, c string) string { return fmt.Sprint(slices.Equal(parseFloats(a), parseFloats(b))) }},
	{"slices.Compare", "LL", `i64_to_str(slices.Compare[f64](parse_f64s(a), parse_f64s(b)))`, func(a, b, c string) string { return fmt.Sprint(slices.Compare(parseFloats(a), parseFloats(b))) }},
	{"slices.Index", "sw", `i64_to_str(slices.Index[str](strings.Fields(a), b))`, func(a, b, c string) string { return fmt.Sprint(slices.Index(strings.Fields(a), b)) }},
	{"slices.Contains", "sw", `bool_text(slices.Contains[str](strings.Fields(a), b))`, func(a, b, c string) string { return fmt.Sprint(slices.Contains(strings.Fields(a), b)) }},
	{"slices.Sort", "L", `slices_sort_f64s(a)`, func(a, b, c string) string { xs := parseFloats(a); slices.Sort(xs); return floatsTextSort(xs) }},
	{"slices.Sort.large", "M", `slices_sort_f64s(a)`, func(a, b, c string) string { xs := parseFloats(a); slices.Sort(xs); return floatsTextSort(xs) }},
	{"slices.IsSorted", "L", `bool_text(slices.IsSorted[f64](parse_f64s(a)))`, func(a, b, c string) string { return fmt.Sprint(slices.IsSorted(parseFloats(a))) }},
	{"slices.BinarySearch", "LF", `slices_bsearch_f64s(a, b)`, func(a, b, c string) string {
		xs := parseFloats(a)
		slices.Sort(xs)
		pos, ok := slices.BinarySearch(xs, atof(b))
		return fmt.Sprint(pos, "|", ok)
	}},
	{"slices.Min", "L", `slices_min_f64(a)`, func(a, b, c string) string {
		xs := parseFloats(a)
		if len(xs) == 0 {
			return "empty"
		}
		// Documented in DIFFERENCES_FROM_GO.md: Go orders -0.0 < 0.0; Aion generic < treats -0.0 == 0.0 (first wins).
		return floatBitsZeroNorm(slices.Min(xs))
	}},
	{"slices.Max", "L", `slices_max_f64(a)`, func(a, b, c string) string {
		xs := parseFloats(a)
		if len(xs) == 0 {
			return "empty"
		}
		// Documented in DIFFERENCES_FROM_GO.md: Go orders -0.0 < 0.0; Aion generic > treats -0.0 == 0.0 (first wins).
		return floatBitsZeroNorm(slices.Max(xs))
	}},
	{"slices.Compact", "s", `list(slices.Compact[str](strings.Fields(a)))`, func(a, b, c string) string { return listText(slices.Compact(strings.Fields(a))) }},
	{"slices.Delete", "s", `slices_del_str(a)`, func(a, b, c string) string {
		xs := strings.Fields(a)
		if len(xs) < 2 {
			return listText(xs)
		}
		return listText(slices.Delete(xs, 0, len(xs)/2))
	}},
	{"slices.Insert", "sw", `slices_ins_str(a, b)`, func(a, b, c string) string {
		xs := strings.Fields(a)
		return listText(slices.Insert(xs, len(xs)/2, b, "Z"))
	}},
	{"slices.Replace", "sw", `slices_rep_str(a, b)`, func(a, b, c string) string {
		xs := strings.Fields(a)
		return listText(slices.Replace(xs, 0, len(xs)/2, b))
	}},
	{"maps.Copy", "ss", `maps_copy_eq(a, b)`, func(a, b, c string) string {
		m1 := makeMap(a)
		m2 := makeMap(b)
		maps.Copy(m1, m2)
		return mapText(m1)
	}},
	{"maps.Equal", "ss", `bool_text(maps.Equal[str, i64](make_map(a), make_map(b)))`, func(a, b, c string) string { return fmt.Sprint(maps.Equal(makeMap(a), makeMap(b))) }},
	{"url.QueryEscape", "x", `url.QueryEscape(a)`, func(a, b, c string) string { return url.QueryEscape(a) }},
	{"url.PathEscape", "p", `url.PathEscape(a)`, func(a, b, c string) string { return url.PathEscape(a) }},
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
	"math.Hypot": math.Hypot, "math.PowF64": goPow, "math.Pow": goPow,
	"math.ExpF64": func(a, _ float64) float64 { return math.Exp(a) }, "math.Exp": func(a, _ float64) float64 { return math.Exp(a) },
	"math.LogF64": func(a, _ float64) float64 { return goLog(a) }, "math.Log": func(a, _ float64) float64 { return goLog(a) },
	"math.Sin": func(a, _ float64) float64 { return math.Sin(a) }, "math.Cos": func(a, _ float64) float64 { return math.Cos(a) },
	"math.Expm1": func(a, _ float64) float64 { return math.Expm1(a) }, "math.Log1p": func(a, _ float64) float64 { return math.Log1p(a) },
}

func parseFloats(s string) []float64 {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]float64, 0, len(parts))
	for _, p := range parts {
		out = append(out, atof(p))
	}
	return out
}

// floatsTextSort normalizes -0.0 to 0.0 because unstable sorts in both Go and Aion
// leave the relative bit order of equal zeros (-0.0 and +0.0) unspecified.
func floatsTextSort(xs []float64) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = floatBitsZeroNorm(x)
	}
	return fmt.Sprint(len(xs), ":", strings.Join(parts, "|"))
}

func floatBitsZeroNorm(v float64) string {
	if v == 0 {
		v = 0
	}
	return floatBits(v)
}

func makeMap(s string) map[string]int64 {
	m := map[string]int64{}
	for i, w := range strings.Fields(s) {
		m[w] = int64(i + 1)
	}
	return m
}

func mapText(m map[string]int64) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	parts := make([]string, len(ks))
	for i, k := range ks {
		parts[i] = fmt.Sprint(k, "=", m[k])
	}
	return strings.Join(parts, ",")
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
import "std/maps"
import "std/math"
import "std/path"
import "std/regexp"
import "std/slices"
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
func b64_res(r Result[[]u8, str]) str {
    match r {
        Ok(xs) => { return bytes_to_str(xs) }
        Err(_) => { return "bad" }
    }
}
func modf(a str) str {
    ip, fp := math.Modf(fl(a))
    return f_text(ip) + "|" + f_text(fp)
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
func str_map(a str) str {
    return strings.Map(func(r i64) i64 {
        if r == i64('a') { return -1 }
        if r >= i64('b') && r <= i64('z') { return r - 32 }
        return r
    }, a)
}
func parse_f64s(a str) []f64 {
    if len(a) == 0 { return []f64{} }
    parts := strings.Split(a, ",")
    var out []f64 = []f64{}
    for _, p := range parts { push(mut out, fl(p)) }
    return out
}
func f_text_z(v f64) str {
    if v == 0.0 { return f_text(0.0) }
    return f_text(v)
}
func floats_text(xs []f64) str {
    var parts []str = []str{}
    for _, x := range xs { push(mut parts, f_text_z(x)) }
    return i64_to_str(len(xs)) + ":" + strings.Join(parts, "|")
}
func sort_f64s(a str) str {
    var xs []f64 = parse_f64s(a)
    _ = sort.Float64s(mut xs)
    return floats_text(xs)
}
func sort_search(a str, k i64) str {
    var xs []i64 = []i64{}
    for i := range make([]u8, len(a)) { push(mut xs, str_byte(a, i)) }
    _ = sort.Ints(mut xs)
    t := k + 60
    return i64_to_str(sort.Search(len(xs), func(i i64) bool { return xs[i] >= t }))
}
func sort_search_strs(a str, b str) str {
    var xs []str = strings.Fields(a)
    _ = sort.Strings(mut xs)
    return i64_to_str(sort.SearchStrings(xs, b))
}
func sort_search_f64s(a str, b str) str {
    var xs []f64 = parse_f64s(a)
    _ = sort.Float64s(mut xs)
    return i64_to_str(sort.SearchFloat64s(xs, fl(b)))
}
func slices_sort_f64s(a str) str {
    var xs []f64 = parse_f64s(a)
    slices.Sort[f64](mut xs)
    return floats_text(xs)
}
func slices_bsearch_f64s(a str, b str) str {
    var xs []f64 = parse_f64s(a)
    slices.Sort[f64](mut xs)
    pos, ok := slices.BinarySearch[f64](xs, fl(b))
    return i64_to_str(pos) + "|" + bool_text(ok)
}
func slices_min_f64(a str) str {
    xs := parse_f64s(a)
    if len(xs) == 0 { return "empty" }
    return f_text_z(slices.Min[f64](xs))
}
func slices_max_f64(a str) str {
    xs := parse_f64s(a)
    if len(xs) == 0 { return "empty" }
    return f_text_z(slices.Max[f64](xs))
}
func slices_del_str(a str) str {
    xs := strings.Fields(a)
    if len(xs) < 2 { return list(xs) }
    return list(slices.Delete[str](xs, 0, len(xs) / 2))
}
func slices_ins_str(a str, b str) str {
    xs := strings.Fields(a)
    return list(slices.Insert[str](xs, len(xs) / 2, []str{b, "Z"}))
}
func slices_rep_str(a str, b str) str {
    xs := strings.Fields(a)
    return list(slices.Replace[str](xs, 0, len(xs) / 2, []str{b}))
}
func make_map(s str) Map[str, i64] {
    var m = make(Map[str, i64])
    ws := strings.Fields(s)
    var i i64 = 0
    for i < len(ws) {
        map_set(mut m, ws[i], i + 1)
        i++
    }
    return m
}
func maps_copy_eq(a str, b str) str {
    var m1 = make_map(a)
    m2 := make_map(b)
    maps.Copy[str, i64](mut m1, m2)
    ks := maps.Keys[str, i64](m1)
    var parts []str = []str{}
    for _, k := range ks { push(mut parts, k + "=" + i64_to_str(map_get(m1, k))) }
    return strings.Join(parts, ",")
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
	case 'X':
		n := r.Intn(101)
		bs := make([]byte, n)
		for i := range bs {
			bs[i] = byte(1 + r.Intn(255))
		}
		return string(bs)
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
	case 'k':
		return strconv.Itoa([]int{-1, 0, 1, 2, 3, 4}[r.Intn(6)])
	case 'L':
		n := r.Intn(7)
		if n == 0 {
			return ""
		}
		vals := []string{"nan", "-inf", "inf", "-2.5", "-1", "-0", "0", "1", "1", "2.5", "10"}
		parts := make([]string, n)
		for i := 0; i < n; i++ {
			parts[i] = vals[r.Intn(len(vals))]
		}
		return strings.Join(parts, ",")
	case 'M':
		n := 20 + r.Intn(60)
		vals := []string{"nan", "-inf", "inf", "-2.5", "-1", "-0", "0", "1", "1", "2.5", "10"}
		parts := make([]string, n)
		for i := 0; i < n; i++ {
			if r.Intn(3) == 0 {
				parts[i] = strconv.FormatFloat(float64(r.Intn(40)-20)*0.5, 'g', -1, 64)
			} else {
				parts[i] = vals[r.Intn(len(vals))]
			}
		}
		return strings.Join(parts, ",")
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

// TestSlicesValueReturnDifference verifies the documented CoW-slice difference
// in docs/DIFFERENCES_FROM_GO.md: Go's slices.Delete/Compact/Replace/Insert
// (with spare cap) mutate the backing array in place, whereas Aion returns a
// new value slice leaving the original slice unchanged.
func TestSlicesValueReturnDifference(t *testing.T) {
	t.Parallel()
	// Go side: Delete, Compact, Replace, and Insert (with spare capacity) mutate backing array in place.
	goDel := []int64{1, 2, 3}
	_ = slices.Delete(goDel, 0, 1)
	if goDel[0] != 2 {
		t.Fatalf("Go slices.Delete backing array: xs[0]=%d want 2", goDel[0])
	}
	goCmp := []int64{1, 1, 2}
	_ = slices.Compact(goCmp)
	if goCmp[1] != 2 {
		t.Fatalf("Go slices.Compact backing array: xs[1]=%d want 2", goCmp[1])
	}
	goRep := []int64{1, 2, 3}
	_ = slices.Replace(goRep, 0, 2, 9)
	if goRep[0] != 9 {
		t.Fatalf("Go slices.Replace backing array: xs[0]=%d want 9", goRep[0])
	}
	goIns := make([]int64, 2, 4)
	goIns[0], goIns[1] = 1, 2
	_ = slices.Insert(goIns, 0, 9)
	if goIns[0] != 9 {
		t.Fatalf("Go slices.Insert backing array: xs[0]=%d want 9", goIns[0])
	}
	// Aion side: bare Delete/Compact/Replace/Insert all leave the original slice intact.
	dir := t.TempDir()
	prog := `package main
import "std/slices"
func main() i64 {
    var d []i64 = []i64{1, 2, 3}
    slices.Delete[i64](d, 0, 1)
    if d[0] != 1 { return 1 }
    var c []i64 = []i64{1, 1, 2}
    slices.Compact[i64](c)
    if c[1] != 1 { return 2 }
    var r []i64 = []i64{1, 2, 3}
    slices.Replace[i64](r, 0, 2, []i64{9})
    if r[0] != 1 { return 3 }
    var ins []i64 = make([]i64, 0)
    push(mut ins, 1)
    push(mut ins, 2)
    slices.Insert[i64](ins, 0, []i64{9})
    if ins[0] != 1 { return 4 }
    print_str("ok")
    return 0
}
`
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runAionc(t, dir, "build", p, "-o", "bin"); code != 0 {
		t.Fatalf("build failed: %s%s", out, errs)
	}
	got, err := exec.Command(filepath.Join(dir, "bin")).Output()
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if strings.TrimSpace(string(got)) != "ok" {
		t.Fatalf("Aion slice mutators check got %q want ok", strings.TrimSpace(string(got)))
	}
}

// TestBatch3CDifferences verifies the remaining Batch 3C rows of docs/DIFFERENCES_FROM_GO.md
// live on both Go and Aion: slices.Min/Max signed zero, -0.0 literal signbit,
// strings.Repeat negative count, maps.Keys/Values single-var range, and math.Pow(1.000000001, 1e9) libm divergence.
func TestBatch3CDifferences(t *testing.T) {
	t.Parallel()
	negZero := math.Copysign(0, -1)
	// Go side: slices.Min/Max order -0.0 < 0.0; -0.0 untyped const is +0.0; Repeat(-1) panics; Keys/Values yield elements.
	if !math.Signbit(slices.Min([]float64{0.0, negZero})) {
		t.Fatal("Go slices.Min({0.0, -0.0}) expected -0.0")
	}
	if math.Signbit(slices.Max([]float64{negZero, 0.0})) {
		t.Fatal("Go slices.Max({-0.0, 0.0}) expected +0.0")
	}
	var goNegZeroConst float64 = -0.0
	if math.Signbit(goNegZeroConst) {
		t.Fatal("Go untyped const -0.0 expected Signbit false")
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_ = strings.Repeat("ab", -1)
	}()
	if !panicked {
		t.Fatal("Go strings.Repeat(\"ab\", -1) expected panic")
	}
	// Go side for range over maps.Keys/Values (requires go 1.23+ range-over-func; run via temp module).
	dir := t.TempDir()
	goMod := "module diffcheck\n\ngo 1.23\n"
	goProg := `package main
import (
	"fmt"
	"maps"
	"slices"
	"strings"
)
func main() {
	m := map[string]int64{"a": 10, "b": 20}
	var sum int64
	for v := range maps.Values(m) {
		sum += v
	}
	var ks []string
	for k := range maps.Keys(m) {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	fmt.Printf("%d|%s", sum, strings.Join(ks, ","))
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go_diff.go"), []byte(goProg), 0o644); err != nil {
		t.Fatal(err)
	}
	goCmd := exec.Command("go", "run", "go_diff.go")
	goCmd.Dir = dir
	goOut, err := goCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run maps.Keys/Values diff failed: %v\n%s", err, goOut)
	}
	if strings.TrimSpace(string(goOut)) != "30|a,b" {
		t.Fatalf("Go range maps.Keys/Values = %q want 30|a,b", strings.TrimSpace(string(goOut)))
	}

	// Aion side: verify all four documented behaviors together in one build.
	prog := `package main
import "std/maps"
import "std/math"
import "std/slices"
import "std/strings"

func main() i64 {
    nz := math.Copysign(0.0, -1.0)
    if math.Signbit(slices.Min[f64]([]f64{0.0, nz})) { return 1 }
    if !math.Signbit(slices.Max[f64]([]f64{nz, 0.0})) { return 2 }
    var lit f64 = -0.0
    if !math.Signbit(lit) { return 3 }
    if strings.Repeat("ab", -1) != "" { return 4 }
    var m = make(Map[str, i64])
    map_set(mut m, "a", 10)
    map_set(mut m, "b", 20)
    var ksum i64 = 0
    for idx := range maps.Keys[str, i64](m) { ksum += idx }
    var vsum i64 = 0
    for idx := range maps.Values[str, i64](m) { vsum += idx }
    if ksum != 1 || vsum != 1 { return 5 }
    print_f64(math.Pow(1.000000001, 1000000000.0))
    return 0
}
`
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runAionc(t, dir, "build", p, "-o", "bin"); code != 0 {
		t.Fatalf("build failed: %s%s", out, errs)
	}
	got, err := exec.Command(filepath.Join(dir, "bin")).Output()
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	aionPow, err := strconv.ParseFloat(strings.TrimSpace(string(got)), 64)
	if err != nil {
		t.Fatalf("parse Aion Pow output %q: %v", string(got), err)
	}
	goPowVal := math.Pow(1.000000001, 1000000000.0)
	if diff := math.Abs(aionPow - goPowVal); diff < 1e-9 || diff > 1e-6 {
		t.Fatalf("Pow(1.000000001, 1e9): aion=%.17g go=%.17g diff=%g expected ~2e-8 divergence", aionPow, goPowVal, diff)
	}
}

// TestViperNegZeroNotIdenticalToPosZero verifies Viper cannot falsely prove
// -0.0 and 0.0 have the same bits or the same reciprocal sign.
func TestViperNegZeroNotIdenticalToPosZero(t *testing.T) {
	needLiveSilicon(t)
	t.Parallel()
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "bits",
			src: `package main
func same_bits() bool
    ensures result == true
{
    var x f64 = -0.0
    var y f64 = 0.0
    return f64_to_bits(x) == f64_to_bits(y)
}
`,
		},
		{
			name: "recip_sign",
			src: `package main
func same_recip() bool
    ensures result == true
{
    var x f64 = -0.0
    var y f64 = 0.0
    return (f64(1.0) / x < f64(0.0)) == (f64(1.0) / y < f64(0.0))
}
`,
		},
		{
			name: "f32_lit_vs_f64_round",
			src: `package main
func same_bits() bool
    ensures result == true
{
    var x f32 = 1.00000005960464477539062500001
    var y f64 = 1.00000005960464477539062500001
    return f32_to_bits(x) == f32_to_bits(f32(y))
}
`,
		},
		{
			name: "f32_neg_lit_vs_f64_round",
			src: `package main
func same_bits_neg() bool
    ensures result == true
{
    var x f32 = -1.00000005960464477539062500001
    var y f64 = -1.00000005960464477539062500001
    return f32_to_bits(x) == f32_to_bits(f32(y))
}
`,
		},
		{
			name: "f32_contract_lit_vs_f64_round",
			src: `package main
pure func tag(x f32) i64
    ensures result >= 0
{
    return f32_to_bits(x)
}
func same_bits_spec() bool
    ensures result == (tag(f32(1.00000005960464477539062500001)) == tag(f32(f64(1.00000005960464477539062500001))))
{
    return true
}
`,
		},
		{
			name: "sqrt_f64_vs_f32",
			src: `package main
func same_sqrt(x f64) bool
    ensures result == true
{
    return f64_to_bits(f64(sqrt(f32(x)))) == f64_to_bits(sqrt(x))
}
`,
		},
		{
			name: "pow_mixed_f32_f64",
			src: `package main
func same_pow(a f32, b f64) bool
    ensures result == true
{
    return f64_to_bits(f64(pow(a, f32(b)))) == f64_to_bits(pow(a, b))
}
`,
		},
		{
			name: "pure_fn_spec_f32_arg",
			src: `package main
pure func same_num(x f32, y f64) bool
    ensures result == (f64(x) == y)
{
    return f64(x) == y
}
func f(y f64) bool
    requires 0.1 == y
    ensures result == same_num(0.1, y)
{
    return true
}
`,
		},
		{
			name: "ghost_pure_var_f32",
			src: `package main
ghost pure func eq_var(y f64) bool {
    var z f32 = 0.1
    return f64(z) == y
}
func f(y f64) bool
    requires 0.1 == y
    ensures result == eq_var(y)
{
    return true
}
`,
		},
		{
			name: "ghost_pure_ret_f32",
			src: `package main
ghost pure func ret_f32() f32 {
    return 0.1
}
func f(y f64) bool
    requires 0.1 == y
    ensures result == (f64(ret_f32()) == y)
{
    return true
}
`,
		},
		{
			name: "ite_f32_cast",
			src: `package main
func f(y f64, z f32) bool
    requires 0.1 == y
    ensures result == (f64(f32(ite(true, 0.1, z))) == y)
{
    return true
}
`,
		},
		{
			name: "ite_pure_arg",
			src: `package main
pure func same_num(x f32, y f64) bool
    ensures result == (f64(x) == y)
{
    return f64(x) == y
}
func f(y f64, z f32) bool
    requires 0.1 == y
    ensures result == same_num(ite(true, 0.1, z), y)
{
    return true
}
`,
		},
		{
			name: "ite_ghost_var",
			src: `package main
ghost pure func eq_ite_var(y f64, z f32) bool {
    var w f32 = ite(true, 0.1, z)
    return f64(w) == y
}
func f(y f64, z f32) bool
    requires 0.1 == y
    ensures result == eq_ite_var(y, z)
{
    return true
}
`,
		},
		{
			name: "ite_ghost_ret",
			src: `package main
ghost pure func ret_ite_f32(z f32) f32 {
    return ite(true, 0.1, z)
}
func f(y f64, z f32) bool
    requires 0.1 == y
    ensures result == (f64(ret_ite_f32(z)) == y)
{
    return true
}
`,
		},
		{
			name: "old_f32_lit",
			src: `package main
func f(y f64) bool
    requires 0.1 == y
    ensures result == (f64(f32(old(0.1))) == y)
{
    return true
}
`,
		},
		{
			name: "pow_var_ensures",
			src: `package main
pure func bits(x f64) i64
    ensures result >= -9223372036854775808
{
    return f64_to_bits(x)
}
func f(a f32, b f64) f64
    ensures bits(f64(f32(result))) == bits(result)
{
    x := pow(a, b)
    return x
}
`,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "main.ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, errs, code := runAionc(t, dir, "check", "--viper", p)
			if code == 0 {
				t.Fatalf("Viper falsely proved %s!\nout=%s\nerr=%s", tc.name, out, errs)
			}
			if !strings.Contains(out+errs, "E311_VIPER_FAILED") {
				t.Fatalf("expected E311_VIPER_FAILED for %s, got code=%d out=%s err=%s", tc.name, code, out, errs)
			}
		})
	}
	t.Run("persistent_ref_i32_to_f64_param", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
type Node struct {
    next Ref[Node]
    n    i32
}
pure func ok_f64(x f64) bool
    ensures result == true
{
    return true
}
func check_node(r Ref[Node]) bool
    requires r != nil
    ensures result == ok_f64(r.n)
{
    return ok_f64(r.n)
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		out, errs, code := runAionc(t, dir, "check", "--viper", p)
		if code != 0 {
			t.Fatalf("expected persistent Ref i32->f64 arg to pass Viper, got code=%d out=%s err=%s", code, out, errs)
		}
	})
	t.Run("pow_var_proof_assert_vpr", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
pure func bits(x f64) i64
    ensures result >= -9223372036854775808
{
    return f64_to_bits(x)
}
func f(a f32, b f64) i64 {
    x := pow(a, b)
    proof_assert(bits(f64(f32(x))) == bits(x))
    return 0
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		u, diag, err := loadUnit(p, nil)
		if err != nil || diag != nil {
			t.Fatalf("loadUnit failed: err=%v diag=%+v", err, diag)
		}
		if cdiag := checkAndLower(u.File); cdiag != nil {
			t.Fatalf("checkAndLower failed: %+v", cdiag)
		}
		vpr, verr := emitViper(u.File)
		if verr != nil {
			t.Fatalf("emitViper failed: %v", verr)
		}
		if !strings.Contains(vpr, "fRound32(x)") {
			t.Fatalf("expected fRound32(x) around pow(a,b) var in proof_assert Viper output:\n%s", vpr)
		}
	})
}

// TestMathBuiltinTypeSafety verifies pow/sqrt checker and prover types match C
// width rules: narrowing is refused, plain `check` never treats sqrt/pow/etc.
// on integers as whole numbers, and bounds checks are never elided unsafely.
func TestMathBuiltinTypeSafety(t *testing.T) {
	t.Parallel()
	typeErrs := []struct {
		name    string
		src     string
		wantMsg string
	}{
		{"pow_f32_f64_to_f32", "package main\nfunc g(a f32, b f64) f32 {\n    return pow(a, b)\n}\n", "f32"},
		{"sqrt_i16_to_i64", "package main\nfunc g(n i16) i64 {\n    var k i64 = sqrt(n)\n    return k\n}\n", "i64"},
		{"sqrt_i64_silent_loss", "package main\nfunc root(n i64) f64 {\n    return sqrt(n)\n}\n", "may lose digits of i64"},
		{"sqrt_lit_too_large_f32", "package main\nfunc g() f64 {\n    var y f64 = sqrt(1e300)\n    return y\n}\n", "too large for f32"},
		{"sqrt_int_lit_inexact_f32", "package main\nfunc g() f64 {\n    return sqrt(16777217)\n}\n", "exactly"},
		{"mixed_int_float_inexact_f64_refused", "package main\nfunc g() f64 {\n    return 9007199254740993 + 0.1\n}\n", "f64 cannot hold 9007199254740993"},
		{"shl63_const_not_untyped_for_f64_generic", "package main\nconst TOP = 1 << 63\nfunc pick[T](c bool, a T, b T) T {\n    if c { return a }\n    return b\n}\nfunc g(f f64) f64 {\n    return pick(true, TOP, f)\n}\n", "drops the fraction"},
	}
	for _, tc := range typeErrs {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "main.ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, diag, err := loadUnit(p, nil)
			if err != nil {
				t.Fatal(err)
			}
			if diag == nil {
				diag = checkAndLower(u.File)
			}
			if diag == nil || diag.ErrorCode != "E200_TYPE_ERROR" || !strings.Contains(diag.Message, tc.wantMsg) {
				t.Fatalf("%s: expected E200_TYPE_ERROR containing %q, got diag=%+v", tc.name, tc.wantMsg, diag)
			}
		})
	}
	// Program A: plain `check` must reject whole-number rounding on float math builtins.
	proverRejects := []struct {
		name string
		expr string
		lo   string
		hi   string
	}{
		{"sqrt_int", "sqrt(n)", "3", "4"},
		{"rsqrt_int", "rsqrt(n)", "0", "1"},
		{"exp_int", "exp(1)", "2", "3"},
		{"log_int", "log(2)", "0", "1"},
		{"cos_int", "cos(1)", "0", "1"},
		{"sin_int", "sin(1)", "0", "1"},
		{"pow_int", "pow(2, 0.5)", "1", "2"},
	}
	for _, tc := range proverRejects {
		tc := tc
		t.Run("prover_rejects_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := fmt.Sprintf("package main\nfunc f(n i16) i64 {\n    x := %s\n    if x > %s {\n        proof_assert(x >= %s)\n    }\n    return 0\n}\nfunc main() i64 { return f(12) }\n", tc.expr, tc.lo, tc.hi)
			p := filepath.Join(dir, "main.ao")
			if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, errs, code := runAionc(t, dir, "check", p)
			if code == 0 {
				t.Fatalf("%s: plain check falsely proved whole-number proof_assert!\nout=%s\nerr=%s", tc.name, out, errs)
			}
			if !strings.Contains(out+errs, "E301_CONTRACT_VIOLATION") {
				t.Fatalf("%s: expected E301_CONTRACT_VIOLATION, got code=%d out=%s err=%s", tc.name, code, out, errs)
			}
		})
	}
	// Program B: bounds check must not be elided when branch depends on fractional sqrt(n).
	t.Run("bounds_check_kept_on_sqrt_int", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
func f(n i16, xs []i64) i64 {
    x := sqrt(n)
    var i i64 = 0
    if x > 3 && x < 4 {
        i = 1000000
    }
    if len(xs) > 0 {
        return xs[i]
    }
    return 0
}
func main() i64 {
    var xs []i64 = make([]i64, 1)
    return f(12, xs)
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, opt := range [][]string{{"run", p}, {"run", "--no-proof-opt", p}} {
			out, errs, code := runAionc(t, dir, opt...)
			if code == 0 {
				t.Fatalf("aionc %v succeeded without index stop! out=%s err=%s", opt, out, errs)
			}
			if !strings.Contains(out+errs, "index") {
				t.Fatalf("aionc %v expected index stop, got code=%d out=%s err=%s", opt, code, out, errs)
			}
		}
	})
	// Generics inference for math builtins, float literals, two-pass Fold/pick, and mixed arithmetic.
	t.Run("generics_math_width", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
import "std/slices"
func same[T](x T) T { return x }
func clamp[T](x T, lo T, hi T) T {
    if x < lo { return lo }
    if x > hi { return hi }
    return x
}
func pick[T](c bool, a T, b T) T {
    if c { return a }
    return b
}
func add[T](a T, b T) T { return a + b }
func g(a f32, b f64) f64 { return same(sqrt(a * b)) }
func main() i64 {
    var n i16 = 4
    var s f32 = same(sqrt(n))
    var y f32 = same(sqrt(2.0))
    var p f64 = same(pow(f32(2.0), f64(3.0)))
    xs := []f64{1.5, 2.5}
    var folded f64 = slices.Fold(xs, 0.0, func(a f64, x f64) f64 { return a + x })
    var foldedExpr f64 = slices.Fold(xs, 1 / 10.0, func(a f64, x f64) f64 { return a + x })
    var y64 f64 = 0.5
    var mixed f64 = pick(true, 0.1, y64)
    var mixedExpr1 f64 = pick(true, 2 * 0.1, y64)
    var mixedExpr2 f64 = pick(false, y64, 2 * 0.1)
    var litOnly f64 = pick(true, 0.1, 0.2)
    var clamped f64 = clamp(0.5, 0, 1)
    var intFloat f64 = pick(true, 1, 0.5)
    var u u8 = 50
    var sumU8 u8 = add(200, u)
    var shU8 u8 = add(1 << 3, u)
    const KI64 i64 = 200
    var u100 u8 = 100
    var sumI64 i64 = add(KI64, u100)
    var u0 u64 = 0
    var hi1 u64 = add(18446744073709551615, u0)
    var hi2 u64 = add(u0, 18446744073709551615)
    if s == f32(2.0) && y > f32(1.4) && p == f64(8.0) && g(f32(2.0), f64(2.0)) == f64(2.0) && folded == f64(4.0) && foldedExpr == f64(4.1) && mixed == f64(0.1) && mixedExpr1 == f64(0.2) && mixedExpr2 == f64(0.2) && litOnly != f64(0.1) && clamped == f64(0.5) && intFloat == f64(1.0) && sumU8 == u8(250) && shU8 == u8(58) && sumI64 == 300 && hi1 == u64(18446744073709551615) && hi2 == u64(18446744073709551615) {
        return 0
    }
    return 1
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		out, errs, code := runAionc(t, dir, "run", p)
		if code != 0 {
			t.Fatalf("generics_math_width failed: code=%d out=%s err=%s", code, out, errs)
		}
	})
	// Two-package test: imported `const K = i64(200)` keeps its typed i64 status in pass 0.
	t.Run("imported_typed_i64_const", func(t *testing.T) {
		dir := t.TempDir()
		libDir := filepath.Join(dir, "lib")
		if err := os.MkdirAll(libDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		libSrc := "package lib\nconst K = i64(200)\nconst FLAG = 1 << 3\n"
		if err := os.WriteFile(filepath.Join(libDir, "lib.ao"), []byte(libSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		mainSrc := `package main
import "demo/lib"
func add[T](a T, b T) T { return a + b }
func main() i64 {
    var u100 u8 = 100
    var sumI64 i64 = add(lib.K, u100)
    var u50 u8 = 50
    var sumU8 u8 = add(lib.FLAG, u50)
    if sumI64 == 300 && sumU8 == u8(58) { return 0 }
    return 1
}
`
		mainPath := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		out, errs, code := runAionc(t, dir, "run", mainPath)
		if code != 0 {
			t.Fatalf("imported_typed_i64_const failed: code=%d out=%s err=%s", code, out, errs)
		}
	})
	// LSP index types for sqrt(i16), sqrt(2.0), sqrt(a * b), and pow(f32, f64).
	t.Run("lsp_math_width", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
func f(n i16, a f32, b f64) f64 {
    s := sqrt(n)
    l := sqrt(2.0)
    m := sqrt(a * b)
    p := pow(a, b)
    return f64(s) + f64(l) + m + p
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		ws := newLSPWorkspace(dir)
		doc := ws.OpenOrUpdateDoc(p, src, 1, true)
		if doc == nil || doc.Analysis == nil {
			t.Fatal("missing LSP analysis")
		}
		got := map[string]string{}
		for _, loc := range doc.Analysis.Locals {
			got[loc.Name] = loc.Type.Name
		}
		want := map[string]string{"s": "f32", "l": "f32", "m": "f64", "p": "f64"}
		for k, w := range want {
			if got[k] != w {
				t.Fatalf("LSP local %q type = %q, want %q (all=%v)", k, got[k], w, got)
			}
		}
	})
	// SSA call result types for sqrt(i16) -> f32 and pow(f32, f64) -> f64.
	t.Run("ssa_math_width", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
func f(n i16, a f32, b f64) f64 {
    s := sqrt(n)
    p := pow(a, b)
    return f64(s) + p
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		u, diag, err := loadUnit(p, nil)
		if err != nil || diag != nil {
			t.Fatalf("loadUnit failed: err=%v diag=%+v", err, diag)
		}
		if cdiag := checkAndLower(u.File); cdiag != nil {
			t.Fatalf("checkAndLower failed: %+v", cdiag)
		}
		mod := buildSSAModule(u.File)
		got := map[string]string{}
		for _, fn := range mod.Funcs {
			for _, blk := range fn.Blocks {
				for _, ins := range blk.Instrs {
					if ins.Op == "call" && len(ins.Args) > 0 {
						got[ins.Args[0]] = ins.Type
					}
				}
			}
		}
		if got["@sqrt"] != "f32" || got["@pow"] != "f64" {
			t.Fatalf("SSA call types = %v, want @sqrt=f32 @pow=f64", got)
		}
	})
	// GPU kernel emission (CUDA & MLIR) uses f64 constant 0.2 for mixed `2 * 0.1`.
	t.Run("kernel_mixed_int_float_f64", func(t *testing.T) {
		dir := t.TempDir()
		src := `package main
@kernel
func k(mut out []f64, xs []f64, n i64)
    requires n >= 0 && len(out) >= n && len(xs) >= n
{
    var i = 0
    for i < n {
        out[i] = xs[i] * (2 * 0.1)
        i = i + 1
    }
}
func main() i64 { return 0 }
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, sub := range []string{"emit-cuda", "emit-mlir"} {
			out, errs, code := runAionc(t, dir, sub, p)
			if code != 0 {
				t.Fatalf("%s failed: code=%d out=%s err=%s", sub, code, out, errs)
			}
			if (!strings.Contains(out, "0.2") && !strings.Contains(out, "2.0e-01 : f64")) || strings.Contains(out, "0.20000000298") || strings.Contains(out, "arith.extf") {
				t.Fatalf("%s expected f64 constant 0.2, got:\n%s", sub, out)
			}
		}
	})
	t.Run("kernel_typed_i8_const_f32", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "main.ao")
		src := `package main
const K8 i8 = -3
@kernel
func scale(mut out []f64, n i64)
    requires n >= 0 && len(out) >= n
{
    var i = 0
    for i < n {
        var x f64 = K8 * 0.1
        out[i] = x
        i = i + 1
    }
}
func main() i64 { return 0 }
`
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, sub := range []string{"emit-cuda", "emit-mlir"} {
			out, errs, code := runAionc(t, dir, sub, p)
			if code != 0 {
				t.Fatalf("%s failed: code=%d out=%s err=%s", sub, code, out, errs)
			}
			if sub == "emit-mlir" && !strings.Contains(out, "arith.extf") {
				t.Fatalf("emit-mlir expected f32->f64 extf for K8 * 0.1, got:\n%s", out)
			}
			if sub == "emit-cuda" && !strings.Contains(out, "(double)(") {
				t.Fatalf("emit-cuda expected float->double cast for K8 * 0.1, got:\n%s", out)
			}
		}
	})
}

// TestGnoForVerifyRefusesNegZero verifies emit-gno in ForVerify mode (--gnoprove)
// refuses negative-zero/underflowing float literals, float negation, and float
// arithmetic instead of letting Go constant-fold them with different semantics,
// and never emits a `--` token on `-N` in specs or integer negation.
func TestGnoForVerifyRefusesNegZero(t *testing.T) {
	t.Parallel()
	refused := []struct {
		name string
		src  string
	}{
		{"lit", "package main\nfunc f() bool ensures result == true {\n    var x f64 = -0.0\n    return f64(1.0) / x < f64(0.0)\n}\n"},
		{"untyped_const", "package main\nconst K0 = 0.0\nfunc f() bool ensures result == true {\n    var x f64 = -K0\n    return f64(1.0) / x < f64(0.0)\n}\n"},
		{"typed_const", "package main\nconst Z f64 = 0.0\nfunc f() bool ensures result == true {\n    var x f64 = -Z\n    return f64(1.0) / x < f64(0.0)\n}\n"},
		{"neg_cast_int_zero", "package main\nfunc f() bool ensures result == false {\n    var x f64 = -f64(0)\n    return f64(1.0) / x < f64(0.0)\n}\n"},
		{"const_mul_zero", "package main\nfunc f() bool ensures result == true {\n    var x f64 = -1.0 * 0.0\n    return f64(1.0) / x < f64(0.0)\n}\n"},
		{"const_mul_int_zero", "package main\nfunc f() bool ensures result == true {\n    var x f64 = -1.0 * 0\n    return f64(1.0) / x < f64(0.0)\n}\n"},
		{"f32_underflow_lit", "package main\nfunc f() bool ensures result == true {\n    var x f32 = -1e-60\n    return f32(1.0) / x < f32(0.0)\n}\n"},
		{"f32_underflow_mul", "package main\nfunc f() bool ensures result == true {\n    var x f32 = f32(-1e-30) * f32(1e-30)\n    return f32(1.0) / x < f32(0.0)\n}\n"},
		{"exact_const_add", "package main\nfunc f() bool ensures result == true {\n    var x f64 = 0.1 + 0.2\n    return x == 0.3\n}\n"},
		{"contract_neg_zero", "package main\nconst K0 = 0.0\nfunc f(x f64) bool\n    requires x == 1.0\n    ensures result == (x / -K0 > 0.0)\n{\n    return true\n}\n"},
		{"contract_exact_add", "package main\nfunc g() f64\n    ensures result == 0.1 + 0.2\n{\n    return 0.3\n}\n"},
		{"lit_lit_cmp", "package main\nfunc f() bool\n    ensures result == false\n{\n    return 3.14159265358979323846 == 3.141592653589793\n}\n"},
		{"contract_f64_eq_big_int", "package main\nfunc f(x f64) bool\n    requires x == 9007199254740992.0\n    ensures result == (x == 9007199254740993)\n{\n    return true\n}\n"},
		{"contract_int_eq_near_one_flit", "package main\nfunc f() bool\n    ensures result == (1 == 1.0000000000000000000001)\n{\n    return false\n}\n"},
	}
	for _, tc := range refused {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "main.ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, diag, err := loadUnit(p, nil)
			if err != nil || diag != nil {
				t.Fatalf("loadUnit failed: err=%v diag=%+v", err, diag)
			}
			if cdiag := checkAndLower(u.File); cdiag != nil {
				t.Fatalf("checkAndLower failed: %+v", cdiag)
			}
			_, gerr := emitGnoWithOptions(u.File, GnoEmitOptions{ForVerify: true})
			if gerr == nil || !strings.Contains(gerr.Error(), "Gno verification mode") {
				t.Fatalf("%s: expected ForVerify emit-gno refusal, got err=%v", tc.name, gerr)
			}
		})
	}
	t.Run("spec_neg_neg_int_no_decrement", func(t *testing.T) {
		dir := t.TempDir()
		src := "package main\nconst N = -1\nfunc id(x i64) i64\n    requires x == 1\n    ensures result == -N\n{\n    return x\n}\n"
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		u, diag, err := loadUnit(p, nil)
		if err != nil || diag != nil {
			t.Fatalf("loadUnit failed: err=%v diag=%+v", err, diag)
		}
		if cdiag := checkAndLower(u.File); cdiag != nil {
			t.Fatalf("checkAndLower failed: %+v", cdiag)
		}
		out, gerr := emitGnoWithOptions(u.File, GnoEmitOptions{ForVerify: true})
		if gerr != nil {
			t.Fatalf("unexpected err: %v", gerr)
		}
		if strings.Contains(out, "--") {
			t.Fatalf("emitted decrement token -- in ForVerify output:\n%s", out)
		}
	})
}

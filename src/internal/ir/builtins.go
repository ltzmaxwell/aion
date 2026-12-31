package ir

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const (
	WeakCell   = "#weak"
	WeakNew    = "#weak_new"
	WeakGet    = "#weak_get"
	InlineName = "an inline function"
	ValueName  = "a function value"
	UseCall    = "call"
	UseValue   = "value"
)

// BuiltinSig is the shape of a builtin: one word per argument and the result type.
type BuiltinSig struct {
	Args, Ret string
}

var BuiltinSigs = map[string]BuiltinSig{
	"str_cmp": {"str str", "i64"}, "str_eq": {"str str", "bool"}, "str_concat": {"str str", "str"},
	"str_slice": {"str i64 i64", "str"}, "str_find": {"str str", "i64"}, "str_byte": {"str i64", "i64"},
	"i64_to_str": {"i64", "str"}, "str_to_i64": {"str", "i64"},
	"str_to_bytes": {"str", "bytes"}, "bytes_to_str": {"bytes", "str"},
	"f32_to_bits": {"f32", "i64"}, "f32_from_bits": {"i64", "f32"}, "f64_to_bits": {"f64", "i64"},
	"f64_from_bits": {"i64", "f64"}, "f64_to_str": {"f64", "str"}, "str_to_f64": {"str", "f64"},
	"f64_is_nan": {"f64", "bool"}, "f64_is_inf": {"f64", "bool"}, "f64_nan": {"", "f64"}, "f64_inf": {"i64", "f64"},
	"print_str": {"str", "i64"}, "print_i64": {"i64", "i64"}, "print_byte": {"i64", "i64"},
	"print_f32": {"num", "i64"}, "print_f64": {"num", "i64"}, "flush_stdout": {"", "i64"},
	"wrap_add": {"i64 i64", "i64"}, "wrap_sub": {"i64 i64", "i64"}, "wrap_mul": {"i64 i64", "i64"},
	"args_len": {"", "i64"}, "args_get": {"i64", "str"}, "env_get": {"str", "str"}, "env_has": {"str", "bool"},
	"sha256_hex": {"str", "str"}, "ed25519_pubkey": {"str", "str"}, "ed25519_sign": {"str str", "str"},
	"ed25519_verify": {"str str str", "bool"}, "csprng_bytes": {"i64", "bytes"},
	"time_ms": {"", "i64"}, "sleep_ms": {"i64", "i64"},
	"sig_trap_shutdown": {"", "i64"}, "sig_shutdown_requested": {"", "bool"},
	"tcp_listen": {"i64", "i64"}, "tcp_listen_addr": {"str i64", "i64"}, "tcp_port": {"i64", "i64"}, "tcp_peer_addr": {"i64", "str"}, "tcp_accept": {"i64", "i64"},
	"tcp_read": {"i64 i64", "str"}, "tcp_write": {"i64 str", "i64"}, "tcp_close": {"i64", "i64"}, "tcp_shutdown": {"i64", "i64"},
	"tcp_connect": {"str i64", "i64"}, "tcp_connect_timeout": {"str i64 i64", "i64"}, "tcp_set_timeout": {"i64 i64", "i64"}, "tcp_accept_timeout": {"i64 i64", "i64"},
	"mutex_new": {"", "i64"}, "mutex_lock": {"i64", "i64"}, "mutex_unlock": {"i64", "i64"}, "mutex_free": {"i64", "i64"},
	"chan_new": {"i64", "i64"}, "chan_send_str": {"i64 str", "i64"}, "chan_recv_str": {"i64", "str"}, "chan_free": {"i64", "i64"},
	"thread_spawn": {"any", "i64"}, "thread_join": {"i64", "i64"},
	"file_open": {"str i64", "i64"}, "file_pread": {"i64 i64 i64", "bytes"}, "file_pwrite": {"i64 i64 bytes", "i64"},
	"file_fsync": {"i64", "i64"}, "file_size": {"i64", "i64"}, "file_close": {"i64", "i64"}, "file_exists": {"str", "bool"},
	"file_rename": {"str str", "i64"}, "file_remove": {"str", "i64"}, "file_len": {"str", "i64"},
	"file_read_text": {"str", "str"}, "file_append_line": {"str str", "i64"},
	"file_read_bytes": {"str i64 i64", "Slice:i64"}, "dir_mkdir_all": {"str", "i64"}, "dir_list": {"str", "Slice:str"},
	"make_slice_u8": {"i64", "bytes"}, "make_slice_i64": {"i64", "Slice:i64"}, "make_slice_f32": {"i64", "Slice:f32"}, "make_slice_str": {"i64", "Slice:str"},
	"make_map_str_i64": {"", "Map:str:i64"}, "make_map_str_str": {"", "Map:str:str"},
	"is_nil": {"any", "bool"}, "len": {"any", "i64"}, "map_has": {"any any", "bool"}, "map_set": {"any any any", "i64"}, "map_del": {"any any", "i64"},
	"map_get": {"any any", ""}, "map_keys": {"any", ""}, "push": {"any any", "i64"}, "append": {"any any", ""}, "new": {"any", ""},
	WeakNew: {"any", WeakCell}, WeakGet: {"any any", ""},
	"idmap_new": {"", "IdMap"}, "idmap_put": {"any any i64", "i64"}, "idmap_get": {"any any", ""}, "idmap_len": {"any", "i64"},
	"chan_send": {"any any", "i64"}, "chan_try_send": {"any any", "i64"}, "chan_recv": {"any", ""}, "chan_try_recv": {"any", ""},
	"chan_recv_timeout": {"any i64", ""}, "chan_len": {"any", "i64"}, "chan_close": {"any", "i64"},
	"mutex_get": {"any", ""}, "mutex_set": {"any any", "i64"},
	"sqrt": {"num", ""}, "rsqrt": {"num", ""}, "exp": {"num", ""}, "log": {"num", ""}, "cos": {"num", ""}, "sin": {"num", ""}, "pow": {"num num", ""},
	"f32": {"num", "f32"}, "f64": {"num", "f64"}, "i8": {"num", "i8"}, "i16": {"num", "i16"}, "i32": {"num", "i32"}, "i64": {"num", "i64"},
	"u8": {"num", "u8"}, "u16": {"num", "u16"}, "u32": {"num", "u32"}, "u64": {"num", "u64"},
	"old": {"any", ""}, "declassify": {"any", ""},
}

type BuiltinKind int

const (
	BuiltinOpaque  BuiltinKind = iota // I/O, locks, threads, or unknown
	BuiltinPure                       // only reads its arguments; may trap
	BuiltinMutates                    // pure apart from changing its first argument
)

func BuiltinEffect(callee string) BuiltinKind {
	if isSimdStoreBuiltin(callee) {
		return BuiltinMutates
	}
	if isSimdBuiltin(callee) {
		return BuiltinPure
	}
	switch callee {
	case "push", "map_set", "map_del", "idmap_put":
		return BuiltinMutates
	case "new", "is_nil", "str_cmp", "rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow",
		"f32", "f64", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64",
		"f32_to_bits", "f32_from_bits", "f64_to_bits", "f64_from_bits",
		"f64_to_str", "str_to_f64", "f64_is_nan", "f64_is_inf", "f64_nan", "f64_inf",
		"str_eq", "str_concat", "str_slice", "str_find", "str_byte",
		"i64_to_str", "str_to_i64", "str_to_bytes", "bytes_to_str", "len", "cap",
		"sha256_hex", "ed25519_pubkey", "ed25519_sign", "ed25519_verify",
		"make_map_str_i64", "make_map_str_str", "map_get", "map_has", "map_keys",
		"idmap_new", "idmap_get", "idmap_len",
		"wrap_add", "wrap_sub", "wrap_mul", "append", "declassify", "old", "assert",
		"proof_assert", "unfold", "fold", "ite", "unchanged", "has", "owns", "reads",
		"ownsAll", "readsAll", "view", WeakNew, WeakGet, sliceLit, arrayLit, zeroBuiltin:
		return BuiltinPure
	}
	for _, p := range []string{"make_slice_", "make_map:", "make_chan:", "make_mutex:"} {
		if strings.HasPrefix(callee, p) {
			return BuiltinPure
		}
	}
	return BuiltinOpaque
}

var cBuiltins = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(`new is_nil str_cmp rsqrt sqrt exp log cos sin pow
		f32 f64 i8 i16 i32 i64 u8 u16 u32 u64 f32_to_bits f32_from_bits f64_to_bits f64_from_bits
		f64_to_str str_to_f64 f64_is_nan f64_is_inf f64_nan f64_inf print_f64 args_len args_get
		str_eq str_concat str_slice str_find str_byte i64_to_str str_to_i64 str_to_bytes bytes_to_str
		len sha256_hex ed25519_pubkey ed25519_sign ed25519_verify make_map_str_i64 make_map_str_str
		map_set map_get map_has map_del map_keys idmap_new idmap_put idmap_get idmap_len flush_stdout tcp_listen tcp_listen_addr tcp_port tcp_peer_addr tcp_accept tcp_read
		tcp_write tcp_close tcp_shutdown tcp_connect tcp_connect_timeout tcp_set_timeout tcp_accept_timeout proof_assert unfold fold
		declassify old time_ms sleep_ms mutex_new mutex_lock mutex_unlock mutex_free chan_new
		chan_send_str chan_recv_str chan_send chan_try_send chan_recv chan_try_recv chan_recv_timeout
		chan_len chan_select mutex_get mutex_set chan_close chan_free thread_spawn thread_join
		file_open file_pread file_pwrite file_fsync file_size file_close file_exists file_rename
		file_remove dir_mkdir_all env_get env_has sig_trap_shutdown sig_shutdown_requested csprng_bytes
		dir_list file_read_text file_append_line push append wrap_add wrap_sub wrap_mul assert
		print_str print_i64 print_f32 print_byte file_len file_read_bytes ite unchanged has owns reads
		ownsAll readsAll slice_u8 slice_i64 slice_f32 slice_str`) {
		m[n] = true
	}
	m[WeakNew], m[WeakGet], m[sliceLit], m[arrayLit], m[zeroBuiltin] = true, true, true, true, true
	return m
}()

func IsCBuiltin(name string) bool {
	if cBuiltins[name] || isSimdBuiltin(name) {
		return true
	}
	for _, pre := range []string{"make_slice_", "make_map:", "make_chan:", "make_mutex:"} {
		if strings.HasPrefix(name, pre) {
			return true
		}
	}
	return false
}

func IsBuiltinName(name string) bool {
	_, sig := BuiltinSigs[name]
	return sig || IsCBuiltin(name) || isNumType(name) || name == "cap" || name == "view"
}

func ClaimOf(e Expr) string { return sourceNames(formatExprShort(e)) }

func FormatHiddenPromise(h HiddenPromise) string {
	s := fmt.Sprintf("%s (line %d) ", sourceNames(h.Fn), h.Line)
	switch {
	case h.Use == UseCall:
		s += fmt.Sprintf("calls %s, which requires %s", sourceNames(h.Callee), h.Claim)
	case h.Kind == "ensures":
		s += fmt.Sprintf("uses %s under a type that ensures %s", sourceNames(h.Callee), h.Claim)
	default:
		s += fmt.Sprintf("uses %s as a value, which requires %s", sourceNames(h.Callee), h.Claim)
	}
	if h.Tested {
		return s + " (tested at run time)"
	}
	return s + " (not tested)"
}

func LitSig(fl *FnLitExpr) *FnDecl {
	return &FnDecl{Params: fl.Params, RetType: fl.RetType, Contracts: fl.Contracts}
}

func TypeParams(ty TypeRef) (out []Param) {
	for i, t := range ty.FnParams {
		prm := Param{Type: t}
		if i < len(ty.FnParamNames) {
			prm.Name = ty.FnParamNames[i]
		}
		out = append(out, prm)
	}
	return out
}

func TypeSig(ty TypeRef) *FnDecl {
	fn := &FnDecl{Params: TypeParams(ty), Contracts: ty.FnContracts}
	if ty.FnRet != nil {
		fn.RetType = *ty.FnRet
	}
	return fn
}

func DiagAt(file string, sp Span, code, msg string) *Diagnostic {
	return &Diagnostic{ErrorCode: code, File: file, Span: sp, Message: msg}
}

func SanitizeCIdent(s string) string {
	r := strings.NewReplacer(":", "_", "-", "_", ">", "_", ",", "__", ".", "__", "(", "L_", ")", "_R")
	return r.Replace(s)
}

func FnSigKey(paramTys []string, retTy string) string {
	ps := make([]string, len(paramTys))
	for i, p := range paramTys {
		if strings.Contains(p, "->") {
			p = "(" + p + ")"
		}
		ps[i] = p
	}
	return "fn:" + strings.Join(ps, ",") + "->" + retTy
}

func ParseFnSig(ty string) ([]string, string) {
	body := strings.TrimPrefix(ty, "fn:")
	var ps []string
	depth, start := 0, 0
	add := func(end int) {
		p := body[start:end]
		if strings.HasPrefix(p, "(") {
			p = p[1 : len(p)-1]
		}
		ps = append(ps, p)
	}
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				add(i)
				start = i + 1
			}
		case '-':
			if depth == 0 {
				if i > 0 {
					add(i)
				}
				return ps, body[i+2:]
			}
		}
	}
	return nil, "i64"
}

func LossyDType(t TypeRef) bool {
	switch t.Name {
	case "Slice", "Array", "Map", "Chan", "Mutex":
	default:
		return false
	}
	if len(t.Inner) == 0 || t.Inner[len(t.Inner)-1] == nil {
		return false
	}
	in := *t.Inner[len(t.Inner)-1]
	if in.Name == "Func" || LossyDType(in) {
		return true
	}
	return t.Name == "Map" && (in.Name == "Map" || in.Name == "Chan" || in.Name == "Mutex")
}

func ValTy(t TypeRef) string {
	if t.Name == "" {
		return "i64"
	}
	return t.Name
}

func CStrLit(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '"' || c == '\\' || c == '?' && i > 0 && s[i-1] == '?':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func ArrayValTyParts(ty string) (n int64, elemValTy string, ok bool) {
	rest, found := strings.CutPrefix(ty, "arr:")
	if !found {
		return 0, "", false
	}
	lenPart, elemValTy, has := strings.Cut(rest, ":")
	if !has || lenPart == "" || elemValTy == "" {
		return 0, "", false
	}
	v, err := strconv.ParseInt(lenPart, 10, 64)
	if err != nil || v < 0 {
		return 0, "", false
	}
	return v, elemValTy, true
}

func ArrCType(ty string) string {
	n, elem, ok := ArrayValTyParts(ty)
	if !ok {
		return "AionArr_" + SanitizeCIdent(strings.TrimPrefix(ty, "arr:"))
	}
	return fmt.Sprintf("AionArr_%d_%s", n, SanitizeCIdent(elem))
}

func HoldsFunc(t TypeRef) bool {
	for _, in := range t.Inner {
		if in != nil && (in.Name == "Func" || HoldsFunc(*in)) {
			return true
		}
	}
	return false
}

func FormatParamType(t TypeRef) string {
	if t.Scoped {
		return "scoped " + FormatTypeRefShort(t)
	}
	return FormatTypeRefShort(t)
}

func FormatTypeRefShort(t TypeRef) string {
	if t.Name == "" {
		return "void"
	}
	if t.Name == "Func" && t.DType != "?" {
		var ps []string
		for _, p := range t.FnParams {
			ps = append(ps, FormatParamType(p))
		}
		out := "func(" + strings.Join(ps, ", ") + ")"
		if t.FnRet != nil && !isVoid(*t.FnRet) {
			out += " " + FormatTypeRefShort(*t.FnRet)
		}
		return out
	}
	if t.Name == "Array" {
		return formatArrayTypeRef(t, FormatTypeRefShort)
	}
	if HoldsFunc(t) {
		var in []string
		for _, x := range t.Inner {
			in = append(in, FormatTypeRefShort(*x))
		}
		if t.Name == "Slice" {
			return "[]" + in[0]
		}
		return t.Name + "[" + strings.Join(in, ", ") + "]"
	}
	if t.DType != "" {
		of := func(key string) string { return FormatTypeRefShort(parseContainerElemKey(key, t.Span)) }
		switch t.Name {
		case "Slice":
			return "[]" + of(t.DType)
		case "Map":
			key, val, _ := strings.Cut(t.DType, ":")
			return "Map[" + key + ", " + of(val) + "]"
		default:
			return t.Name + "[" + of(t.DType) + "]"
		}
	}
	return t.Name
}

func TypeSourceSpell(ty TypeRef) string {
	switch ty.Name {
	case "Slice":
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return "[]" + TypeSourceSpell(*ty.Inner[0])
		}
		if ty.DType != "" {
			return "[]" + TypeSourceSpell(parseContainerElemKey(ty.DType, ty.Span))
		}
		return "[]u8"
	case "Map":
		return FormatTypeRefShort(ty)
	case "Ref":
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return "Ref[" + TypeSourceSpell(*ty.Inner[0]) + "]"
		}
		return "Ref[" + ty.DType + "]"
	case "Option":
		if len(ty.TypeArgs) == 1 {
			return "Option[" + TypeSourceSpell(ty.TypeArgs[0]) + "]"
		}
	case "Result":
		if len(ty.TypeArgs) == 2 {
			return "Result[" + TypeSourceSpell(ty.TypeArgs[0]) + ", " + TypeSourceSpell(ty.TypeArgs[1]) + "]"
		}
	}
	if len(ty.TypeArgs) > 0 {
		args := make([]string, len(ty.TypeArgs))
		for i, a := range ty.TypeArgs {
			args[i] = TypeSourceSpell(a)
		}
		return ty.Name + "[" + strings.Join(args, ", ") + "]"
	}
	return ty.Name
}

func NotGenericText(name string, targs []TypeRef) string {
	written := make([]string, len(targs))
	for i, ta := range targs {
		written[i] = strings.TrimPrefix(TypeSourceSpell(ta), "#const:")
	}
	return fmt.Sprintf("%q is not generic; remove `[%s]` after it", sourceNames(name), strings.Join(written, ", "))
}

var (
	BigMinI8  = big.NewInt(-128)
	BigMaxI8  = big.NewInt(127)
	BigMinI16 = big.NewInt(-32768)
	BigMaxI16 = big.NewInt(32767)
	BigMinI32 = big.NewInt(-2147483648)
	BigMaxI32 = big.NewInt(2147483647)
	BigMinI64 = big.NewInt(math.MinInt64)
	BigMaxI64 = big.NewInt(math.MaxInt64)
	BigZero   = big.NewInt(0)
	BigMaxU8  = big.NewInt(255)
	BigMaxU16 = big.NewInt(65535)
	BigMaxU32 = big.NewInt(4294967295)
	BigMaxU64 = new(big.Int).SetUint64(math.MaxUint64)
)

func IntTypeBigBounds(ty string) (lo, hi *big.Int, unsigned bool, ok bool) {
	switch ty {
	case "i8":
		return BigMinI8, BigMaxI8, false, true
	case "i16":
		return BigMinI16, BigMaxI16, false, true
	case "i32":
		return BigMinI32, BigMaxI32, false, true
	case "i64":
		return BigMinI64, BigMaxI64, false, true
	case "u8":
		return BigZero, BigMaxU8, true, true
	case "u16":
		return BigZero, BigMaxU16, true, true
	case "u32":
		return BigZero, BigMaxU32, true, true
	case "u64":
		return BigZero, BigMaxU64, true, true
	}
	return nil, nil, false, false
}

func IsWideningIntCast(srcTy, dstTy string) bool {
	if srcTy == "" || dstTy == "" {
		return false
	}
	slo, shi, _, okS := IntTypeBigBounds(srcTy)
	dlo, dhi, _, okD := IntTypeBigBounds(dstTy)
	if !okS || !okD {
		return false
	}
	return slo.Cmp(dlo) >= 0 && shi.Cmp(dhi) <= 0
}

func IsFloatTy(ty string) bool { return ty == "f32" || ty == "f64" }
func IsNumTy(ty string) bool   { return isIntType(ty) || IsFloatTy(ty) }

func F64Holds(e Expr, ty string) bool {
	if lit, ok := e.(*IntLitExpr); ok {
		n := big.NewInt(lit.Val)
		if lit.Unsigned {
			n.SetUint64(lit.UVal)
		}
		return floatHolds(n, "f64")
	}
	return intBits(ty) <= 32
}

func FlipCmp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	}
	return op
}

func RuntimeDecls(stmts []Stmt) map[string]bool {
	out := map[string]bool{}
	var walk func([]Stmt)
	walk = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				if !s.Ghost {
					out[s.Name] = true
				}
			case *MultiVarDeclStmt:
				for _, n := range s.Names {
					out[n] = true
				}
			case *IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *WhileStmt:
				walk(s.Body)
			case *RegionStmt:
				walk(s.Body)
			case *WithStmt:
				out[s.Name] = true
				walk(s.Body)
			case *MatchStmt:
				for _, arm := range s.Arms {
					if arm.Binding != "" {
						out[arm.Binding] = true
					}
					walk(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					walk(sc.Body)
				}
			}
		}
	}
	walk(stmts)
	return out
}

func ForEachExpr(stmts []Stmt, f func(Expr)) {
	var expr func(Expr)
	expr = func(e Expr) {
		switch x := e.(type) {
		case nil:
			return
		case *BinaryExpr:
			expr(x.Left)
			expr(x.Right)
		case *UnaryExpr:
			expr(x.X)
		case *IndexExpr:
			if x.BaseExpr != nil {
				expr(x.BaseExpr)
			}
			expr(x.Index)
			for _, r := range x.Rest {
				expr(r)
			}
		case *FieldExpr:
			expr(x.X)
		case *SliceExpr:
			expr(x.Lo)
			expr(x.Hi)
		case *StructLitExpr:
			for _, fl := range x.Fields {
				expr(fl.Value)
			}
		case *CallExpr:
			for _, a := range x.Args {
				expr(a.Expr)
			}
		case *FnLitExpr:
			ForEachExpr(x.Body, f)
		}
		f(e)
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			expr(s.Init)
		case *AssignStmt:
			expr(s.Value)
		case *FieldAssignStmt:
			expr(s.Value)
		case *IndexAssignStmt:
			expr(s.Index)
			for _, r := range s.Rest {
				expr(r)
			}
			expr(s.Value)
		case *ExprStmt:
			expr(s.Expr)
		case *MultiVarDeclStmt:
			expr(s.Init)
		case *MultiAssignStmt:
			expr(s.Init)
		case *ReturnStmt:
			expr(s.Value)
			for _, v := range s.Values {
				expr(v)
			}
		case *DeferStmt:
			ForEachExpr([]Stmt{s.Stmt}, f)
		case *IfStmt:
			expr(s.Cond)
			ForEachExpr(s.Then, f)
			ForEachExpr(s.Else, f)
		case *WhileStmt:
			expr(s.Cond)
			ForEachExpr(s.Body, f)
		case *RegionStmt:
			ForEachExpr(s.Body, f)
		case *WithStmt:
			expr(s.Target)
			ForEachExpr(s.Body, f)
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				ForEachExpr(arm.Body, f)
			}
		case *SwitchStmt:
			expr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				ForEachExpr(sc.Body, f)
			}
		}
	}
}

// Package-internal shorthand aliases for moved files in package ir.
type (
	elisionState = ElisionState
	invKey       = InvKey
	ruleKey      = RuleKey
	builtinSig   = BuiltinSig
	builtinKind  = BuiltinKind
)

const (
	elisionUnseen      = ElisionUnseen
	elisionProven      = ElisionProven
	elisionUnconfirmed = ElisionUnconfirmed
	elisionUnsafe      = ElisionUnsafe
	builtinOpaque      = BuiltinOpaque
	builtinPure        = BuiltinPure
	builtinMutates     = BuiltinMutates
	weakCell           = WeakCell
)

var builtinSigs = BuiltinSigs

func builtinEffect(callee string) builtinKind { return BuiltinEffect(callee) }
func diagAt(file string, sp Span, code, msg string) *Diagnostic {
	return DiagAt(file, sp, code, msg)
}
func cStrLit(s string) string                            { return CStrLit(s) }
func valTy(t TypeRef) string                             { return ValTy(t) }
func fnSigKey(paramTys []string, retTy string) string    { return FnSigKey(paramTys, retTy) }
func lossyDType(t TypeRef) bool                          { return LossyDType(t) }
func arrCType(ty string) string                          { return ArrCType(ty) }
func arrayValTyParts(ty string) (int64, string, bool)    { return ArrayValTyParts(ty) }
func isWideningIntCast(srcTy, dstTy string) bool         { return IsWideningIntCast(srcTy, dstTy) }
func runtimeDecls(stmts []Stmt) map[string]bool          { return RuntimeDecls(stmts) }
func formatTypeRefShort(t TypeRef) string                { return FormatTypeRefShort(t) }
func notGenericText(name string, targs []TypeRef) string { return NotGenericText(name, targs) }

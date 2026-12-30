package main

import (
	"fmt"
	"math"
	"math/big"
	"strings"
)

// checkCallbackWrites refuses a call that holds a variable as `mut` and can also run a
// closure that writes the same variable.
func (c *Checker) checkCallbackWrites(caps []CaptureInfo, held []borrowedPlace, sp Span) *Diagnostic {
	if c.lenient {
		return nil
	}
	for _, ci := range caps {
		for _, h := range held {
			if ci.ByRef && h.root == ci.Name {
				return &Diagnostic{ErrorCode: "E102_MUT_ALIAS", File: c.file, Span: sp,
					Message:       fmt.Sprintf("%q is passed as `mut` while a closure in the same call also writes it", ci.Name),
					SuggestedEdit: fmt.Sprintf("let the closure write another variable, or pass %q to it as a parameter", ci.Name)}
			}
		}
	}
	return nil
}

// checkMutArg requires a place of exactly the parameter's type: the callee writes through
// its address, and a write into a converted copy would be lost.
func (c *Checker) checkMutArg(arg CallArg, got TypeRef, p Param, isRecv bool) *Diagnostic {
	if c.lenient {
		return nil
	}
	_, _, isPlace := checkerPlacePath(arg.Expr)
	if ix, ok := arg.Expr.(*IndexExpr); ok {
		base := c.exprTypes[ix.BaseExpr]
		if vi := c.vars[ix.Base]; ix.BaseExpr == nil && vi != nil {
			base = vi.ty
		}
		isPlace = isPlace && base.Name != "str" // the bytes of a str cannot be written
	}
	if !isPlace {
		return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: arg.Span,
			Message:       fmt.Sprintf("`mut` parameter %q needs a variable, field or element, not a temporary value", p.Name),
			SuggestedEdit: "store the value in a `var` first and pass that"}
	}
	if typeRefExactEqual(got, p.Type) || got.Name == "Func" && p.Type.Name == "Func" && funcSigMatches(got, p.Type) && funcSigMatches(p.Type, got) ||
		isRecv && got.Name == "Ref" && got.DType == p.Type.Name {
		return nil
	}
	d := c.typeErr(arg.Span, "`mut` parameter %q is %s, so the argument must be too, not %s", p.Name, formatTypeRefShort(p.Type), formatTypeRefShort(got))
	d.SuggestedEdit = fmt.Sprintf("copy the value into a `var` of type %s, pass that, then copy it back", formatTypeRefShort(p.Type))
	return d
}

// checkMutWanted refuses `mut x` for a parameter that is not `mut`: the call could not change x.
func (c *Checker) checkMutWanted(callee string, arg CallArg, i int, params []Param, declared bool) *Diagnostic {
	name := ""
	vi := c.vars[callee]
	switch {
	case c.lenient:
		return nil
	case vi != nil && vi.ty.Name == "Func":
	case declared:
		if i >= len(params) || params[i].Mode == ModeMut {
			return nil
		}
		name = fmt.Sprintf(" %q", params[i].Name)
	case !isBuiltinName(callee) || i == 0 && (callee == "idmap_put" || builtinEffect(callee) == builtinMutates):
		return nil
	}
	d := c.typeErr(arg.Span, "%s takes parameter%s by value and cannot change the variable, so `mut` is wrong here", callee, name)
	d.SuggestedEdit = "leave out `mut`, or make the parameter `mut`"
	return d
}

// mutBoundary: a `mut` param of another package's fn needs an explicit
// `mut v` arg, and v must be mutable here (a `var` or our own `mut` param).
func (c *Checker) mutBoundary(fn *FnDecl, args []CallArg) *Diagnostic {
	if c.cur == nil || fn.Pkg == c.cur.Pkg {
		return nil
	}
	for i, prm := range fn.Params {
		if prm.Mode != ModeMut || i >= len(args) {
			continue
		}
		a := args[i]
		if a.Mode != ModeMut {
			return &Diagnostic{ErrorCode: "E104_MUT_BOUNDARY", File: c.file, Span: a.Span,
				Message:       fmt.Sprintf("%s mutates parameter %q across a package boundary; the call must say `mut`", fn.Name, prm.Name),
				SuggestedEdit: "pass the argument as `mut <var>`"}
		}
		var vi *varInfo
		if id := rootIdent(a.Expr); id != nil {
			vi = c.vars[id.Name]
		}
		if vi == nil || !vi.mutable {
			return &Diagnostic{ErrorCode: "E104_MUT_BOUNDARY", File: c.file, Span: a.Span,
				Message:       fmt.Sprintf("only a `var` or `mut` binding can be lent as `mut` to %s", fn.Name),
				SuggestedEdit: "copy the value into a `var` and pass `mut` of that"}
		}
	}
	return nil
}

// checkerPlacePath decomposes an addressable place expression (`x`, `b.items`,
// `xs[0].name`, etc.) into its root variable name and projection segments.
// Index expressions map to a wildcard segment "[]" so two indices into the same
// container are conservatively treated as potentially overlapping.
func checkerPlacePath(e Expr) (string, []string, bool) {
	switch x := e.(type) {
	case *IdentExpr:
		return x.Name, nil, true
	case *FieldExpr:
		root, segs, ok := checkerPlacePath(x.X)
		if !ok {
			return "", nil, false
		}
		return root, append(segs, "."+x.Field), true
	case *IndexExpr:
		if x.BaseExpr != nil {
			root, segs, ok := checkerPlacePath(x.BaseExpr)
			if !ok {
				return "", nil, false
			}
			return root, append(segs, "[]"), true
		}
		if x.Base != "" {
			return x.Base, []string{"[]"}, true
		}
		return "", nil, false
	default:
		return "", nil, false
	}
}

// checkerPlacesOverlap reports whether two place paths may refer to overlapping
// storage (identical path, one is a prefix of the other, or both index into the
// same container). Disjoint struct fields (e.g. `b.x` and `b.y`) do not overlap.
func checkerPlacesOverlap(r1 string, s1 []string, r2 string, s2 []string) bool {
	if r1 != r2 {
		return false
	}
	n := len(s1)
	if len(s2) < n {
		n = len(s2)
	}
	for i := 0; i < n; i++ {
		if s1[i] == "[]" || s2[i] == "[]" {
			continue
		}
		if s1[i] != s2[i] {
			return false
		}
	}
	return true
}

func formatPlacePath(root string, segs []string) string {
	var b strings.Builder
	b.WriteString(root)
	for _, s := range segs {
		b.WriteString(s)
	}
	return b.String()
}

// typeIsNonSend reports whether a value of type ty cannot safely cross thread
// boundaries (Ref[T], interfaces that may wrap Ref[T], non-Send/scoped closures,
// or containers/structs/enums transitively containing any of the above).
func (c *Checker) typeIsNonSend(ty TypeRef, seen map[string]bool) (bool, string) {
	if ty.Scoped || ty.NonSend {
		return true, "closure capturing non-thread-safe state"
	}
	if ty.Name == "Rand" { // every call updates its state without a lock
		return true, "Rand"
	}
	if ty.Name == "Ref" {
		if ty.DType != "" {
			return true, "Ref[" + ty.DType + "]"
		}
		return true, "Ref"
	}
	if ty.Name == "IdMap" {
		return true, "IdMap (holds Ref keys)"
	}
	if ty.Name == "Slice" && ty.DType != "" {
		return c.typeIsNonSend(c.elemTypeFromKey(ty.DType, ty.Span), seen)
	}
	if ty.Name == "Array" {
		return c.typeIsNonSend(c.elemType(ty, ty.Span), seen)
	}
	if ty.Name == "Map" && ty.DType != "" {
		return c.typeIsNonSend(c.mapValType(ty.DType, ty.Span), seen)
	}
	if id, isIface := c.ifaces[ty.Name]; isIface {
		if id.IsSend {
			return false, ""
		}
		return true, "interface " + ty.Name
	}
	if sd, ok := c.structs[ty.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["S:"+sd.Name] {
			return false, ""
		}
		seen["S:"+sd.Name] = true
		if sd.WeakOf != nil {
			return true, "Weak[" + sd.WeakOf.Name + "]"
		}
		for _, fld := range sd.Fields {
			if ns, why := c.typeIsNonSend(fld.Type, seen); ns {
				return true, fmt.Sprintf("%s.%s (%s)", sd.Name, fld.Name, why)
			}
		}
	}
	if ed, ok := c.enums[ty.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+ed.Name] {
			return false, ""
		}
		seen["E:"+ed.Name] = true
		for _, v := range ed.Variants {
			if v.HasType {
				if ns, why := c.typeIsNonSend(v.Type, seen); ns {
					return true, fmt.Sprintf("%s.%s (%s)", ed.Name, v.Name, why)
				}
			}
		}
	}
	return false, ""
}

func (c *Checker) exprIsKnownSendFn(e Expr, ty TypeRef) bool {
	if ty.Scoped || ty.NonSend {
		return false
	}
	switch x := e.(type) {
	case *FnLitExpr:
		return true
	case *IdentExpr:
		if vi, ok := c.vars[x.Name]; ok {
			return vi.isKnownSendFn && !vi.nonSend && len(vi.capturedByRef) == 0
		}
		if _, isFn := c.funcs[x.Name]; isFn {
			return true
		}
	}
	return false
}

func (c *Checker) checkSendType(ty TypeRef, sp Span, where string) *Diagnostic {
	if ns, why := c.typeIsNonSend(ty, nil); ns {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("cannot share non-thread-safe type %s via %s (Ref[T] is single-thread shared mutable state)", why, where),
			SuggestedEdit: "store owned values directly inside `Mutex[T]` or send value copies over `Chan[T]` instead of sharing `Ref[T]` across threads",
		}
	}
	return nil
}

func (c *Checker) checkThreadSpawnArg(arg CallArg, aty TypeRef, where string) *Diagnostic {
	if fl, ok := arg.Expr.(*FnLitExpr); ok {
		for _, capInfo := range fl.Captures {
			if capInfo.ByRef {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s closure cannot capture mutable stack variable %q by reference across threads", where, capInfo.Name),
					SuggestedEdit: fmt.Sprintf("wrap shared mutable state in `Mutex[T]` or pass messages through `Chan[T]` instead of mutating %q directly", capInfo.Name),
				}
			}
			if ns, why := c.typeIsNonSend(capInfo.Ty, nil); ns {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s closure cannot capture non-thread-safe variable %q (%s) across threads", where, capInfo.Name, why),
					SuggestedEdit: fmt.Sprintf("wrap shared state in `Mutex[T]` or pass values through `Chan[T]` instead of sharing %q across threads", capInfo.Name),
				}
			}
			if outerVi, ok2 := c.vars[capInfo.Name]; ok2 && outerVi.nonSend {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s closure cannot capture non-thread-safe binding %q across threads", where, capInfo.Name),
					SuggestedEdit: "use `Mutex[T]` or `Chan[T]` for cross-thread sharing",
				}
			}
		}
	}
	if err := c.checkNotScopedEscape(aty, arg.Span, where); err != nil {
		return err
	}
	if aty.NonSend {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          arg.Span,
			Message:       fmt.Sprintf("%s cannot spawn closure capturing non-thread-safe state (such as Ref[T])", where),
			SuggestedEdit: "use `Mutex[T]` or `Chan[T]` instead of sharing `Ref[T]` across threads",
		}
	}
	if id, ok := arg.Expr.(*IdentExpr); ok {
		if vi, exists := c.vars[id.Name]; exists {
			if len(vi.capturedByRef) > 0 || vi.nonSend {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s cannot spawn closure %q capturing non-thread-safe state across threads", where, id.Name),
					SuggestedEdit: "use `Mutex[T]` or `Chan[T]` instead of sharing mutable references or `Ref[T]` across threads",
				}
			}
		}
	}
	return nil
}

// checkRecursiveValueTypes rejects direct value-type cycles in structs/enums
// (e.g. `type A struct { a A }`) that have infinite size and would overflow the
// compiler stack during C layout/zero-init generation.
func (c *Checker) checkRecursiveValueTypes(f *File) *Diagnostic {
	state := map[string]int{} // 0=unvisited, 1=visiting, 2=done
	var dfs func(key string, sp Span, displayName string) *Diagnostic
	unwrapArray := func(t TypeRef) TypeRef {
		for t.Name == "Array" {
			if len(t.Inner) == 1 && t.Inner[0] != nil {
				t = *t.Inner[0]
			} else if _, ek, ok := arrayDTypeParts(t.DType); ok {
				t = parseContainerElemKey(ek, t.Span)
			} else {
				break
			}
		}
		return t
	}
	dfs = func(key string, sp Span, displayName string) *Diagnostic {
		if state[key] == 2 {
			return nil
		}
		if state[key] == 1 {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("recursive value type %q has infinite size", displayName),
				SuggestedEdit: fmt.Sprintf("wrap the recursive field in `Ref[%s]` or `[]%s` for heap indirection", displayName, displayName),
			}
		}
		state[key] = 1
		if strings.HasPrefix(key, "S:") {
			sn := strings.TrimPrefix(key, "S:")
			if sd, ok := c.structs[sn]; ok {
				for _, fld := range sd.Fields {
					fn := unwrapArray(fld.Type).Name
					if _, isS := c.structs[fn]; isS {
						if err := dfs("S:"+fn, fld.Span, fn); err != nil {
							return err
						}
					} else if _, isE := c.enums[fn]; isE {
						if err := dfs("E:"+fn, fld.Span, fn); err != nil {
							return err
						}
					}
				}
			}
		} else if strings.HasPrefix(key, "E:") {
			en := strings.TrimPrefix(key, "E:")
			if ed, ok := c.enums[en]; ok {
				for _, v := range ed.Variants {
					if !v.HasType {
						continue
					}
					vn := unwrapArray(v.Type).Name
					if _, isS := c.structs[vn]; isS {
						if err := dfs("S:"+vn, v.Span, vn); err != nil {
							return err
						}
					} else if _, isE := c.enums[vn]; isE {
						if err := dfs("E:"+vn, v.Span, vn); err != nil {
							return err
						}
					}
				}
			}
		}
		state[key] = 2
		return nil
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		if err := dfs("S:"+sd.Name, sd.Span, sd.Name); err != nil {
			return err
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		if err := dfs("E:"+ed.Name, ed.Span, ed.Name); err != nil {
			return err
		}
	}
	return nil
}

// builtinSig is the shape of a builtin: one word per argument and the result type.
// Words: a type name, "bytes" ([]u8), "num" (any number), "any" (checked where it is used).
type builtinSig struct{ args, ret string }

var builtinSigs = map[string]builtinSig{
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
	weakNew: {"any", weakCell}, weakGet: {"any any", ""},
	"idmap_new": {"", "IdMap"}, "idmap_put": {"any any i64", "i64"}, "idmap_get": {"any any", ""}, "idmap_len": {"any", "i64"},
	"chan_send": {"any any", "i64"}, "chan_try_send": {"any any", "i64"}, "chan_recv": {"any", ""}, "chan_try_recv": {"any", ""},
	"chan_recv_timeout": {"any i64", ""}, "chan_len": {"any", "i64"}, "chan_close": {"any", "i64"},
	"mutex_get": {"any", ""}, "mutex_set": {"any any", "i64"},
	"sqrt": {"num", ""}, "rsqrt": {"num", ""}, "exp": {"num", ""}, "log": {"num", ""}, "cos": {"num", ""}, "sin": {"num", ""}, "pow": {"num num", ""},
	"f32": {"num", "f32"}, "f64": {"num", "f64"}, "i8": {"num", "i8"}, "i16": {"num", "i16"}, "i32": {"num", "i32"}, "i64": {"num", "i64"},
	"u8": {"num", "u8"}, "u16": {"num", "u16"}, "u32": {"num", "u32"}, "u64": {"num", "u64"},
	"old": {"any", ""}, "declassify": {"any", ""},
}

func builtinType(word string) TypeRef {
	if word == "bytes" {
		return TypeRef{Name: "Slice", DType: "u8"}
	}
	if i := strings.IndexByte(word, ':'); i > 0 {
		return TypeRef{Name: word[:i], DType: word[i+1:]}
	}
	return TypeRef{Name: word}
}

// span is an inclusive range of integers.
type span struct{ lo, hi *big.Int }

func typeRange(name string) span {
	one := big.NewInt(1)
	if name[0] == 'u' {
		return span{new(big.Int), new(big.Int).Sub(new(big.Int).Lsh(one, intBits(name)), one)}
	}
	lim := new(big.Int).Lsh(one, intBits(name)-1)
	return span{new(big.Int).Neg(lim), new(big.Int).Sub(lim, one)}
}

func (r span) within(o span) bool { return r.lo.Cmp(o.lo) >= 0 && r.hi.Cmp(o.hi) <= 0 }

// numberLoss explains why a got value may not survive in a want place, "" when it always does.
// e may be nil when the expression is not known.
func (c *Checker) numberLoss(e Expr, got, want string) string {
	if want == "f32" && isFloatLit(e) {
		if fl, ok := e.(*FloatLitExpr); ok {
			if f32, parsed := parseFloat32Text(fl.Text); parsed {
				if !math.IsInf(fl.Val, 0) && math.IsInf(float64(f32), 0) {
					return fmt.Sprintf("%s is too large for f32", floatText(fl.Val))
				}
				return ""
			}
		}
		if v := floatLiteral(e); !math.IsInf(v, 0) && math.IsInf(float64(float32(v)), 0) {
			return fmt.Sprintf("%s is too large for f32", floatText(v))
		}
	}
	if got == want || !isNumType(want) || !isNumType(got) {
		return ""
	}
	if want == "f64" || want == "f32" {
		if isFloatLit(e) || got == "f32" {
			return ""
		}
		digits := uint(53)
		if want == "f32" {
			digits = 24
		}
		lim := new(big.Int).Lsh(big.NewInt(1), digits)
		if got != "f64" {
			r := c.valueRange(e, got)
			if r.within(span{new(big.Int).Neg(lim), lim}) {
				return ""
			}
			if r.lo.Cmp(r.hi) == 0 {
				if floatHolds(r.lo, want) {
					return ""
				}
				return fmt.Sprintf("%s cannot hold %s exactly", want, r.lo)
			}
		}
		return fmt.Sprintf("%s may lose digits of %s", want, got)
	}
	if !isIntType(got) {
		return fmt.Sprintf("%s drops the fraction of %s", want, got)
	}
	if ce, ok := e.(*CallExpr); ok && want == "u64" && c.isWrapCall(ce) {
		return "" // its 64 result bits mean the same value modulo 2^64
	}
	r := c.valueRange(e, got)
	if r.within(typeRange(want)) {
		return ""
	}
	if r.lo.Cmp(r.hi) == 0 {
		return fmt.Sprintf("%s does not fit in %s", r.lo, want)
	}
	return fmt.Sprintf("%s may not fit in %s", got, want)
}

// isWrapCall: wrap_add, wrap_sub and wrap_mul work on 64 bits, signed or not.
func (c *Checker) isWrapCall(ce *CallExpr) bool {
	return strings.HasPrefix(ce.Callee, "wrap_") && builtinSigs[ce.Callee].args != "" && c.funcs[ce.Callee] == nil && c.vars[ce.Callee] == nil
}

// mixLoss explains why `l op r` may compute with a changed operand, "" when it cannot.
func (c *Checker) mixLoss(ex *BinaryExpr, l, r string) string {
	if isFloatLit(ex.Left) && isFloatLit(ex.Right) {
		return "" // its type comes from where the result goes
	}
	if isFloatLit(ex) {
		if isFloatMixIntLit(ex.Left) {
			return c.numberLoss(ex.Left, l, "f64")
		}
		if isFloatMixIntLit(ex.Right) {
			return c.numberLoss(ex.Right, r, "f64")
		}
	}
	at := arithType(ex.Left, ex.Right, l, r)
	switch ex.Op {
	case "<<", ">>":
		return ""
	case "&", "|", "^":
		at = bitType(ex.Op, ex.Left, ex.Right, l, r)
	}
	switch ex.Op {
	case "==", "!=", "<", "<=", ">", ">=": // exact, but a float literal takes the other float's type
		if isIntType(l) || isIntType(r) || at != "f32" {
			return ""
		}
	}
	if why := c.numberLoss(ex.Left, l, at); why != "" {
		return why
	}
	return c.numberLoss(ex.Right, r, at)
}

// valueRange bounds integer e of type ty by its types and constants alone. Arithmetic that
// leaves ty stops the program, so the result is always inside ty.
func (c *Checker) valueRange(e Expr, ty string) span {
	all := typeRange(ty)
	of := func(x Expr) span {
		t := c.exprTypes[x].Name
		if !isIntType(t) {
			t = "i64"
		}
		return c.valueRange(x, t)
	}
	clamp := func(r span) span {
		if r.lo.Cmp(all.lo) < 0 {
			r.lo = all.lo
		}
		if r.hi.Cmp(all.hi) > 0 {
			r.hi = all.hi
		}
		if r.lo.Cmp(r.hi) > 0 {
			return all
		}
		return r
	}
	switch x := e.(type) {
	case nil:
		return all
	case *IntLitExpr:
		v := big.NewInt(x.Val)
		if x.Unsigned {
			v.SetUint64(x.UVal)
		}
		return span{v, v}
	case *UnaryExpr:
		if x.Op == "-" {
			r := of(x.X)
			return clamp(span{new(big.Int).Neg(r.hi), new(big.Int).Neg(r.lo)})
		}
	case *IndexExpr:
		base := c.exprTypes[x.BaseExpr].Name
		if vi := c.vars[x.Base]; x.BaseExpr == nil && vi != nil {
			base = vi.ty.Name
		}
		if base == "str" && len(x.Rest) == 0 {
			return typeRange("u8")
		}
	case *CallExpr:
		if c.funcs[x.Callee] != nil || c.vars[x.Callee] != nil {
			return all
		}
		switch x.Callee {
		case "len", "cap", "chan_len":
			return span{new(big.Int), all.hi}
		}
		if isIntType(x.Callee) && len(x.Args) == 1 && isIntType(c.exprTypes[x.Args[0].Expr].Name) {
			if r := of(x.Args[0].Expr); r.within(typeRange(x.Callee)) {
				return r
			}
		}
	case *BinaryExpr:
		l, r := of(x.Left), of(x.Right)
		nonNeg := l.lo.Sign() >= 0 && r.lo.Sign() >= 0
		switch x.Op {
		case "+":
			return clamp(span{new(big.Int).Add(l.lo, r.lo), new(big.Int).Add(l.hi, r.hi)})
		case "-":
			return clamp(span{new(big.Int).Sub(l.lo, r.hi), new(big.Int).Sub(l.hi, r.lo)})
		case "*":
			if nonNeg {
				return clamp(span{new(big.Int).Mul(l.lo, r.lo), new(big.Int).Mul(l.hi, r.hi)})
			}
		case "/":
			if l.lo.Sign() >= 0 && r.lo.Sign() > 0 {
				return span{new(big.Int).Quo(l.lo, r.hi), new(big.Int).Quo(l.hi, r.lo)}
			}
		case "%":
			if l.lo.Sign() >= 0 && r.lo.Sign() > 0 {
				return span{new(big.Int), new(big.Int).Sub(r.hi, big.NewInt(1))}
			}
		case "&": // a non-negative operand bounds the result from both sides
			if l.lo.Sign() >= 0 || r.lo.Sign() >= 0 {
				hi := all.hi
				if l.lo.Sign() >= 0 && l.hi.Cmp(hi) < 0 {
					hi = l.hi
				}
				if r.lo.Sign() >= 0 && r.hi.Cmp(hi) < 0 {
					hi = r.hi
				}
				return span{new(big.Int), hi}
			}
		case "|", "^":
			if nonNeg {
				bits := l.hi.BitLen()
				if b := r.hi.BitLen(); b > bits {
					bits = b
				}
				return clamp(span{new(big.Int), new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(bits)), big.NewInt(1))})
			}
		case ">>":
			if l.lo.Sign() >= 0 && r.lo.Sign() >= 0 && r.lo.IsInt64() && r.lo.Int64() < 64 {
				return span{new(big.Int), new(big.Int).Rsh(l.hi, uint(r.lo.Int64()))}
			}
		}
	}
	return all
}

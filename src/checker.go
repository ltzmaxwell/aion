package main

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

type varInfo struct {
	ty              TypeRef
	mutable         bool
	ghost           bool
	moved           bool
	movedAt         Span
	lockedMut       bool
	lockedRead      bool
	scopedProj      bool
	outerProj       bool // a `with` name of the function around this closure
	projRoot        string
	isMutParam      bool
	isMutRefParam   bool
	scopeDepth      int
	maxCaptureDepth int
	capturedByRef   []string
	capturedVars    []string
	capturesCap     bool // its function value may run with a captured capability
	capFixed        bool // it writes back to a caller's place, so it must not take such a value
	nonSend         bool
	isKnownSendFn   bool
}

var strictCapsFlag bool

type Checker struct {
	unit                *File
	pkg                 string // the package of the declaration being checked, when no function is
	path                string // the file or package given on the command line
	program             bool   // package main, or no package
	file                string
	multiInit           Expr // call being bound by a multi-value decl/assign (idmap_get)
	chanRecvOK          Expr // chan_recv* in fresh immutable 2-var decl or `_, ... =`
	structs             map[string]*StructDecl
	generic             map[string]bool // generic types, usable only with type arguments
	enums               map[string]*EnumDecl
	ifaces              map[string]*InterfaceDecl
	funcs               map[string]*FnDecl
	vars                map[string]*varInfo
	blockDecls          []map[string]Span
	cur                 *FnDecl
	strictCaps          bool
	sandbox             *SandboxPolicy // the unit's sandbox policy; nil while checking imported bodies
	inGhost             bool
	inSpecExpr          bool
	lastFnCaptures      []CaptureInfo
	lastMaxCaptureDepth int
	exprTypes           map[Expr]TypeRef
	resolvedCalls       map[*CallExpr]*FnDecl
	// wholeCall is the call whose result is taken whole: a statement, or the source of `a, b :=`.
	wholeCall *CallExpr
	// methodNames is filled by mayUseFuncValue.
	methodNames map[string]bool
	// loops and breakable count the loops, and loops or switches, around the current statement.
	loops, breakable int
	// lenient is set while an imported body is walked only to record closure captures.
	lenient bool
	// typeRulesDone skips the types of rules inside a type: imported, or a generic pattern.
	typeRulesDone bool
	top           *FnDecl // the named function being checked
	valueUses     *[]valueUse
}

// typeErr reports a broken typing rule. Imported bodies were checked in their own package.
func (c *Checker) typeErr(sp Span, format string, args ...any) *Diagnostic {
	if c.lenient {
		return nil
	}
	return diagAt(c.file, sp, "E200_TYPE_ERROR", fmt.Sprintf(format, args...))
}

// typeHint is typeErr with a suggestion.
func (c *Checker) typeHint(hint string, sp Span, format string, args ...any) *Diagnostic {
	d := c.typeErr(sp, format, args...)
	if d != nil {
		d.SuggestedEdit = hint
	}
	return d
}

// inFile makes diagnostics name the file a declaration came from.
func (c *Checker) inFile(file string) {
	if file == "" { // generated declarations have no file of their own
		file = c.path
	}
	c.file = file
}

// checkTypeKnown refuses type names that nothing declares and map keys without a C map.
func (c *Checker) checkTypeKnown(t TypeRef, sp Span) *Diagnostic {
	if t.Span.Line > 0 {
		sp = t.Span
	}
	inner := t.Inner
	if len(inner) == 0 && t.DType != "" {
		if t.Name == "Map" {
			m := parseContainerElemKey("Map:"+t.DType, sp)
			inner = m.Inner
		} else {
			el := parseContainerElemKey(t.DType, sp)
			inner = []*TypeRef{&el}
		}
	}
	switch t.Name {
	case "", "bool", "str", "f32", "f64", "u8x16", "u8x32", "f32x4", "i32x4", "IdMap", weakCell:
		return nil
	case "Slice", "Ref", "Chan", "Mutex", "Map":
		if idmapInContainer(t) {
			return c.typeErr(sp, "IdMap cannot be an element of a slice, map or channel")
		}
		if len(inner) == 0 {
			return c.typeErr(sp, "type %s needs its element type, e.g. `%s[i64]`", t.Name, t.Name)
		}
		if t.Name == "Map" {
			if why := c.badMapKey(*inner[0], ""); why != "" {
				return c.typeErr(sp, "map keys must be str, bool, an integer or a struct of those%s", why)
			}
		}
		for _, el := range inner {
			if err := c.checkTypeKnown(*el, sp); err != nil {
				return err
			}
		}
		if el := inner[0]; t.Name == "Ref" && c.structs[el.Name] == nil {
			return c.typeErr(sp, "a `Ref` points to a struct, and %s is not one: put the value in a struct field", formatTypeRefShort(*el))
		}
		// A missing key or a closed channel yields a zero value, which would forge a ticket.
		if val := inner[len(inner)-1]; (t.Name == "Map" || t.Name == "Chan") && !c.lenient && c.typeContainsCap(*val, nil) {
			return &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("%s cannot hold capability-bearing type %q: its zero value would forge a ticket", t.Name, formatTypeRefShort(*val)),
				SuggestedEdit: "keep capability tickets in struct fields or function parameters",
			}
		}
		return nil
	case "Func":
		for _, p := range t.FnParams {
			if err := c.checkTypeKnown(p, sp); err != nil {
				return err
			}
		}
		if t.FnRet != nil && !isVoid(*t.FnRet) {
			return c.checkTypeKnown(*t.FnRet, sp)
		}
		return nil
	}
	if sd := c.structs[t.Name]; sd != nil && sd.WeakOf != nil {
		return c.checkTypeKnown(*sd.WeakOf, sp)
	}
	if isIntType(t.Name) || isCapType(t.Name) || c.structs[t.Name] != nil || c.enums[t.Name] != nil || c.ifaces[t.Name] != nil {
		return nil
	}
	if c.generic[t.Name] {
		eg := "i64"
		if t.Name == "Weak" {
			eg = "Node"
		}
		return c.typeErr(sp, "generic type %s needs type arguments, e.g. `%s[%s]`", t.Name, t.Name, eg)
	}
	return c.typeErr(sp, "unknown type %q", t.Name)
}

// isFloatLit reports an expression built only from float literals; C gives it the other operand's width.
func isFloatLit(e Expr) bool {
	switch x := e.(type) {
	case *FloatLitExpr:
		return true
	case *UnaryExpr:
		return x.Op == "-" && isFloatLit(x.X)
	case *BinaryExpr:
		return strings.Contains("+-*/", x.Op) && isFloatLit(x.Left) && isFloatLit(x.Right)
	}
	return false
}

// arithType is the type the generated code computes `l op r` in.
func arithType(l, r Expr, lt, rt string) string {
	lf, rf := isFloatLit(l), isFloatLit(r)
	switch {
	case lt == "f64" || rt == "f64":
		return "f64"
	case lt == "f32" && !lf || rt == "f32" && !rf || lf || rf:
		return "f32"
	case lt == rt:
		return lt
	}
	if lit, ok := r.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, lt) {
		return lt
	}
	if lit, ok := l.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, rt) {
		return rt
	}
	return "i64"
}

// bitType is the type of `l op r` for `&`, `|`, `^`, `<<` and `>>`, as in Go: that of both sides,
// or of the left side of a shift.
func bitType(op string, l, r Expr, lt, rt string) string {
	switch {
	case isIntType(lt) && (lt == "u64" || op == "<<" || op == ">>"):
		return lt
	case !isIntType(lt) || !isIntType(rt):
		return "i64"
	}
	return arithType(l, r, lt, rt)
}

// boolHint says how to make a condition of a value of type name.
func boolHint(name string) string {
	switch {
	case isNumType(name):
		return "compare it: `x != 0`"
	case name == "str":
		return "compare it: `s != \"\"`"
	}
	return ""
}

// checkCond accepts only a bool, as Go does.
func (c *Checker) checkCond(e Expr, where string) *Diagnostic {
	ty, err := c.checkExpr(e)
	if err != nil || ty.Name == "bool" {
		return err
	}
	return c.typeHint(boolHint(ty.Name), e.exprSpan(), "%s must be a bool, not %s", where, formatTypeRefShort(ty))
}

// checkIndexValue accepts any integer as an index or slice bound.
func (c *Checker) checkIndexValue(e Expr) *Diagnostic {
	if e == nil {
		return nil
	}
	ty, err := c.checkExpr(e)
	if err != nil || isIntType(ty.Name) {
		return err
	}
	return c.typeErr(e.exprSpan(), "an index must be an integer, not %s", formatTypeRefShort(ty))
}

// specMap reports a map where contracts and ghost code may write m[k].
func (c *Checker) specMap(t TypeRef) bool {
	return t.Name == "Map" && (c.inSpecExpr || c.inGhost)
}

// isScalarKey reports a map key type without parts.
func isScalarKey(name string) bool { return name == "str" || name == "bool" || isIntType(name) }

// badMapKey says why t cannot be a map key, or "". A key needs one order for all its values,
// so no floats (NaN) and no addresses; a lookup would also reveal a `@secret` field.
func (c *Checker) badMapKey(t TypeRef, field string) string {
	if isScalarKey(t.Name) {
		return ""
	}
	sd := c.structs[t.Name]
	if sd == nil && c.enums[t.Name] == nil && c.ifaces[t.Name] == nil && !isBuiltinType(t.Name) {
		return "" // an unknown type is reported as such
	}
	if sd == nil || sd.WeakOf != nil {
		if field == "" {
			return ", not " + formatTypeRefShort(t)
		}
		return fmt.Sprintf("; field %s is %s", field, formatTypeRefShort(t))
	}
	for _, f := range sd.Fields {
		at := plainTypeName(t.Name) + "." + f.Name
		if f.Secret {
			return fmt.Sprintf("; field %s is `@secret`, and looking up a key would reveal it", at)
		}
		if why := c.badMapKey(f.Type, at); why != "" {
			return why
		}
	}
	return ""
}

// noEquality says why two values of type t cannot be compared with `==`, or "". Structs are equal
// when all their fields are, as in Go.
func (c *Checker) noEquality(t TypeRef, field string) string {
	sd := c.structs[t.Name]
	switch {
	case isNumType(t.Name), t.Name == "bool", t.Name == "str", t.Name == "Ref", t.Name == "Chan", t.Name == "Mutex":
		return ""
	case sd == nil || sd.WeakOf != nil:
		if field == "" {
			return "compare the parts instead"
		}
		return fmt.Sprintf("field %s is %s, which has no `==`; compare the other fields", field, formatTypeRefShort(t))
	}
	for _, f := range sd.Fields {
		at := plainTypeName(t.Name) + "." + f.Name
		if f.Secret {
			return fmt.Sprintf("field %s is `@secret`, and comparing would reveal it", at)
		}
		if why := c.noEquality(f.Type, at); why != "" {
			return why
		}
	}
	return ""
}

func (c *Checker) mapIndexType(ex *IndexExpr, m TypeRef) (TypeRef, *Diagnostic) {
	ty, err := c.checkExpr(ex.Index)
	if err != nil {
		return TypeRef{}, err
	}
	key, _, _ := strings.Cut(m.DType, ":")
	return c.elemType(m, ex.Span), c.checkStore(ex.Index, ty, TypeRef{Name: key}, ex.Span, "map key")
}

func (c *Checker) nullable(t TypeRef) bool {
	switch t.Name {
	case "nil", "Ref", "Slice", "Map", "Chan", "Mutex", "Func":
		return true
	}
	return false
}

func (c *Checker) unaryType(ex *UnaryExpr, ty TypeRef) (TypeRef, *Diagnostic) {
	ok, hint := isNumType(ty.Name), ""
	if ex.Op == "!" {
		ok, hint = ty.Name == "bool", strings.Replace(boolHint(ty.Name), "!=", "==", 1)
		ty = TypeRef{Name: "bool", Span: ex.Span}
	}
	if !ok {
		if c.exprTypes[ex.X].Name == "Ref" {
			return ty, c.refAddrDiag(ex.Span, fmt.Sprintf("operator %s is not defined on Ref[T]", ex.Op))
		}
		return ty, c.typeHint(hint, ex.Span, "operator %s does not apply to %s", ex.Op, formatTypeRefShort(c.exprTypes[ex.X]))
	}
	return ty, nil
}

// orderStrings writes `a < b` of two strings as `str_cmp(a, b) < 0`, which every output knows.
func (c *Checker) orderStrings(ex *BinaryExpr) {
	call := &CallExpr{Callee: "str_cmp", Span: ex.Span, EndSpan: ex.Span, Args: []CallArg{
		{Expr: ex.Left, Span: ex.Left.exprSpan()}, {Expr: ex.Right, Span: ex.Right.exprSpan()}}}
	ex.Left, ex.Right = call, &IntLitExpr{Span: ex.Span}
	if c.exprTypes != nil {
		c.exprTypes[ex.Left] = TypeRef{Name: "i64", Span: ex.Span}
		c.exprTypes[ex.Right] = TypeRef{Name: "i64", Span: ex.Span}
	}
}

// binaryType gives the result type of `l op r`, refusing operands the operator has no meaning for.
func (c *Checker) binaryType(ex *BinaryExpr, lt, rt TypeRef) (TypeRef, *Diagnostic) {
	boolTy := TypeRef{Name: "bool", Span: ex.Span}
	l, r := lt.Name, rt.Name
	bad := func(hint string) *Diagnostic {
		if l == "Ref" || r == "Ref" {
			return c.refAddrDiag(ex.Span, fmt.Sprintf("operator %s is not defined on Ref[T]", ex.Op))
		}
		d := c.typeErr(ex.Span, "operator %s does not apply to %s and %s", ex.Op, formatTypeRefShort(lt), formatTypeRefShort(rt))
		if d != nil {
			d.SuggestedEdit = hint
		}
		return d
	}
	nums := isNumType(l) && isNumType(r)
	ints := isIntType(l) && isIntType(r)
	mixed := func() *Diagnostic {
		why := c.mixLoss(ex, l, r)
		if why == "" || c.lenient || c.inSpecExpr {
			return nil
		}
		d := c.typeErr(ex.Span, "operator %s on %s and %s: %s", ex.Op, l, r, why)
		d.SuggestedEdit = "convert one operand so that both have the same type"
		return d
	}
	switch ex.Op {
	case "&&", "||", "==>":
		if l != "bool" || r != "bool" {
			hint := boolHint(l)
			if l == "bool" {
				hint = boolHint(r)
			}
			return boolTy, bad(hint)
		}
		return boolTy, nil
	case "<", "<=", ">", ">=":
		if l == "str" && r == "str" {
			c.orderStrings(ex)
			return boolTy, nil
		}
		if !nums {
			return boolTy, bad("")
		}
		return boolTy, mixed()
	case "==", "!=":
		switch {
		case nums, l == "str" && r == "str", l == "bool" && r == "bool":
		case l == "nil" && r == "nil":
			return boolTy, bad("a `nil` needs a typed value on the other side")
		case l == "nil" && (c.nullable(rt) || c.ifaces[r] != nil), r == "nil" && (c.nullable(lt) || c.ifaces[l] != nil):
			c.noteNil(ex.Left, rt)
			c.noteNil(ex.Right, lt)
		case l == r && (l == "Ref" || l == "Chan" || l == "Mutex") && lt.DType == rt.DType:
		case l == r && c.structs[l] != nil:
			if why := c.noEquality(lt, ""); why != "" {
				return boolTy, c.typeErr(ex.Span, "operator %s does not apply to %s: %s", ex.Op, formatTypeRefShort(lt), why)
			}
		case isCapType(l) && l == r:
		case l == "bool" && isNumType(r), r == "bool" && isNumType(l):
			return boolTy, bad("a bool is not a number: write `b` for `b == 1`, and `!b` for `b == 0`")
		default:
			return boolTy, bad("compare the parts (fields, elements, `match` arms) instead")
		}
		if nums {
			return boolTy, mixed()
		}
		return boolTy, nil
	case "+", "-", "*", "/":
		if ex.Op == "+" && l == "str" && r == "str" {
			return TypeRef{Name: "str", Span: ex.Span}, nil
		}
		if !nums {
			return lt, bad("")
		}
		return TypeRef{Name: arithType(ex.Left, ex.Right, l, r), Span: ex.Span}, mixed()
	case "%":
		if !ints {
			return lt, bad("")
		}
		return TypeRef{Name: arithType(ex.Left, ex.Right, l, r), Span: ex.Span}, mixed()
	case "&", "|", "^", "<<", ">>":
		if !ints {
			return TypeRef{Name: "i64", Span: ex.Span}, bad("")
		}
		ty := bitType(ex.Op, ex.Left, ex.Right, l, r)
		if ex.Op == "<<" && intBits(ty) < 64 && !c.lenient {
			if _, msg := evalConst(ex, nil, 0, nil); strings.HasPrefix(msg, "constant ") {
				return lt, c.typeErr(ex.Span, "%s", msg)
			}
		}
		return TypeRef{Name: ty, Span: ex.Span}, mixed()
	}
	return lt, nil
}

// checkStore checks that the value e of type got may be stored in a place of type want.
func (c *Checker) checkStore(e Expr, got, want TypeRef, sp Span, where string) *Diagnostic {
	if isVoid(got) && !isVoid(want) {
		return c.typeErr(sp, "%s: the expression has no value", where)
	}
	if err := c.checkAssignType(got, want, sp, where); err != nil {
		if c.lenient {
			return nil
		}
		return err
	}
	if why := c.numberLoss(e, got.Name, want.Name); why != "" && !c.lenient {
		d := c.typeErr(sp, "%s: %s", where, why)
		d.SuggestedEdit = fmt.Sprintf("write the conversion out: `%s(...)`", want.Name)
		return d
	}
	if err := c.checkIfaceSatisfied(e, got, want.Name, sp); err != nil {
		return err
	}
	c.noteStore(e, got, want, sp)
	c.noteNil(e, want)
	return nil
}

// noteNil records which type a `nil` stands for.
func (c *Checker) noteNil(e Expr, want TypeRef) {
	if _, ok := e.(*NilLitExpr); ok && c.exprTypes != nil {
		c.exprTypes[e] = want
	}
}

// checkArg is checkAssignType for an argument written in a call.
func (c *Checker) checkArg(a CallArg, got, want TypeRef, where string) *Diagnostic {
	c.noteNil(a.Expr, want)
	return c.checkAssignType(got, want, a.Span, where)
}

// elemType is the element type of a container, keeping function signatures when they are known.
func (c *Checker) elemType(t TypeRef, sp Span) TypeRef {
	var in *TypeRef
	if n := len(t.Inner); n > 0 {
		in = t.Inner[n-1]
	}
	if in != nil && in.Name == "Func" {
		return *in
	}
	if t.Name == "Map" {
		return withElems(c.mapValType(t.DType, sp), in)
	}
	return withElems(c.elemTypeFromKey(t.DType, sp), in)
}

// withElems is container type t with the function signatures that written, the same type in full, has.
func withElems(t TypeRef, written *TypeRef) TypeRef {
	if written != nil && written.Name == t.Name && holdsFunc(*written) {
		t.Inner = written.Inner
	}
	return t
}

// dropCaptures forgets what a closure in the expression captured, when its value, of type ty, cannot
// hold the closure: `func() i64 { return k }()` leaves only a number.
func (c *Checker) dropCaptures(ty TypeRef) {
	if c.lastMaxCaptureDepth == 0 && len(c.lastFnCaptures) == 0 {
		return
	}
	if cc := (&closureCopies{c: c, holds: map[string]bool{}}); !cc.mayHold(ty) {
		c.lastFnCaptures, c.lastMaxCaptureDepth = nil, 0
	}
}

// holdsFunc reports whether t is a container with functions at any depth.
func holdsFunc(t TypeRef) bool {
	for _, in := range t.Inner {
		if in != nil && (in.Name == "Func" || holdsFunc(*in)) {
			return true
		}
	}
	return false
}

// sameElemFuncs reports whether functions held by a container of type got may be used as want says.
// A handle is shared, so whatever is put in through one name comes out of the other.
func sameElemFuncs(got, want TypeRef) bool {
	if got.Name != want.Name || len(got.Inner) != len(want.Inner) {
		return true
	}
	fits := func(x, y TypeRef) bool {
		if x.Name == "Func" && y.Name == "Func" {
			return funcSigMatches(x, y)
		}
		return sameElemFuncs(x, y)
	}
	for i, g := range got.Inner {
		w := want.Inner[i]
		if g == nil || w == nil {
			continue
		}
		shared := got.Name == "Chan" || got.Name == "Mutex" || got.Name == "Ref"
		if !fits(*g, *w) || shared && !fits(*w, *g) {
			return false
		}
	}
	return true
}

// capArgs lists the argument words of capability methods that take any; see builtinSig.
var capArgs = map[string]string{
	"OS.dir": "str", "OS.rand_seeded": "i64", "OS.env": "str", "OS.has_env": "str", "OS.csprng_bytes": "i64",
	"Dir.read_str": "str", "Dir.write_str": "str str", "Dir.read_bytes": "str", "Dir.mmap_bytes": "str",
	"Dir.read_range": "str i64 i64", "Dir.write_bytes": "str bytes", "Dir.write_atomic": "str bytes",
	"Dir.file_size": "str", "Dir.stat_is_dir": "str", "Dir.stat_mtime_ms": "str", "Dir.mkdir_all": "str",
	"Dir.remove": "str", "Dir.rename": "str str", "Dir.open": "str i64", "Dir.fd_read": "i64 i64",
	"Dir.fd_write": "i64 bytes", "Dir.fd_seek": "i64 i64 i64", "Dir.fd_fsync": "i64", "Dir.fd_close": "i64",
	"Dir.exists": "str", "Dir.sub": "str", "Dir.list_dir": "str",
	"Exec.run_capture": "str Slice:str", "Exec.run_capture_dir": "str Slice:str Dir", "Exec.run_capture_in": "str Slice:str str",
	"Exec.run_opts": "str Slice:str bool str bool i64", "Exec.run_dir_opts": "str Slice:str Dir bool str bool i64",
	"Net.listen": "i64", "Net.connect": "str i64", "Net.accept_timeout": "i64 i64", "Net.read": "i64 i64",
	"Net.write": "i64 str", "Net.read_bytes": "i64 i64", "Net.write_bytes": "i64 bytes", "Net.set_timeout": "i64 i64",
	"Net.close": "i64", "Net.port": "i64", "Net.lookup_host": "str", "Net.udp_bind": "i64", "Net.listen_shared": "i64",
	"Net.udp_send_to": "i64 str i64 bytes", "Net.udp_recv_from": "i64 i64 i64", "Net.unix_listen": "Dir str", "Net.unix_connect": "Dir str",
	"Clock.sleep_ms": "i64", "Rand.range": "i64 i64", "Spawn.join": "i64",
	"IO.println": "str", "IO.print": "str", "IO.args_get": "i64",
}

// checkArgWords checks arguments against a builtinSig word list, count included.
func (c *Checker) checkArgWords(name, words string, args []CallArg, types []TypeRef, sp Span) *Diagnostic {
	want := strings.Fields(words)
	if len(args) != len(want) {
		return c.typeErr(sp, "%s expects %d argument(s), got %d", name, len(want), len(args))
	}
	for i, w := range want {
		where := fmt.Sprintf("argument %d of %s", i+1, name)
		switch w {
		case "any":
			if isVoid(types[i]) {
				return c.typeErr(args[i].Span, "%s: the expression has no value", where)
			}
		case "num":
			if !isNumType(types[i].Name) {
				return c.typeErr(args[i].Span, "%s must be a number, not %s", where, formatTypeRefShort(types[i]))
			}
		default:
			if strings.HasPrefix(name, "wrap_") && types[i].Name == "u64" {
				continue // works on the 64 bits, signed or not
			}
			if err := c.checkStore(args[i].Expr, types[i], builtinType(w), args[i].Span, where); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkBuiltinArgs checks the count and types of a builtin's arguments; unknown names are refused.
func (c *Checker) checkBuiltinArgs(ex *CallExpr, types []TypeRef) *Diagnostic {
	name := ex.Callee
	switch {
	case strings.HasPrefix(name, "make_map:"):
		return c.checkArgWords("make(Map)", "", ex.Args, types, ex.Span)
	case strings.HasPrefix(name, "make_chan:"), strings.HasPrefix(name, "make_mutex:"):
		if len(ex.Args) == 0 {
			return nil
		}
		if strings.HasPrefix(name, "make_chan:") {
			return c.checkArgWords("make(Chan)", "i64", ex.Args, types, ex.Span)
		}
		if len(ex.Args) != 1 {
			return c.typeErr(ex.Span, "make(Mutex) expects at most 1 argument, got %d", len(ex.Args))
		}
		el := c.elemType(withElems(TypeRef{Name: "Mutex", DType: strings.TrimPrefix(name, "make_mutex:")}, ex.MakeType), ex.Span)
		return c.checkStore(ex.Args[0].Expr, types[0], el, ex.Args[0].Span, "initial value of the mutex")
	case strings.HasPrefix(name, "make_slice_"):
		return c.checkArgWords("make([]T)", "i64", ex.Args, types, ex.Span)
	}
	switch name {
	case sliceLit:
		el := c.elemType(*ex.MakeType, ex.Span)
		for i, t := range types {
			what := fmt.Sprintf("element %d of the slice", i)
			if err := c.checkStore(ex.Args[i].Expr, t, el, ex.Args[i].Span, what); err != nil {
				return err
			}
			if err := c.checkNotScopedEscape(t, ex.Args[i].Span, what); err != nil {
				return err
			}
		}
		return nil
	case "assert":
		if len(types) == 0 || len(types) > 2 {
			return c.typeErr(ex.Span, "assert expects a condition and an optional message")
		}
		if types[0].Name != "bool" {
			return c.typeHint(boolHint(types[0].Name), ex.Args[0].Span, "assert condition must be a bool, not %s", formatTypeRefShort(types[0]))
		}
		if len(types) == 2 && types[1].Name != "str" {
			return c.typeErr(ex.Args[1].Span, "assert message must be a str, not %s", formatTypeRefShort(types[1]))
		}
		return nil
	case "cap":
		if len(types) != 1 || types[0].Name != "Slice" {
			return c.typeErr(ex.Span, "cap expects one slice")
		}
		return nil
	case "proof_assert", "unfold", "fold", "chan_select", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "ite":
		return nil
	}
	sig, ok := builtinSigs[name]
	if !ok {
		if c.lenient {
			return nil
		}
		if name == "range" {
			return c.typeErr(ex.Span, "undefined function \"range\"; a loop over a slice has no parentheses: `for range xs`")
		}
		return withNearName(&Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
			Message: fmt.Sprintf("undefined function %q", name) + typedCase(name)}, name, c.fnNames(head(name)))
	}
	if err := c.checkArgWords(name, sig.args, ex.Args, types, ex.Span); err != nil || c.lenient {
		return err
	}
	arg := func(i int, want TypeRef) *Diagnostic {
		return c.checkStore(ex.Args[i].Expr, types[i], want, ex.Args[i].Span, fmt.Sprintf("argument %d of %s", i+1, name))
	}
	need := func(ok bool, what string) *Diagnostic {
		if ok {
			return nil
		}
		return c.typeErr(ex.Args[0].Span, "%s expects %s, not %s", name, what, formatTypeRefShort(types[0]))
	}
	switch name {
	case "len":
		return need(types[0].Name == "str" || types[0].Name == "Slice" || types[0].Name == "Map", "a str, slice or map")
	case "is_nil":
		return need(c.nullable(types[0]), "a Ref, slice, map or handle")
	case "new":
		return need(c.structs[types[0].Name] != nil, "a struct")
	case "thread_spawn":
		return need(types[0].Name == "Func", "a function")
	case "push", "append":
		if err := need(types[0].Name == "Slice", "a slice"); err != nil {
			return err
		}
		return arg(1, c.elemType(types[0], ex.Span))
	case "chan_send", "chan_try_send", "mutex_set":
		return arg(1, c.elemType(types[0], ex.Span))
	case "chan_close":
		return need(types[0].Name == "Chan" || isIntType(types[0].Name), "a channel")
	case "map_set", "map_get", "map_has", "map_del", "map_keys":
		if err := need(types[0].Name == "Map", "a map"); err != nil {
			return err
		}
		if len(types) > 1 {
			if err := arg(1, c.elemTypeFromKey(strings.SplitN(types[0].DType, ":", 2)[0], ex.Span)); err != nil {
				return err
			}
		}
		if len(types) > 2 {
			return arg(2, c.elemType(types[0], ex.Span))
		}
	}
	return nil
}

// checkContractTypes type-checks contract expressions with the result names in scope.
func (c *Checker) checkContractTypes(cts []Contract, results map[string]TypeRef) *Diagnostic {
	saved := c.vars
	c.vars = make(map[string]*varInfo, len(saved)+len(results))
	for n, ty := range results {
		c.vars[n] = &varInfo{ty: ty}
	}
	for n, vi := range saved {
		c.vars[n] = vi
	}
	prevSpec := c.inSpecExpr
	c.inSpecExpr = true
	defer func() { c.vars, c.inSpecExpr = saved, prevSpec }()
	for _, ct := range cts {
		if ct.Expr == nil {
			continue
		}
		if ct.Kind == "requires" || ct.Kind == "ensures" || ct.Kind == "invariant" {
			if err := c.checkCond(ct.Expr, "`"+ct.Kind+"`"); err != nil {
				return err
			}
		} else if _, err := c.checkExpr(ct.Expr); err != nil {
			return err
		}
	}
	return nil
}

func isVoid(t TypeRef) bool { return t.Name == "" || t.Name == "void" }

func (c *Checker) checkParamTypes(params []Param, ret TypeRef, rets []TypeRef, sp Span) *Diagnostic {
	for _, p := range params {
		if err := c.checkTypeKnown(p.Type, p.Span); err != nil {
			return err
		}
	}
	if len(rets) == 0 {
		if isVoid(ret) {
			return nil
		}
		return c.checkTypeKnown(ret, sp)
	}
	for _, rt := range rets {
		if err := c.checkTypeKnown(rt, sp); err != nil {
			return err
		}
	}
	return nil
}

// checkDeclTypes checks every type named by a declaration of this package.
func (c *Checker) checkDeclTypes(f *File) *Diagnostic {
	for _, sd := range f.Structs {
		if sd.Imported || len(sd.TypeParams) > 0 {
			continue
		}
		c.inFile(sd.File)
		for _, fld := range sd.Fields {
			if err := c.checkTypeKnown(fld.Type, fld.Span); err != nil {
				return err
			}
		}
	}
	for _, ed := range f.Enums {
		if ed.Imported || len(ed.TypeParams) > 0 {
			continue
		}
		c.inFile(ed.File)
		for _, v := range ed.Variants {
			if v.HasType {
				if err := c.checkTypeKnown(v.Type, v.Span); err != nil {
					return err
				}
			}
		}
	}
	for _, id := range f.Interfaces {
		if id.Imported {
			continue
		}
		c.inFile(id.File)
		for _, im := range id.Methods {
			if err := c.checkParamTypes(im.Params, im.RetType, im.RetTypes, im.Span); err != nil {
				return err
			}
		}
	}
	for _, fn := range f.Funcs {
		if fn.Imported || len(fn.TypeParams) > 0 {
			continue
		}
		c.inFile(fn.File)
		if err := c.checkParamTypes(fn.Params, fn.RetType, fn.RetTypes, fn.Span); err != nil {
			return err
		}
		if fn.Name != "main" || !c.program {
			continue
		}
		if len(fn.Params) > 0 && !hasOSMain(f) || len(fn.RetTypes) > 1 || !isVoid(fn.RetType) && fn.RetType.Name != "i64" {
			if err := c.typeErr(fn.Span, "main takes nothing or one OS value, and returns nothing or an i64"); err != nil {
				return err
			}
		}
	}
	c.file = f.Path
	return nil
}

func hasOSMain(f *File) bool {
	for _, fn := range f.Funcs {
		if fn.Name == "main" && !fn.Imported && len(fn.Params) == 1 && fn.Params[0].Type.Name == "OS" {
			return true
		}
	}
	return false
}

// isPureBuiltin reports whether name is an explicitly allowlisted pure builtin
// with no ambient OS, IO, or concurrency side effects.
func isPureBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_slice_") || strings.HasPrefix(name, "make_map:") || isSimdBuiltin(name) {
		return true
	}
	switch name {
	case "new", "is_nil", "len", "cap", "append", "push",
		"slice_u8", "slice_i64", "slice_f32", "slice_str",
		"make_map_str_i64", "make_map_str_str", "map_set", "map_get", "map_has", "map_del", "map_keys",
		"idmap_new", "idmap_put", "idmap_get", "idmap_len", weakNew, sliceLit,
		"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
		"wrap_add", "wrap_sub", "wrap_mul",
		"rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow",
		"f32_to_bits", "f32_from_bits", "f64_to_bits", "f64_from_bits",
		"f64_to_str", "str_to_f64", "f64_is_nan", "f64_is_inf", "f64_nan", "f64_inf",
		"str_cmp", "str_eq", "str_concat", "str_slice", "str_find", "str_byte",
		"i64_to_str", "str_to_i64", "str_to_bytes", "bytes_to_str",
		"sha256_hex", "ed25519_pubkey", "ed25519_sign", "ed25519_verify",
		"assert", "proof_assert", "old", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold", "declassify":
		return true
	}
	return false
}

// isObjectCapBuiltin reports whether name is a typed object-capability operation on
// `Chan[T]` or `Mutex[T]` handles. Allowed in `--strict-caps` / sandbox mode (no ambient
// OS authority), disallowed in `@pure` / `@kernel`.
func isObjectCapBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_chan:") || strings.HasPrefix(name, "make_mutex:") {
		return true
	}
	switch name {
	case "chan_send", "chan_try_send", "chan_recv", "chan_try_recv", "chan_recv_timeout",
		"chan_close", "chan_len", "chan_select", "mutex_get", "mutex_set",
		weakGet: // its answer changes when the object goes away
		return true
	}
	return false
}

// isImpureBuiltin fails closed: any builtin not in the explicit pure allowlist is
// treated as impure inside `@pure` and `@kernel` functions.
func isImpureBuiltin(name string) bool {
	return !isPureBuiltin(name)
}

// isAmbientImpureBuiltin fails closed: any builtin that is neither explicitly pure
// nor a typed object-capability builtin is forbidden in `--strict-caps` and sandbox mode.
func isAmbientImpureBuiltin(name string) bool {
	return !isPureBuiltin(name) && !isObjectCapBuiltin(name)
}

// typeContainsCap reports whether ty is a capability handle or recursively contains one
// (through structs, refs, enums, slices, maps, channels, or mutexes).
func (c *Checker) typeContainsCap(ty TypeRef, seen map[string]bool) bool {
	if isCapType(ty.Name) {
		return true
	}
	switch ty.Name {
	case "Slice", "Chan", "Mutex":
		if ty.DType != "" {
			return c.typeContainsCap(c.elemTypeFromKey(ty.DType, ty.Span), seen)
		}
		return false
	case "Map":
		if ty.DType != "" {
			return c.typeContainsCap(c.mapValType(ty.DType, ty.Span), seen)
		}
		return false
	}
	sn := ty.Name
	if sn == "Ref" {
		sn = ty.DType
	}
	if sd, ok := c.structs[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return false
		}
		seen[sn] = true
		if sd.WeakOf != nil && c.typeContainsCap(*sd.WeakOf, seen) {
			return true
		}
		for _, fld := range sd.Fields {
			if c.typeContainsCap(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := c.enums[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["enum:"+sn] {
			return false
		}
		seen["enum:"+sn] = true
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsCap(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// typeContainsFunc reports whether ty is a function/closure type or recursively contains one.
func (c *Checker) typeContainsFunc(ty TypeRef, seen map[string]bool) bool {
	if ty.Name == "Func" {
		return true
	}
	switch ty.Name {
	case "Slice", "Chan", "Mutex":
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return c.typeContainsFunc(*ty.Inner[0], seen)
		}
		if ty.DType != "" {
			return c.typeContainsFunc(c.elemTypeFromKey(ty.DType, ty.Span), seen)
		}
		return false
	case "Map":
		if ty.DType != "" {
			return c.typeContainsFunc(c.mapValType(ty.DType, ty.Span), seen)
		}
		return false
	}
	sn := ty.Name
	if sn == "Ref" {
		sn = ty.DType
	}
	if sd, ok := c.structs[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return false
		}
		seen[sn] = true
		for _, fld := range sd.Fields {
			if c.typeContainsFunc(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := c.enums[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["enum:"+sn] {
			return false
		}
		seen["enum:"+sn] = true
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsFunc(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// zeroHasCap reports whether the zero value of ty holds a (forged) capability ticket.
// Empty slices, maps and channels and nil refs hold none.
func (c *Checker) zeroHasCap(ty TypeRef, seen map[string]bool) bool {
	switch ty.Name {
	case "Slice", "Map", "Chan", "Ref":
		return false
	case "Mutex":
		return c.typeContainsCap(ty, nil)
	}
	if isCapType(ty.Name) {
		return true
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	if seen[ty.Name] {
		return false
	}
	seen[ty.Name] = true
	if sd, ok := c.structs[ty.Name]; ok {
		for _, fld := range sd.Fields {
			if c.zeroHasCap(fld.Type, seen) {
				return true
			}
		}
	}
	return c.enums[ty.Name] != nil && c.typeContainsCap(ty, nil)
}

// paramsHaveCap reports whether a signature shows authority: a parameter holds a capability.
func (c *Checker) paramsHaveCap(ps []Param) bool {
	for _, p := range ps {
		if c.typeContainsCap(p.Type, nil) {
			return true
		}
	}
	return false
}

func (c *Checker) typesHaveCap(ts []TypeRef) bool {
	for _, t := range ts {
		if c.typeContainsCap(t, nil) {
			return true
		}
	}
	return false
}

// capMarked marks a function value read from a place that may hold a capability-capturing closure.
func capMarked(ty TypeRef, marked bool) TypeRef {
	ty.CapCapture = ty.Name == "Func" && marked
	return ty
}

// refuseCapClosure stops a capability-capturing closure from reaching a place whose type shows
// no capability: code reading it there would gain authority its signature does not show.
func (c *Checker) refuseCapClosure(ty TypeRef, sp Span, where string) *Diagnostic {
	if !c.strictCaps || ty.Name != "Func" || !ty.CapCapture {
		return nil
	}
	return &Diagnostic{
		ErrorCode:     "E107_CAPABILITY_MISSING",
		File:          c.file,
		Span:          sp,
		Message:       fmt.Sprintf("cannot smuggle capability-capturing closure into %s in strict capability mode", where),
		SuggestedEdit: "pass the capability explicitly instead of capturing it inside a closure",
	}
}

// checkCapReturn lets a capability-capturing closure leave only a closure or a function whose
// signature shows a capability; a call to either marks its function result.
func (c *Checker) checkCapReturn(ty TypeRef, sp Span) *Diagnostic {
	if c.cur == nil || c.cur.Name == "<closure>" || c.paramsHaveCap(c.cur.Params) {
		return nil
	}
	return c.refuseCapClosure(ty, sp, fmt.Sprintf("the result of %q, which takes no capability", c.cur.Name))
}

func (c *Checker) checkClosureNotLocked(vi *varInfo, varName string, sp Span) *Diagnostic {
	if vi == nil {
		return nil
	}
	for _, cn := range vi.capturedVars {
		if outer, ok := c.vars[cn]; ok && outer.lockedMut {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("cannot use closure %q capturing %q while %q is mutably projected by an active `with mut` block", varName, cn, cn),
				SuggestedEdit: "wait until the `with mut` block ends before invoking or passing this closure",
			}
		}
	}
	for _, cn := range vi.capturedByRef {
		if outer, ok := c.vars[cn]; ok && (outer.lockedMut || outer.lockedRead) {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("cannot use closure %q that mutates %q while %q is projected by an active `with` block", varName, cn, cn),
				SuggestedEdit: "wait until the `with` block ends before invoking or passing this closure",
			}
		}
	}
	return nil
}

// inferExprTypeBestEffort resolves the TypeRef of an expression using localTypes,
// already-computed c.exprTypes, and AST structure (structs, refs, fields, indices, calls).
func (c *Checker) inferExprTypeBestEffort(e Expr, localTypes map[string]TypeRef) (TypeRef, bool) {
	if e == nil {
		return TypeRef{}, false
	}
	if c.exprTypes != nil {
		if ty, ok := c.exprTypes[e]; ok && ty.Name != "" {
			return ty, true
		}
	}
	switch ex := e.(type) {
	case *FnLitExpr:
		return TypeRef{Name: "Func", Span: ex.Span}, true
	case *StructLitExpr:
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, true
	case *IdentExpr:
		if ty, ok := localTypes[ex.Name]; ok {
			return ty, true
		}
	case *FieldExpr:
		if baseTy, ok := c.inferExprTypeBestEffort(ex.X, localTypes); ok {
			sn := baseTy.Name
			if sn == "Ref" {
				sn = baseTy.DType
			}
			if sd, ok2 := c.structs[sn]; ok2 {
				for _, fld := range sd.Fields {
					if fld.Name == ex.Field {
						return fld.Type, true
					}
				}
			}
		}
	case *IndexExpr:
		var baseTy TypeRef
		var ok bool
		if ex.BaseExpr != nil {
			baseTy, ok = c.inferExprTypeBestEffort(ex.BaseExpr, localTypes)
		} else {
			baseTy, ok = localTypes[ex.Base]
		}
		if ok {
			if baseTy.Name == "Slice" {
				return c.elemType(baseTy, ex.Span), true
			}
			if baseTy.Name == "Map" {
				return c.elemType(baseTy, ex.Span), true
			}
		}
	case *CallExpr:
		if ex.Callee == "new" && len(ex.Args) == 1 {
			if argTy, ok := c.inferExprTypeBestEffort(ex.Args[0].Expr, localTypes); ok && argTy.Name != "" {
				return TypeRef{Name: "Ref", DType: argTy.Name, Span: ex.Span}, true
			}
		}
		if ex.Callee == sliceLit {
			return *ex.MakeType, true
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			return TypeRef{Name: "Chan", DType: strings.TrimPrefix(ex.Callee, "make_chan:"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(ex.Callee, "make_mutex:"), Span: ex.Span}, true
		}
		if c.resolvedCalls != nil {
			if rc, ok := c.resolvedCalls[ex]; ok && rc != nil {
				return rc.RetType, true
			}
		}
		if callee, ok := c.funcs[ex.Callee]; ok {
			return callee.RetType, true
		}
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			recv := ex.Callee[:dot]
			meth := ex.Callee[dot+1:]
			if rty, ok2 := localTypes[recv]; ok2 {
				if isCapType(rty.Name) {
					if spec, ok3 := capMethodLookup(rty.Name, meth, ex.Span); ok3 {
						return spec.ret, true
					}
				}
				if mfn := c.resolveMethodByRecvType(rty, meth); mfn != nil {
					return mfn.RetType, true
				}
			}
		}
	}
	return TypeRef{}, false
}

func (c *Checker) resolveMethodByRecvType(rty TypeRef, meth string) *FnDecl {
	target := rty.Name + "." + meth
	if rty.Name == "Ref" {
		target = "Ref_" + rty.DType + "." + meth
	}
	if mfn, ok := c.funcs[target]; ok {
		return mfn
	}
	if rty.Name == "Ref" {
		if mfn, ok := c.funcs[rty.DType+"."+meth]; ok {
			return mfn
		}
	}
	suffix := "." + target
	for fnName, cand := range c.funcs {
		if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
			return cand
		}
	}
	if rty.Name == "Ref" {
		suffix2 := "." + rty.DType + "." + meth
		for fnName, cand := range c.funcs {
			if cand.Recv != nil && strings.HasSuffix(fnName, suffix2) {
				return cand
			}
		}
	}
	return nil
}

func (c *Checker) collectLocalTypesBestEffort(fn *FnDecl) map[string]TypeRef {
	localTypes := map[string]TypeRef{}
	if fn.Recv != nil {
		localTypes[fn.Recv.Name] = fn.Recv.Type
	}
	for _, p := range fn.Params {
		localTypes[p.Name] = p.Type
	}
	var scanDecls func([]Stmt)
	var scanExprClosures func(Expr)
	scanExprClosures = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *FnLitExpr:
			for _, p := range ex.Params {
				localTypes[p.Name] = p.Type
			}
			scanDecls(ex.Body)
		case *CallExpr:
			for _, a := range ex.Args {
				scanExprClosures(a.Expr)
			}
		case *BinaryExpr:
			scanExprClosures(ex.Left)
			scanExprClosures(ex.Right)
		case *UnaryExpr:
			scanExprClosures(ex.X)
		case *FieldExpr:
			scanExprClosures(ex.X)
		case *IndexExpr:
			scanExprClosures(ex.BaseExpr)
			scanExprClosures(ex.Index)
			for _, r := range ex.Rest {
				scanExprClosures(r)
			}
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				scanExprClosures(fld.Value)
			}
		}
	}
	scanDecls = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					localTypes[s.Name] = *s.Type
				} else if ty, ok := c.inferExprTypeBestEffort(s.Init, localTypes); ok {
					localTypes[s.Name] = ty
				}
				scanExprClosures(s.Init)
			case *AssignStmt:
				scanExprClosures(s.Value)
			case *ExprStmt:
				scanExprClosures(s.Expr)
			case *ReturnStmt:
				scanExprClosures(s.Value)
				for _, v := range s.Values {
					scanExprClosures(v)
				}
			case *MultiVarDeclStmt:
				if ce, ok := s.Init.(*CallExpr); ok {
					var rets []TypeRef
					if c.resolvedCalls != nil && c.resolvedCalls[ce] != nil {
						rets = c.resolvedCalls[ce].RetTypes
					} else if callee, ok2 := c.funcs[ce.Callee]; ok2 {
						rets = callee.RetTypes
					} else if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
						if rty, ok2 := localTypes[ce.Callee[:dot]]; ok2 {
							if mfn := c.resolveMethodByRecvType(rty, ce.Callee[dot+1:]); mfn != nil {
								rets = mfn.RetTypes
							} else if im := c.ifaces[rty.Name].method(ce.Callee[dot+1:]); im != nil {
								rets = im.RetTypes
							}
						}
					} else if ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout" {
						if len(ce.Args) >= 1 {
							if chTy, ok2 := c.inferExprTypeBestEffort(ce.Args[0].Expr, localTypes); ok2 && chTy.Name == "Chan" {
								rets = []TypeRef{c.elemType(chTy, ce.Span), {Name: "bool"}}
							}
						}
					}
					for i, nm := range s.Names {
						if i < len(rets) && nm != "_" {
							localTypes[nm] = rets[i]
						}
					}
				}
			case *WithStmt:
				if tty, ok := c.inferExprTypeBestEffort(s.Target, localTypes); ok {
					if tty.Name == "Mutex" && tty.DType != "" {
						localTypes[s.Name] = c.elemType(tty, s.Span)
					} else if tty.Name == "Ref" && tty.DType != "" {
						localTypes[s.Name] = TypeRef{Name: tty.DType, Span: s.Span}
					} else {
						localTypes[s.Name] = tty
					}
				}
				scanDecls(s.Body)
			case *IfStmt:
				scanDecls(s.Then)
				scanDecls(s.Else)
			case *WhileStmt:
				scanDecls(s.Body)
			case *RegionStmt:
				scanDecls(s.Body)
			case *GhostBlockStmt:
				scanDecls(s.Body)
			case *MatchStmt:
				ety, hasEty := c.inferExprTypeBestEffort(s.Expr, localTypes)
				for _, arm := range s.Arms {
					if arm.Binding != "" && arm.Binding != "_" && hasEty {
						if ed, ok := c.enums[ety.Name]; ok {
							for _, v := range ed.Variants {
								if v.Name == arm.Variant && v.HasType {
									localTypes[arm.Binding] = v.Type
									break
								}
							}
						}
					}
					scanDecls(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					scanDecls(sc.Body)
				}
			case *DeferStmt:
				scanDecls([]Stmt{s.Stmt})
			}
		}
	}
	scanDecls(fn.Body)
	return localTypes
}

// checkPureTransitive verifies that a @pure/@kernel function does not directly or transitively
// invoke any impure ambient builtin, extern "C" function, capability method, interface method,
// or indirect function value.
func (c *Checker) checkPureTransitive(root *FnDecl) *Diagnostic {
	visited := map[string]bool{}
	var walk func(fn *FnDecl, originSpan Span) *Diagnostic
	walk = func(fn *FnDecl, originSpan Span) *Diagnostic {
		if visited[fn.Name] {
			return nil
		}
		visited[fn.Name] = true
		if fn.Recv != nil && c.typeContainsCap(fn.Recv.Type, nil) {
			sp := fn.Recv.Span
			if fn != root && originSpan.Line > 0 {
				sp = originSpan
			}
			return &Diagnostic{
				ErrorCode:     "E106_IMPURE_EFFECT",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("@%s function %q cannot transitively call %q accepting capability type %q", root.Attr, root.Name, fn.Name, fn.Recv.Type.Name),
				SuggestedEdit: "remove the capability-bearing call or drop `@" + root.Attr + "`",
			}
		}
		for _, p := range fn.Params {
			if c.typeContainsCap(p.Type, nil) {
				sp := p.Span
				if fn != root && originSpan.Line > 0 {
					sp = originSpan
				}
				return &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("@%s function %q cannot transitively call %q accepting capability type %q", root.Attr, root.Name, fn.Name, p.Type.Name),
					SuggestedEdit: "remove the capability-bearing call or drop `@" + root.Attr + "`",
				}
			}
		}
		localTypes := c.collectLocalTypesBestEffort(fn)

		var found *Diagnostic
		var checkBody func([]Stmt)
		checkBody = func(stmts []Stmt) {
			walkCalls(stmts, func(ce *CallExpr) {
				if found != nil {
					return
				}
				sp := ce.Span
				if fn != root && originSpan.Line > 0 {
					sp = originSpan
				}
				if resolved := c.resolvedCalls[ce]; resolved != nil {
					if resolved.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E106_IMPURE_EFFECT",
							File:          c.file,
							Span:          sp,
							Message:       fmt.Sprintf("@%s function %q cannot call extern %q function %q", root.Attr, root.Name, resolved.ExternABI, resolved.Name),
							SuggestedEdit: "move FFI calls out of `@" + root.Attr + "` functions",
						}
						return
					}
					if d := walk(resolved, sp); d != nil {
						found = d
					}
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok {
					if callee.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E106_IMPURE_EFFECT",
							File:          c.file,
							Span:          sp,
							Message:       fmt.Sprintf("@%s function %q cannot call extern %q function %q", root.Attr, root.Name, callee.ExternABI, callee.Name),
							SuggestedEdit: "move FFI calls out of `@" + root.Attr + "` functions",
						}
						return
					}
					if d := walk(callee, sp); d != nil {
						found = d
					}
					return
				}
				// Check dot-calls: enum constructors, capability methods, interface methods, and struct methods.
				// Fail closed if receiver or target method cannot be statically resolved to a pure function.
				if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
					recv := ce.Callee[:dot]
					meth := ce.Callee[dot+1:]
					if _, isEnum := c.enums[recv]; isEnum {
						return
					}
					if lastDot := strings.LastIndexByte(ce.Callee, '.'); lastDot > 0 {
						if _, isEnum := c.enums[ce.Callee[:lastDot]]; isEnum {
							return
						}
					}
					if rty, ok := localTypes[recv]; ok {
						if isCapType(rty.Name) {
							found = &Diagnostic{
								ErrorCode:     "E106_IMPURE_EFFECT",
								File:          c.file,
								Span:          sp,
								Message:       fmt.Sprintf("@%s function %q cannot invoke capability method %s.%s", root.Attr, root.Name, rty.Name, meth),
								SuggestedEdit: "remove the capability call or drop `@" + root.Attr + "`",
							}
							return
						}
						if _, isIface := c.ifaces[rty.Name]; isIface {
							found = &Diagnostic{
								ErrorCode:     "E106_IMPURE_EFFECT",
								File:          c.file,
								Span:          sp,
								Message:       fmt.Sprintf("@%s function %q cannot invoke interface method %s.%s (dynamic dispatch may perform side effects)", root.Attr, root.Name, rty.Name, meth),
								SuggestedEdit: "use a concrete pure function instead of an interface call inside `@" + root.Attr + "`",
							}
							return
						}
						if mfn := c.resolveMethodByRecvType(rty, meth); mfn != nil {
							if d := walk(mfn, sp); d != nil {
								found = d
							}
							return
						}
					}
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot invoke unresolved method call %q (purity cannot be verified)", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "call a statically known pure function or drop `@" + root.Attr + "`",
					}
					return
				}
				// Indirect function-value calls may capture capabilities or perform side effects.
				if vty, ok := localTypes[ce.Callee]; ok && vty.Name == "Func" {
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot invoke indirect function value %q", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "call a concrete pure function directly or drop `@" + root.Attr + "`",
					}
					return
				}
				// A kernel gets a bare pointer and a length, so it has no capacity to read.
				if isImpureBuiltin(ce.Callee) || root.Attr == "kernel" && ce.Callee == "cap" {
					shown := ce.Callee
					if shown == weakGet {
						shown = "Weak.Value"
					}
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot perform side effect via %q", root.Attr, root.Name, shown),
						SuggestedEdit: "remove the side-effecting call or drop `@" + root.Attr + "` from the function signature",
					}
					return
				}
			})
		}
		checkBody(fn.Body)
		return found
	}
	return walk(root, root.Span)
}

func checkFile(f *File) *Diagnostic {
	return checkAndLower(f)
}

func checkFileEx(f *File, strictCaps bool) *Diagnostic {
	return checkAndLowerEx(f, strictCaps)
}

func checkFileRaw(f *File, strictCaps bool) *Diagnostic {
	f.ExprTypes = make(map[Expr]TypeRef)
	f.ResolvedCalls = make(map[*CallExpr]*FnDecl)
	f.methodValues = make(map[Expr]methodValue)
	f.packedCalls = make(map[Expr]int)
	c := &Checker{
		unit:          f,
		file:          f.Path,
		path:          f.Path,
		program:       f.Package == "" || f.Package == "main",
		structs:       make(map[string]*StructDecl),
		generic:       make(map[string]bool),
		enums:         make(map[string]*EnumDecl),
		ifaces:        make(map[string]*InterfaceDecl),
		funcs:         make(map[string]*FnDecl),
		strictCaps:    strictCaps,
		sandbox:       f.Sandbox,
		exprTypes:     f.ExprTypes,
		resolvedCalls: f.ResolvedCalls,
		valueUses:     &f.valueUses,
	}
	f.valueUses = nil
	f.errVars = map[Stmt][]errVar{}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			c.generic[sd.Name] = true
			continue
		}
		c.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			c.generic[ed.Name] = true
			continue
		}
		c.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		c.ifaces[id.Name] = id
	}
	if err := c.checkRecursiveValueTypes(f); err != nil {
		return err
	}
	if err := c.checkDeclTypes(f); err != nil {
		return err
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		if fn.Recv != nil {
			if ed := c.enums[fn.Recv.Type.Name]; ed != nil {
				if dot := strings.LastIndexByte(fn.Name, '.'); dot > 0 {
					mName := fn.Name[dot+1:]
					for _, v := range ed.Variants {
						if v.Name == mName {
							c.inFile(fn.File)
							return c.typeErr(fn.NameSpan, "method %q conflicts with variant %q of enum %q", fn.Name, v.Name, ed.Name)
						}
					}
				}
			}
		}
		c.funcs[fn.Name] = fn
	}
	for _, sd := range f.Structs {
		c.inFile(sd.File)
		c.pkg = sd.Pkg
		c.typeRulesDone = sd.Imported || len(sd.TypeParams) > 0
		for _, fld := range sd.Fields {
			if err := c.checkTypeRefContractPurity(fld.Type, "struct field type"); err != nil {
				return err
			}
		}
		c.typeRulesDone = false
		for _, inv := range sd.Invariants {
			extra := map[string]TypeRef{}
			if inv.Binder != "" {
				extra[inv.Binder] = TypeRef{Name: sd.Name}
			}
			if err := c.checkContractExprPurity(inv.Expr, "struct invariant", extra); err != nil {
				return err
			}
			if !sd.Imported && len(sd.TypeParams) == 0 {
				if err := c.checkContractTypes([]Contract{{Kind: "invariant", Expr: inv.Expr}}, extra); err != nil {
					return err
				}
			}
		}
	}
	for _, ed := range f.Enums {
		c.inFile(ed.File)
		c.pkg = ed.Pkg
		c.typeRulesDone = ed.Imported || len(ed.TypeParams) > 0
		for _, v := range ed.Variants {
			if err := c.checkTypeRefContractPurity(v.Type, "enum payload type"); err != nil {
				return err
			}
		}
		c.typeRulesDone = false
	}
	for _, id := range f.Interfaces {
		c.inFile(id.File)
		c.pkg = id.Pkg
		c.typeRulesDone = id.Imported
		for _, m := range id.Methods {
			extra := map[string]TypeRef{"result": m.RetType}
			for i, rt := range m.RetTypes {
				extra[fmt.Sprintf("r%d", i)] = rt
			}
			for _, p := range m.Params {
				extra[p.Name] = p.Type
				if err := c.checkTypeRefContractPurity(p.Type, "interface param type"); err != nil {
					return err
				}
			}
			if err := c.checkTypeRefContractPurity(m.RetType, "interface return type"); err != nil {
				return err
			}
			for _, ct := range m.Contracts {
				if err := c.checkContractExprPurity(ct.Expr, ct.Kind, extra); err != nil {
					return err
				}
			}
			if !id.Imported {
				if err := c.checkContractTypes(m.Contracts, extra); err != nil {
					return err
				}
			}
		}
		c.typeRulesDone = false
	}
	var bad []Diagnostic
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		c.inFile(fn.File)
		clean := *c
		if err := c.checkFn(fn); err != nil {
			bad = append(bad, err.each()...)
			*c = clean
		}
	}
	if len(bad) > 0 {
		return joinDiags(bad)
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		c.inFile(fn.File)
		if (fn.Attr == "pure" || fn.Attr == "kernel" || fn.Ghost) && !fn.Imported && fn.ExternABI == "" {
			kindLbl := "@" + fn.Attr
			if fn.Attr == "" {
				if fn.IsLemma {
					kindLbl = "lemma"
				} else {
					kindLbl = "ghost"
				}
			}
			for _, p := range fn.Params {
				if c.typeContainsCap(p.Type, nil) {
					return &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          p.Span,
						Message:       fmt.Sprintf("%s function %q cannot accept capability ticket %q", kindLbl, fn.Name, p.Type.Name),
						SuggestedEdit: "remove the capability parameter or drop `" + kindLbl + "`",
					}
				}
				if fn.Attr == "kernel" {
					okKernelParam := isIntType(p.Type.Name) || p.Type.Name == "f32" || p.Type.Name == "f64" || p.Type.Name == "bool" ||
						(p.Type.Name == "Slice" && (p.Type.DType == "f32" || p.Type.DType == "f64" || p.Type.DType == "u8" || isIntType(p.Type.DType)))
					if !okKernelParam {
						return &Diagnostic{
							ErrorCode:     "E108_KERNEL_UNSUPPORTED",
							File:          c.file,
							Span:          p.Span,
							Message:       fmt.Sprintf("@kernel function %q parameter %q has non-accelerator type %q", fn.Name, p.Name, p.Type.Name),
							SuggestedEdit: "use flat numeric scalars or slices ([]f32, []u8, []i64) in @kernel signatures",
						}
					}
				}
			}
			if err := c.checkPureTransitive(fn); err != nil {
				return err
			}
		}
	}
	if c.strictCaps {
		reachable := c.reachableImportedFuncs(f)
		for _, fn := range f.Funcs {
			c.inFile(fn.File)
			if c.sandbox != nil && fn.ExternABI != "" {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          fn.Span,
					Message:       fmt.Sprintf("extern %q declaration %q is forbidden in sandbox mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "remove extern FFI declarations from sandboxed code",
				}
			}
			if !fn.Imported || fn.ExternABI != "" || !reachable[fn.Name] {
				continue
			}
			localCalls, externRef := c.importedNameUses(fn)
			if externRef != nil {
				return externRef
			}
			var found *Diagnostic
			walkCalls(fn.Body, func(ce *CallExpr) {
				if found != nil {
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok {
					if callee.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E107_CAPABILITY_MISSING",
							File:          c.file,
							Span:          ce.Span,
							Message:       fmt.Sprintf("imported function %q calls extern %q function %q in strict capability mode", fn.Name, callee.ExternABI, callee.Name),
							SuggestedEdit: "remove ambient FFI calls from strict-capability packages",
						}
					}
					return
				}
				if strings.IndexByte(ce.Callee, '.') > 0 {
					return
				}
				// Built-in names always mean the built-in: a local that hides one was renamed.
				if localCalls[ce] && !isBuiltinName(ce.Callee) {
					return
				}
				if isAmbientImpureBuiltin(ce.Callee) {
					ticket := capTicketForBuiltin(ce.Callee)
					found = &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ce.Span,
						Message:       fmt.Sprintf("imported function %q calls ambient side-effect builtin %q without a %s capability ticket", fn.Name, ce.Callee, ticket),
						SuggestedEdit: fmt.Sprintf("update %q to accept a %s capability ticket instead of calling %q", fn.Name, ticket, ce.Callee),
					}
					return
				}
			})
			if found != nil {
				return found
			}
			impExtra := map[string]TypeRef{"result": fn.RetType}
			for _, p := range fn.Params {
				impExtra[p.Name] = p.Type
			}
			for _, ct := range fn.Contracts {
				if err := c.checkContractExprPurity(ct.Expr, "imported "+ct.Kind, impExtra); err != nil {
					return err
				}
			}
			// Under an active sandbox policy, also enforce capability method restrictions on imported packages
			// so a caller-supplied --dep-cert cannot smuggle denied capability calls past the sandbox.
			if c.sandbox != nil {
				if err := c.checkImportedSandboxCaps(fn); err != nil {
					return err
				}
			}
		}
	}
	c.file = f.Path
	if (f.Package == "" && c.funcs["main"] == nil) || (f.Package == "main" && len(f.Funcs) == 0) {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          Span{Line: 1, Col: 1},
			Message:       "missing entry point: `func main` is required",
			SuggestedEdit: "define `func main() i64` or declare a library package name",
		}
	}
	return nil
}

func (c *Checker) reachableImportedFuncs(f *File) map[string]bool {
	visited := make(map[string]bool)
	seenMeth := make(map[string]bool)
	var queue []*FnDecl
	enqueue := func(fn *FnDecl) {
		if fn == nil || visited[fn.Name] {
			return
		}
		visited[fn.Name] = true
		queue = append(queue, fn)
	}
	for _, fn := range f.Funcs {
		if !fn.Imported && fn.ExternABI == "" && len(fn.TypeParams) == 0 {
			enqueue(fn)
		}
	}
	enqueueMeth := func(meth string) {
		if meth == "" || seenMeth[meth] {
			return
		}
		seenMeth[meth] = true
		suffix := "." + meth
		for _, fn := range f.Funcs {
			if fn.Recv != nil && strings.HasSuffix(fn.Name, suffix) {
				enqueue(fn)
			}
		}
	}
	var walkStmts func([]Stmt)
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if fn, ok := c.funcs[ex.Name]; ok {
				enqueue(fn)
			}
		case *CallExpr:
			if fn, ok := c.funcs[ex.Callee]; ok {
				enqueue(fn)
			}
			if dot := strings.LastIndex(ex.Callee, "."); dot >= 0 {
				enqueueMeth(ex.Callee[dot+1:])
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				walkExpr(ex.BaseExpr)
			}
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *FieldExpr:
			walkExpr(ex.X)
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *FnLitExpr:
			walkStmts(ex.Body)
		}
	}
	walkStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walkStmts(sc.Body)
				}
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			}
		}
	}
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		for _, ct := range fn.Contracts {
			walkExpr(ct.Expr)
		}
		walkStmts(fn.Body)
	}
	for _, sd := range f.Structs {
		for _, inv := range sd.Invariants {
			walkExpr(inv.Expr)
		}
	}
	return visited
}

// importedNameUses resolves names in an imported body by scope: it returns the calls whose
// callee is a local in scope there, and an error for any use of an extern function as a value.
func (c *Checker) importedNameUses(fn *FnDecl) (map[*CallExpr]bool, *Diagnostic) {
	local := map[*CallExpr]bool{}
	idents := map[*string]Span{}
	forEachExpr(fn.Body, func(e Expr) {
		if id, ok := e.(*IdentExpr); ok {
			idents[&id.Name] = id.Span
		}
	})
	var found *Diagnostic
	r := &nameResolver{
		call: func(ce *CallExpr, inScope func(string) bool) {
			if inScope(ce.Callee) {
				local[ce] = true
			}
		},
		visit: func(p *string) {
			sp, isIdent := idents[p]
			if callee := c.funcs[*p]; found == nil && isIdent && callee != nil && callee.ExternABI != "" {
				found = &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("imported function %q uses extern %q function %q as a value in strict capability mode", fn.Name, callee.ExternABI, callee.Name),
					SuggestedEdit: "remove ambient FFI calls from strict-capability packages",
				}
			}
		},
	}
	r.fn(fn)
	return local, found
}

func (c *Checker) checkImportedSandboxCaps(fn *FnDecl) *Diagnostic {
	localTypes := c.collectLocalTypesBestEffort(fn)
	var found *Diagnostic
	walkCalls(fn.Body, func(ce *CallExpr) {
		if found != nil {
			return
		}
		if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
			recv := ce.Callee[:dot]
			meth := ce.Callee[dot+1:]
			if rty, ok := localTypes[recv]; ok && isCapType(rty.Name) {
				if diag := c.sandbox.checkCapMethod(rty.Name, meth, c.file, ce.Span); diag != nil {
					found = diag
				}
			}
		}
	})
	return found
}

func fnHasClosure(stmts []Stmt) bool {
	found := false
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch ex := e.(type) {
		case *FnLitExpr:
			found = true
		case *CallExpr:
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			walkExpr(ex.BaseExpr)
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		}
	}
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					walkStmts(sc.Body)
				}
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			}
		}
	}
	walkStmts(stmts)
	return found
}

func (c *Checker) pushBlockDecls(initial map[string]Span) {
	m := make(map[string]Span, len(initial))
	for k, v := range initial {
		m[k] = v
	}
	c.blockDecls = append(c.blockDecls, m)
}

func (c *Checker) popBlockDecls() {
	if len(c.blockDecls) > 0 {
		c.blockDecls = c.blockDecls[:len(c.blockDecls)-1]
	}
}

func (c *Checker) declareInBlock(name string, sp Span) *Diagnostic {
	if name == "" || name == "_" || len(c.blockDecls) == 0 {
		return nil
	}
	cur := c.blockDecls[len(c.blockDecls)-1]
	if prev, dup := cur[name]; dup {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("duplicate variable declaration %q in the same block (previously declared at line %d)", name, prev.Line),
			SuggestedEdit: fmt.Sprintf("assign to %q with `=` instead of redeclaring it, or use a distinct name", name),
		}
	}
	cur[name] = sp
	return nil
}

func (c *Checker) checkScopedBlock(stmts []Stmt, initial map[string]Span) *Diagnostic {
	saved := make(map[string]*varInfo, len(c.vars))
	for k, v := range c.vars {
		saved[k] = v
	}
	c.pushBlockDecls(initial)
	outErr := c.checkBody(stmts)
	c.popBlockDecls()
	c.vars = saved
	return outErr
}

func (c *Checker) checkFn(fn *FnDecl) *Diagnostic {
	if fn.ExternABI != "" {
		return nil
	}
	if fn.Imported {
		if !c.unit.readImported && !fnHasClosure(fn.Body) && !stmtsHaveTry(fn.Body) && !c.mayUseFuncValue(fn) {
			return nil
		}
		// Closures need their captures, methods as values their type, `?` and `??` the types of their values, emit-gno every call.
		prevStrict := c.strictCaps
		prevPol := c.sandbox
		c.strictCaps = false
		c.lenient = true
		c.sandbox = nil
		c.cur, c.top = fn, fn
		c.vars = make(map[string]*varInfo)
		c.blockDecls = nil
		for _, p := range fn.Params {
			sd := 1
			if p.Mode == ModeMut {
				sd = 0
			}
			mcd := 0
			if p.Type.Scoped && p.Mode != ModeMut {
				mcd = 1
			}
			c.vars[p.Name] = &varInfo{
				ty:              p.Type,
				mutable:         p.Mode == ModeMut,
				ghost:           fn.Ghost || p.Ghost,
				isMutParam:      p.Mode == ModeMut,
				isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
				scopeDepth:      sd,
				maxCaptureDepth: mcd,
			}
		}
		for _, st := range fn.Body {
			_ = c.checkStmt(st)
		}
		c.strictCaps = prevStrict
		c.lenient = false
		c.sandbox = prevPol
		return nil
	}
	c.cur, c.top = fn, fn
	c.vars = make(map[string]*varInfo)
	c.blockDecls = nil
	prevInGhost := c.inGhost
	c.inGhost = fn.Ghost
	defer func() { c.inGhost = prevInGhost }()
	paramDecls := make(map[string]Span, len(fn.Params))
	sigCap := c.paramsHaveCap(fn.Params)
	for _, p := range fn.Params {
		sd := 1
		if p.Mode == ModeMut {
			sd = 0
		}
		mcd := 0
		if p.Type.Scoped && p.Mode != ModeMut {
			mcd = 1
		}
		c.vars[p.Name] = &varInfo{
			ty:              p.Type,
			mutable:         p.Mode == ModeMut,
			ghost:           fn.Ghost || p.Ghost,
			isMutParam:      p.Mode == ModeMut,
			isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
			scopeDepth:      sd,
			maxCaptureDepth: mcd,
			capturesCap:     sigCap,
			capFixed:        p.Mode == ModeMut,
		}
		paramDecls[p.Name] = p.Span
	}
	c.pushBlockDecls(paramDecls)
	defer c.popBlockDecls()
	for _, p := range fn.Params {
		if err := c.checkTypeRefContractPurity(p.Type, "parameter type"); err != nil {
			return err
		}
	}
	if err := c.checkTypeRefContractPurity(fn.RetType, "return type"); err != nil {
		return err
	}
	for _, rt := range fn.RetTypes {
		if err := c.checkTypeRefContractPurity(rt, "return type"); err != nil {
			return err
		}
	}
	retExtra := map[string]TypeRef{"result": fn.RetType}
	for i, rt := range fn.RetTypes {
		retExtra[fmt.Sprintf("r%d", i)] = rt
	}
	for _, ct := range fn.Contracts {
		if err := c.checkContractExprPurity(ct.Expr, ct.Kind, retExtra); err != nil {
			return err
		}
		if err := c.checkContractClause(ct.Expr, retExtra); err != nil {
			return err
		}
	}
	if err := c.checkContractTypes(fn.Contracts, retExtra); err != nil {
		return err
	}
	if err := c.checkBody(fn.Body); err != nil {
		return err
	}
	if err := c.checkExits(fn, fn.Span); err != nil {
		return err
	}
	if err := c.checkSecretFlow(fn); err != nil {
		return err
	}
	return nil
}

// checkBody checks the statements of a block. After an error it goes on with those
// that do not use a name the failed statement declares, so each error stands on its own.
func (c *Checker) checkBody(body []Stmt) *Diagnostic {
	var bad []Diagnostic
	unknown := map[string]bool{}
	for _, st := range body {
		if len(unknown) > 0 && usesAny(st, unknown) {
			declaredBy(st, unknown)
			continue
		}
		clean := *c
		err := c.checkStmt(st)
		if err == nil {
			continue
		}
		bad = append(bad, err.each()...)
		*c = clean
		for _, vi := range c.vars {
			vi.lockedMut, vi.lockedRead = false, false // a `with` that failed inside
		}
		declaredBy(st, unknown)
	}
	return joinDiags(bad)
}

// declaredBy adds the names that st declares for the statements after it.
func declaredBy(st Stmt, names map[string]bool) {
	switch s := st.(type) {
	case *VarDeclStmt:
		names[s.Name] = true
	case *MultiVarDeclStmt:
		for _, nm := range s.Names {
			names[nm] = true
		}
	}
}

// usesAny reports whether st mentions one of names.
func usesAny(st Stmt, names map[string]bool) bool {
	found := false
	see := func(nm string) { found = found || names[head(nm)] }
	visitStmts([]Stmt{st}, func(e Expr) {
		see(exprBaseName(e))
		if ce, ok := e.(*CallExpr); ok {
			see(ce.Callee)
		}
	}, func(s Stmt) {
		switch x := s.(type) {
		case *AssignStmt:
			see(x.Name)
		case *MultiAssignStmt:
			for _, nm := range x.Names {
				see(nm)
			}
		case *IndexAssignStmt:
			see(x.Base)
		case *FieldAssignStmt:
			see(x.Base)
		}
	})
	return found
}

// idmapInContainer reports an IdMap used as a slice/map/channel element (unsupported).
func idmapInContainer(tr TypeRef) bool {
	switch tr.Name {
	case "Slice", "Map", "Chan", "Mutex":
		for _, part := range strings.Split(tr.DType, ":") {
			if part == "IdMap" {
				return true
			}
		}
	}
	for _, in := range tr.Inner {
		if in != nil && idmapInContainer(*in) {
			return true
		}
	}
	return false
}

func (c *Checker) idmapContainerErr(tr TypeRef) *Diagnostic {
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: tr.Span,
		Message:       fmt.Sprintf("IdMap cannot be an element of %s", formatTypeRefShort(tr)),
		SuggestedEdit: "wrap the IdMap in a struct field or keep it in a variable"}
}

func (c *Checker) checkTypeRefContractPurity(tr TypeRef, where string) *Diagnostic {
	if idmapInContainer(tr) {
		return c.idmapContainerErr(tr)
	}
	if tr.ResourceInv != nil {
		extra := map[string]TypeRef{}
		if tr.ResourceInv.Binder != "" && tr.DType != "" {
			extra[tr.ResourceInv.Binder] = TypeRef{Name: tr.DType}
		}
		if len(tr.Inner) > 0 && tr.Inner[0] != nil {
			extra[tr.ResourceInv.Binder] = *tr.Inner[0]
		}
		if err := c.checkContractExprPurity(tr.ResourceInv.Expr, where+" invariant", extra); err != nil {
			return err
		}
		if err := c.checkRulesInType([]Contract{{Kind: "invariant", Expr: tr.ResourceInv.Expr}}, extra); err != nil {
			return err
		}
	}
	if len(tr.FnContracts) > 0 {
		extra := map[string]TypeRef{}
		for i, pn := range tr.FnParamNames {
			if i < len(tr.FnParams) && pn != "" {
				extra[pn] = tr.FnParams[i]
			}
		}
		if tr.FnRet != nil {
			extra["result"] = *tr.FnRet
		}
		for _, ct := range tr.FnContracts {
			if err := c.checkContractExprPurity(ct.Expr, where+" "+ct.Kind, extra); err != nil {
				return err
			}
		}
		if err := c.checkRulesInType(tr.FnContracts, extra); err != nil {
			return err
		}
	}
	for _, fp := range tr.FnParams {
		if err := c.checkTypeRefContractPurity(fp, where); err != nil {
			return err
		}
	}
	if tr.FnRet != nil {
		if err := c.checkTypeRefContractPurity(*tr.FnRet, where); err != nil {
			return err
		}
	}
	for _, inner := range tr.Inner {
		if inner != nil {
			if err := c.checkTypeRefContractPurity(*inner, where); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkRulesInType type-checks rules written inside a type; their own names hide outer ones.
func (c *Checker) checkRulesInType(cts []Contract, own map[string]TypeRef) *Diagnostic {
	if c.lenient || c.typeRulesDone {
		return nil
	}
	saved := c.vars
	c.vars = make(map[string]*varInfo, len(saved)+len(own))
	for n, vi := range saved {
		c.vars[n] = vi
	}
	for n, ty := range own {
		c.vars[n] = &varInfo{ty: ty}
	}
	defer func() { c.vars = saved }()
	return c.checkContractTypes(cts, nil)
}

// checkContractExprPurity ensures specification/contract expressions (`requires`, `ensures`,
// `invariant`, `decreases`, `proof_assert`) never invoke ambient side-effect builtins,
// `extern "C"`, capability methods, interface methods, indirect closures, or impure user functions.
func (c *Checker) checkContractExprPurity(e Expr, where string, extraTypes map[string]TypeRef) *Diagnostic {
	if e == nil {
		return nil
	}
	var found *Diagnostic
	deny := func(sp Span, msg string) {
		if found != nil {
			return
		}
		code := "E106_IMPURE_EFFECT"
		if c.sandbox != nil {
			code = "E108_SANDBOX_CAP_DENIED"
		} else if c.strictCaps {
			code = "E107_CAPABILITY_MISSING"
		}
		found = &Diagnostic{
			ErrorCode:     code,
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("%s contract cannot invoke side-effecting/impure %s", where, msg),
			SuggestedEdit: "keep contract expressions pure and free of I/O, filesystem, network, clock, or FFI calls",
		}
	}
	lookupVarType := func(name string) (TypeRef, bool) {
		if c.vars != nil {
			if vi, ok := c.vars[name]; ok {
				return vi.ty, true
			}
		}
		if extraTypes != nil {
			if ty, ok := extraTypes[name]; ok {
				return ty, true
			}
		}
		return TypeRef{}, false
	}
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found != nil {
			return
		}
		switch x := ex.(type) {
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *TryExpr:
			walk(x.X)
		case *CoalesceExpr:
			walk(x.Left)
			walk(x.Right)
		case *IndexExpr:
			walk(x.BaseExpr)
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *FieldExpr:
			walk(x.X)
		case *SliceExpr:
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				walk(fld.Value)
			}
		case *QuantExpr:
			walk(x.Collection)
			walk(x.Where)
			walk(x.Body)
		case *FnLitExpr:
			deny(x.Span, "closure literal")
		case *CallExpr:
			for _, a := range x.Args {
				walk(a.Expr)
			}
			if found != nil {
				return
			}
			if x.Callee == "old" || x.Callee == "ite" {
				return
			}
			if callee, ok := c.funcs[x.Callee]; ok {
				if callee.ExternABI != "" {
					deny(x.Span, fmt.Sprintf("extern %q function %q", callee.ExternABI, callee.Name))
					return
				}
				if d := c.checkPureTransitive(callee); d != nil {
					deny(x.Span, fmt.Sprintf("function %q (%s)", callee.Name, d.Message))
					return
				}
				return
			}
			if dot := strings.IndexByte(x.Callee, '.'); dot > 0 {
				recv := x.Callee[:dot]
				meth := x.Callee[dot+1:]
				if _, isEnum := c.enums[recv]; isEnum {
					return
				}
				if lastDot := strings.LastIndexByte(x.Callee, '.'); lastDot > 0 {
					if _, isEnum := c.enums[x.Callee[:lastDot]]; isEnum {
						return
					}
				}
				if rty, ok := lookupVarType(recv); ok {
					if isCapType(rty.Name) {
						deny(x.Span, fmt.Sprintf("capability method %s.%s", rty.Name, meth))
						return
					}
					if _, isIface := c.ifaces[rty.Name]; isIface {
						deny(x.Span, fmt.Sprintf("interface method %s.%s", rty.Name, meth))
						return
					}
					target := rty.Name + "." + meth
					if rty.Name == "Ref" {
						target = "Ref_" + rty.DType + "." + meth
					}
					mfn, ok2 := c.funcs[target]
					if !ok2 && rty.Name == "Ref" {
						mfn, ok2 = c.funcs[rty.DType+"."+meth]
					}
					if !ok2 {
						suffix := "." + target
						for fnName, cand := range c.funcs {
							if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
								mfn = cand
								ok2 = true
								break
							}
						}
					}
					if ok2 {
						if mfn.ExternABI != "" {
							deny(x.Span, fmt.Sprintf("extern %q method %s", mfn.ExternABI, target))
							return
						}
						if d := c.checkPureTransitive(mfn); d != nil {
							deny(x.Span, fmt.Sprintf("method %s (%s)", target, d.Message))
							return
						}
						return
					}
				}
				deny(x.Span, fmt.Sprintf("unresolved/impure call %q", x.Callee))
				return
			}
			if vty, ok := lookupVarType(x.Callee); ok && vty.Name == "Func" {
				deny(x.Span, fmt.Sprintf("indirect function value %q", x.Callee))
				return
			}
			if isImpureBuiltin(x.Callee) || isAmbientImpureBuiltin(x.Callee) {
				deny(x.Span, fmt.Sprintf("builtin %q", x.Callee))
				return
			}
		}
	}
	walk(e)
	return found
}

// checkNoGhostInExpr enforces strict ghost non-interference: non-ghost runtime expressions
// must not read any ghost variable/parameter or call any ghost/lemma function.
func (c *Checker) checkNoGhostInExpr(e Expr, where string) *Diagnostic {
	if e == nil || c.inGhost || c.inSpecExpr {
		return nil
	}
	var found *Diagnostic
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found != nil {
			return
		}
		switch x := ex.(type) {
		case *IdentExpr:
			if vi, ok := c.vars[x.Name]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be used in %s", x.Name, where),
					SuggestedEdit: "restrict ghost variables to `ghost { ... }`, `ghost var`, `lemma`, `proof_assert`, or specifications",
				}
			}
		case *UnaryExpr:
			walk(x.X)
		case *TryExpr:
			walk(x.X)
		case *CoalesceExpr:
			walk(x.Left)
			walk(x.Right)
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *FieldExpr:
			walk(x.X)
		case *IndexExpr:
			if x.BaseExpr != nil {
				walk(x.BaseExpr)
			} else if vi, ok := c.vars[x.Base]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be indexed in %s", x.Base, where),
					SuggestedEdit: "move ghost reads into `ghost { ... }` or specifications",
				}
				return
			}
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *SliceExpr:
			if vi, ok := c.vars[x.Base]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be sliced in %s", x.Base, where),
					SuggestedEdit: "move ghost reads into `ghost { ... }` or specifications",
				}
				return
			}
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walk(f.Value)
			}
		case *CallExpr:
			if x.Callee == "proof_assert" || x.Callee == "unfold" || x.Callee == "fold" {
				return
			}
			if callee, ok := c.funcs[x.Callee]; ok && callee.Ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost/lemma function %q cannot be called inside %s", callee.Name, where),
					SuggestedEdit: "call lemmas as standalone proof statements or inside `ghost { ... }` / contracts",
				}
				return
			}
			callee := c.funcs[x.Callee]
			for i, a := range x.Args {
				if callee != nil && i < len(callee.Params) && callee.Params[i].Ghost {
					continue
				}
				walk(a.Expr)
			}
		}
	}
	walk(e)
	return found
}

func (c *Checker) findMethod(structName, methName string) *FnDecl {
	if fn, ok := c.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := c.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func typeRefExactEqual(a, b TypeRef) bool {
	if a.Name != b.Name || a.DType != b.DType || !sameElemFuncs(a, b) || !sameElemFuncs(b, a) {
		return false
	}
	if a.Name == "Func" {
		if a.Scoped != b.Scoped || len(a.FnParams) != len(b.FnParams) {
			return false
		}
		for i := range a.FnParams {
			if !typeRefExactEqual(a.FnParams[i], b.FnParams[i]) {
				return false
			}
		}
		if (a.FnRet == nil) != (b.FnRet == nil) {
			return false
		}
		if a.FnRet != nil && !typeRefExactEqual(*a.FnRet, *b.FnRet) {
			return false
		}
	}
	return true
}

// funcSigMatches reports whether a function value of type a may stand where b is expected.
// Where b lends a closure (`scoped`), a must not keep it.
func funcSigMatches(a, b TypeRef) bool {
	if a.DType == "?" || b.DType == "?" {
		return true
	}
	if len(a.FnParams) != len(b.FnParams) {
		return false
	}
	same := func(x, y TypeRef) bool {
		if isVoid(x) || isVoid(y) {
			return isVoid(x) && isVoid(y)
		}
		return x.Name == y.Name && (x.Name == "Func" && funcSigMatches(x, y) || x.Name != "Func" && x.DType == y.DType && sameElemFuncs(x, y))
	}
	for i := range a.FnParams {
		// b's arguments go into a's parameters
		if !same(b.FnParams[i], a.FnParams[i]) || b.FnParams[i].Scoped && !a.FnParams[i].Scoped {
			return false
		}
	}
	ar, br := TypeRef{}, TypeRef{}
	if a.FnRet != nil {
		ar = *a.FnRet
	}
	if b.FnRet != nil {
		br = *b.FnRet
	}
	return same(ar, br) && !(ar.Scoped && !br.Scoped)
}

// keepsWhatIsLent reports whether got lacks the `scoped` mark on a parameter where want has it.
func keepsWhatIsLent(got, want TypeRef) bool {
	for i, p := range want.FnParams {
		if p.Scoped && !got.FnParams[i].Scoped {
			return true
		}
	}
	return false
}

// formatParamType is formatTypeRefShort for a parameter, with its `scoped` mark.
func formatParamType(t TypeRef) string {
	if t.Scoped {
		return "scoped " + formatTypeRefShort(t)
	}
	return formatTypeRefShort(t)
}

func formatTypeRefShort(t TypeRef) string {
	if t.Name == "" {
		return "void"
	}
	if t.Name == "Func" && t.DType != "?" {
		var ps []string
		for _, p := range t.FnParams {
			ps = append(ps, formatParamType(p))
		}
		out := "func(" + strings.Join(ps, ", ") + ")"
		if t.FnRet != nil && !isVoid(*t.FnRet) {
			out += " " + formatTypeRefShort(*t.FnRet)
		}
		return out
	}
	if holdsFunc(t) { // the short key says only "Func"
		var in []string
		for _, x := range t.Inner {
			in = append(in, formatTypeRefShort(*x))
		}
		if t.Name == "Slice" {
			return "[]" + in[0]
		}
		return t.Name + "[" + strings.Join(in, ", ") + "]"
	}
	if t.DType != "" {
		of := func(key string) string { return formatTypeRefShort(parseContainerElemKey(key, t.Span)) }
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

// checkAssignType rejects incompatible type assignments that would cause C type confusion
// (e.g., assigning i64 to Map[K,V]/Slice/str/struct/enum/Func/Chan/Mutex/Ref, or mismatched container types).
func (c *Checker) checkAssignType(got, want TypeRef, sp Span, where string) *Diagnostic {
	if got.Name == "" || want.Name == "" {
		return nil
	}
	if got.Name == "nil" {
		switch want.Name {
		case "Ref", "Slice", "Map", "Chan", "Mutex", "Func":
			return nil
		}
		if _, isIface := c.ifaces[want.Name]; isIface {
			return nil
		}
		return &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      sp,
			Message:   fmt.Sprintf("type mismatch in %s: cannot assign nil to non-nullable type %s", where, formatTypeRefShort(want)),
		}
	}
	if _, isIface := c.ifaces[want.Name]; isIface {
		return nil
	}
	mismatch := func(hint string) *Diagnostic {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("type mismatch in %s: cannot assign %s to %s", where, formatTypeRefShort(got), formatTypeRefShort(want)),
			SuggestedEdit: hint,
		}
	}
	if !sameElemFuncs(got, want) {
		return mismatch("make the functions inside agree, `scoped` marks included")
	}
	switch want.Name {
	case "Chan", "Mutex":
		if got.Name != want.Name || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch(fmt.Sprintf("construct a typed handle with `make(%s, ...)` instead of an untyped handle", formatTypeRefShort(want)))
		}
	case "Ref":
		if got.Name != "Ref" || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "Map", "Slice":
		if got.Name != want.Name || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "str", "Func", "IdMap", weakCell:
		if got.Name != want.Name || (want.Name == "Func" && !funcSigMatches(got, want)) {
			if got.Name == "Func" && want.Name == "Func" && funcSigMatches(want, got) && keepsWhatIsLent(got, want) {
				d := mismatch("mark the parameter `scoped` too")
				d.Message += " (it may keep the closure, which is only lent here)"
				return d
			}
			return mismatch("")
		}
	case "bool":
		if got.Name != "bool" {
			return mismatch(boolHint(got.Name))
		}
	default:
		if isIntType(want.Name) || want.Name == "f32" || want.Name == "f64" {
			if got.Name == "bool" {
				return mismatch("choose the number with an `if`")
			}
			if !isNumType(got.Name) {
				return mismatch("")
			}
			return nil
		}
		if isCapType(want.Name) || c.structs[want.Name] != nil || c.enums[want.Name] != nil {
			if got.Name != want.Name {
				return mismatch("")
			}
		}
	}
	return nil
}

// ifaceNeedsRef returns the first implementing method of struct sn for interface id
// that requires a Ref[sn] receiver (mut receiver or Ref[sn] receiver), or nil if plain sn suffices.
func ifaceNeedsRef(funcs map[string]*FnDecl, sn string, id *InterfaceDecl) (*FnDecl, string) {
	if id == nil {
		return nil, ""
	}
	for _, m := range id.Methods {
		mfn := funcs[sn+"."+m.Name]
		if mfn == nil {
			mfn = funcs["Ref_"+sn+"."+m.Name]
		}
		if mfn == nil || len(mfn.Params) == 0 {
			continue
		}
		if mfn.Params[0].Mode == ModeMut {
			return mfn, m.Name
		}
		if mfn.Params[0].Type.Name == "Ref" {
			return mfn, m.Name
		}
	}
	return nil, ""
}

// isMutRootExpr reports whether e accesses a `mut` parameter or receiver (including fields, elements, or `with mut` projections).
func (c *Checker) isMutRootExpr(e Expr) bool {
	id := rootIdent(e)
	if id == nil {
		return false
	}
	vi := c.vars[id.Name]
	for vi != nil && vi.scopedProj && vi.projRoot != "" {
		vi = c.vars[vi.projRoot]
	}
	return vi != nil && vi.isMutParam
}

func (c *Checker) checkIfaceSatisfied(e Expr, concrete TypeRef, ifaceName string, sp Span) *Diagnostic {
	id, ok := c.ifaces[ifaceName]
	if !ok {
		return nil
	}
	if concrete.Name == "" || concrete.Name == ifaceName || concrete.Name == "nil" {
		return nil
	}
	sn := concrete.Name
	if concrete.Name == "Ref" {
		sn = concrete.DType
	}
	if c.ifaces[sn] != nil {
		return &Diagnostic{
			ErrorCode:     "E209_MISSING_METHOD",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("a value of interface %q cannot become a value of interface %q", sn, ifaceName),
			SuggestedEdit: fmt.Sprintf("make the %s from the value of its own type, or take a %s here", ifaceName, sn),
		}
	}
	nonStructDiag := func() *Diagnostic {
		w := writtenType(concrete)
		return &Diagnostic{
			ErrorCode:     "E209_MISSING_METHOD",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("type %q cannot implement interface %q: only structs and Ref[Struct] satisfy interfaces", w, ifaceName),
			SuggestedEdit: fmt.Sprintf("wrap %s in a struct to satisfy %s", w, ifaceName),
		}
	}
	if len(id.Methods) == 0 && c.structs[sn] == nil {
		return nonStructDiag()
	}
	for _, m := range id.Methods {
		mfn := c.findMethod(sn, m.Name)
		// A private method counts only for an interface of the same package.
		if !isPublic(m.Name) && (mfn == nil || mfn.Pkg != id.Pkg) {
			if err := c.checkIfaceMethodVisible(id, m.Name, sp); err != nil {
				return err
			}
			if err := c.checkFnVisible(mfn, sp); err != nil {
				return err
			}
		}
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) {
			return &Diagnostic{
				ErrorCode:     "E209_MISSING_METHOD",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q does not implement interface %q: missing method %q", sn, ifaceName, m.Name),
				SuggestedEdit: fmt.Sprintf("implement `func (x %s) %s(...)`", sn, m.Name),
			}
		}
		if c.structs[sn] == nil {
			return nonStructDiag()
		}
		if concrete.Name != "Ref" && len(mfn.Params) > 0 && (mfn.Params[0].Mode == ModeMut || mfn.Params[0].Type.Name == "Ref") {
			w := writtenType(concrete)
			recvDesc := "a mut receiver"
			if mfn.Params[0].Mode != ModeMut {
				recvDesc = fmt.Sprintf("a Ref[%s] receiver", w)
			}
			hint := fmt.Sprintf("declare the value as a Ref (`var x = new(%s{...})`) at the owner (`new(v)` copies `v`), do not forward a Ref parameter into a mut-method interface, and read updated slice fields back from the Ref", w)
			if c.isMutRootExpr(e) {
				hint = fmt.Sprintf("take `%s` directly or hold `Ref[%s]` at the owner (required for foreign structs with private fields and hot loops); as a last resort, allocate `r := new(v)`, call the interface, and copy back every changed field before any `?` or `return` (copies slice fields per call)", ifaceName, w)
			}
			return &Diagnostic{
				ErrorCode:     "E209_MISSING_METHOD",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q does not implement interface %q: method %q has %s (use Ref[%s])", w, ifaceName, m.Name, recvDesc, w),
				SuggestedEdit: hint,
			}
		}
		for i, mp := range m.Params {
			cp := mfn.Params[i+1]
			if cp.Mode != mp.Mode || !typeRefExactEqual(cp.Type, mp.Type) {
				return &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("type %q method %q does not match interface %q: parameter %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatParamType(mp.Type), formatParamType(cp.Type)),
					SuggestedEdit: fmt.Sprintf("change parameter %d of `%s.%s` to `%s`", i+1, sn, m.Name, formatTypeRefShort(mp.Type)),
				}
			}
		}
		if !typeRefExactEqual(mfn.RetType, m.RetType) || len(mfn.RetTypes) != len(m.RetTypes) {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q method %q does not match interface %q: return type expects %s, got %s", sn, m.Name, ifaceName, formatTypeRefShort(m.RetType), formatTypeRefShort(mfn.RetType)),
				SuggestedEdit: fmt.Sprintf("change return type of `%s.%s` to `%s`", sn, m.Name, formatTypeRefShort(m.RetType)),
			}
		}
		as := fmt.Sprintf("the interface method `%s.%s`", ifaceName, m.Name)
		if d := c.secretResultHidden(mfn, sp, as); d != nil {
			return d
		}
		if d := c.checkGhostCallee(mfn, sp, as); d != nil {
			return d
		}
		for i := range m.RetTypes {
			if !typeRefExactEqual(mfn.RetTypes[i], m.RetTypes[i]) {
				return &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      sp,
					Message:   fmt.Sprintf("type %q method %q does not match interface %q: return value %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatTypeRefShort(m.RetTypes[i]), formatTypeRefShort(mfn.RetTypes[i])),
				}
			}
		}
		// Prevent capability-capturing closure smuggling through interface erasure:
		// a capability-bearing concrete receiver could return a closure capturing its
		// capability field, which the interface call site would then treat as untainted.
		if c.typeContainsCap(concrete, nil) && !c.paramsHaveCap(m.Params) {
			retHasFunc := c.typeContainsFunc(m.RetType, nil)
			for _, rt := range m.RetTypes {
				if c.typeContainsFunc(rt, nil) {
					retHasFunc = true
					break
				}
			}
			if retHasFunc {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_VIOLATION",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("capability-bearing type %q cannot satisfy interface %q: method %q returns a function value without taking a capability parameter", sn, ifaceName, m.Name),
					SuggestedEdit: "pass the required capability explicitly to the interface method instead of hiding it inside a returned closure",
				}
			}
		}
	}
	return nil
}

// refAddrDiag refuses an operation that would expose a Ref's heap address,
// which differs per run and must never reach consensus.
func (c *Checker) refAddrDiag(sp Span, what string) *Diagnostic {
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message:       what + ": a Ref[T] heap address differs per run (only == and != on Refs are allowed)",
		SuggestedEdit: "compare with == / != (or is_nil); use an IdMap or an explicit id field for identity keys"}
}

// checkRefBuiltinArgs fails closed: a builtin may take a Ref[T] argument only
// where the slot holds a heap reference, never a number, bool or str.
func (c *Checker) checkRefBuiltinArgs(callee string, args []CallArg, argTypes []TypeRef) *Diagnostic {
	scalarSlot := func(t TypeRef) bool {
		return isIntType(t.Name) || t.Name == "f32" || t.Name == "f64" || t.Name == "bool" || t.Name == "str"
	}
	for i, at := range argTypes {
		if at.Name != "Ref" {
			continue
		}
		ok := false
		switch callee {
		case "is_nil", "thread_spawn", "chan_send", "chan_try_send", "mutex_set", "assert", "proof_assert",
			"old", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold", "declassify":
			ok = true
		case "idmap_put", "idmap_get", weakGet:
			ok = i == 1
		case weakNew:
			ok = i == 0
		case sliceLit:
			ok = true // the element type was checked
		case "push", "append":
			ok = i == 1 && len(argTypes) > 0 && argTypes[0].Name == "Slice" &&
				!scalarSlot(c.elemTypeFromKey(argTypes[0].DType, at.Span))
		case "map_set", "map_get", "map_has", "map_del":
			if i >= 1 && i <= 2 && len(argTypes) > 0 && argTypes[0].Name == "Map" {
				kv := strings.SplitN(argTypes[0].DType, ":", 2)
				if i == 1 {
					ok = !scalarSlot(c.elemTypeFromKey(kv[0], at.Span))
				} else {
					ok = callee == "map_set" && !scalarSlot(c.mapValType(argTypes[0].DType, at.Span))
				}
			}
		}
		if !ok {
			return c.refAddrDiag(args[i].Span, fmt.Sprintf("cannot pass Ref[T] to %s", callee))
		}
	}
	return c.checkBuiltinSlots(callee, args, argTypes)
}

// isNumSlotType: an integer or float type (unknown "" is left to later checks).
func isNumSlotType(t TypeRef) bool {
	return t.Name == "" || isIntType(t.Name) || t.Name == "f32" || t.Name == "f64"
}

// checkContractClause type-checks a requires/ensures clause with the same
// expression checker as the body, with `result` / `rN` bound to the results.
func (c *Checker) checkContractClause(e Expr, extra map[string]TypeRef) *Diagnostic {
	added := []string{}
	for n, t := range extra {
		if _, ok := c.vars[n]; !ok && t.Name != "" {
			c.vars[n] = &varInfo{ty: t, ghost: true}
			added = append(added, n)
		}
	}
	prevSpec := c.inSpecExpr
	c.inSpecExpr = true
	_, err := c.checkExpr(e)
	c.inSpecExpr = prevSpec
	for _, n := range added {
		delete(c.vars, n)
	}
	return err
}

// builtinSlotSigs declares each builtin's argument slots: 'n' number, 's' str,
// 'c' Chan[T] or legacy number handle, 'x' checked elsewhere (element/key/value/handle slots, polymorphic args).
var builtinSlotSigs = map[string]string{
	"rsqrt": "n", "sqrt": "n", "exp": "n", "log": "n", "cos": "n", "sin": "n", "pow": "nn",
	"f32_to_bits": "n", "f32_from_bits": "n", "f64_to_bits": "n", "f64_from_bits": "n",
	"f64_to_str": "n", "f64_is_nan": "n", "f64_is_inf": "n", "f64_inf": "n",
	"wrap_add": "nn", "wrap_sub": "nn", "wrap_mul": "nn",
	"i64_to_str": "n", "print_i64": "n", "print_f32": "n", "print_f64": "n", "print_byte": "n",
	"print_str": "s", "args_get": "n", "sleep_ms": "n",
	"str_to_f64": "s", "str_to_i64": "s", "str_to_bytes": "s", "str_eq": "ss", "str_cmp": "ss",
	"str_concat": "ss", "str_find": "ss", "str_slice": "snn", "str_byte": "sn",
	"tcp_listen": "n", "tcp_listen_addr": "sn", "tcp_port": "n", "tcp_peer_addr": "n",
	"tcp_accept": "n", "tcp_close": "n", "tcp_shutdown": "n", "tcp_read": "nn",
	"tcp_write": "nx", "tcp_connect": "xn", "tcp_connect_timeout": "xnn", "tcp_set_timeout": "nn", "tcp_accept_timeout": "nn",
	"mutex_lock": "n", "mutex_unlock": "n", "mutex_free": "n",
	"chan_new": "n", "chan_send_str": "nx", "chan_recv_str": "n", "chan_close": "c", "chan_free": "n",
	"chan_recv_timeout": "xn", "chan_select": "n", "thread_join": "n",
	"file_open": "xn", "file_pread": "nnn", "file_pwrite": "nnx", "file_read_bytes": "xnn",
	"file_fsync": "n", "file_size": "n", "file_close": "n", "csprng_bytes": "n",
	"idmap_put": "xxn",
}

// isKnownBuiltin: a name some backend accepts as a builtin. Any other callee not
// in c.funcs is unresolved (e.g. a sibling-file function in a one-file check).
func isKnownBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_") || isPureBuiltin(name) || isObjectCapBuiltin(name) || isSimdBuiltin(name) || otherBuiltins[name] {
		return true
	}
	_, ok := builtinSlotSigs[name]
	return ok
}

var otherBuiltins = map[string]bool{
	"args_len": true, "cap": true, "dir_list": true, "dir_mkdir_all": true, "env_get": true, "env_has": true,
	"file_append_line": true, "file_exists": true, "file_len": true, "file_read_text": true, "file_read_u8": true,
	"file_remove": true, "file_rename": true, "flush_stdout": true, "http_get": true, "make": true, "mutex_new": true,
	"pop": true, "sig_shutdown_requested": true, "sig_trap_shutdown": true, "str_len": true, "tcp_peer_addr": true,
	"tcp_read_n": true, "thread_spawn": true, "time_ms": true, "tls_read": true, "view": true, "waitgroup_new": true,
}

// checkIntIndex requires an integer index or length (never an address).
func (c *Checker) checkIntIndex(ty TypeRef, sp Span, what string) *Diagnostic {
	if ty.Name == "" || isIntType(ty.Name) {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("%s must be an integer, got %s", what, formatTypeRefShort(ty))}
}

// checkBuiltinSlots: number conversions take numbers only, and values flowing
// into a builtin's typed slot (length, element, key, value) must be assignable.
func (c *Checker) checkBuiltinSlots(callee string, args []CallArg, argTypes []TypeRef) *Diagnostic {
	if sig, ok := builtinSlotSigs[callee]; ok {
		for i, at := range argTypes {
			if i >= len(sig) {
				break
			}
			var bad bool
			var want string
			switch sig[i] {
			case 'n':
				bad, want = !isNumSlotType(at), "a number"
			case 's':
				bad, want = at.Name != "" && at.Name != "str", "str"
			case 'c':
				bad, want = !isNumSlotType(at) && at.Name != "Chan", "a channel"
			}
			if bad {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message: fmt.Sprintf("argument %d of %s must be %s, got %s", i+1, callee, want, formatTypeRefShort(at))}
			}
		}
	}
	switch callee {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		for i, at := range argTypes {
			if at.Name == "bool" {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message:       fmt.Sprintf("cannot convert bool to %s: a bool is not a number", callee),
					SuggestedEdit: "choose the number with an `if`"}
			}
			if at.Name != "" && !isNumType(at.Name) {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message: fmt.Sprintf("cannot convert %s to %s: only numbers convert (a heap value's address differs per run)", formatTypeRefShort(at), callee)}
			}
		}
	case "chan_send", "chan_try_send", "mutex_set":
		if len(argTypes) == 2 && (argTypes[0].Name == "Chan" || argTypes[0].Name == "Mutex") {
			return c.checkArg(args[1], argTypes[1], c.elemType(argTypes[0], args[1].Span), callee+" value")
		}
	case "push", "append":
		if len(argTypes) == 2 && argTypes[0].Name == "Slice" {
			return c.checkArg(args[1], argTypes[1], c.elemType(argTypes[0], args[1].Span), callee+" element")
		}
	case "map_set", "map_get", "map_has", "map_del":
		if len(argTypes) >= 2 && argTypes[0].Name == "Map" {
			kv := strings.SplitN(argTypes[0].DType, ":", 2)
			if err := c.checkArg(args[1], argTypes[1], c.elemTypeFromKey(kv[0], args[1].Span), callee+" key"); err != nil {
				return err
			}
			if callee == "map_set" && len(argTypes) == 3 {
				return c.checkArg(args[2], argTypes[2], c.elemType(argTypes[0], args[2].Span), "map_set value")
			}
		}
	}
	return nil
}

// checkBuiltinMutTarget: a builtin that mutates its first argument needs a
// place (variable, field or element); a temporary may share its buffer (§5.2).
func (c *Checker) checkBuiltinMutTarget(callee string, args []CallArg) *Diagnostic {
	switch callee {
	case "push", "map_set", "map_del":
	default:
		return nil
	}
	if len(args) == 0 || c.isMutPlace(args[0].Expr) {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[0].Span,
		Message:       fmt.Sprintf("%s needs a mutable variable, field or element, not a temporary value", callee),
		SuggestedEdit: "bind the value to a `var` first, mutate it, and use that variable"}
}

// isMutPlace: a variable, or a field/element path rooted at one or passing
// through a Ref[T] (a heap object is shared on purpose, so its field is a place).
func (c *Checker) isMutPlace(e Expr) bool {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return true
		case *FieldExpr:
			if ty, ok := c.inferExprTypeBestEffort(x.X, nil); ok && ty.Name == "Ref" {
				return true
			}
			e = x.X
		case *IndexExpr:
			if x.BaseExpr == nil {
				return x.Base != ""
			}
			e = x.BaseExpr
		default:
			return false
		}
	}
}

func rootIdent(e Expr) *IdentExpr {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return x
		case *FieldExpr:
			e = x.X
		case *IndexExpr:
			if x.BaseExpr != nil {
				e = x.BaseExpr
			} else if x.Base != "" {
				return &IdentExpr{Name: x.Base, Span: x.Span}
			} else {
				return nil
			}
		default:
			return nil
		}
	}
}

func (c *Checker) checkNotScopedEscape(ty TypeRef, sp Span, where string) *Diagnostic {
	if ty.Scoped {
		return &Diagnostic{
			ErrorCode:     "E105_SCOPED_ESCAPE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("scoped function value cannot escape via %s", where),
			SuggestedEdit: "use a non-capturing/read-only `func(...)` or keep the callback within its call frame",
		}
	}
	if ty.Name == "Func" && ty.NonSend {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("closure capturing non-thread-safe state (such as Ref[T]) cannot escape via %s", where),
			SuggestedEdit: "keep closures capturing `Ref[T]` local (or pass to `scoped func`), or use `Mutex[T]`/`Chan[T]` for Send closures",
		}
	}
	return nil
}

func (c *Checker) elemTypeFromKey(key string, sp Span) TypeRef {
	if key == "Func" {
		return TypeRef{Name: "Func", DType: "?", Span: sp} // the key does not carry the signature
	}
	if strings.HasPrefix(key, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(key, "Ref:"), Span: sp}
	}
	if strings.HasPrefix(key, "Slice:") {
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(key, "Slice:"), Span: sp}
	}
	if strings.HasPrefix(key, "Map:") {
		return TypeRef{Name: "Map", DType: strings.TrimPrefix(key, "Map:"), Span: sp}
	}
	if strings.HasPrefix(key, "Chan:") {
		return TypeRef{Name: "Chan", DType: strings.TrimPrefix(key, "Chan:"), Span: sp}
	}
	if strings.HasPrefix(key, "Mutex:") {
		return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(key, "Mutex:"), Span: sp}
	}
	return TypeRef{Name: key, Span: sp}
}

func (c *Checker) mapValType(mapDType string, sp Span) TypeRef {
	colon := strings.IndexByte(mapDType, ':')
	if colon < 0 {
		return TypeRef{Name: "i64", Span: sp}
	}
	return c.elemTypeFromKey(mapDType[colon+1:], sp)
}

func (c *Checker) builtinMultiRetTypes(ce *CallExpr) ([]TypeRef, bool) {
	switch ce.Callee {
	case "idmap_get":
		return []TypeRef{{Name: "i64", Span: ce.Span}, {Name: "bool", Span: ce.Span}}, true
	case "chan_recv", "chan_try_recv", "chan_recv_timeout":
		if len(ce.Args) >= 1 {
			if chTy, err := c.checkExpr(ce.Args[0].Expr); err == nil && chTy.Name == "Chan" {
				return []TypeRef{c.elemType(chTy, ce.Span), {Name: "bool", Span: ce.Span}}, true
			}
		}
	}
	return nil, false
}

// ifaceMethod is the interface method that ce calls through a variable, or nil.
func (c *Checker) ifaceMethod(ce *CallExpr) *IfaceMethod {
	recv, meth, _ := strings.Cut(ce.Callee, ".")
	if vi := c.vars[recv]; vi != nil {
		return c.ifaces[vi.ty.Name].method(meth)
	}
	return nil
}

// methodOf finds a method of ty, also of the struct behind a Ref and of an imported type.
func (c *Checker) methodOf(ty TypeRef, meth string) (string, *FnDecl) {
	names := []string{ty.Name + "." + meth}
	if ty.Name == "Ref" {
		names = []string{"Ref_" + ty.DType + "." + meth, ty.DType + "." + meth}
	}
	for _, n := range names {
		if fn := c.funcs[n]; fn != nil {
			return n, fn
		}
	}
	for n, fn := range c.funcs {
		if fn.Recv != nil && strings.HasSuffix(n, "."+names[len(names)-1]) {
			return n, fn
		}
	}
	return "", nil
}

func (c *Checker) collectClosureCaptures(fl *FnLitExpr, outer map[string]*varInfo) []CaptureInfo {
	local := map[string]bool{"_": true} // no variable: an outer `_` is a parameter or a match binding
	for _, p := range fl.Params {
		local[p.Name] = true
	}
	used := map[string]bool{}
	mutated := map[string]bool{}

	var scanExpr func(e Expr)
	var scanStmts func(stmts []Stmt)
	scanExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !local[ex.Name] {
				if _, ok := outer[ex.Name]; ok {
					used[ex.Name] = true
				}
			}
		case *BinaryExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *UnaryExpr:
			scanExpr(ex.X)
		case *TryExpr:
			scanExpr(ex.X)
		case *CoalesceExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *FieldExpr:
			scanExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				scanExpr(ex.BaseExpr)
			} else if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Index)
			for _, r := range ex.Rest {
				scanExpr(r)
			}
		case *SliceExpr:
			if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Lo)
			scanExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value)
			}
		case *CallExpr:
			if !local[ex.Callee] {
				if _, ok := outer[ex.Callee]; ok {
					used[ex.Callee] = true
				}
			}
			if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
				recv := ex.Callee[:idx]
				if !local[recv] {
					if vi, ok := outer[recv]; ok {
						used[recv] = true
						if _, fn := c.methodOf(vi.ty, ex.Callee[idx+1:]); fn != nil && len(fn.Params) > 0 && fn.Params[0].Mode == ModeMut {
							mutated[recv] = true
						}
					}
				}
			}
			calleeFn := c.funcs[ex.Callee]
			for ai, a := range ex.Args {
				isMutArg := a.Mode == ModeMut || (calleeFn != nil && ai < len(calleeFn.Params) && calleeFn.Params[ai].Mode == ModeMut)
				if isMutArg {
					if id := rootIdent(a.Expr); id != nil && !local[id.Name] {
						if _, ok := outer[id.Name]; ok {
							used[id.Name] = true
							mutated[id.Name] = true
						}
					}
				}
				scanExpr(a.Expr)
			}
		case *FnLitExpr:
			for _, capInfo := range c.collectClosureCaptures(ex, outer) {
				if !local[capInfo.Name] {
					used[capInfo.Name] = true
					if capInfo.ByRef {
						mutated[capInfo.Name] = true
					}
				}
			}
		}
	}
	scanStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				scanExpr(s.Init)
				local[s.Name] = true
			case *MultiVarDeclStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					local[nm] = true
				}
			case *AssignStmt:
				scanExpr(s.Value)
				if s.Name != "_" && !local[s.Name] {
					if _, ok := outer[s.Name]; ok {
						used[s.Name] = true
						mutated[s.Name] = true
					}
				}
			case *MultiAssignStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					if nm != "_" && !local[nm] {
						if _, ok := outer[nm]; ok {
							used[nm] = true
							mutated[nm] = true
						}
					}
				}
			case *FieldAssignStmt:
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *IndexAssignStmt:
				scanExpr(s.Index)
				for _, r := range s.Rest {
					scanExpr(r)
				}
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						scanExpr(v)
					}
				} else {
					scanExpr(s.Value)
				}
			case *ExprStmt:
				scanExpr(s.Expr)
			case *IfStmt:
				scanExpr(s.Cond)
				scanStmts(s.Then)
				scanStmts(s.Else)
			case *WhileStmt:
				scanExpr(s.Cond)
				for _, cs := range [][]Contract{s.Invariants, s.Decreases} {
					for _, ct := range cs {
						scanExpr(ct.Expr)
					}
				}
				scanStmts(s.Body)
			case *SwitchStmt:
				scanExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v)
					}
					scanStmts(sc.Body)
				}
			case *MatchStmt:
				scanExpr(s.Expr)
				for _, arm := range s.Arms {
					scanStmts(arm.Body)
				}
			case *RegionStmt:
				scanStmts(s.Body)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt})
			case *WithStmt:
				scanExpr(s.Target)
				if id := rootIdent(s.Target); s.IsMut && id != nil && !local[id.Name] {
					// A Mutex is a handle: what it holds changes, the variable does not.
					if vi, ok := outer[id.Name]; ok && vi.ty.Name != "Mutex" {
						mutated[id.Name] = true
					}
				}
				local[s.Name] = true
				scanStmts(s.Body)
			}
		}
	}
	scanStmts(fl.Body)
	var names []string
	for nm := range used {
		names = append(names, nm)
	}
	// Deterministic sorted order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	var caps []CaptureInfo
	for _, nm := range names {
		caps = append(caps, CaptureInfo{Name: nm, Ty: outer[nm].ty, ByRef: mutated[nm], MutRef: outer[nm].isMutRefParam})
	}
	return caps
}

const deferScope = "defer statement cannot reference block-scoped variable"

func (c *Checker) checkDeferStmtValid(st Stmt) *Diagnostic {
	if st == nil {
		return nil
	}
	var found *Diagnostic
	var checkIdent func(name string, sp Span)
	checkIdent = func(name string, sp Span) {
		if found != nil || name == "" || name == "_" {
			return
		}
		if vi, ok := c.vars[name]; ok && (vi.scopeDepth > 1 || vi.scopedProj) {
			msg := fmt.Sprintf(deferScope+" %q declared inside a nested block", name)
			if vi.scopedProj {
				msg = fmt.Sprintf("defer statement cannot reference `with` projection %q, which ends before the function returns", name)
			}
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       msg,
				SuggestedEdit: fmt.Sprintf("declare %q in function top-level scope so it remains in scope when defer runs on return", name),
			}
		}
	}
	var walkExpr func(Expr)
	var walkStmt func(Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found != nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			checkIdent(ex.Name, ex.Span)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				walkExpr(ex.BaseExpr)
			} else {
				checkIdent(ex.Base, ex.Span)
			}
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			checkIdent(ex.Base, ex.Span)
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *CallExpr:
			if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
				checkIdent(ex.Callee[:dot], ex.Span)
			} else {
				checkIdent(ex.Callee, ex.Span)
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *FnLitExpr:
			for _, capInfo := range c.collectClosureCaptures(ex, c.vars) {
				checkIdent(capInfo.Name, ex.Span)
			}
		case *QuantExpr:
			walkExpr(ex.Collection)
			walkExpr(ex.Where)
			walkExpr(ex.Body)
		}
	}
	walkBlock := func(b []Stmt) {
		for _, st := range b {
			walkStmt(st)
		}
	}
	walkStmt = func(s Stmt) {
		if s == nil || found != nil {
			return
		}
		switch x := s.(type) {
		case *ReturnStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `return`",
				SuggestedEdit: "move the `return` out of `defer`",
			}
		case *BreakStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `break`",
				SuggestedEdit: "move `break` out of `defer`",
			}
		case *ContinueStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `continue`",
				SuggestedEdit: "move `continue` out of `defer`",
			}
		case *AssignStmt:
			checkIdent(x.Name, x.Span)
			walkExpr(x.Value)
		case *FieldAssignStmt:
			checkIdent(x.Base, x.Span)
			walkExpr(x.Value)
		case *IndexAssignStmt:
			checkIdent(x.Base, x.Span)
			walkExpr(x.Index)
			for _, r := range x.Rest {
				walkExpr(r)
			}
			walkExpr(x.Value)
		case *VarDeclStmt:
			walkExpr(x.Init)
		case *MultiVarDeclStmt:
			walkExpr(x.Init)
		case *MultiAssignStmt:
			for _, n := range x.Names {
				checkIdent(n, x.Span)
			}
			walkExpr(x.Init)
		case *ExprStmt:
			walkExpr(x.Expr)
		case *IfStmt:
			walkExpr(x.Cond)
			walkBlock(x.Then)
			walkBlock(x.Else)
		case *WhileStmt:
			walkExpr(x.Cond)
			walkBlock(x.Body)
		case *SwitchStmt:
			walkExpr(x.Expr)
			for _, sc := range x.Cases {
				for _, v := range sc.Values {
					walkExpr(v)
				}
				walkBlock(sc.Body)
			}
		case *MatchStmt:
			walkExpr(x.Expr)
			for _, arm := range x.Arms {
				walkBlock(arm.Body)
			}
		case *WithStmt:
			walkExpr(x.Target)
			walkBlock(x.Body)
		case *RegionStmt:
			walkBlock(x.Body)
		case *DeferStmt:
			walkStmt(x.Stmt)
		}
	}
	walkStmt(st)
	return found
}

func (c *Checker) checkStmt(st Stmt) *Diagnostic {
	switch s := st.(type) {
	case *VarDeclStmt:
		c.lastFnCaptures = nil
		c.lastMaxCaptureDepth = 0
		isGhostDecl := s.Ghost || c.inGhost
		if !isGhostDecl {
			if err := c.checkNoGhostInExpr(s.Init, fmt.Sprintf("non-ghost variable %q", s.Name)); err != nil {
				return err
			}
		}
		if s.Type != nil && idmapInContainer(*s.Type) {
			return c.idmapContainerErr(*s.Type)
		}
		prevGhost := c.inGhost
		if isGhostDecl {
			c.inGhost = true
		}
		if s.RangeOf {
			if err := c.checkRange(s); err != nil {
				return err
			}
		}
		if strings.HasPrefix(s.Name, "res"+shadowMark) {
			c.wholeCall, _ = s.Init.(*CallExpr)
		}
		ty, err := c.checkExpr(s.Init)
		c.inGhost = prevGhost
		if err != nil {
			return err
		}
		c.dropCaptures(ty)
		caps := c.lastFnCaptures
		capsCap := ty.CapCapture
		if s.Type != nil {
			if err := c.checkTypeKnown(*s.Type, s.Span); err != nil {
				return err
			}
			if err := c.checkTypeRefContractPurity(*s.Type, "variable type"); err != nil {
				return err
			}
			if lit, isLit := s.Init.(*IntLitExpr); isLit && lit.Unsigned && s.Type.Name != "u64" {
				return &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      s.Span,
					Message:   fmt.Sprintf("integer literal %d overflows type %q", lit.UVal, s.Type.Name),
				}
			}
			if isCapType(s.Type.Name) && ty.Name != s.Type.Name {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot forge capability %q from value of type %q", s.Type.Name, ty.Name),
					SuggestedEdit: fmt.Sprintf("obtain %q from `main(os OS)` or a caller parameter", s.Type.Name),
				}
			}
			if ty.Scoped && !s.Type.Scoped {
				return c.checkNotScopedEscape(ty, s.Span, fmt.Sprintf("non-scoped variable %q", s.Name))
			}
			if err := c.checkStoreIn(isGhostDecl, s.Init, ty, *s.Type, s.Span, fmt.Sprintf("declaration of %q", s.Name)); err != nil {
				return err
			}
			rhsNonSend := ty.NonSend
			ty = *s.Type
			ty.NonSend = ty.NonSend || rhsNonSend
		} else if isVoid(ty) || ty.Name == "nil" {
			if err := c.typeErr(s.Span, "cannot tell the type of %q from its value (%s)", s.Name, formatTypeRefShort(ty)); err != nil {
				return err
			}
		}
		if s.Type == nil && ty.Name == "f32" && !c.lenient {
			if why := c.numberLoss(s.Init, "f32", "f32"); why != "" {
				d := c.typeErr(s.Span, "declaration of %q: %s", s.Name, why)
				d.SuggestedEdit = fmt.Sprintf("give it a type: `var %s f64 = ...`", s.Name)
				return d
			}
		}
		if s.Name != "_" {
			if err := c.declareInBlock(s.Name, s.Span); err != nil {
				return err
			}
			origNonSend := ty.NonSend
			if ns, _ := c.typeIsNonSend(ty, nil); ns {
				origNonSend = true
			}
			knownSendFn := c.exprIsKnownSendFn(s.Init, ty) && !origNonSend
			vi := &varInfo{
				ty:              ty,
				mutable:         s.Mutable,
				ghost:           isGhostDecl,
				scopeDepth:      len(c.blockDecls),
				maxCaptureDepth: c.lastMaxCaptureDepth,
				capturesCap:     capsCap,
				nonSend:         origNonSend,
				isKnownSendFn:   knownSendFn,
			}
			for _, ci := range caps {
				vi.capturedVars = append(vi.capturedVars, ci.Name)
				if ci.ByRef {
					vi.capturedByRef = append(vi.capturedByRef, ci.Name)
				}
			}
			c.vars[s.Name] = vi
			if !isGhostDecl {
				c.noteErrorVar(s, s.Name, s.Span, ty)
			}
		}
		return nil

	case *MultiVarDeclStmt:
		if err := c.checkNoGhostInExpr(s.Init, "a call whose results are kept"); err != nil {
			return err
		}
		c.wholeCall, _ = s.Init.(*CallExpr)
		c.multiInit = s.Init
		if !s.Mutable && !s.OneUse && len(s.Names) == 2 {
			c.chanRecvOK = s.Init
		}
		ity, err := c.checkExpr(s.Init)
		c.multiInit = nil
		c.chanRecvOK = nil
		if err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value declaration requires a function call"}
		}
		var retTypes []TypeRef
		retCap := false
		if bRets, bok := c.builtinMultiRetTypes(ce); bok {
			retTypes = bRets
		} else if fn, fok := c.funcs[ce.Callee]; fok {
			retTypes = fn.RetTypes
			retCap = c.paramsHaveCap(fn.Params)
		} else if im := c.ifaceMethod(ce); im != nil {
			retTypes = im.RetTypes
			retCap = c.paramsHaveCap(im.Params)
		}
		if rets := resultsOf(c.structs, ity); rets != nil {
			retTypes = rets
			c.unit.packedCalls[s.Init] = len(rets)
			retCap = retCap || ity.CapCapture
		}
		if len(retTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d variables for %q", len(s.Names), ce.Callee)}
		}
		for i, nm := range s.Names {
			if nm != "_" {
				sp := s.Span
				if i < len(s.NameSpans) && s.NameSpans[i].Line > 0 {
					sp = s.NameSpans[i]
				}
				if err := c.declareInBlock(nm, sp); err != nil {
					return err
				}
				c.vars[nm] = &varInfo{ty: retTypes[i], mutable: s.Mutable, ghost: c.inGhost, scopeDepth: len(c.blockDecls), capturesCap: retCap}
				c.noteErrorVar(s, nm, sp, retTypes[i])
			}
		}
		return nil

	case *MultiAssignStmt:
		if err := c.checkNoGhostInExpr(s.Init, "a call whose results are kept"); err != nil {
			return err
		}
		c.wholeCall, _ = s.Init.(*CallExpr)
		c.multiInit = s.Init
		if len(s.Names) == 2 && s.Names[0] == "_" {
			c.chanRecvOK = s.Init
		}
		ity, err := c.checkExpr(s.Init)
		c.multiInit = nil
		c.chanRecvOK = nil
		if err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value assignment requires a function call"}
		}
		var retTypes []TypeRef
		retCap := false
		if bRets, bok := c.builtinMultiRetTypes(ce); bok {
			retTypes = bRets
		} else if fn, fok := c.funcs[ce.Callee]; fok {
			retTypes = fn.RetTypes
			retCap = c.paramsHaveCap(fn.Params)
		} else if im := c.ifaceMethod(ce); im != nil {
			retTypes = im.RetTypes
			retCap = c.paramsHaveCap(im.Params)
		}
		if rets := resultsOf(c.structs, ity); rets != nil {
			retTypes = rets
			c.unit.packedCalls[s.Init] = len(rets)
			retCap = retCap || ity.CapCapture
		}
		if len(retTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d targets for %q", len(s.Names), ce.Callee)}
		}
		for i, nm := range s.Names {
			if nm == "_" {
				continue
			}
			vi, exists := c.vars[nm]
			if !exists {
				return &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("undefined variable %q", nm)}
			}
			if vi.moved {
				return &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", nm, vi.movedAt.Line)}
			}
			if vi.lockedMut || vi.lockedRead {
				return &Diagnostic{
					ErrorCode:     "E102_MUT_ALIAS",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", nm),
					SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
				}
			}
			if !vi.mutable {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot assign to immutable binding %q", nm),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", nm)}
			}
			if vi.isMutRefParam {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot rebind `mut Ref[T]` parameter %q", nm),
					SuggestedEdit: fmt.Sprintf("mutate fields of %q instead of reassigning the reference parameter", nm)}
			}
			if c.inGhost && !vi.ghost {
				return c.ghostErr(s.Span, fmt.Sprintf("ghost code cannot mutate non-ghost variable %q", nm),
					"only assign to `ghost var` variables inside `ghost { ... }` or `lemma`")
			}
			if err := c.checkStoreIn(vi.ghost, nil, retTypes[i], vi.ty, s.Span, fmt.Sprintf("assignment to %q", nm)); err != nil {
				return err
			}
			if rt := capMarked(retTypes[i], retCap); rt.CapCapture && (!vi.capturesCap || vi.capFixed) {
				if err := c.refuseCapClosure(rt, s.Span, fmt.Sprintf("variable %q, which was declared without one or belongs to a caller", nm)); err != nil {
					return err
				}
				vi.capturesCap = true
			}
		}
		return nil

	case *AssignStmt:
		if s.Name == "_" {
			ty, err := c.checkExpr(s.Value)
			if err == nil && isVoid(ty) {
				err = c.typeHint("write the call alone, without `_ =`", s.Span, "assignment to _: the expression has no value")
			}
			if err == nil && ty.Name == "nil" {
				err = c.typeErr(s.Span, "assignment to _: `nil` has no type here")
			}
			return err
		}
		vi, ok := c.vars[s.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Name),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", s.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("pass `borrow %s` instead of `sink %s`", s.Name, s.Name),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", s.Name),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to immutable binding %q", s.Name),
				SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", s.Name),
			}
		}
		if vi.isMutRefParam {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot rebind `mut Ref[T]` parameter %q", s.Name),
				SuggestedEdit: fmt.Sprintf("mutate fields of %q instead of reassigning the reference parameter", s.Name),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate non-ghost variable %q", s.Name),
				SuggestedEdit: "only assign to `ghost var` variables inside `ghost { ... }` or `lemma`",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("assignment to non-ghost variable %q", s.Name)); err != nil {
				return err
			}
		}
		c.lastFnCaptures = nil
		c.lastMaxCaptureDepth = 0
		prevGhostAssign := c.inGhost
		if vi.ghost {
			c.inGhost = true
		}
		vty, err := c.checkExpr(s.Value)
		c.inGhost = prevGhostAssign
		if err != nil {
			return err
		}
		c.dropCaptures(vty)
		if vty.Scoped && !vi.ty.Scoped {
			return c.checkNotScopedEscape(vty, s.Span, fmt.Sprintf("assignment to non-scoped variable %q", s.Name))
		}
		if c.lastMaxCaptureDepth > c.placeDepth(s.Name) {
			return &Diagnostic{
				ErrorCode:     "E105_SCOPED_ESCAPE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("scoped closure ends with the block it is created in, so it cannot be assigned to outer binding %q", s.Name),
				SuggestedEdit: fmt.Sprintf("create the closure in the block that declares %q, or write to no captured variable", s.Name),
			}
		}
		if lit, isLit := s.Value.(*IntLitExpr); isLit && lit.Unsigned && vi.ty.Name != "u64" {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("integer literal %d overflows type %q", lit.UVal, vi.ty.Name),
			}
		}
		if len(c.blockDecls) <= vi.scopeDepth { // in a branch the old closure may stay
			vi.capturedVars = nil
			vi.capturedByRef = nil
		}
		if vty.CapCapture && (!vi.capturesCap || vi.capFixed) {
			// The binding's mark is fixed where it is declared, so a later read cannot miss it.
			if err := c.refuseCapClosure(vty, s.Span, fmt.Sprintf("variable %q, which was declared without one or belongs to a caller", s.Name)); err != nil {
				return err
			}
			vi.capturesCap = true
		}
		if c.lastMaxCaptureDepth > vi.maxCaptureDepth {
			vi.maxCaptureDepth = c.lastMaxCaptureDepth
		}
		vNonSend := vty.NonSend
		if ns, _ := c.typeIsNonSend(vty, nil); ns {
			vNonSend = true
		}
		if vNonSend {
			if vi.isMutParam && !vi.ty.Scoped {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign non-Send closure/value into non-scoped mut parameter %q", s.Name),
					SuggestedEdit: "mark the parameter `scoped func(...)` or avoid capturing non-Send state like Ref[T]",
				}
			}
			if vi.scopedProj && vi.projRoot != "" {
				if rv, okR := c.vars[vi.projRoot]; okR {
					if rv.isMutParam && !rv.ty.Scoped {
						return &Diagnostic{
							ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
							File:          c.file,
							Span:          s.Span,
							Message:       fmt.Sprintf("cannot assign non-Send closure/value through `with mut` into non-scoped mut parameter %q", vi.projRoot),
							SuggestedEdit: "mark the parameter `scoped func(...)` or avoid capturing non-Send state like Ref[T]",
						}
					}
					rv.nonSend = true
					rv.isKnownSendFn = false
				}
			}
		}
		vi.nonSend = vNonSend
		vi.isKnownSendFn = c.exprIsKnownSendFn(s.Value, vty) && !vNonSend
		for _, ci := range c.lastFnCaptures {
			vi.capturedVars = append(vi.capturedVars, ci.Name)
			if ci.ByRef {
				vi.capturedByRef = append(vi.capturedByRef, ci.Name)
			}
		}
		return c.checkStoreIn(vi.ghost, s.Value, vty, vi.ty, s.Span, fmt.Sprintf("assignment to %q", s.Name))

	case *FieldAssignStmt:
		vi, ok := c.vars[s.Base]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Base),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be mutated", s.Base, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("borrow %s instead of moving it", s.Base),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate field %q of %q while projected by an active `with` block", s.Field, s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign field %q on immutable binding %q", s.Field, s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate field %q of non-ghost variable %q", s.Field, s.Base),
				SuggestedEdit: "only mutate `ghost var` bindings inside `ghost` blocks or lemmas",
			}
		}
		if vi.ty.Name == "Ref" {
			if err := c.checkGhostRefWrite(s.Base, vi.ghost, vi.ty, s.Span); err != nil {
				return err
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("field assignment `%s.%s`", s.Base, s.Field)); err != nil {
				return err
			}
		}
		structName := vi.ty.Name
		if vi.ty.Name == "Ref" {
			structName = vi.ty.DType
		}
		sd, ok := c.structs[structName]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("type %q is not a struct", writtenType(vi.ty)),
			}
		}
		found := false
		var fldType TypeRef
		for _, fld := range sd.Fields {
			if fld.Name == s.Field {
				found = true
				if err := c.checkFieldVisible(sd, fld.Name, s.Span); err != nil {
					return err
				}
				fldType = fld.Type
				break
			}
		}
		if !found {
			return withNearName(&Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, s.Field),
			}, s.Field, fieldNames(sd))
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "field assignment"); err != nil {
			return err
		}
		if !c.typeContainsCap(TypeRef{Name: sd.Name}, nil) {
			if err := c.refuseCapClosure(vty, s.Span, fmt.Sprintf("field %s.%s of a struct without a capability", sd.Name, s.Field)); err != nil {
				return err
			}
		}
		return c.checkStoreIn(vi.ghost, s.Value, vty, fldType, s.Span, fmt.Sprintf("assignment to field %s.%s", s.Base, s.Field))

	case *IndexAssignStmt:
		vi, err := c.indexableVar(s.Base, s.Span, true)
		if err != nil {
			return err
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate elements of %q while projected by an active `with` block", s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot store into elements of immutable binding %q", s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate elements of non-ghost slice %q", s.Base),
				SuggestedEdit: "only mutate `ghost var` bindings inside `ghost` blocks or lemmas",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Index, fmt.Sprintf("index of non-ghost slice %q", s.Base)); err != nil {
				return err
			}
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("element assignment to non-ghost slice %q", s.Base)); err != nil {
				return err
			}
		}
		if err := c.checkIndexValue(s.Index); err != nil {
			return err
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "slice element assignment"); err != nil {
			return err
		}
		if err := c.refuseCapClosure(vty, s.Span, fmt.Sprintf("an element of %q", s.Base)); err != nil {
			return err
		}
		return c.checkStoreIn(vi.ghost, s.Value, vty, c.elemType(vi.ty, s.Span), s.Span, fmt.Sprintf("element of %q", s.Base))

	case *MatchStmt:
		if err := c.checkNoGhostInExpr(s.Expr, "non-ghost `match` scrutinee"); err != nil {
			return err
		}
		sty, err := c.checkExpr(s.Expr)
		if err != nil {
			return err
		}
		ed, ok := c.enums[sty.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("match scrutinee has non-enum type %q", writtenType(sty)),
			}
		}
		variants := make(map[string]EnumVariant, len(ed.Variants))
		for _, v := range ed.Variants {
			variants[v.Name] = v
		}
		covered := make(map[string]bool)
		hasWild := false
		// For synthetic top-level `?`/`??` continuation matches, check the early-exit arm
		// (Arms[1]) first in a nested block scope, then check the continuation arm (Arms[0])
		// in the enclosing block scope so top-level bindings and statements remain at
		// scopeDepth == 1 for `defer`.
		armOrder := make([]int, len(s.Arms))
		if s.TryContinuation && len(s.Arms) == 2 {
			armOrder[0], armOrder[1] = 1, 0
		} else {
			for i := range s.Arms {
				armOrder[i] = i
			}
		}
		for _, ai := range armOrder {
			arm := s.Arms[ai]
			flatCont := s.TryContinuation && len(s.Arms) == 2 && ai == 0
			if name := sourceType(ed.Name); !arm.Wildcard && c.hidden(name, ed.Pkg) {
				return privateName(c.file, arm.Span, "case", arm.Variant, name, ed.Pkg, nil)
			}
			saved := make(map[string]*varInfo, len(c.vars))
			for k, v := range c.vars {
				saved[k] = v
			}
			if arm.Wildcard {
				hasWild = true
			} else {
				v, ok := variants[arm.Variant]
				if !ok {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      arm.Span,
						Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, arm.Variant),
					}
				}
				if arm.EnumName != "" && arm.EnumName != ed.Name && arm.EnumName != sourceType(ed.Name) {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      arm.EnumSpan,
						Message:   fmt.Sprintf("case of %q in a match on %q", arm.EnumName, ed.Name),
					}
				}
				armOwner := arm.EnumName
				if armOwner == "" {
					armOwner = arm.Variant
				}
				if err := c.noTypeArgs(armOwner, arm.EnumTypeArgs, arm.Span); err != nil {
					return err
				}
				if covered[arm.Variant] {
					if err := c.typeErr(arm.Span, "variant %s.%s is matched twice", ed.Name, arm.Variant); err != nil {
						return err
					}
				}
				covered[arm.Variant] = true
				if arm.Binding != "" {
					if !v.HasType {
						return &Diagnostic{
							ErrorCode: "E200_TYPE_ERROR",
							File:      c.file,
							Span:      arm.Span,
							Message:   fmt.Sprintf("unit variant %s.%s has no payload to bind", ed.Name, v.Name),
						}
					}
					sd := len(c.blockDecls) + 1
					if flatCont {
						sd = len(c.blockDecls)
					}
					c.vars[arm.Binding] = &varInfo{ty: v.Type, mutable: false, scopeDepth: sd,
						capturesCap: c.typeContainsCap(TypeRef{Name: ed.Name}, nil)}
				}
			}
			if flatCont {
				if arm.Binding != "" && len(c.blockDecls) > 0 {
					c.blockDecls[len(c.blockDecls)-1][arm.Binding] = arm.Span
				}
				err := c.checkBody(arm.Body)
				c.vars = saved
				if err != nil {
					return err
				}
				continue
			}
			armInit := map[string]Span{}
			if arm.Binding != "" {
				armInit[arm.Binding] = arm.Span
			}
			c.pushBlockDecls(armInit)
			err := c.checkBody(arm.Body)
			c.popBlockDecls()
			c.vars = saved
			if err != nil {
				return err
			}
		}
		if !hasWild {
			var missing []string
			for _, v := range ed.Variants {
				if !covered[v.Name] {
					missing = append(missing, v.Name)
				}
			}
			if len(missing) > 0 {
				return &Diagnostic{
					ErrorCode:     "E208_NON_EXHAUSTIVE_MATCH",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("non-exhaustive match on enum %q: missing variant(s) %s", ed.Name, strings.Join(missing, ", ")),
					SuggestedEdit: fmt.Sprintf("add arm(s) for %s or a `_ => { ... }` wildcard", strings.Join(missing, ", ")),
				}
			}
		}
		return nil

	case *ReturnStmt:
		if len(s.Values) > 0 {
			if err := c.checkReturnCount(s); err != nil {
				return err
			}
			for i, v := range s.Values {
				if err := c.checkNoGhostInExpr(v, "non-ghost return value"); err != nil {
					return err
				}
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
					return err
				}
				if err := c.checkCapReturn(vty, s.Span); err != nil {
					return err
				}
				if i < len(c.cur.RetTypes) {
					if err := c.checkStore(v, vty, c.cur.RetTypes[i], s.Span, "return statement"); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if s.Value == nil {
			return c.checkReturnCount(s)
		}
		if err := c.checkNoGhostInExpr(s.Value, "non-ghost return value"); err != nil {
			return err
		}
		if len(c.cur.RetTypes) > 1 {
			c.wholeCall, _ = s.Value.(*CallExpr)
		} else if resultsOf(c.structs, c.cur.RetType) != nil {
			c.wholeCall, _ = s.Value.(*CallExpr) // of a function that this compiler wrote
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
			return err
		}
		if err := c.checkCapReturn(vty, s.Span); err != nil {
			return err
		}
		if err := c.checkReturnCount(s); err != nil || len(c.cur.RetTypes) > 1 {
			return err
		}
		return c.checkStore(s.Value, vty, c.cur.RetType, s.Span, "return statement")

	case *SwitchStmt:
		var scrut TypeRef
		if s.Expr != nil {
			if err := c.checkNoGhostInExpr(s.Expr, "non-ghost switch scrutinee"); err != nil {
				return err
			}
			ty, err := c.checkExpr(s.Expr)
			if err != nil {
				return err
			}
			scrut = ty
		}
		c.breakable++
		defer func() { c.breakable-- }()
		seen := map[string]Span{}
		for _, sc := range s.Cases {
			for _, v := range sc.Values {
				if err := c.checkNoGhostInExpr(v, "non-ghost switch case"); err != nil {
					return err
				}
				if s.Expr == nil {
					if err := c.checkCond(v, "switch case"); err != nil {
						return err
					}
					continue
				}
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if _, err := c.binaryType(&BinaryExpr{Op: "==", Left: s.Expr, Right: v, Span: v.exprSpan()}, scrut, vty); err != nil {
					return err
				}
				if err := c.checkCaseOnce(v, seen); err != nil {
					return err
				}
			}
			if err := c.checkScopedBlock(sc.Body, nil); err != nil {
				return err
			}
		}
		return nil

	case *IfStmt:
		if err := c.checkNoGhostInExpr(s.Cond, "non-ghost `if` condition"); err != nil {
			return err
		}
		if err := c.checkCond(s.Cond, "`if` condition"); err != nil {
			return err
		}
		var bad []Diagnostic
		for _, body := range [][]Stmt{s.Then, s.Else} {
			if err := c.checkScopedBlock(body, nil); err != nil {
				bad = append(bad, err.each()...)
			}
		}
		return joinDiags(bad)

	case *WhileStmt:
		if err := c.checkNoGhostInExpr(s.Cond, "non-ghost loop condition"); err != nil {
			return err
		}
		for _, inv := range s.Invariants {
			if err := c.checkContractExprPurity(inv.Expr, "loop invariant", nil); err != nil {
				return err
			}
		}
		for _, dec := range s.Decreases {
			if err := c.checkContractExprPurity(dec.Expr, "decreases", nil); err != nil {
				return err
			}
		}
		live := map[string]*varInfo{}
		for n, vi := range c.vars {
			if !vi.moved {
				live[n] = vi
			}
		}
		if err := c.checkCond(s.Cond, "loop condition"); err != nil {
			return err
		}
		prevSpec := c.inSpecExpr
		c.inSpecExpr = true
		for _, inv := range s.Invariants {
			if err := c.checkCond(inv.Expr, "loop invariant"); err != nil {
				c.inSpecExpr = prevSpec
				return err
			}
		}
		for _, dec := range s.Decreases {
			if _, err := c.checkExpr(dec.Expr); err != nil {
				c.inSpecExpr = prevSpec
				return err
			}
		}
		c.inSpecExpr = prevSpec
		c.loops++
		c.breakable++
		defer func() { c.loops--; c.breakable-- }()
		if err := c.checkScopedBlock(s.Body, nil); err != nil {
			return err
		}
		return c.checkLoopMoves(s, live)

	case *BreakStmt:
		if c.breakable == 0 {
			return c.typeErr(s.Span, "`break` is not inside a loop or switch")
		}
		return nil

	case *ContinueStmt:
		if c.loops == 0 {
			return c.typeErr(s.Span, "`continue` is not inside a loop")
		}
		return nil

	case *DeferStmt:
		if err := c.checkDeferStmtValid(s.Stmt); err != nil {
			return err
		}
		return c.checkStmt(s.Stmt)

	case *RegionStmt:
		return c.checkScopedBlock(s.Body, nil)

	case *GhostBlockStmt:
		if !c.inGhost {
			if err := c.checkGhostStays(s.Body, false); err != nil {
				return err
			}
		}
		prevGhost := c.inGhost
		c.inGhost = true
		err := c.checkScopedBlock(s.Body, nil)
		c.inGhost = prevGhost
		return err

	case *WithStmt:
		if err := c.checkNoGhostInExpr(s.Target, "non-ghost `with` target"); err != nil {
			return err
		}
		targetTy, err := c.checkExpr(s.Target)
		if err != nil {
			return err
		}
		isMutex := targetTy.Name == "Mutex"
		boundTy := targetTy
		if isMutex {
			boundTy = c.elemType(targetTy, s.Span)
		}
		root := ""
		if rid := rootIdent(s.Target); rid != nil {
			root = rid.Name
		}
		var rootVar *varInfo
		if root != "" {
			rootVar = c.vars[root]
		}
		if s.Assign && isMutex {
			d := diagAt(c.file, s.Span, "E200_TYPE_ERROR", "cannot assign to a part of a Mutex: what it holds changes only while it is locked")
			d.SuggestedEdit = "lock it first: `with mut v := m { ... }`"
			return d
		}
		if s.IsMut && !isMutex {
			switch s.Target.(type) {
			case *IdentExpr, *FieldExpr, *IndexExpr:
			default:
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("`with mut %s` requires an addressable lvalue target (variable, field, or slice element)", s.Name),
					SuggestedEdit: "project a mutable variable, struct field, or slice element `items[i]`",
				}
			}
			if rootVar == nil || !rootVar.mutable {
				msg := fmt.Sprintf("cannot create mutable projection `with mut %s` from immutable binding %q", s.Name, root)
				if s.Assign {
					msg = fmt.Sprintf("cannot assign to a part of immutable binding %q", root)
				}
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       msg,
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass it as `mut`", root),
				}
			}
		}
		prevLockedMut := false
		prevLockedRead := false
		if rootVar != nil {
			prevLockedMut = rootVar.lockedMut
			prevLockedRead = rootVar.lockedRead
			if s.IsMut || isMutex {
				if rootVar.lockedMut || rootVar.lockedRead {
					msg := fmt.Sprintf("cannot project/lock %q while already locked by an outer `with` block", root)
					if s.Assign {
						msg = fmt.Sprintf("cannot assign to a part of %q while projected by an active `with` block", root)
					}
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       msg,
						SuggestedEdit: "finish the outer `with` block before re-acquiring",
					}
				}
				rootVar.lockedMut = true
			} else {
				if rootVar.lockedMut {
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot project %q while mutably projected by an outer `with mut` block", root),
						SuggestedEdit: "read through the active `with mut` projection instead",
					}
				}
				rootVar.lockedRead = true
			}
		}
		prevBinding, hadPrev := c.vars[s.Name]
		projDepth := len(c.blockDecls) + 1
		if rootVar != nil && rootVar.scopeDepth < projDepth {
			projDepth = rootVar.scopeDepth
		}
		wv := &varInfo{
			ty:            boundTy,
			mutable:       s.IsMut,
			isMutRefParam: s.IsMut && boundTy.Name == "Ref",
			scopedProj:    true,
			projRoot:      root,
			scopeDepth:    projDepth,
		}
		wv.capturesCap = !isMutex && targetTy.CapCapture
		if _, direct := s.Target.(*IdentExpr); direct && rootVar != nil {
			wv.capFixed = rootVar.capFixed
		}
		c.vars[s.Name] = wv
		withInit := map[string]Span{s.Name: s.Span}
		bodyErr := c.checkScopedBlock(s.Body, withInit)
		if hadPrev {
			c.vars[s.Name] = prevBinding
		} else {
			delete(c.vars, s.Name)
		}
		if rootVar != nil {
			rootVar.lockedMut = prevLockedMut
			rootVar.lockedRead = prevLockedRead
		}
		return bodyErr

	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok {
			if ce.Callee == "proof_assert" || ce.Callee == "unfold" || ce.Callee == "fold" {
				prevSpec := c.inSpecExpr
				c.inSpecExpr = true
				_, err := c.checkExpr(s.Expr)
				c.inSpecExpr = prevSpec
				return err
			}
			if callee, ok2 := c.funcs[ce.Callee]; ok2 && callee.Ghost {
				prevGhost := c.inGhost
				c.inGhost = true
				_, err := c.checkExpr(s.Expr)
				c.inGhost = prevGhost
				return err
			}
		}
		if err := c.checkNoGhostInExpr(s.Expr, "non-ghost statement"); err != nil {
			return err
		}
		c.wholeCall, _ = s.Expr.(*CallExpr)
		ty, err := c.checkExpr(s.Expr)
		if err != nil {
			return err
		}
		if err := c.checkErrorDropped(s, ty); err != nil {
			return err
		}
		return c.checkValueUsed(s)
	}
	return nil
}

// checkCaseOnce refuses a constant that an earlier case of the same switch has too.
func (c *Checker) checkCaseOnce(v Expr, seen map[string]Span) *Diagnostic {
	val, isConst, _ := evalConstExpr(v, nil, 0, false)
	if !isConst {
		return nil
	}
	var key string
	switch val.kind {
	case ckInt:
		key = val.num.String()
	case ckFloat:
		key = floatText(val.fval)
		if val.fval == math.Trunc(val.fval) {
			key = new(big.Float).SetFloat64(val.fval).Text('f', 0)
		}
	case ckStr:
		key = strconv.Quote(val.sval)
	case ckBool:
		key = strconv.FormatBool(val.bval)
	}
	if prev, dup := seen[key]; dup {
		return c.typeErr(v.exprSpan(), "duplicate case %s (first at line %d), which can never run", key, prev.Line)
	}
	seen[key] = v.exprSpan()
	return nil
}

// checkValueUsed refuses a statement that only computes a value. Which calls count is Go's list.
func (c *Checker) checkValueUsed(s *ExprStmt) *Diagnostic {
	switch e := s.Expr.(type) {
	case *TryExpr, *CoalesceExpr:
		return nil
	case *CallExpr:
		switch name := e.Callee; {
		case c.funcs[name] != nil || c.vars[name] != nil:
			return nil
		case isNumType(name), name == "len", name == "cap", name == "append", name == "new", name == sliceLit, strings.HasPrefix(name, "make_"):
		case name == "map_get", name == "map_has", name == "str_eq", name == "str_cmp", name == "str_concat", name == "str_slice",
			name == "str_byte", name == "bytes_to_str", name == "str_to_bytes": // operators and conversions in Go
		default:
			return nil
		}
	}
	return c.typeHint("use it, remove it, or write `_ = ...` to drop it on purpose", s.Span, "nothing uses this value")
}

// blockExits reports whether control can never reach the end of stmts.
func blockExits(stmts []Stmt) bool {
	for _, st := range stmts {
		switch s := st.(type) {
		case *ReturnStmt:
			return true
		case *ExprStmt:
			if ce, ok := s.Expr.(*CallExpr); ok && ce.Callee == "assert" && len(ce.Args) > 0 {
				if b, ok := ce.Args[0].Expr.(*BoolLitExpr); ok && !b.Val {
					return true
				}
			}
		case *IfStmt:
			if blockExits(s.Then) && blockExits(s.Else) {
				return true
			}
		case *WhileStmt:
			if b, ok := s.Cond.(*BoolLitExpr); ok && b.Val && !hasBreak(s.Body) {
				return true
			}
		case *RegionStmt:
			if blockExits(s.Body) {
				return true
			}
		case *WithStmt:
			if blockExits(s.Body) {
				return true
			}
		case *SwitchStmt:
			exits, hasDefault := true, false
			for _, sc := range s.Cases {
				hasDefault = hasDefault || sc.Default
				exits = exits && blockExits(sc.Body) && !hasBreak(sc.Body)
			}
			if exits && hasDefault {
				return true
			}
		case *MatchStmt:
			exits := len(s.Arms) > 0
			for _, arm := range s.Arms {
				exits = exits && blockExits(arm.Body)
			}
			if exits {
				return true
			}
		}
	}
	return false
}

// hasBreak reports a `break` that leaves the loop or switch directly around stmts.
func hasBreak(stmts []Stmt) bool {
	for _, st := range stmts {
		found := false
		switch s := st.(type) {
		case *BreakStmt:
			return true
		case *IfStmt:
			found = hasBreak(s.Then) || hasBreak(s.Else)
		case *RegionStmt:
			found = hasBreak(s.Body)
		case *WithStmt:
			found = hasBreak(s.Body)
		case *MatchStmt:
			for _, arm := range s.Arms {
				found = found || hasBreak(arm.Body)
			}
		}
		if found {
			return true
		}
	}
	return false
}

// leavesLoop reports whether stmts always end the loop around them before its next pass.
// breaks says that a `break` here belongs to that loop and not to a switch.
func leavesLoop(stmts []Stmt, breaks bool) bool {
	again := false
	visitStmts(stmts, func(e Expr) {}, func(st Stmt) {
		if _, ok := st.(*ContinueStmt); ok {
			again = true
		}
	})
	if again {
		return false
	}
	for i, st := range stmts {
		if _, ok := st.(*BreakStmt); ok && breaks || blockExits(stmts[i:i+1]) {
			return true
		}
		if s, ok := st.(*IfStmt); ok && leavesLoop(s.Then, breaks) && leavesLoop(s.Else, breaks) {
			return true
		}
	}
	return false
}

// checkLoopMoves refuses a `move` of an outer variable that a second pass of the loop would repeat.
func (c *Checker) checkLoopMoves(loop *WhileStmt, live map[string]*varInfo) *Diagnostic {
	var found *Diagnostic
	moves1 := func(x Expr) {
		ce, ok := x.(*CallExpr)
		if !ok {
			return
		}
		fn := c.funcs[ce.Callee]
		for i, a := range ce.Args {
			id, isVar := a.Expr.(*IdentExpr)
			sinks := a.Mode == ModeSink || fn != nil && i < len(fn.Params) && fn.Params[i].Mode == ModeSink
			if isVar && sinks && found == nil && live[id.Name] != nil && live[id.Name].moved {
				found = &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: a.Span,
					Message:       fmt.Sprintf("%q is moved in a loop, so the next pass would use it after the move", id.Name),
					SuggestedEdit: "declare the variable inside the loop, leave the loop after the move, or drop `move`"}
			}
		}
	}
	moves := func(e Expr) { visitExpr(e, moves1, nil) }
	var scan func(stmts []Stmt, breaks bool)
	scan = func(stmts []Stmt, breaks bool) {
		for i, st := range stmts {
			if leavesLoop(stmts[i:], breaks) {
				return
			}
			switch s := st.(type) {
			case *IfStmt:
				moves(s.Cond)
				scan(s.Then, breaks)
				scan(s.Else, breaks)
			case *SwitchStmt:
				moves(s.Expr)
				for _, sc := range s.Cases {
					scan(sc.Body, false)
				}
			case *MatchStmt:
				moves(s.Expr)
				for _, arm := range s.Arms {
					scan(arm.Body, breaks)
				}
			case *RegionStmt:
				scan(s.Body, breaks)
			case *WithStmt:
				scan(s.Body, breaks)
			case *WhileStmt:
				moves(s.Cond)
				scan(s.Body, false)
			default:
				visitStmts([]Stmt{st}, moves1, nil)
			}
		}
	}
	if !c.lenient {
		moves(loop.Cond)
		scan(loop.Body, true)
	}
	return found
}

// checkExits refuses a function with a result whose body can end without returning one.
func (c *Checker) checkExits(fn *FnDecl, sp Span) *Diagnostic {
	if isVoid(fn.RetType) && len(fn.RetTypes) == 0 || blockExits(fn.Body) {
		return nil
	}
	d := c.typeErr(sp, "missing return: %s can reach its end without returning a value", fn.Name)
	if d != nil {
		d.SuggestedEdit = "add a `return` on every path, or end an impossible path with `assert(false)`"
	}
	return d
}

// checkReturnCount checks that a return gives as many values as the function declares.
// It runs after the value is checked, so a method call already names its function.
func (c *Checker) checkReturnCount(s *ReturnStmt) *Diagnostic {
	want := len(c.cur.RetTypes)
	if want == 0 && !isVoid(c.cur.RetType) {
		want = 1
	}
	got := len(s.Values)
	if got == 0 && s.Value != nil {
		got = 1
		if ce, ok := s.Value.(*CallExpr); ok && want > 1 {
			var rets []TypeRef
			if callee := c.funcs[ce.Callee]; callee != nil {
				rets = callee.RetTypes
			} else if im := c.ifaceMethod(ce); im != nil {
				rets = im.RetTypes
			}
			if in := resultsOf(c.structs, c.exprTypes[s.Value]); in != nil {
				rets = in
				c.unit.packedCalls[s.Value] = len(in)
			}
			if len(rets) == want {
				for i, rt := range rets {
					if err := c.checkStore(nil, rt, c.cur.RetTypes[i], s.Span, "return statement"); err != nil {
						return err
					}
				}
				return nil
			}
		} else if want == 0 && ok && isVoid(c.exprTypes[s.Value]) {
			return nil
		}
	}
	if got == want {
		return nil
	}
	return c.typeErr(s.Span, "%s returns %d value(s), got %d", c.cur.Name, want, got)
}

func (c *Checker) checkExpr(e Expr) (TypeRef, *Diagnostic) {
	ce, call := e.(*CallExpr)
	whole := call && c.wholeCall == ce
	ty, err := c.checkExprInner(e)
	if call && !whole && err == nil {
		if n := len(resultsOf(c.structs, ty)); n > 0 {
			name := sourceNames(ce.Callee)
			err = c.typeErr(ce.Span, "%s returns %d values; take them with `a, b := %s(...)`", name, n, name)
		}
	}
	if err == nil && idmapInContainer(ty) {
		return TypeRef{}, c.idmapContainerErr(ty)
	}
	if err == nil {
		err = c.checkLeftTypeArgs(e)
	}
	if err == nil && c.exprTypes != nil && e != nil {
		c.exprTypes[e] = ty
	}
	return ty, err
}

// checkLeftTypeArgs refuses `f[str](3)` when f is not generic. A use of a generic was replaced
// by its copy, so type arguments that are still here would be ignored.
func (c *Checker) checkLeftTypeArgs(e Expr) *Diagnostic {
	switch ex := e.(type) {
	case *CallExpr:
		name := ex.Callee
		if dot := strings.LastIndexByte(name, '.'); dot > 0 && c.enums[name[:dot]] != nil {
			name = name[:dot]
		}
		if ex.MakeType != nil {
			name = "make"
		}
		return c.noTypeArgs(name, ex.TypeArgs, ex.Span)
	case *StructLitExpr:
		return c.noTypeArgs(ex.TypeName, ex.TypeArgs, ex.Span)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			return c.noTypeArgs(id.Name, id.TypeArgs, id.Span)
		}
	}
	return nil
}

func (c *Checker) noTypeArgs(name string, targs []TypeRef, sp Span) *Diagnostic {
	if len(targs) == 0 {
		return nil
	}
	return c.typeErr(sp, "%s", notGenericText(name, targs))
}

func notGenericText(name string, targs []TypeRef) string {
	written := make([]string, len(targs))
	for i, ta := range targs {
		written[i] = strings.TrimPrefix(typeSourceSpell(ta), "#const:")
	}
	return fmt.Sprintf("%q is not generic; remove `[%s]` after it", sourceNames(name), strings.Join(written, ", "))
}

func (c *Checker) checkExprInner(e Expr) (TypeRef, *Diagnostic) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return TypeRef{Name: "u64", Span: ex.Span}, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil

	case *FloatLitExpr:
		return TypeRef{Name: "f32", Span: ex.Span}, nil

	case *BoolLitExpr:
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *NilLitExpr:
		return TypeRef{Name: "nil", Span: ex.Span}, nil

	case *StrLitExpr:
		return TypeRef{Name: "str", Span: ex.Span}, nil

	case *UnaryExpr:
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		return c.unaryType(ex, ty)

	case *TryExpr:
		opTy, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		opEd := c.enums[opTy.Name]
		if !isBuiltinResult(opEd) && !isBuiltinOption(opEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("`?` only applies to built-in `Result[T, E]` or `Option[T]`, got %s", formatTypeRefShort(opTy)),
				SuggestedEdit: "return `Result[T, E]` or `Option[T]` to propagate with `?`",
			}
		}
		if c.cur == nil || len(c.cur.RetTypes) > 0 || isVoid(c.cur.RetType) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       "`?` can only be used inside a function or closure returning `Result[T, E]` or `Option[T]`",
				SuggestedEdit: "change the enclosing return type to `Result[T, E]` / `Option[T]` or handle with `match`",
			}
		}
		retEd := c.enums[c.cur.RetType.Name]
		if isBuiltinResult(opEd) {
			if isBuiltinOption(retEd) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       "cannot use `?` on `Result[T, E]` inside a function returning `Option[U]`",
					SuggestedEdit: "handle the `Result` with `match` or change the return type to `Result[U, E]`",
				}
			}
			if !isBuiltinResult(retEd) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot use `?` on `Result[T, E]` in function %q returning %s", c.cur.Name, formatTypeRefShort(c.cur.RetType)),
					SuggestedEdit: "return `Result[U, E]` from the enclosing function or handle with `match`",
				}
			}
			if !sameTypeRef(opEd.OriginArgs[1], retEd.OriginArgs[1]) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("`?` error type mismatch: expression has error type %s, enclosing function %q returns error type %s", formatTypeRefShort(opEd.OriginArgs[1]), c.cur.Name, formatTypeRefShort(retEd.OriginArgs[1])),
					SuggestedEdit: "map the error explicitly with `match` before returning",
				}
			}
			valTy := opEd.OriginArgs[0]
			return capMarked(valTy, c.typeContainsCap(valTy, nil)), nil
		}
		// isBuiltinOption(opEd)
		if isBuiltinResult(retEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       "cannot use `?` on `Option[T]` inside a function returning `Result[U, E]`",
				SuggestedEdit: "convert the `Option` to `Result` explicitly with `match` or `??`",
			}
		}
		if !isBuiltinOption(retEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot use `?` on `Option[T]` in function %q returning %s", c.cur.Name, formatTypeRefShort(c.cur.RetType)),
				SuggestedEdit: "return `Option[U]` from the enclosing function or provide a default with `??`",
			}
		}
		valTy := opEd.OriginArgs[0]
		return capMarked(valTy, c.typeContainsCap(valTy, nil)), nil

	case *CoalesceExpr:
		lTy, err := c.checkExpr(ex.Left)
		if err != nil {
			return TypeRef{}, err
		}
		lEd := c.enums[lTy.Name]
		if isBuiltinResult(lEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       "`??` only works on `Option[T]`, not `Result[T, E]`",
				SuggestedEdit: "propagate errors with `?`, handle with `match`, or use `UnwrapResultOr` of `std/result`",
			}
		}
		if !isBuiltinOption(lEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("`??` requires an `Option[T]` left-hand operand, got %s", formatTypeRefShort(lTy)),
			}
		}
		valTy := lEd.OriginArgs[0]
		rTy, err := c.checkExpr(ex.Right)
		if err != nil {
			return TypeRef{}, err
		}
		if err := c.checkStore(ex.Right, rTy, valTy, ex.Span, "`??` fallback"); err != nil {
			return TypeRef{}, err
		}
		if err := c.checkNotScopedEscape(rTy, ex.Span, "the fallback of `??`"); err != nil {
			return TypeRef{}, err
		}
		return capMarked(valTy, c.typeContainsCap(valTy, nil)), nil

	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := c.enums[id.Name]; ok2 {
				for _, v := range ed.Variants {
					if v.Name == ex.Field {
						if v.HasType {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E200_TYPE_ERROR",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("enum variant %s.%s requires a payload argument", ed.Name, v.Name),
							}
						}
						return TypeRef{Name: ed.Name, Span: ex.Span}, nil
					}
				}
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, ex.Field),
				}
			}
		}
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		sn := ty.Name
		if ty.Name == "Ref" {
			sn = ty.DType
		}
		sd, ok := c.structs[sn]
		if !ok {
			if mt, err := c.methodAsValue(ex, ty); mt.Name != "" || err != nil {
				return mt, err
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("cannot access field %q on non-struct type %q", ex.Field, writtenType(ty)),
			}
		}
		for _, fld := range sd.Fields {
			if fld.Name == ex.Field {
				if err := c.checkFieldVisible(sd, fld.Name, ex.Span); err != nil {
					return TypeRef{}, err
				}
				return capMarked(fld.Type, c.typeContainsCap(ty, nil)), nil
			}
		}
		if mt, err := c.methodAsValue(ex, ty); mt.Name != "" || err != nil {
			return mt, err
		}
		return TypeRef{}, withNearName(&Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      ex.Span,
			Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, ex.Field),
		}, ex.Field, fieldNames(sd))

	case *StructLitExpr:
		if isCapType(ex.TypeName) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot forge capability ticket %q via struct literal", ex.TypeName),
				SuggestedEdit: fmt.Sprintf("accept %q as a parameter derived from `main(os OS)`", ex.TypeName),
			}
		}
		sd, ok := c.structs[ex.TypeName]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("unknown struct type %q", ex.TypeName),
			}
		}
		if sd.WeakOf != nil {
			if err := c.checkTypeKnown(*sd.WeakOf, ex.Span); err != nil {
				return TypeRef{}, err
			}
		}
		fieldSet := make(map[string]*StructField, len(sd.Fields))
		for idx := range sd.Fields {
			fieldSet[sd.Fields[idx].Name] = &sd.Fields[idx]
		}
		provided := make(map[string]bool, len(ex.Fields))
		for i, fld := range ex.Fields {
			var df *StructField
			if fld.Name != "" {
				var exists bool
				df, exists = fieldSet[fld.Name]
				if !exists {
					return TypeRef{}, withNearName(&Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      fld.Span,
						Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, fld.Name),
					}, fld.Name, fieldNames(sd))
				}
			} else if i >= len(sd.Fields) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      fld.Span,
					Message:   fmt.Sprintf("too many positional fields for struct %q", sd.Name),
				}
			} else {
				df = &sd.Fields[i]
			}
			if provided[df.Name] {
				if err := c.typeErr(fld.Span, "field %s.%s is given twice", sd.Name, df.Name); err != nil {
					return TypeRef{}, err
				}
			}
			if (fld.Name == "") != (ex.Fields[0].Name == "") {
				if err := c.typeErr(fld.Span, "struct literal %s mixes named and positional fields", sd.Name); err != nil {
					return TypeRef{}, err
				}
			}
			provided[df.Name] = true
			if err := c.checkFieldVisible(sd, df.Name, fld.Span); err != nil {
				return TypeRef{}, err
			}
			ft, err := c.checkExpr(fld.Value)
			if err != nil {
				return TypeRef{}, err
			}
			if isCapType(df.Type.Name) && ft.Name != df.Type.Name {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          fld.Span,
					Message:       fmt.Sprintf("cannot initialize capability field %s.%s (%s) from %q", sd.Name, df.Name, df.Type.Name, ft.Name),
					SuggestedEdit: fmt.Sprintf("pass a valid %s capability ticket", df.Type.Name),
				}
			}
			if err := c.checkNotScopedEscape(ft, fld.Span, "struct literal"); err != nil {
				return TypeRef{}, err
			}
			if !c.typeContainsCap(TypeRef{Name: sd.Name}, nil) {
				if err := c.refuseCapClosure(ft, fld.Span, fmt.Sprintf("field %s.%s of a struct without a capability", sd.Name, df.Name)); err != nil {
					return TypeRef{}, err
				}
			}
			if err := c.checkStore(fld.Value, ft, df.Type, fld.Span, fmt.Sprintf("field %s.%s", sd.Name, df.Name)); err != nil {
				return TypeRef{}, err
			}
		}
		for _, df := range sd.Fields {
			if c.zeroHasCap(df.Type, nil) && !provided[df.Name] {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot omit capability field %s.%s (%s) in struct literal (zero-init forging is forbidden)", sd.Name, df.Name, df.Type.Name),
					SuggestedEdit: fmt.Sprintf("provide an explicit %s capability ticket for field %q", df.Type.Name, df.Name),
				}
			}
			if !c.typeHasZero(df.Type) && !provided[df.Name] {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot omit field %s.%s (%s) in struct literal: type has no zero value", sd.Name, df.Name, writtenType(df.Type)),
					SuggestedEdit: fmt.Sprintf("provide an explicit value for field %q", df.Name),
				}
			}
		}
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, nil

	case *FnLitExpr:
		flExtra := map[string]TypeRef{"result": ex.RetType}
		if err := c.checkParamTypes(ex.Params, ex.RetType, nil, ex.Span); err != nil {
			return TypeRef{}, err
		}
		for i, p := range ex.Params {
			for _, q := range ex.Params[:i] {
				if q.Name == p.Name && p.Name != "_" {
					if err := c.typeErr(p.Span, "duplicate parameter %q", p.Name); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if mode := map[PassMode]string{ModeMut: "mut", ModeSink: "move"}[p.Mode]; mode != "" && !c.lenient {
				d := c.typeErr(p.Span, "closure parameter %q cannot be `%s`: a function value passes its arguments by value", p.Name, mode)
				d.SuggestedEdit = "capture the variable instead, return the new value, or declare a named function"
				return TypeRef{}, d
			}
			flExtra[p.Name] = p.Type
			if err := c.checkTypeRefContractPurity(p.Type, "closure parameter type"); err != nil {
				return TypeRef{}, err
			}
		}
		if err := c.checkTypeRefContractPurity(ex.RetType, "closure return type"); err != nil {
			return TypeRef{}, err
		}
		for _, ct := range ex.Contracts {
			if err := c.checkContractExprPurity(ct.Expr, "closure "+ct.Kind, flExtra); err != nil {
				return TypeRef{}, err
			}
		}
		c.noteRef(litSig(ex), inlineName, ex.Span)
		caps := c.collectClosureCaptures(ex, c.vars)
		ex.Captures = caps
		capturesCap := false
		capturesNonSend := false
		maxCapDepth := 0
		for _, capInfo := range caps {
			if outerVi, ok := c.vars[capInfo.Name]; ok {
				if capInfo.ByRef && !outerVi.mutable {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E103_IMMUTABLE_MUT",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("closure cannot mutate immutable outer binding %q", capInfo.Name),
						SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", capInfo.Name),
					}
				}
				if outerVi.lockedMut || (capInfo.ByRef && outerVi.lockedRead) {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("closure cannot capture %q while projected by an active `with` block", capInfo.Name),
						SuggestedEdit: "move closure creation outside the `with` block or capture by value",
					}
				}
				if c.typeContainsCap(capInfo.Ty, nil) || capMarked(outerVi.ty, outerVi.capturesCap).CapCapture {
					capturesCap = true
				}
				if outerVi.nonSend {
					capturesNonSend = true
				}
				if outerVi.scopedProj || outerVi.outerProj {
					if !ex.Scoped {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E105_SCOPED_ESCAPE",
							File:          c.file,
							Span:          ex.Span,
							Message:       fmt.Sprintf("scoped projection %q cannot be captured by an escaping closure", capInfo.Name),
							SuggestedEdit: "copy the value out of the projection or use a `scoped func`",
						}
					}
					ex.Scoped = true
				}
				if capInfo.ByRef || outerVi.scopedProj {
					if outerVi.scopeDepth > maxCapDepth {
						maxCapDepth = outerVi.scopeDepth
					}
				}
				if outerVi.maxCaptureDepth > maxCapDepth {
					maxCapDepth = outerVi.maxCaptureDepth
				}
			}
			if ns, _ := c.typeIsNonSend(capInfo.Ty, nil); ns {
				capturesNonSend = true
			}
			if capInfo.ByRef || capInfo.Ty.Scoped {
				ex.Scoped = true
				capturesNonSend = true
			}
		}
		if ex.Scoped && len(caps) > 0 && maxCapDepth < len(c.blockDecls) {
			maxCapDepth = len(c.blockDecls) // the captures of a scoped closure live in this block
		}
		savedVars := c.vars
		savedCur := c.cur
		savedDecls := c.blockDecls
		innerVars := make(map[string]*varInfo)
		for _, capInfo := range caps {
			outerMut := false
			outerCap := false
			outerDepth := len(savedDecls)
			outerMCD := 0
			outerMutRef := false
			outerFixed := false
			outerProj := false
			if ov, ok := savedVars[capInfo.Name]; ok {
				outerProj = ov.scopedProj || ov.outerProj
				outerMut = ov.mutable
				outerCap = ov.capturesCap
				outerDepth = ov.scopeDepth
				outerMCD = ov.maxCaptureDepth
				outerMutRef = ov.isMutRefParam
				outerFixed = ov.capFixed
			}
			innerVars[capInfo.Name] = &varInfo{
				ty:              capInfo.Ty,
				mutable:         capInfo.ByRef && outerMut,
				capturesCap:     outerCap,
				capFixed:        outerFixed,
				outerProj:       outerProj,
				scopeDepth:      outerDepth,
				maxCaptureDepth: outerMCD,
				isMutRefParam:   outerMutRef,
			}
		}
		var ptypes []TypeRef
		closDecls := make(map[string]Span, len(ex.Params))
		closDepth := len(savedDecls) + 1
		closSigCap := c.paramsHaveCap(ex.Params)
		for _, p := range ex.Params {
			pDepth := closDepth
			if p.Mode == ModeMut {
				pDepth = 0
			}
			pMCD := 0
			if p.Type.Scoped && p.Mode != ModeMut {
				pMCD = closDepth
			}
			innerVars[p.Name] = &varInfo{
				ty:              p.Type,
				mutable:         p.Mode == ModeMut,
				isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
				scopeDepth:      pDepth,
				maxCaptureDepth: pMCD,
				capturesCap:     closSigCap,
			}
			ptypes = append(ptypes, p.Type)
			closDecls[p.Name] = p.Span
		}
		savedLoops, savedBreakable := c.loops, c.breakable
		c.loops, c.breakable = 0, 0
		defer func() { c.loops, c.breakable = savedLoops, savedBreakable }()
		c.vars = innerVars
		c.cur = &FnDecl{Name: "<closure>", Params: ex.Params, RetType: ex.RetType, Pkg: savedCur.Pkg}
		c.blockDecls = append(append([]map[string]Span(nil), savedDecls...), closDecls)
		if err := c.checkContractTypes(ex.Contracts, map[string]TypeRef{"result": ex.RetType}); err != nil {
			c.vars, c.cur, c.blockDecls = savedVars, savedCur, savedDecls
			return TypeRef{}, err
		}
		if err := c.checkBody(ex.Body); err != nil {
			c.vars, c.cur, c.blockDecls = savedVars, savedCur, savedDecls
			return TypeRef{}, err
		}
		exitErr := c.checkExits(&FnDecl{Name: "closure", RetType: ex.RetType, Body: ex.Body}, ex.Span)
		c.vars = savedVars
		c.cur = savedCur
		c.blockDecls = savedDecls
		if exitErr != nil {
			return TypeRef{}, exitErr
		}
		for _, capInfo := range caps {
			if vi := innerVars[capInfo.Name]; vi != nil && vi.moved && !c.lenient {
				return TypeRef{}, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: vi.movedAt,
					Message:       fmt.Sprintf("closure moves captured variable %q, but a closure can run more than once", capInfo.Name),
					SuggestedEdit: fmt.Sprintf("pass %q to the closure as a parameter, or pass it on without `move`", capInfo.Name)}
			}
		}
		c.lastFnCaptures = caps
		for _, capInfo := range caps {
			c.lastFnCaptures = append(c.lastFnCaptures[:len(c.lastFnCaptures):len(c.lastFnCaptures)], c.heldCaptures(capInfo.Name)...)
		}
		c.lastMaxCaptureDepth = maxCapDepth
		rt := ex.RetType
		return TypeRef{Name: "Func", Scoped: ex.Scoped, NonSend: capturesNonSend, CapCapture: capturesCap, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil

	case *SliceExpr:
		vi, ok := c.vars[ex.Base]
		if !ok {
			return TypeRef{}, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("undefined variable %q", ex.Base)}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("use of moved variable %q", ex.Base)}
		}
		if vi.ty.Name != "Slice" && vi.ty.Name != "str" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot slice %q of type %s", ex.Base, writtenType(vi.ty))}
		}
		if err := c.checkIndexValue(ex.Lo); err != nil {
			return TypeRef{}, err
		}
		if err := c.checkIndexValue(ex.Hi); err != nil {
			return TypeRef{}, err
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot slice %q while mutably projected by an active `with mut` block", ex.Base),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		return vi.ty, nil

	case *IndexExpr:
		if ex.BaseExpr != nil {
			bty, err := c.checkExpr(ex.BaseExpr)
			if err != nil {
				return TypeRef{}, err
			}
			if c.specMap(bty) {
				return c.mapIndexType(ex, bty)
			}
			if err := c.checkIndexValue(ex.Index); err != nil {
				return TypeRef{}, err
			}
			if bty.Name == "str" {
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			if bty.Name == "Slice" {
				return c.elemType(bty, ex.Span), nil
			}
			return TypeRef{}, &Diagnostic{ErrorCode: "E205_NOT_A_TENSOR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot index value of type %s", bty.Name)}
		}
		vi, err := c.indexableVar(ex.Base, ex.Span, false)
		if err != nil {
			return TypeRef{}, err
		}
		if c.specMap(vi.ty) {
			return c.mapIndexType(ex, vi.ty)
		}
		if err := c.checkIndexValue(ex.Index); err != nil {
			return TypeRef{}, err
		}
		if vi.ty.Name == "str" {
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		return c.elemType(vi.ty, ex.Span), nil

	case *IdentExpr:
		if ex.Name == "_" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
				Message: "cannot use _ as a value: it names nothing"}
		}
		vi, ok := c.vars[ex.Name]
		if !ok {
			if fn, ok2 := c.funcs[ex.Name]; ok2 {
				if c.strictCaps && fn.ExternABI != "" {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("ambient extern %q function %q cannot be used as a value in strict capability mode", fn.ExternABI, fn.Name),
						SuggestedEdit: "use capability tickets instead of ambient FFI in strict capability mode",
					}
				}
				if err := c.checkFnVisible(fn, ex.Span); err != nil {
					return TypeRef{}, err
				}
				var ptypes []TypeRef
				for _, p := range fn.Params {
					if p.Mode == ModeMut || p.Mode == ModeSink {
						modeName := "mut"
						if p.Mode == ModeSink {
							modeName = "sink"
						}
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E200_TYPE_ERROR",
							File:          c.file,
							Span:          ex.Span,
							Message:       fmt.Sprintf("cannot use function %q with `%s` parameter %q as a first-class function value", fn.Name, modeName, p.Name),
							SuggestedEdit: "wrap the call in a closure or remove `mut`/`sink` from the parameter",
						}
					}
					ptypes = append(ptypes, p.Type)
				}
				if d := c.secretResultHidden(fn, ex.Span, "a function value"); d != nil {
					return TypeRef{}, d
				}
				if d := c.checkGhostCallee(fn, ex.Span, "a function value"); d != nil {
					return TypeRef{}, d
				}
				c.noteRef(fn, fn.Name, ex.Span)
				rt := fn.RetType
				if len(fn.RetTypes) > 1 {
					rt = c.funcAsValue(ex, fn)
				}
				return TypeRef{Name: "Func", Scoped: false, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("undefined variable %q", ex.Name) + typedCase(ex.Name),
			}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("use of moved variable %q (moved by `sink` at line %d)", ex.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("use `borrow %s` instead of `sink %s`", ex.Name, ex.Name),
			}
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot access %q while mutably projected by an active `with mut` block", ex.Name),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		if err := c.checkClosureNotLocked(vi, ex.Name, ex.Span); err != nil {
			return TypeRef{}, err
		}
		if len(vi.capturedVars) > 0 {
			c.lastFnCaptures = c.heldCaptures(ex.Name)
		}
		c.lastMaxCaptureDepth = vi.maxCaptureDepth
		ty := capMarked(vi.ty, vi.capturesCap)
		ty.NonSend = ty.NonSend || ty.Name == "Func" && vi.nonSend
		return ty, nil

	case *QuantExpr:
		// Typecheck quantifier binders in a nested lexical scope.
		savedKey, hadKey := c.vars[ex.KeyVar]
		var savedVal *varInfo
		hadVal := false
		if ex.ValVar != "" {
			savedVal, hadVal = c.vars[ex.ValVar]
		}
		if ex.Collection != nil {
			colTy, err := c.checkExpr(ex.Collection)
			if err != nil {
				return TypeRef{}, err
			}
			elemTy := TypeRef{Name: "i64", Span: ex.Span}
			if colTy.Name == "Slice" {
				if len(colTy.Inner) > 0 && colTy.Inner[0] != nil {
					elemTy = *colTy.Inner[0]
				} else if colTy.DType != "" {
					elemTy = TypeRef{Name: colTy.DType, Span: ex.Span}
				}
			}
			if ex.ValVar != "" {
				c.vars[ex.KeyVar] = &varInfo{ty: TypeRef{Name: "i64", Span: ex.Span}}
				c.vars[ex.ValVar] = &varInfo{ty: elemTy}
			} else {
				c.vars[ex.KeyVar] = &varInfo{ty: elemTy}
			}
		} else if ex.VarType != nil {
			c.vars[ex.KeyVar] = &varInfo{ty: *ex.VarType}
		} else {
			c.vars[ex.KeyVar] = &varInfo{ty: TypeRef{Name: "i64", Span: ex.Span}}
		}
		if ex.Where != nil {
			if _, err := c.checkExpr(ex.Where); err != nil {
				return TypeRef{}, err
			}
		}
		if _, err := c.checkExpr(ex.Body); err != nil {
			return TypeRef{}, err
		}
		if hadKey {
			c.vars[ex.KeyVar] = savedKey
		} else {
			delete(c.vars, ex.KeyVar)
		}
		if ex.ValVar != "" {
			if hadVal {
				c.vars[ex.ValVar] = savedVal
			} else {
				delete(c.vars, ex.ValVar)
			}
		}
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *BinaryExpr:
		lt, err := c.checkExpr(ex.Left)
		if err != nil {
			return TypeRef{}, err
		}
		rt, err := c.checkExpr(ex.Right)
		if err != nil {
			return TypeRef{}, err
		}
		return c.binaryType(ex, lt, rt)

	case *CallExpr:
		wholeCall := c.wholeCall == ex
		c.wholeCall = nil
		var ifaceCall *IfaceMethod // set for a call through an interface value
		var ifaceRecv string
		// Resolve Go/Gno-style struct method calls: `a.deposit(150)` -> `Vault.deposit(mut a, 150)`.
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if _, isFn := c.funcs[ex.Callee]; !isFn {
				recvName := ex.Callee[:dot]
				methName := ex.Callee[dot+1:]
				if _, isEnum := c.enums[recvName]; !isEnum {
					if vi, ok := c.vars[recvName]; ok {
						if vi.moved {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E101_USE_AFTER_MOVE",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("use of moved variable %q in method call %s", recvName, methName),
							}
						}
						if isCapType(vi.ty.Name) {
							if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@%s function %q cannot invoke capability method %s.%s", c.cur.Attr, c.cur.Name, vi.ty.Name, methName),
									SuggestedEdit: "remove the capability call or drop `@" + c.cur.Attr + "`",
								}
							}
							spec, okCap := capMethodLookup(vi.ty.Name, methName, ex.Span)
							if !okCap {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability %q has no method %q", vi.ty.Name, methName),
								}
							}
							if diag := c.sandbox.checkCapMethod(vi.ty.Name, methName, c.file, ex.Span); diag != nil {
								return TypeRef{}, diag
							}
							if len(ex.Args) != spec.nArgs {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability method %s.%s expects %d argument(s), got %d", vi.ty.Name, methName, spec.nArgs, len(ex.Args)),
								}
							}
							var atys []TypeRef
							for _, a := range ex.Args {
								aty, err := c.checkExpr(a.Expr)
								if err != nil {
									return TypeRef{}, err
								}
								atys = append(atys, aty)
								if vi.ty.Name == "Spawn" && methName == "run" {
									if err := c.checkThreadSpawnArg(a, aty, "Spawn.run"); err != nil {
										return TypeRef{}, err
									}
								}
							}
							if words, ok := capArgs[vi.ty.Name+"."+methName]; ok {
								if err := c.checkArgWords(vi.ty.Name+"."+methName, words, ex.Args, atys, ex.Span); err != nil {
									return TypeRef{}, err
								}
							}
							return spec.ret, nil
						}
						if iface, isIface := c.ifaces[vi.ty.Name]; isIface {
							if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@%s function %q cannot invoke interface method %s.%s (dynamic dispatch may perform side effects)", c.cur.Attr, c.cur.Name, iface.Name, methName),
									SuggestedEdit: "call a concrete pure function instead of an interface method inside `@" + c.cur.Attr + "`",
								}
							}
							im := iface.method(methName)
							if im == nil {
								return TypeRef{}, withNearName(&Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("interface %q has no method %q", iface.Name, methName),
								}, methName, methodNames(iface))
							}
							if len(ex.Args) != len(im.Params) {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("method %s.%s expects %d arguments, got %d", iface.Name, methName, len(im.Params), len(ex.Args)),
								}
							}
							if err := c.checkIfaceMethodVisible(iface, im.Name, ex.Span); err != nil {
								return TypeRef{}, err
							}
							ifaceCall, ifaceRecv = im, recvName
						} else {
							targetName, mfn := c.methodOf(vi.ty, methName)
							if mfn == nil {
								return TypeRef{}, withNearName(&Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("type %q has no method %q", writtenType(vi.ty), methName),
								}, methName, c.methodsOf(vi.ty.Name))
							}
							if mfn.Params[0].Mode == ModeMut && !vi.mutable {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E103_IMMUTABLE_MUT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("cannot call mut method %q on immutable binding %q", methName, recvName),
									SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass `mut %s`", recvName, recvName),
								}
							}
							ex.Callee = targetName
							ex.Args = append([]CallArg{{
								Mode: mfn.Params[0].Mode,
								Expr: &IdentExpr{Name: recvName, Span: ex.Span},
								Span: ex.Span,
							}}, ex.Args...)
						}
					}
				}
			}
		}

		// Check aliasing across arguments in the same call (handles plain vars,
		// field projections, and slice/map indexing via place-path overlap).
		// captures of the closures this call can run while it holds its `mut` arguments
		var callbackWrites []CaptureInfo
		if vi := c.vars[ex.Callee]; vi != nil && vi.ty.Name == "Func" {
			callbackWrites = append(callbackWrites, c.heldCaptures(ex.Callee)...)
		}
		var mutBorrowed []borrowedPlace
		var anyBorrowed []borrowedPlace
		argTypes := make([]TypeRef, 0, len(ex.Args))

		args := ex.Args
		calleeFn := c.funcs[ex.Callee]
		if err := c.checkFnVisible(calleeFn, ex.Span); err != nil {
			return TypeRef{}, err
		}
		if calleeFn != nil && calleeFn.Pkg == preludeOriginPkg {
			ret := calleeFn.RetType
			ret.Span = Span{}
			if err := c.checkTypeKnown(ret, ex.Span); err != nil {
				return TypeRef{}, err
			}
		}
		if isBuiltinName(ex.Callee) {
			// Later passes know built-ins by name. Locals were renamed, imported functions are qualified;
			// a package may reuse an outside-world name such as sleep_ms: no proof gives it a value.
			if vi := c.vars[ex.Callee]; vi != nil && vi.ty.Name == "Func" || calleeFn != nil && (c.program || !isCBuiltin(ex.Callee) || !isAmbientImpureBuiltin(ex.Callee)) {
				if err := c.typeErr(ex.Span, "%s is also a built-in function, so this call is unclear; give your own a different name", ex.Callee); err != nil {
					return TypeRef{}, err
				}
			}
		}
		var params []Param
		if ifaceCall != nil {
			params = ifaceCall.Params
			anyBorrowed = append(anyBorrowed, borrowedPlace{root: ifaceRecv, span: ex.Span})
		} else if calleeFn != nil {
			params = calleeFn.Params
		}

		for i, arg := range args {
			effMode := arg.Mode
			if arg.Mode == ModeMut {
				if err := c.checkMutWanted(ex.Callee, arg, i, params, ifaceCall != nil || calleeFn != nil); err != nil {
					return TypeRef{}, err
				}
			}
			if i < len(params) {
				if params[i].Mode == ModeMut {
					effMode = ModeMut
				} else if params[i].Mode == ModeSink {
					effMode = ModeSink
				}
			}
			if root, segs, ok := checkerPlacePath(arg.Expr); ok {
				place := borrowedPlace{root: root, segs: segs, span: arg.Span}
				placeLabel := formatPlacePath(root, segs)
				if effMode == ModeMut && (calleeFn == nil || c.cur == nil || calleeFn.Pkg == c.cur.Pkg) {
					if vi, exists := c.vars[root]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E103_IMMUTABLE_MUT",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot pass immutable binding %q to `mut` parameter of %q", placeLabel, ex.Callee),
							SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", root),
						}
					}
				}
				if effMode == ModeMut || effMode == ModeSink {
					for _, prev := range mutBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E102_MUT_ALIAS",
								File:          c.file,
								Span:          arg.Span,
								Message:       fmt.Sprintf("cannot pass overlapping mutable/move borrow `mut %s` in the same call (first borrow at col %d)", placeLabel, prev.span.Col),
								SuggestedEdit: fmt.Sprintf("pass distinct variables or non-overlapping fields instead of %s", placeLabel),
							}
						}
					}
					if vi, exists := c.vars[root]; exists && (vi.lockedMut || vi.lockedRead) {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E102_MUT_ALIAS",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot mutably borrow %q while projected by an active `with` block", placeLabel),
							SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
						}
					}
					for _, prev := range anyBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E102_MUT_ALIAS",
								File:          c.file,
								Span:          arg.Span,
								Message:       fmt.Sprintf("cannot mutably borrow %q while already borrowed at col %d", placeLabel, prev.span.Col),
								SuggestedEdit: "separate reads from mutable borrows",
							}
						}
					}
					mutBorrowed = append(mutBorrowed, place)
					anyBorrowed = append(anyBorrowed, place)
				} else if effMode == ModeBorrow || effMode == ModeValue {
					for _, prev := range mutBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E102_MUT_ALIAS",
								File:      c.file,
								Span:      arg.Span,
								Message:   fmt.Sprintf("cannot borrow %q while mutably borrowed at col %d", placeLabel, prev.span.Col),
							}
						}
					}
					anyBorrowed = append(anyBorrowed, place)
				}
			}

			if c.inGhost && (effMode == ModeMut || effMode == ModeSink) {
				if root, _, ok := checkerPlacePath(arg.Expr); ok {
					if vi, exists := c.vars[root]; exists && !vi.ghost {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E306_GHOST_INTERFERENCE",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("ghost code cannot pass non-ghost variable %q as `mut`/`sink`", root),
							SuggestedEdit: "pass non-ghost values by value/borrow in ghost code, or mutate only `ghost var` bindings",
						}
					} else if exists && calleeFn != nil {
						if err := c.checkGhostRefWrite(root, true, vi.ty, arg.Span); err != nil {
							return TypeRef{}, err
						}
					}
				}
			}
			c.lastFnCaptures = nil
			c.lastMaxCaptureDepth = 0
			prevArgGhost := c.inGhost
			if calleeFn != nil && i < len(calleeFn.Params) && calleeFn.Params[i].Ghost {
				c.inGhost = true
			}
			if lit, ok := arg.Expr.(*FnLitExpr); ok {
				lent := i < len(params) && params[i].Type.Scoped
				if fv := c.vars[ex.Callee]; fv != nil && fv.ty.Name == "Func" {
					lent = i < len(fv.ty.FnParams) && fv.ty.FnParams[i].Scoped
				}
				if lent {
					lit.Scoped = true // it cannot outlive the call, so it may use a `with` name
				}
			}
			ty, err := c.checkExpr(arg.Expr)
			c.inGhost = prevArgGhost
			if err != nil {
				return TypeRef{}, err
			}
			if _, isCall := arg.Expr.(*CallExpr); ty.Name == "Func" && !isCall {
				callbackWrites = append(callbackWrites, c.lastFnCaptures...)
			}
			if i < len(params) && params[i].Mode == ModeMut {
				if err := c.checkMutArg(arg, ty, params[i], i == 0 && calleeFn != nil && calleeFn.Recv != nil); err != nil {
					return TypeRef{}, err
				}
			}
			argTypes = append(argTypes, ty)

			// Apply move semantics for `sink`
			if effMode == ModeSink {
				if id, ok := arg.Expr.(*IdentExpr); ok {
					if vi, exists := c.vars[id.Name]; exists {
						vi.moved = true
						vi.movedAt = arg.Span
					}
				}
			}
		}

		if err := c.checkCallbackWrites(callbackWrites, mutBorrowed, ex.Span); err != nil {
			return TypeRef{}, err
		}

		if ifaceCall != nil {
			for ai, a := range args {
				aty, where := argTypes[ai], fmt.Sprintf("argument %d of %s", ai+1, ex.Callee)
				if (aty.Scoped || (aty.Name == "Func" && aty.NonSend)) && !params[ai].Type.Scoped {
					if err := c.checkNotScopedEscape(aty, a.Span, "interface call "+ex.Callee); err != nil {
						return TypeRef{}, err
					}
				}
				if err := c.checkStore(a.Expr, aty, params[ai].Type, a.Span, where); err != nil {
					return TypeRef{}, err
				}
				if !c.paramsHaveCap(params) {
					if err := c.refuseCapClosure(aty, a.Span, fmt.Sprintf("interface method %q, which takes no capability", ex.Callee)); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if n := len(ifaceCall.RetTypes); n > 1 && !wholeCall {
				if err := c.typeErr(ex.Span, "%s returns %d values; take them with `a, b := %s(...)`", ex.Callee, n, ex.Callee); err != nil {
					return TypeRef{}, err
				}
			}
			return capMarked(ifaceCall.RetType, c.paramsHaveCap(params)), nil
		}

		if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
			if _, isFn := c.funcs[ex.Callee]; !isFn {
				if ed, ok := c.enums[ex.Callee[:idx]]; ok {
					vName := ex.Callee[idx+1:]
					for _, v := range ed.Variants {
						if v.Name == vName {
							if !v.HasType {
								return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
									Message: fmt.Sprintf("unit variant %s.%s takes no arguments", ed.Name, v.Name)}
							}
							if len(args) != 1 {
								return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
									Message: fmt.Sprintf("enum variant %s.%s expects 1 payload argument, got %d", ed.Name, v.Name, len(args))}
							}
							if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, fmt.Sprintf("enum payload %s.%s", ed.Name, v.Name)); err != nil {
								return TypeRef{}, err
							}
							if !c.typeContainsCap(TypeRef{Name: ed.Name}, nil) {
								if err := c.refuseCapClosure(argTypes[0], args[0].Span, fmt.Sprintf("payload of %s.%s, an enum without a capability", ed.Name, v.Name)); err != nil {
									return TypeRef{}, err
								}
							}
							if err := c.checkStore(args[0].Expr, argTypes[0], v.Type, args[0].Span, fmt.Sprintf("payload of %s.%s", ed.Name, v.Name)); err != nil {
								return TypeRef{}, err
							}
							if err := c.checkArg(args[0], argTypes[0], v.Type, fmt.Sprintf("payload of %s.%s", ed.Name, v.Name)); err != nil {
								return TypeRef{}, err
							}
							return TypeRef{Name: ed.Name, Span: ex.Span}, nil
						}
					}
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
						Message: fmt.Sprintf("enum %q has no variant %q", ed.Name, vName)}
				}
			}
		}
		if fn, ok := c.funcs[ex.Callee]; ok {
			if fn.Ghost && !c.inGhost && !c.inSpecExpr {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ghost/lemma function %q cannot be used in a non-ghost expression", fn.Name),
					SuggestedEdit: "call lemmas as standalone statements or inside `ghost { ... }` / contracts",
				}
			}
			if c.inGhost && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ghost code cannot call extern %q function %q", fn.ExternABI, fn.Name),
					SuggestedEdit: "only call pure functions or lemmas inside ghost code",
				}
			}
			if c.strictCaps && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ambient extern %q call %q is forbidden in strict capability mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "use capability tickets instead of ambient FFI in strict capability mode",
				}
			}
			if err := c.mutBoundary(fn, args); err != nil {
				return TypeRef{}, err
			}
			if len(args) != len(fn.Params) {
				self := 0
				if fn.Recv != nil {
					self = 1
				}
				if err := c.typeErr(ex.Span, "%s expects %d argument(s), got %d", fn.Name, len(fn.Params)-self, len(args)-self); err != nil {
					return TypeRef{}, err
				}
			}
			for i, at := range argTypes {
				if i >= len(fn.Params) {
					break
				}
				pt := fn.Params[i].Type
				if isCapType(pt.Name) && at.Name != pt.Name {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("argument %d of %s requires capability ticket %q, got %q", i+1, fn.Name, pt.Name, at.Name),
						SuggestedEdit: fmt.Sprintf("pass a valid %q capability ticket derived from `main(os OS)`", pt.Name),
					}
				}
				isAutoDerefRecv := i == 0 && fn.Recv != nil && at.Name == "Ref" && at.DType == pt.Name
				if !isAutoDerefRecv {
					if err := c.checkStoreIn(fn.Params[i].Ghost, args[i].Expr, at, pt, args[i].Span, fmt.Sprintf("argument %d of %s", i+1, fn.Name)); err != nil {
						return TypeRef{}, err
					}
				}
				if at.Scoped && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E105_SCOPED_ESCAPE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass scoped function value to non-scoped parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)`", fn.Params[i].Name),
					}
				}
				if at.Name == "Func" && at.NonSend && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass closure capturing non-thread-safe state (Ref[T]) to parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)` or avoid capturing `Ref[T]`", fn.Params[i].Name),
					}
				}
				if !c.paramsHaveCap(fn.Params) {
					if err := c.refuseCapClosure(at, args[i].Span, fmt.Sprintf("capability-free function %q", fn.Name)); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if c.resolvedCalls != nil {
				c.resolvedCalls[ex] = fn
			}
			if len(fn.RetTypes) > 1 && !wholeCall {
				if err := c.typeErr(ex.Span, "%s returns %d values; take them with `a, b := %s(...)`", fn.Name, len(fn.RetTypes), fn.Name); err != nil {
					return TypeRef{}, err
				}
			}
			return capMarked(fn.RetType, c.paramsHaveCap(fn.Params)), nil
		}
		if vi, ok := c.vars[ex.Callee]; ok && vi.ty.Name == "Func" {
			if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("@%s function %q cannot invoke indirect function value %q", c.cur.Attr, c.cur.Name, ex.Callee),
					SuggestedEdit: "call a concrete pure function directly or drop `@" + c.cur.Attr + "`",
				}
			}
			if err := c.checkClosureNotLocked(vi, ex.Callee, ex.Span); err != nil {
				return TypeRef{}, err
			}
			if vi.ty.DType != "?" && len(argTypes) != len(vi.ty.FnParams) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("function value %q expects %d arguments, got %d", ex.Callee, len(vi.ty.FnParams), len(argTypes)),
				}
			}
			// The value's own parameters must show a capability before it may take such a closure.
			fnCap := vi.ty.DType != "?" && c.typesHaveCap(vi.ty.FnParams)
			for i, at := range argTypes {
				if !fnCap {
					if err := c.refuseCapClosure(at, args[i].Span, fmt.Sprintf("function value %q, which takes no capability", ex.Callee)); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if vi.ty.DType == "?" {
				for i, at := range argTypes {
					if err := c.checkNotScopedEscape(TypeRef{Scoped: at.Scoped}, args[i].Span, "a function value of unknown type"); err != nil {
						return TypeRef{}, err
					}
				}
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			for i, at := range argTypes {
				if (at.Scoped || (at.Name == "Func" && at.NonSend)) && !vi.ty.FnParams[i].Scoped {
					return TypeRef{}, c.checkNotScopedEscape(at, args[i].Span, "non-scoped function call")
				}
				if err := c.checkArg(args[i], at, vi.ty.FnParams[i], fmt.Sprintf("argument %d of %s", i+1, ex.Callee)); err != nil {
					return TypeRef{}, err
				}
			}
			for i, at := range argTypes {
				if err := c.checkStore(args[i].Expr, at, vi.ty.FnParams[i], args[i].Span, fmt.Sprintf("argument %d of %s", i+1, ex.Callee)); err != nil {
					return TypeRef{}, err
				}
			}
			if vi.ty.FnRet != nil {
				return capMarked(*vi.ty.FnRet, fnCap || vi.capturesCap), nil
			}
			return TypeRef{}, nil
		}
		// Built-ins that keep a value (push, map_set, chan_send, new, ...) would hide the closure.
		into := fmt.Sprintf("built-in %q", ex.Callee)
		if ex.Callee == sliceLit {
			into = "a slice"
		}
		for i, at := range argTypes {
			if err := c.refuseCapClosure(at, args[i].Span, into); err != nil {
				return TypeRef{}, err
			}
		}
		if !strings.HasPrefix(ex.Callee, "idmap_") {
			for i, at := range argTypes {
				if at.Name == "IdMap" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("IdMap cannot be passed to %s: only idmap_* builtins accept it (no conversion or address)", ex.Callee)}
				}
			}
		}
		if mk := strings.TrimPrefix(ex.Callee, "make_slice_"); strings.HasPrefix(ex.Callee, "make_") &&
			idmapInContainer(TypeRef{Name: "Slice", DType: mk[strings.IndexByte(mk, ':')+1:]}) ||
			ex.Callee == sliceLit && idmapInContainer(*ex.MakeType) {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: "IdMap cannot be an element of a slice, map or channel"}
		}
		if c.inGhost && isImpureBuiltin(ex.Callee) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ghost code cannot call impure builtin %q", ex.Callee),
				SuggestedEdit: "only call pure builtins or ghost/lemma functions inside ghost code",
			}
		}
		if ex.MakeType != nil {
			if err := c.checkTypeRefContractPurity(*ex.MakeType, "`make` type"); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkTypeKnown(*ex.MakeType, ex.Span); err != nil {
				return TypeRef{}, err
			}
		}
		if vi, isVar := c.vars[ex.Callee]; isVar {
			if err := c.typeErr(ex.Span, "%q is a %s, not a function", ex.Callee, formatTypeRefShort(vi.ty)); err != nil {
				return TypeRef{}, err
			}
		}
		if d := c.checkRefBuiltinArgs(ex.Callee, args, argTypes); d != nil {
			return TypeRef{}, d
		}
		if err := c.checkBuiltinArgs(ex, argTypes); err != nil {
			return TypeRef{}, err
		}
		if ex.Callee == sliceLit {
			sl := *ex.MakeType
			sl.Span = ex.Span
			return sl, nil
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_slice_")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			for i, at := range argTypes {
				if err := c.checkIntIndex(at, args[i].Span, "slice length"); err != nil {
					return TypeRef{}, err
				}
			}
			if c.typeContainsCap(elemTy, nil) {
				// Allow only empty make([]Cap, 0) since zero-length slices create no zero-initialized tickets.
				isZeroLen := len(args) == 1
				if isZeroLen {
					if il, ok := args[0].Expr.(*IntLitExpr); !ok || il.Unsigned || il.Val != 0 {
						isZeroLen = false
					}
				}
				if !isZeroLen {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("cannot zero-initialize slice of capability-bearing type %q via make([]%s, ...)", elemKey, elemKey),
						SuggestedEdit: "construct an empty slice `make([]T, 0)` and push legitimately obtained capability tickets",
					}
				}
			}
			if !c.typeHasZero(elemTy) {
				isZeroLen := len(args) == 1
				if isZeroLen {
					if il, ok := args[0].Expr.(*IntLitExpr); !ok || il.Unsigned || il.Val != 0 {
						isZeroLen = false
					}
				}
				if !isZeroLen {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E200_TYPE_ERROR",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("cannot zero-initialize slice of type %q without a zero value via make([]%s, ...)", writtenType(elemTy), writtenType(elemTy)),
						SuggestedEdit: "construct an empty slice `make([]T, 0)` and push values, or use a slice literal",
					}
				}
			}
			sl := TypeRef{Name: "Slice", DType: elemKey, Span: ex.Span}
			return withElems(sl, ex.MakeType), nil
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			mapKey := strings.TrimPrefix(ex.Callee, "make_map:")
			valTy := c.mapValType(mapKey, ex.Span)
			if c.typeContainsCap(valTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot create Map with capability-bearing value type %q (missing-key lookups would forge zero-initialized tickets)", writtenType(valTy)),
					SuggestedEdit: "store capability tickets in explicit struct fields or function parameters rather than Map values",
				}
			}
			return withElems(TypeRef{Name: "Map", DType: mapKey, Span: ex.Span}, ex.MakeType), nil
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_chan:")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			for i, at := range argTypes {
				if err := c.checkIntIndex(at, args[i].Span, "channel capacity"); err != nil {
					return TypeRef{}, err
				}
			}
			if c.typeContainsCap(elemTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot create Chan of capability-bearing type %q (receiving from a closed channel would forge a zero-initialized ticket)", elemKey),
					SuggestedEdit: "pass capability tickets directly to spawned closures or wrap in a checked option",
				}
			}
			if err := c.checkSendType(elemTy, ex.Span, "Chan["+elemKey+"]"); err != nil {
				return TypeRef{}, err
			}
			return withElems(TypeRef{Name: "Chan", DType: elemKey, Span: ex.Span}, ex.MakeType), nil
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_mutex:")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			if len(argTypes) >= 1 {
				if err := c.checkArg(args[0], argTypes[0], elemTy, "Mutex initial value"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) == 0 && c.typeContainsCap(elemTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot zero-initialize Mutex of capability-bearing type %q without an initial value", elemKey),
					SuggestedEdit: "provide a legitimately obtained capability value to `make(Mutex[T], init)`",
				}
			}
			if len(argTypes) == 0 && !c.typeHasZero(elemTy) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot zero-initialize Mutex of type %q without an initial value", writtenType(elemTy)),
					SuggestedEdit: "provide an initial value to `make(Mutex[T], init)`",
				}
			}
			if err := c.checkSendType(elemTy, ex.Span, "Mutex["+elemKey+"]"); err != nil {
				return TypeRef{}, err
			}
			if len(argTypes) >= 1 {
				if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "Mutex["+elemKey+"]"); err != nil {
					return TypeRef{}, err
				}
				if err := c.checkSendType(argTypes[0], args[0].Span, "Mutex["+elemKey+"]"); err != nil {
					return TypeRef{}, err
				}
			}
			return withElems(TypeRef{Name: "Mutex", DType: elemKey, Span: ex.Span}, ex.MakeType), nil
		}
		if c.strictCaps && isAmbientImpureBuiltin(ex.Callee) {
			ticket := capTicketForBuiltin(ex.Callee)
			fnName := "this function"
			if c.cur != nil && c.cur.Name != "" {
				fnName = c.cur.Name
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_MISSING",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ambient side-effect builtin %q is forbidden in strict capability mode (requires %s ticket)", ex.Callee, ticket),
				SuggestedEdit: fmt.Sprintf("accept a %s capability parameter in %s instead of calling ambient %q", ticket, fnName, ex.Callee),
			}
		}
		if d := c.checkBuiltinMutTarget(ex.Callee, args); d != nil {
			return TypeRef{}, d
		}
		switch ex.Callee {
		case "new":
			if len(argTypes) != 1 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "new(...) expects 1 struct literal argument"}
			}
			if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "new(...)"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "Ref", DType: argTypes[0].Name, Span: ex.Span}, nil
		case weakNew:
			return TypeRef{Name: weakCell, Span: ex.Span}, nil
		case weakGet:
			return argTypes[1], nil
		case "is_nil", "map_has", "str_eq", "file_exists", "ed25519_verify", "sig_shutdown_requested":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "str_cmp":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "args_get", "str_concat", "str_slice", "i64_to_str", "bytes_to_str", "sha256_hex", "ed25519_pubkey", "ed25519_sign", "tcp_read", "tcp_peer_addr", "file_read_text", "chan_recv_str", "env_get":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "env_has":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "sig_trap_shutdown", "file_rename", "file_remove", "dir_mkdir_all":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "thread_spawn":
			if len(argTypes) >= 1 {
				if err := c.checkThreadSpawnArg(args[0], argTypes[0], "thread_spawn"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_send", "chan_try_send":
			if len(argTypes) != 2 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("%s expects (Chan[T], T)", ex.Callee)}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, ex.Callee); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkSendType(argTypes[1], args[1].Span, ex.Callee); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "idmap_new":
			if len(argTypes) != 0 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_new expects no arguments"}
			}
			return TypeRef{Name: "IdMap", Span: ex.Span}, nil
		case "idmap_len":
			if len(argTypes) != 1 || argTypes[0].Name != "IdMap" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_len expects (IdMap)"}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "idmap_put", "idmap_get":
			want := 2
			sig := "idmap_get expects (IdMap, Ref[T])"
			if ex.Callee == "idmap_put" {
				want, sig = 3, "idmap_put expects (mut IdMap, Ref[T], i64)"
			}
			if len(argTypes) != want || argTypes[0].Name != "IdMap" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span, Message: sig}
			}
			if argTypes[1].Name != "Ref" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[1].Span,
					Message:       fmt.Sprintf("%s key must be a heap reference Ref[T], got %s", ex.Callee, formatTypeRefShort(argTypes[1])),
					SuggestedEdit: "allocate the key with new(T{...}); IdMap compares object identity, not values"}
			}
			if ex.Callee == "idmap_get" {
				if c.multiInit == Expr(ex) {
					return TypeRef{Name: "i64", Span: ex.Span}, nil
				}
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_get returns (i64, bool); bind both results: v, ok := idmap_get(m, r)"}
			}
			if !isIntType(argTypes[2].Name) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[2].Span,
					Message: fmt.Sprintf("idmap_put value must be i64, got %s", formatTypeRefShort(argTypes[2]))}
			}
			id := rootIdent(args[0].Expr)
			if _, isCall := args[0].Expr.(*CallExpr); id == nil || isCall {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[0].Span,
					Message: "idmap_put needs a mutable variable or field, not a temporary value"}
			}
			if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
				return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
					Message: fmt.Sprintf("cannot mutate immutable IdMap %q", id.Name)}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_recv", "chan_try_recv":
			if len(argTypes) != 1 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("%s expects (Chan[T])", ex.Callee)}
			}
			elemTy := c.elemType(argTypes[0], ex.Span)
			if !c.typeHasZero(elemTy) && c.chanRecvOK != Expr(ex) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message:       fmt.Sprintf("%s on Chan[%s] requires a fresh immutable `v, ok := %s(...)` or `_, ok = %s(...)` binding", ex.Callee, writtenType(elemTy), ex.Callee, ex.Callee),
					SuggestedEdit: fmt.Sprintf("bind the result with `v, ok := %s(...)`", ex.Callee)}
			}
			return elemTy, nil
		case "chan_recv_timeout":
			if len(argTypes) != 2 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_recv_timeout expects (Chan[T], timeout_ms i64)"}
			}
			elemTy := c.elemType(argTypes[0], ex.Span)
			if !c.typeHasZero(elemTy) && c.chanRecvOK != Expr(ex) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message:       fmt.Sprintf("chan_recv_timeout on Chan[%s] requires a fresh immutable `v, ok := chan_recv_timeout(...)` or `_, ok = chan_recv_timeout(...)` binding", writtenType(elemTy)),
					SuggestedEdit: "bind the result with `v, ok := chan_recv_timeout(...)`"}
			}
			return elemTy, nil
		case "chan_len":
			if len(argTypes) != 1 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_len expects (Chan[T])"}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_close":
			if c.strictCaps && (len(argTypes) != 1 || argTypes[0].Name != "Chan") {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       "ambient chan_close(i64) is forbidden in strict capability mode; pass a typed Chan[T] handle",
					SuggestedEdit: "use a typed `Chan[T]` handle with `chan_close(ch)`",
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_select":
			if len(argTypes) < 2 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_select expects (timeout_ms i64, ch0 Chan[T0], ...)"}
			}
			for i := 1; i < len(argTypes); i++ {
				if argTypes[i].Name != "Chan" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("chan_select argument %d must be Chan[T], got %s", i, argTypes[i].Name)}
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "mutex_get":
			if len(argTypes) != 1 || argTypes[0].Name != "Mutex" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "mutex_get expects (Mutex[T])"}
			}
			return c.elemType(argTypes[0], ex.Span), nil
		case "mutex_set":
			if len(argTypes) != 2 || argTypes[0].Name != "Mutex" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "mutex_set expects (Mutex[T], T)"}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "mutex_set"); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkSendType(argTypes[1], args[1].Span, "mutex_set"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "proof_assert", "unfold", "fold":
			if ex.Callee == "proof_assert" {
				for _, a := range ex.Args {
					if err := c.checkContractExprPurity(a.Expr, "proof_assert", nil); err != nil {
						return TypeRef{}, err
					}
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "unchanged", "has", "owns", "reads", "ownsAll", "readsAll":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "ite":
			if len(argTypes) >= 2 {
				return argTypes[1], nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "old", "declassify":
			if len(argTypes) >= 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_map_str_i64":
			return TypeRef{Name: "Map", DType: "str:i64", Span: ex.Span}, nil
		case "make_map_str_str":
			return TypeRef{Name: "Map", DType: "str:str", Span: ex.Span}, nil
		case "map_set", "map_del":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot mutate immutable map %q", id.Name)}
					}
				}
			}
			if ex.Callee == "map_set" && len(argTypes) >= 3 {
				if err := c.checkNotScopedEscape(argTypes[2], args[2].Span, "map_set"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_get":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" {
				return c.elemType(argTypes[0], ex.Span), nil
			}
			if len(argTypes) >= 1 && argTypes[0].Name == "" {
				return TypeRef{}, nil // map of unknown type (e.g. from an unresolved callee)
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_keys":
			key := "str"
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" && argTypes[0].DType != "" {
				key, _, _ = strings.Cut(argTypes[0].DType, ":")
			}
			return TypeRef{Name: "Slice", DType: key, Span: ex.Span}, nil
		case "make_slice_u8", "slice_u8", "str_to_bytes", "file_pread", "csprng_bytes":
			return TypeRef{Name: "Slice", DType: "u8", Span: ex.Span}, nil
		case "make_slice_i64", "slice_i64":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "make_slice_f32", "slice_f32":
			return TypeRef{Name: "Slice", DType: "f32", Span: ex.Span}, nil
		case "make_slice_str", "slice_str", "dir_list":
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "append":
			if len(argTypes) != 2 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("append expects 2 arguments (slice, value), got %d", len(argTypes))}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "append"); err != nil {
				return TypeRef{}, err
			}
			if argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(args[1].Expr, argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return argTypes[0], nil
		case "push":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot push into immutable slice %q", id.Name)}
					}
				}
			}
			if len(argTypes) >= 2 {
				if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "push"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) >= 2 && argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(args[1].Expr, argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "file_read_bytes":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "rsqrt", "sqrt", "exp", "log", "cos", "sin":
			if len(argTypes) == 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "pow":
			if len(argTypes) == 2 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "f32", "f64", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
			return TypeRef{Name: ex.Callee, Span: ex.Span}, nil
		case "f32_from_bits":
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "f64_from_bits", "str_to_f64", "f64_nan", "f64_inf":
			return TypeRef{Name: "f64", Span: ex.Span}, nil
		case "f64_to_str":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "f64_is_nan", "f64_is_inf":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "f32_to_bits", "f64_to_bits", "print_f64", "wrap_add", "wrap_sub", "wrap_mul":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if sig, ok := simdBuiltinSigs[ex.Callee]; ok {
			if isSimdStoreBuiltin(ex.Callee) && len(args) >= 1 {
				if args[0].Mode != ModeMut {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E103_IMMUTABLE_MUT",
						File:          c.file,
						Span:          args[0].Span,
						Message:       fmt.Sprintf("%s requires explicit `mut` on target slice", ex.Callee),
						SuggestedEdit: "pass `mut` on the destination slice argument",
					}
				}
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{
							ErrorCode: "E103_IMMUTABLE_MUT",
							File:      c.file,
							Span:      args[0].Span,
							Message:   fmt.Sprintf("cannot mutate immutable slice %q via %s", id.Name, ex.Callee),
						}
					}
				}
			}
			rt := builtinType(sig.ret)
			rt.Span = ex.Span
			return rt, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil
	}
	return TypeRef{}, nil
}

// indexableVar resolves a live Slice or (for reads) str binding used with x[i].
func (c *Checker) indexableVar(name string, sp Span, write bool) (*varInfo, *Diagnostic) {
	vi, ok := c.vars[name]
	if !ok {
		return nil, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: sp,
			Message: fmt.Sprintf("undefined variable %q", name)}
	}
	if vi.moved {
		return nil, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: sp,
			Message: fmt.Sprintf("use of moved variable %q (moved at line %d)", name, vi.movedAt.Line)}
	}
	if vi.ty.Name == "Slice" || (!write && (vi.ty.Name == "str" || c.specMap(vi.ty))) {
		return vi, nil
	}
	return nil, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("cannot index %q of type %s", name, writtenType(vi.ty))}
}

type borrowedPlace struct {
	root string
	segs []string
	span Span
}

// placeDepth is the block depth of the variable that a write to name ends up in.
func (c *Checker) placeDepth(name string) int {
	vi := c.vars[name]
	for vi.scopedProj && c.vars[vi.projRoot] != nil && c.vars[vi.projRoot] != vi {
		vi = c.vars[vi.projRoot]
	}
	return vi.scopeDepth
}

// heldCaptures lists what the closure in variable name captures, also through closures it holds.
func (c *Checker) heldCaptures(name string) []CaptureInfo {
	vi := c.vars[name]
	if vi == nil {
		return nil
	}
	byRef := map[string]bool{}
	for _, r := range vi.capturedByRef {
		byRef[r] = true
	}
	var out []CaptureInfo
	for _, n := range vi.capturedVars {
		out = append(out, CaptureInfo{Name: n, ByRef: byRef[n]})
	}
	return out
}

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
	if ty.Name == "Map" && ty.DType != "" {
		return c.typeIsNonSend(c.mapValType(ty.DType, ty.Span), seen)
	}
	if _, isIface := c.ifaces[ty.Name]; isIface {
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
					fn := fld.Type.Name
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
					vn := v.Type.Name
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

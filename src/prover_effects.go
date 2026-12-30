package main

import "strings"

// Static types and write effects: what running a piece of code may change.

// typeLookup resolves a variable name to its type; ok=false when not a variable.
type typeLookup func(name string) (TypeRef, bool)

// cBuiltins are the names the C backend compiles itself before looking at user functions.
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
	m[weakNew], m[weakGet], m[sliceLit], m[arrayLit], m[zeroBuiltin] = true, true, true, true, true
	return m
}()

func isCBuiltin(name string) bool {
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

// isBuiltinName reports whether some pass gives calls of name a fixed meaning.
func isBuiltinName(name string) bool {
	_, sig := builtinSigs[name]
	return sig || isCBuiltin(name) || isNumType(name) || name == "cap" || name == "view"
}

type calleeKind int

const (
	calleeUnknown calleeKind = iota // closure, interface method, or an ambiguous name
	calleeBuiltin
	calleeFunc
	calleeCap  // method of a capability handle such as `io.println`
	calleeEnum // enum variant constructor
)

// resolveCallee names the code a call really runs; any doubt gives calleeUnknown.
func (p *prover) resolveCallee(ce *CallExpr, look typeLookup) (calleeKind, *FnDecl) {
	fn := p.funcs[ce.Callee]
	if _, isVar := look(ce.Callee); isVar {
		return calleeUnknown, nil
	}
	if isCBuiltin(ce.Callee) {
		if fn != nil {
			return calleeUnknown, nil // the checker and the C backend pick different targets
		}
		return calleeBuiltin, nil
	}
	if fn != nil {
		if len(ce.Args) != len(fn.Params) {
			return calleeUnknown, nil
		}
		return calleeFunc, fn
	}
	if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
		root := ce.Callee[:dot]
		if ty, isVar := look(root); isVar {
			if isCapType(ty.Name) {
				return calleeCap, nil
			}
			return calleeUnknown, nil
		}
		if _, ok := p.enums[root]; ok {
			return calleeEnum, nil
		}
	}
	return calleeUnknown, nil
}

func elemTypeOfKey(key string) TypeRef {
	if strings.HasPrefix(key, "Array:") {
		rest := strings.TrimPrefix(key, "Array:")
		if n, _, ok := parseArrayDType(rest); ok {
			return TypeRef{Name: "Array", ArrayLen: n, DType: rest}
		}
		return TypeRef{Name: "Array", DType: rest}
	}
	for _, n := range []string{"Ref", "Slice", "Map", "Chan", "Mutex"} {
		if strings.HasPrefix(key, n+":") {
			return TypeRef{Name: n, DType: key[len(n)+1:]}
		}
	}
	return TypeRef{Name: key}
}

func isSeqType(name string) bool {
	return name == "Slice" || name == "str" || name == "Map" || plainTypeName(name) == "Tensor"
}

func isFloatType(name string) bool { return name == "f32" || name == "f64" }

// scalarType reports the types whose values enter the linear integer core.
func scalarType(name string) bool { return isIntType(name) || name == "bool" }

// builtinRetType covers bodies the checker did not annotate (imported packages).
func builtinRetType(ce *CallExpr, arg func(int) TypeRef) TypeRef {
	n := ce.Callee
	if sig, ok := simdBuiltinSigs[n]; ok && sig.ret != "" {
		return builtinType(sig.ret)
	}
	if isIntType(n) || isFloatType(n) {
		return TypeRef{Name: n}
	}
	if strings.HasPrefix(n, "make_") || n == sliceLit || n == arrayLit || n == zeroBuiltin {
		if ce.MakeType != nil {
			return *ce.MakeType
		}
		switch {
		case strings.HasPrefix(n, "make_slice_"):
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(n, "make_slice_")}
		case strings.HasPrefix(n, "make_map:"):
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(n, "make_map:")}
		case strings.HasPrefix(n, "make_chan:"):
			return TypeRef{Name: "Chan", DType: strings.TrimPrefix(n, "make_chan:")}
		case strings.HasPrefix(n, "make_mutex:"):
			return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(n, "make_mutex:")}
		}
	}
	switch n {
	case "idmap_new":
		return TypeRef{Name: "IdMap"}
	case weakNew:
		return TypeRef{Name: weakCell}
	case weakGet:
		return arg(1)
	case "len", "str_cmp", "str_find", "str_byte", "str_to_i64", "map_set", "map_del",
		"idmap_put", "idmap_len",
		"push", "args_len", "time_ms", "chan_len", "wrap_add", "wrap_sub", "wrap_mul", "f32_to_bits", "f64_to_bits",
		"assert", "print_str", "print_i64", "print_byte", "file_len":
		return TypeRef{Name: "i64"}
	case "str_concat", "str_slice", "i64_to_str", "bytes_to_str", "sha256_hex", "f64_to_str", "args_get":
		return TypeRef{Name: "str"}
	case "map_keys":
		if t := arg(0); t.Name == "Map" {
			if c := strings.IndexByte(t.DType, ':'); c >= 0 {
				return TypeRef{Name: "Slice", DType: t.DType[:c]}
			}
		}
	case "str_to_bytes", "csprng_bytes":
		return TypeRef{Name: "Slice", DType: "u8"}
	case "is_nil", "f64_is_nan", "f64_is_inf", "map_has", "str_eq":
		return TypeRef{Name: "bool"}
	case "f64_from_bits", "str_to_f64", "f64_nan", "f64_inf":
		return TypeRef{Name: "f64"}
	case "append", "old", "declassify":
		return arg(0)
	case "sqrt", "rsqrt", "exp", "log", "cos", "sin", "pow":
		argNames := make([]string, len(ce.Args))
		for i := range ce.Args {
			argNames[i] = arg(i).Name
		}
		rt, _ := mathBuiltinResultType(n, argNames...)
		return TypeRef{Name: rt}
	case "new":
		if t := arg(0); t.Name != "" {
			return TypeRef{Name: "Ref", DType: t.Name}
		}
	case "map_get":
		if t := arg(0); t.Name == "Map" {
			if c := strings.IndexByte(t.DType, ':'); c >= 0 {
				return elemTypeOfKey(t.DType[c+1:])
			}
		}
	}
	return TypeRef{}
}

// typeOf gives the static type of e; the zero TypeRef means "not known".
func (p *prover) typeOf(e Expr, look typeLookup) TypeRef {
	switch x := e.(type) {
	case nil:
		return TypeRef{}
	case *IntLitExpr:
		if x.Unsigned {
			return TypeRef{Name: "u64"}
		}
		return TypeRef{Name: "i64"}
	case *FloatLitExpr:
		return TypeRef{Name: "f64"}
	case *BoolLitExpr:
		return TypeRef{Name: "bool"}
	case *StrLitExpr:
		return TypeRef{Name: "str"}
	case *StructLitExpr:
		return TypeRef{Name: x.TypeName}
	case *IdentExpr:
		if ty, ok := look(x.Name); ok && ty.Name != "" {
			return ty
		}
	case *FieldExpr:
		if sd, ok := p.structDeclOf(p.typeOf(x.X, look)); ok {
			for _, fld := range sd.Fields {
				if fld.Name == x.Field {
					return fld.Type
				}
			}
		}
	case *UnaryExpr:
		if x.Op == "!" {
			return TypeRef{Name: "bool"}
		}
		if x.Op == "-" {
			return p.typeOf(x.X, look)
		}
	case *BinaryExpr:
		switch x.Op {
		case "==>", "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			return TypeRef{Name: "bool"}
		}
		return p.binType(x, p.typeOf(x.Left, look), p.typeOf(x.Right, look))
	case *IndexExpr:
		base := TypeRef{}
		if x.BaseExpr != nil {
			base = p.typeOf(x.BaseExpr, look)
		} else if ty, ok := look(x.Base); ok {
			base = ty
		}
		if base.Name == "str" || (base.Name == "Slice" && base.DType == "u8") {
			return TypeRef{Name: "i64"}
		}
		if base.Name == "Slice" && base.DType != "" {
			return elemTypeOfKey(base.DType)
		}
		if base.Name == "Array" {
			if len(base.Inner) == 1 && base.Inner[0] != nil {
				return *base.Inner[0]
			}
			if _, ek, ok := arrayDTypeParts(base.DType); ok {
				return elemTypeOfKey(ek)
			}
		}
	case *SliceExpr:
		if ty, ok := look(x.Base); ok {
			if ty.Name == "Array" {
				if len(ty.Inner) == 1 && ty.Inner[0] != nil {
					ec := *ty.Inner[0]
					return TypeRef{Name: "Slice", DType: containerElemKey(ec), Inner: []*TypeRef{&ec}}
				}
				if _, ek, has := arrayDTypeParts(ty.DType); has {
					return TypeRef{Name: "Slice", DType: ek}
				}
			}
			return ty
		}
	case *CallExpr:
		switch kind, fn := p.resolveCallee(x, look); kind {
		case calleeFunc:
			return fn.RetType
		case calleeEnum:
			return TypeRef{Name: x.Callee[:strings.IndexByte(x.Callee, '.')]}
		case calleeCap:
			root, method, _ := strings.Cut(x.Callee, ".")
			handle, _ := look(root)
			if spec, ok := capMethodLookup(handle.Name, method, x.Span); ok {
				return TypeRef{Name: spec.ret.Name, DType: spec.ret.DType}
			}
		case calleeBuiltin:
			if ty := builtinRetType(x, func(i int) TypeRef {
				if i < len(x.Args) {
					return p.typeOf(x.Args[i].Expr, look)
				}
				return TypeRef{}
			}); ty.Name != "" {
				return ty
			}
		case calleeUnknown:
			if p.funcs[x.Callee] != nil {
				return TypeRef{} // clash: the checker's answer may be for another function
			}
		}
	}
	return p.exprTypes[e]
}

// binType is the type C computes an arithmetic or bit operation in.
func (p *prover) binType(x *BinaryExpr, lt, rt TypeRef) TypeRef {
	switch x.Op {
	case "+", "-", "*", "/", "%":
		if lt.Name == "str" {
			return lt
		}
		if isFloatType(lt.Name) || isFloatType(rt.Name) {
			return TypeRef{Name: "f64"}
		}
		return TypeRef{Name: unifyBinIntType(lt.Name, rt.Name, x.Left, x.Right)}
	case "&", "|", "^", "<<", ">>":
		if isIntType(lt.Name) {
			return TypeRef{Name: bitType(x.Op, x.Left, x.Right, lt.Name, rt.Name)}
		}
	}
	return TypeRef{}
}

// effects lists what code may change, apart from its own locals.
type effects struct {
	places map[string]bool // env places: "x" (whole variable) or "x.f"
	fields map[string]bool // fields written through some Ref, by name
	all    bool            // every Ref field and every variable captured by a closure
}

func noEffects() *effects {
	return &effects{places: map[string]bool{}, fields: map[string]bool{}}
}

func (e *effects) empty() bool {
	return e == nil || (!e.all && len(e.places) == 0 && len(e.fields) == 0)
}

// addHeap merges o's Ref writes and reports whether anything was new.
func (e *effects) addHeap(o *effects) bool {
	changed := o.all && !e.all
	e.all = e.all || o.all
	for f := range o.fields {
		changed = changed || !e.fields[f]
		e.fields[f] = true
	}
	return changed
}

func (e *effects) addAll(o *effects) {
	e.addHeap(o)
	for k := range o.places {
		e.places[k] = true
	}
}

// effScan walks code and collects effects; locals declared inside the code do not count.
type effScan struct {
	p      *prover
	eff    *effects
	scopes []map[string]TypeRef
	outer  func(string) (key string, ty TypeRef, ok bool)
	skip   string // variable whose plain assignments are ignored

	deferred *effects // when set, only deferred statements count and they go here
	onCall   func(s *effScan, x *CallExpr, kind calleeKind, fn *FnDecl)
	aliases  map[string]bool // names bound by `with mut` to storage behind a Ref
	direct   map[string]bool // when set: variables written other than by a call that got the whole variable
	lending  bool
}

func (s *effScan) local(name string) (TypeRef, bool) {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if ty, ok := s.scopes[i][name]; ok {
			return ty, true
		}
	}
	return TypeRef{}, false
}

func (s *effScan) look(name string) (TypeRef, bool) {
	if ty, ok := s.local(name); ok {
		return ty, true
	}
	if s.outer != nil {
		if _, ty, ok := s.outer(name); ok {
			return ty, true
		}
	}
	return TypeRef{}, false
}

func (s *effScan) declare(name string, ty TypeRef) {
	if name != "" && name != "_" {
		s.scopes[len(s.scopes)-1][name] = ty
	}
}

func (s *effScan) scoped(f func()) {
	s.scopes = append(s.scopes, map[string]TypeRef{})
	f()
	s.scopes = s.scopes[:len(s.scopes)-1]
}

func (s *effScan) writeVar(name string) {
	if _, isLocal := s.local(name); isLocal || s.outer == nil {
		return
	}
	if key, _, ok := s.outer(name); ok {
		s.eff.places[key] = true
		s.wrote(key)
	}
}

func (s *effScan) wrote(key string) {
	if s.direct != nil && !s.lending {
		s.direct[key] = true
	}
}

func (s *effScan) writeField(base, field string) {
	if ty, isLocal := s.local(base); isLocal {
		if _, byValue := s.p.structs[ty.Name]; !byValue {
			s.eff.fields[field] = true
		}
		return
	}
	if s.outer != nil {
		if key, _, ok := s.outer(base); ok {
			s.eff.places[key+"."+field] = true
			s.wrote(key)
			if !s.p.byValueStruct(key) {
				s.eff.fields[field] = true
			}
			return
		}
	}
	s.eff.fields[field] = true
}

// writePlace records a write to an addressable expression (`mut` argument, `with mut` target).
func (s *effScan) writePlace(e Expr) {
	switch x := e.(type) {
	case *IdentExpr:
		s.writeVar(x.Name)
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			s.writeField(id.Name, x.Field)
			return
		}
		if _, byValue := s.p.structs[s.p.typeOf(x.X, s.look).Name]; !byValue {
			s.eff.fields[x.Field] = true
		}
		s.writePlace(x.X)
	case *IndexExpr:
		base := x.BaseExpr
		if base == nil {
			base = &IdentExpr{Name: x.Base}
		}
		// An element is not tracked, and writing one keeps the slice's length.
		if s.p.typeOf(base, s.look).Name != "Slice" || s.p.throughRef(base, s.look) || s.sharedRoot(base) {
			s.writePlace(base)
		}
	}
}

func (s *effScan) sharedRoot(e Expr) bool {
	root := rootIdent(e)
	if root == nil || s.outer == nil {
		return root == nil
	}
	if _, isLocal := s.local(root.Name); isLocal {
		return false
	}
	key, _, ok := s.outer(root.Name)
	return ok && s.p.byKey[key] != nil && s.p.byKey[key].shared
}

func (s *effScan) expr(e Expr) {
	switch x := e.(type) {
	case *BinaryExpr:
		s.expr(x.Left)
		s.expr(x.Right)
	case *UnaryExpr:
		s.expr(x.X)
	case *IndexExpr:
		if x.BaseExpr != nil {
			s.expr(x.BaseExpr)
		}
		s.expr(x.Index)
		for _, r := range x.Rest {
			s.expr(r)
		}
	case *FieldExpr:
		s.expr(x.X)
	case *SliceExpr:
		s.expr(x.Lo)
		s.expr(x.Hi)
	case *StructLitExpr:
		for _, f := range x.Fields {
			s.expr(f.Value)
		}
	case *CallExpr:
		for _, a := range x.Args {
			s.expr(a.Expr)
		}
		s.call(x)
	}
}

// call adds what the call itself does, after its arguments were evaluated.
func (s *effScan) call(x *CallExpr) {
	kind, fn := s.p.resolveCallee(x, s.look)
	if s.onCall != nil {
		s.onCall(s, x, kind, fn)
	}
	switch kind {
	case calleeFunc:
		if fn.Ghost {
			return
		}
		s.eff.addHeap(s.p.fnEffects(fn))
		for i, a := range x.Args {
			if a.Mode == ModeMut || fn.Params[i].Mode == ModeMut {
				if s.lendWhole(a.Expr, fn, i) {
					continue
				}
				s.writePlace(a.Expr)
				s.derefWrite(a.Expr, fn.Params[i].Type)
			}
		}
	case calleeUnknown:
		s.eff.all = true
		for _, a := range x.Args {
			s.writePlace(a.Expr)
		}
	case calleeCap:
		if strings.HasSuffix(x.Callee, ".run") {
			s.eff.all = true
		}
	case calleeBuiltin:
		if x.Callee == "thread_spawn" {
			s.eff.all = true
		}
		for i, a := range x.Args {
			if i == 0 && isSimdStoreBuiltin(x.Callee) {
				// SIMD store overwrites existing slice elements and never changes len(dst).
				if s.p.typeOf(a.Expr, s.look).Name != "Slice" || s.p.throughRef(a.Expr, s.look) || s.sharedRoot(a.Expr) {
					s.writePlace(a.Expr)
				}
				continue
			}
			if a.Mode == ModeMut || (i == 0 && (x.Callee == "push" || x.Callee == "map_set" || x.Callee == "map_del" || x.Callee == "idmap_put")) {
				s.writePlace(a.Expr)
			}
		}
	}
}

// derefWrite covers a Ref lent to a `mut` struct parameter: the callee writes the shared object.
func (s *effScan) derefWrite(arg Expr, prm TypeRef) {
	sd, ok := s.p.structs[prm.Name]
	if !ok {
		return
	}
	if at := s.p.typeOf(arg, s.look); at.Name != prm.Name {
		for _, f := range sd.Fields {
			s.eff.fields[f.Name] = true
		}
	} else if id, ok := arg.(*IdentExpr); ok && s.outer != nil {
		if _, isLocal := s.local(id.Name); isLocal {
			return
		}
		if key, _, ok := s.outer(id.Name); ok && !s.p.byValueStruct(key) {
			for _, f := range sd.Fields {
				s.eff.fields[f.Name] = true
			}
		}
	}
}

func (s *effScan) stmts(body []Stmt) {
	s.scoped(func() {
		for _, st := range body {
			s.stmt(st)
		}
	})
}

func (s *effScan) stmt(st Stmt) {
	switch x := st.(type) {
	case *VarDeclStmt:
		if !x.Ghost {
			s.expr(x.Init)
		}
		ty := TypeRef{}
		if x.Type != nil {
			ty = *x.Type
		} else {
			ty = s.p.typeOf(x.Init, s.look)
		}
		s.declare(x.Name, ty)
	case *AssignStmt:
		s.expr(x.Value)
		if x.Name != s.skip {
			s.writeVar(x.Name)
		}
	case *FieldAssignStmt:
		s.expr(x.Value)
		s.writeField(x.Base, x.Field)
	case *IndexAssignStmt:
		s.expr(x.Index)
		for _, r := range x.Rest {
			s.expr(r)
		}
		s.expr(x.Value)
		if ty, ok := s.look(x.Base); !ok {
			s.eff.all = true
		} else if ty.Name != "Slice" {
			s.writeVar(x.Base)
		}
	case *ExprStmt:
		s.expr(x.Expr)
	case *MultiVarDeclStmt:
		s.expr(x.Init)
		tys := s.p.multiTypes(x.Init, s.look)
		for i, nm := range x.Names {
			ty := TypeRef{}
			if i < len(tys) {
				ty = tys[i]
			}
			s.declare(nm, ty)
		}
	case *MultiAssignStmt:
		s.expr(x.Init)
		for _, nm := range x.Names {
			s.writeVar(nm)
		}
	case *ReturnStmt:
		s.expr(x.Value)
		for _, v := range x.Values {
			s.expr(v)
		}
	case *DeferStmt:
		if s.deferred != nil {
			saved := s.eff
			s.eff = s.deferred
			defer func() { s.eff = saved }()
		}
		s.stmt(x.Stmt)
	case *IfStmt:
		s.expr(x.Cond)
		s.stmts(x.Then)
		s.stmts(x.Else)
	case *WhileStmt:
		s.expr(x.Cond)
		s.stmts(x.Body)
	case *RegionStmt:
		s.stmts(x.Body)
	case *WithStmt:
		s.expr(x.Target)
		if x.IsMut {
			s.writePlace(x.Target)
			s.derefWrite(x.Target, s.p.withType(x, s.look))
		}
		if s.aliases != nil && x.IsMut && s.p.throughRef(x.Target, s.look) {
			s.aliases[x.Name] = true
		}
		s.scoped(func() {
			s.declare(x.Name, s.p.withType(x, s.look))
			s.stmts(x.Body)
		})
	case *MatchStmt:
		s.expr(x.Expr)
		for _, arm := range x.Arms {
			s.scoped(func() {
				ty, _ := s.p.armPayload(arm)
				s.declare(arm.Binding, ty)
				s.stmts(arm.Body)
			})
		}
	case *SwitchStmt:
		s.expr(x.Expr)
		for _, sc := range x.Cases {
			for _, v := range sc.Values {
				s.expr(v)
			}
			s.stmts(sc.Body)
		}
	}
}

// withType is the type of the name bound by `with`; a Mutex binds its protected value.
func (p *prover) withType(w *WithStmt, look typeLookup) TypeRef {
	ty := p.typeOf(w.Target, look)
	if ty.Name == "Mutex" {
		return elemTypeOfKey(ty.DType)
	}
	return ty
}

// multiTypes are the types of a multi-value initializer.
func (p *prover) multiTypes(e Expr, look typeLookup) []TypeRef {
	ce, ok := e.(*CallExpr)
	if !ok {
		return nil
	}
	if kind, fn := p.resolveCallee(ce, look); kind == calleeFunc {
		return fn.RetTypes
	} else if kind == calleeBuiltin && strings.HasPrefix(ce.Callee, "chan_") && len(ce.Args) > 0 {
		if ty := p.typeOf(ce.Args[0].Expr, look); ty.Name == "Chan" {
			return []TypeRef{elemTypeOfKey(ty.DType), {Name: "bool"}}
		}
	}
	return nil
}

// armPayload is the type bound by a match arm; ok=false when not certain.
func (p *prover) armPayload(arm MatchArm) (TypeRef, bool) {
	var ty TypeRef
	found := false
	for name, ed := range p.enums {
		if arm.EnumName != "" && name != arm.EnumName {
			continue
		}
		for _, v := range ed.Variants {
			if v.Name == arm.Variant && v.HasType {
				if found {
					return TypeRef{}, false
				}
				ty, found = v.Type, true
			}
		}
	}
	return ty, found
}

// fnEffects summarizes which Ref fields a call to fn may write, through any depth of calls.
func (p *prover) fnEffects(fn *FnDecl) *effects {
	if p.fnEff == nil {
		p.fnEff = map[*FnDecl]*effects{}
		for _, f := range p.funcs {
			e := noEffects()
			if len(f.Body) == 0 && !f.Ghost {
				e.all = p.reachesHeap(f)
			}
			p.fnEff[f] = e
		}
		for changed := true; changed; {
			changed = false
			for _, f := range p.funcs {
				if len(f.Body) == 0 || f.Ghost {
					continue
				}
				s := &effScan{p: p, eff: noEffects()}
				s.scoped(func() {
					for _, prm := range f.Params {
						s.declare(prm.Name, prm.Type)
					}
					s.stmts(f.Body)
				})
				if p.fnEff[f].addHeap(s.eff) {
					changed = true
				}
			}
		}
	}
	if e, ok := p.fnEff[fn]; ok {
		return e
	}
	return &effects{all: true}
}

// reachesHeap reports whether code without a body could reach a Ref or run a closure.
func (p *prover) reachesHeap(fn *FnDecl) bool {
	for _, prm := range fn.Params {
		switch n := prm.Type.Name; {
		case scalarType(n), isFloatType(n), n == "str", isCapType(n):
		case n == "Slice" && (scalarType(prm.Type.DType) || isFloatType(prm.Type.DType) || prm.Type.DType == "str"):
		default:
			return true
		}
	}
	return false
}

// writtenInClosures lists names that closures in stmts may assign when they run.
func writtenInClosures(stmts []Stmt, out map[string]bool) {
	collectByRefCaptures(stmts, out)
	forEachExpr(stmts, func(e Expr) {
		fl, ok := e.(*FnLitExpr)
		if !ok {
			return
		}
		for _, c := range fl.Captures {
			if c.ByRef {
				out[c.Name] = true
			}
		}
		collectAssigned(fl.Body, out)
		collectUnsafeMutVars(fl.Body, nil, out)
		forEachExpr(fl.Body, func(in Expr) {
			if ce, ok := in.(*CallExpr); ok {
				for _, a := range ce.Args {
					if id := rootIdent(a.Expr); id != nil {
						out[id.Name] = true
					}
				}
			}
		})
	})
}

// forEachExpr visits every expression in stmts, including nested ones and closure bodies.
func forEachExpr(stmts []Stmt, f func(Expr)) {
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
			forEachExpr(x.Body, f)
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
			forEachExpr([]Stmt{s.Stmt}, f)
		case *IfStmt:
			expr(s.Cond)
			forEachExpr(s.Then, f)
			forEachExpr(s.Else, f)
		case *WhileStmt:
			expr(s.Cond)
			forEachExpr(s.Body, f)
		case *RegionStmt:
			forEachExpr(s.Body, f)
		case *WithStmt:
			expr(s.Target)
			forEachExpr(s.Body, f)
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				forEachExpr(arm.Body, f)
			}
		case *SwitchStmt:
			expr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				forEachExpr(sc.Body, f)
			}
		}
	}
}

// lentFuncs finds functions that some call hands a `mut` argument living inside a shared object:
// inside them, two parameters may name the same storage.
func (p *prover) lentFuncs() map[*FnDecl]bool {
	lent := map[*FnDecl]bool{}
	needs := map[*FnDecl][]*FnDecl{} // caller -> callees that receive the caller's own `mut` parameter
	everyone := false
	var scan func(body []Stmt, params []Param, caller *FnDecl, closure bool)
	scan = func(body []Stmt, params []Param, caller *FnDecl, closure bool) {
		own, aliases := map[string]bool{}, map[string]bool{}
		for _, prm := range params {
			if prm.Mode == ModeMut && closure {
				aliases[prm.Name] = true
			} else if prm.Mode == ModeMut {
				own[prm.Name] = true
			}
		}
		s := &effScan{p: p, eff: noEffects(), aliases: aliases}
		s.onCall = func(s *effScan, x *CallExpr, kind calleeKind, fn *FnDecl) {
			for i, a := range x.Args {
				if a.Mode != ModeMut && (fn == nil || fn.Params[i].Mode != ModeMut) {
					continue
				}
				if fn != nil && fn.Params[i].Type.Name == "Ref" {
					continue
				}
				root := rootIdent(a.Expr)
				ref := p.throughRef(a.Expr, s.look) || (root != nil && aliases[root.Name])
				switch {
				case ref && kind == calleeFunc:
					lent[fn] = true
				case ref && kind == calleeUnknown:
					everyone = true
				case root != nil && own[root.Name] && kind == calleeFunc:
					needs[caller] = append(needs[caller], fn)
				case root != nil && own[root.Name] && kind == calleeUnknown:
					needs[caller] = append(needs[caller], nil)
				}
			}
		}
		s.scoped(func() {
			for _, prm := range params {
				s.declare(prm.Name, prm.Type)
			}
			s.stmts(body)
		})
		forEachExpr(body, func(e Expr) {
			if fl, ok := e.(*FnLitExpr); ok {
				scan(fl.Body, fl.Params, caller, true)
			}
		})
	}
	for _, f := range p.funcs {
		if !f.Ghost {
			scan(f.Body, f.Params, f, false)
		}
	}
	for changed := true; changed; {
		changed = false
		for caller, fns := range needs {
			if !lent[caller] {
				continue
			}
			for _, fn := range fns {
				if fn == nil {
					everyone = true
				} else if !lent[fn] {
					lent[fn], changed = true, true
				}
			}
		}
	}
	if everyone {
		for _, f := range p.funcs {
			lent[f] = true
		}
	}
	return lent
}

// throughRef reports whether e names storage inside an object that a Ref may also reach.
func (p *prover) throughRef(e Expr, look typeLookup) bool {
	switch x := e.(type) {
	case *IdentExpr:
		ty, ok := look(x.Name)
		return !ok || ty.Name == "" || ty.Name == "Ref"
	case *FieldExpr:
		return p.throughRef(x.X, look)
	case *IndexExpr:
		if x.BaseExpr != nil {
			return p.throughRef(x.BaseExpr, look)
		}
		return p.throughRef(&IdentExpr{Name: x.Base}, look)
	}
	return true
}

// forEachStmt visits every statement in stmts, including nested ones.
func forEachStmt(stmts []Stmt, f func(Stmt)) {
	for _, st := range stmts {
		f(st)
		switch s := st.(type) {
		case *DeferStmt:
			forEachStmt([]Stmt{s.Stmt}, f)
		case *IfStmt:
			forEachStmt(s.Then, f)
			forEachStmt(s.Else, f)
		case *WhileStmt:
			forEachStmt(s.Body, f)
		case *RegionStmt:
			forEachStmt(s.Body, f)
		case *WithStmt:
			forEachStmt(s.Body, f)
		case *MatchStmt:
			for _, arm := range s.Arms {
				forEachStmt(arm.Body, f)
			}
		case *SwitchStmt:
			for _, sc := range s.Cases {
				forEachStmt(sc.Body, f)
			}
		}
	}
}

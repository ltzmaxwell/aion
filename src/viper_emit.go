package main

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ViperEmitOptions configures native Aion -> Viper IVL lowering (`aionc emit-vpr` / `--viper`).
type ViperEmitOptions struct {
	// OnlyFns, if non-empty, restricts verification targets to these functions plus
	// their transitive local callees, certified imported callees, structs, enums, and constants.
	OnlyFns map[string]bool
	// ForVerify enables verification mode (skips unannotated `main` when OnlyFns is empty).
	ForVerify bool
	// CheckOverflow emits SPEC.md §3 overflow, div-by-zero, bounds, shift, and nil-Ref assertions.
	CheckOverflow bool
	// AutoFold uses RefInv_<T> predicates for Ref[T] structs that declare invariants.
	AutoFold bool
}

type makeSeqSpec struct {
	vElem      string
	defaultVal string
}

type mapHelperSpec struct {
	vKey    string
	vVal    string
	keyAion string
}

type viperVarEntry struct {
	isTemp   bool // compiler-made temporary: never reassigned, so loops carry no invariant for it
	aionName string
	vName    string
	ty       TypeRef
	isRef    bool
	isGhost  bool
	refType  string
	okVar    string // Viper Bool local guarding !hasZero channel receive
}

type viperLoopCtx struct {
	breakLabel string
	contLabel  string
	usedBreak  bool
	usedCont   bool
	wbMark     int
	decVar     string
	decExpr    Expr
}

type viperDeferEntry struct {
	node     *DeferStmt
	stmt     Stmt
	armedVar string
}

type viperWriteback struct {
	// Either direct target place writeback or mutex unlock call.
	isMutex   bool
	mutexExpr string
	mutexElem TypeRef
	mutexType TypeRef
	varVName  string
	placeExpr Expr
	ty        TypeRef
	stmt      *WithStmt
	savedIdx  string // captured index temp for `with mut v := xs[i]`
	savedIdx2 string // reserved for nested index
}

type vipergen struct {
	file     *File
	meaning  *Meaning
	rootFile string
	opts     ViperEmitOptions

	structs   map[string]*StructDecl
	enums     map[string]*EnumDecl
	ifaces    map[string]*InterfaceDecl
	funcs     map[string]*FnDecl
	consts    map[string]*ConstDecl
	constVals map[string]constVal

	keepFns              map[string]bool
	keepImportedFns      map[string]bool
	keepStructs          map[string]bool
	keepEnums            map[string]bool
	keepIfaces           map[string]bool
	refStructs           map[string]bool
	persistentRefStructs map[string]bool

	needWrap       bool
	needDiv        bool
	needBitwise    bool
	needStr        bool
	needFloat      bool
	needCap        bool
	capSpecID      int
	needDecreases  bool
	needOpaqueSpec bool
	opaqueSpecID   int
	freshResource  map[string]string // temp holding a just-made Mutex/Chan -> its initial value ("" for Chan)
	recursiveFns   map[string]bool
	terminatingFns map[string]bool
	needDomains    map[string]bool
	needDefaultFns map[string]bool
	needMakeSeq    map[string]makeSeqSpec
	needSeqSet     map[string]string // tag -> Viper elem type
	needMapDel     map[string]mapHelperSpec
	needMapKeys    map[string]mapHelperSpec
	strLits        map[string]string // raw string -> helper fn name
	strLitOrder    []string
	fltLits        map[string]int
	stubs          map[string]viperStubDecl
	pureSpecFns    map[string]*FnDecl // pure Aion funcs referenced inside specs

	// Per-function mutable lowering state
	curFn              *FnDecl
	curFnFile          string
	fnRules            *fnRules
	closureLit         *FnLitExpr      // set while a closure's body is emitted
	sharedParams       map[string]bool // its by-reference captures
	scopes             []map[string]viperVarEntry
	usedVNames         map[string]bool
	varTypes           map[string]TypeRef // flat lookup for specExpr
	refVars            map[string]string  // var -> struct name for Ref[T]
	mutParamOut        map[string]string  // Aion mut param name -> Viper out param name
	mutParamIn         map[string]string  // Aion mut param name -> Viper in param name
	fnLitBindings      map[string]*FnLitExpr
	fnLitCaptures      map[string]map[string]string
	byRefCaptured      map[string]bool
	curFnDecVar        string
	curFnDecExpr       Expr
	curFnUnsupportedSp bool
	quantSubst         map[string]string
	quantTypes         map[string]TypeRef
	inSpec             bool
	inEnsures          bool
	inOld              bool
	inGhost            bool
	inRefPredDef       bool
	refUnfoldedInScope map[string]bool
	persistentUnfolded map[string]bool
	indirectWrites     refFieldSet     // heap fields any interface method or closure may write
	mayCallIndirect    map[string]bool // functions that may reach an interface or closure call
	refOrigins         []viperVarEntry // method-wide names for heap objects returned by calls and new
	closureChecks      []viperClosureCheck
	closureCovered     map[*FnLitExpr]bool // checked against the contracted type it is passed to
	tmpCounter         int
	labelCounter       int
	usedRetEnd         bool
	defers             []viperDeferEntry
	deferByNode        map[*DeferStmt]string
	deferSeen          map[*DeferStmt]bool // already written, see emitPendingDefers
	writebacks         []viperWriteback
	loopStack          []*viperLoopCtx
	breakStack         []*viperLoopCtx // enclosing loops and switches, innermost last

	// Source map & accounting
	rawLocs     []rawViperLocEntry
	vprFnToAion map[string]string
	varToAion   map[string]string
	emittedFns  []string
	importedFns []string
	skippedFns  []ViperSkippedFn
}

func emitViper(f *File) (string, error) {
	res, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		return "", err
	}
	return res.Source, nil
}

func emitViperWithSourceMap(f *File, opts ViperEmitOptions) (*ViperEmitResult, error) {
	m, err := requireMeaning(f, "emit-vpr")
	if err != nil {
		return nil, err
	}
	g := &vipergen{
		file:                 f,
		meaning:              m,
		rootFile:             f.Path,
		opts:                 opts,
		structs:              map[string]*StructDecl{},
		enums:                map[string]*EnumDecl{},
		ifaces:               map[string]*InterfaceDecl{},
		freshResource:        map[string]string{},
		closureCovered:       map[*FnLitExpr]bool{},
		funcs:                map[string]*FnDecl{},
		consts:               map[string]*ConstDecl{},
		constVals:            map[string]constVal{},
		keepFns:              map[string]bool{},
		keepImportedFns:      map[string]bool{},
		keepStructs:          map[string]bool{},
		keepEnums:            map[string]bool{},
		keepIfaces:           map[string]bool{},
		refStructs:           map[string]bool{},
		persistentRefStructs: map[string]bool{},
		needDomains:          map[string]bool{},
		needDefaultFns:       map[string]bool{},
		needMakeSeq:          map[string]makeSeqSpec{},
		needSeqSet:           map[string]string{},
		needMapDel:           map[string]mapHelperSpec{},
		needMapKeys:          map[string]mapHelperSpec{},
		strLits:              map[string]string{},
		fltLits:              map[string]int{},
		stubs:                map[string]viperStubDecl{},
		pureSpecFns:          map[string]*FnDecl{},
		vprFnToAion:          map[string]string{},
		varToAion:            map[string]string{},
	}

	// Register concrete (non-generic-template) declarations including certified imports.
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		g.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		g.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		g.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		g.funcs[fn.Name] = fn
	}
	for _, cd := range f.Consts {
		g.consts[cd.Name] = cd
		if cv, ok, _ := evalConstExpr(cd.Init, g.constVals, cd.Iota, true); ok {
			g.constVals[cd.Name] = cv
		}
	}

	g.recursiveFns = computeRecursiveFns(f)
	g.selectTargets(f)
	g.collectRefStructs(f)
	g.computeIndirectEffects(f)
	g.computeTerminationInfo(f)

	// Emit functions into fnBuf FIRST so all on-demand helpers, domains, stubs,
	// string literals, Ref structs, and imported structs/enums are discovered.
	var fnBuf bytes.Buffer
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		if fn.Imported {
			if g.keepImportedFns[fn.Name] {
				g.emitImportedFnStub(&fnBuf, fn)
				g.importedFns = append(g.importedFns, fn.Name)
			}
			continue
		}
		if fn.ExternABI != "" {
			if g.keepFns[fn.Name] || g.keepImportedFns[fn.Name] {
				g.emitImportedFnStub(&fnBuf, fn)
				g.importedFns = append(g.importedFns, fn.Name)
			}
			continue
		}
		if !g.keepFns[fn.Name] {
			continue
		}
		if fn.Ghost && fn.Attr == "pure" {
			// @pure ghost func is emitted & verified as a Viper `function pfn_<name>` with its body + decreases!
			g.pureSpecFns[fn.Name] = fn
			g.emittedFns = append(g.emittedFns, fn.Name)
			continue
		}
		g.emitFn(&fnBuf, fn)
		g.emittedFns = append(g.emittedFns, fn.Name)
	}

	// Phase 12B: Emit Liskov behavioral subtyping verification methods for contracted interfaces.
	g.emitIfaceRefinementChecks(&fnBuf, f)
	// Phase 12C: Emit closure / higher-order function contract verification methods.
	g.emitClosureContractChecks(&fnBuf)

	// Close transitive type refs discovered during emission (structs/enums referenced by fields/variants).
	g.closeTypeRefs()

	// Emit ADTs, struct invariant functions, direct Seq update helpers, Ref heap fields/predicates, pure spec functions, string lits, stubs.
	var declBuf bytes.Buffer
	g.emitEnumsAndStructs(&declBuf)
	g.emitSeqSetHelpers(&declBuf)
	g.emitRefHeapDecls(&declBuf)
	g.emitPureSpecFns(&declBuf, &fnBuf)
	g.emitStrLitFns(&declBuf)
	g.emitViperStubs(&declBuf)

	// Emit prelude LAST (after all `need*` flags are known), then assemble pre + decl + fn.
	var preBuf bytes.Buffer
	g.emitViperPrelude(&preBuf)

	preSrc := preBuf.String()
	declSrc := declBuf.String()
	fnSrc := fnBuf.String()
	fullSrc := preSrc + declSrc + fnSrc

	sm := buildViperSourceMap(preSrc, declSrc, fnSrc, g.rawLocs, g.vprFnToAion, g.varToAion)
	return &ViperEmitResult{
		Source:      fullSrc,
		SourceMap:   sm,
		EmittedFns:  g.emittedFns,
		ImportedFns: g.importedFns,
		SkippedFns:  g.skippedFns,
	}, nil
}

// selectTargets computes the local functions, certified imported callees, and referenced
// structs/enums needed for emission.
func (g *vipergen) selectTargets(f *File) {
	var queue []string
	enqueue := func(fnName string) {
		fn := g.funcs[fnName]
		if fn == nil {
			return
		}
		if fn.Imported || fn.ExternABI != "" {
			if !g.keepImportedFns[fnName] {
				g.keepImportedFns[fnName] = true
				queue = append(queue, fnName)
			}
			return
		}
		if !g.keepFns[fnName] {
			g.keepFns[fnName] = true
			queue = append(queue, fnName)
		}
	}

	if len(g.opts.OnlyFns) > 0 {
		for nm := range g.opts.OnlyFns {
			enqueue(nm)
		}
	} else {
		for _, fn := range f.Funcs {
			if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
				continue
			}
			if g.opts.ForVerify && viperSkipsMain(f, fn) {
				continue
			}
			enqueue(fn.Name)
		}
		for _, sd := range f.Structs {
			if !sd.Imported && len(sd.TypeParams) == 0 {
				g.keepStructs[sd.Name] = true
			}
		}
		for _, ed := range f.Enums {
			if !ed.Imported && len(ed.TypeParams) == 0 {
				g.keepEnums[ed.Name] = true
			}
		}
	}

	var markType func(t TypeRef)
	markType = func(t TypeRef) {
		if _, ok := g.structs[t.Name]; ok {
			g.keepStructs[t.Name] = true
		}
		if _, ok := g.enums[t.Name]; ok {
			g.keepEnums[t.Name] = true
		}
		if _, ok := g.ifaces[t.Name]; ok {
			g.keepIfaces[t.Name] = true
		}
		if t.Name == "Ref" || t.Name == "Slice" || t.Name == "Chan" || t.Name == "Mutex" {
			dt := strings.TrimPrefix(t.DType, "Ref:")
			if _, ok := g.structs[dt]; ok {
				g.keepStructs[dt] = true
			}
			if _, ok := g.enums[dt]; ok {
				g.keepEnums[dt] = true
			}
			if _, ok := g.ifaces[dt]; ok {
				g.keepIfaces[dt] = true
			}
		}
		if t.Name == "Map" && t.DType != "" {
			ks, vs := splitMapKeyVal(t.DType)
			markType(parseElemKeyToTypeRef(ks))
			markType(parseElemKeyToTypeRef(vs))
		}
		for _, in := range t.Inner {
			if in != nil {
				markType(*in)
			}
		}
	}

	var walkExpr func(e Expr)
	var walkStmts func(stmts []Stmt)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		if ty, ok := g.file.ExprTypes[e]; ok {
			markType(ty)
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if _, ok := g.enums[ex.Name]; ok {
				g.keepEnums[ex.Name] = true
			}
		case *UnaryExpr:
			walkExpr(ex.X)
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			if id, ok := ex.X.(*IdentExpr); ok {
				if _, ok2 := g.enums[id.Name]; ok2 {
					g.keepEnums[id.Name] = true
				}
			}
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
			if _, ok := g.structs[ex.TypeName]; ok {
				g.keepStructs[ex.TypeName] = true
			}
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *QuantExpr:
			if ex.VarType != nil {
				markType(*ex.VarType)
			}
			walkExpr(ex.Collection)
			walkExpr(ex.Where)
			walkExpr(ex.Body)
		case *FnLitExpr:
			for _, p := range ex.Params {
				markType(p.Type)
			}
			markType(ex.RetType)
			walkStmts(ex.Body)
		case *CallExpr:
			if fn, ok := g.file.ResolvedCalls[ex]; ok && fn != nil {
				enqueue(fn.Name)
			} else if _, ok := g.funcs[ex.Callee]; ok {
				enqueue(ex.Callee)
			}
			if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
				if _, ok := g.enums[ex.Callee[:dot]]; ok {
					g.keepEnums[ex.Callee[:dot]] = true
				}
			}
			if ex.MakeType != nil {
				markType(*ex.MakeType)
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		}
	}
	walkStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					markType(*s.Type)
				}
				walkExpr(s.Init)
			case *ConstDeclStmt:
				for _, cd := range s.Decls {
					if cd.Type != nil {
						markType(*cd.Type)
					}
					walkExpr(cd.Init)
				}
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
				walkExpr(s.Value)
				for _, v := range s.Values {
					walkExpr(v)
				}
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, c := range s.Cases {
					for _, v := range c.Values {
						walkExpr(v)
					}
					walkStmts(c.Body)
				}
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					if arm.EnumName != "" {
						if _, ok := g.enums[arm.EnumName]; ok {
							g.keepEnums[arm.EnumName] = true
						}
					}
					walkStmts(arm.Body)
				}
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *ExprStmt:
				walkExpr(s.Expr)
			}
		}
	}

	drainQueue := func() {
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			fn := g.funcs[cur]
			if fn == nil {
				continue
			}
			for _, p := range fn.Params {
				markType(p.Type)
			}
			markType(fn.RetType)
			for _, rt := range fn.RetTypes {
				markType(rt)
			}
			for _, ct := range fn.Contracts {
				walkExpr(ct.Expr)
			}
			// Only walk body for local functions; imported functions are modular contract stubs!
			if !fn.Imported && fn.ExternABI == "" {
				walkStmts(fn.Body)
			}
		}
	}
	drainQueue()
	g.closeTypeRefs()

	// Ensure every contracted interface (reachable under OnlyFns, or any in full-file mode)
	// enqueues all implementing struct methods (including imported structs) so Liskov
	// behavioral-subtyping refinement checks `__iface_refines_*` are always emitted and verified.
	if len(g.opts.OnlyFns) == 0 {
		for _, id := range f.Interfaces {
			g.keepIfaces[id.Name] = true
		}
	}
	for {
		beforeQ := len(queue)
		for _, id := range f.Interfaces {
			if len(g.opts.OnlyFns) > 0 && !g.keepIfaces[id.Name] {
				continue
			}
			hasContract := false
			for _, m := range id.Methods {
				if len(m.Contracts) > 0 {
					hasContract = true
					break
				}
			}
			if !hasContract {
				continue
			}
			for _, sd := range f.Structs {
				if len(sd.TypeParams) > 0 {
					continue
				}
				if id.Imported && sd.Imported && id.Pkg != "" && id.Pkg == sd.Pkg {
					continue
				}
				if !g.structImplementsIface(sd.Name, id) {
					continue
				}
				g.keepStructs[sd.Name] = true
				for _, m := range id.Methods {
					if len(m.Contracts) == 0 {
						continue
					}
					mfn := g.funcs[sd.Name+"."+m.Name]
					if mfn == nil {
						mfn = g.funcs["Ref_"+sd.Name+"."+m.Name]
					}
					if mfn != nil {
						enqueue(mfn.Name)
					}
				}
			}
		}
		if len(queue) == beforeQ {
			break
		}
		drainQueue()
		g.closeTypeRefs()
	}
}

func (g *vipergen) closeTypeRefs() {
	var mark func(t TypeRef) bool
	mark = func(t TypeRef) bool {
		changed := false
		if _, ok := g.structs[t.Name]; ok && !g.keepStructs[t.Name] {
			g.keepStructs[t.Name] = true
			changed = true
		}
		if _, ok := g.enums[t.Name]; ok && !g.keepEnums[t.Name] {
			g.keepEnums[t.Name] = true
			changed = true
		}
		if _, ok := g.ifaces[t.Name]; ok && !g.keepIfaces[t.Name] {
			g.keepIfaces[t.Name] = true
			changed = true
		}
		if t.Name == "Ref" || t.Name == "Slice" || t.Name == "Chan" || t.Name == "Mutex" {
			if mark(parseElemKeyToTypeRef(t.DType)) {
				changed = true
			}
		}
		if t.Name == "Map" && t.DType != "" {
			ks, vs := splitMapKeyVal(t.DType)
			if mark(parseElemKeyToTypeRef(ks)) {
				changed = true
			}
			if mark(parseElemKeyToTypeRef(vs)) {
				changed = true
			}
		}
		for _, in := range t.Inner {
			if in != nil && mark(*in) {
				changed = true
			}
		}
		return changed
	}

	for {
		changed := false
		for sn := range g.keepStructs {
			sd := g.structs[sn]
			if sd == nil {
				continue
			}
			for _, fld := range sd.Fields {
				if mark(fld.Type) {
					changed = true
				}
			}
		}
		for en := range g.keepEnums {
			ed := g.enums[en]
			if ed == nil {
				continue
			}
			for _, v := range ed.Variants {
				if v.HasType && mark(v.Type) {
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
}

func (g *vipergen) emitEnumsAndStructs(buf *bytes.Buffer) {
	enumNames := sortedFnNames(g.keepEnums)
	structNames := sortedFnNames(g.keepStructs)
	if len(enumNames) == 0 && len(structNames) == 0 {
		return
	}
	buf.WriteString("// === Algebraic Value Types: Enums & Structs as Pure Viper ADTs ===\n")
	for _, en := range enumNames {
		ed := g.enums[en]
		if ed == nil {
			continue
		}
		fmt.Fprintf(buf, "adt %s {\n", viperTypeIdent(ed.Name))
		for _, v := range ed.Variants {
			if v.HasType {
				fmt.Fprintf(buf, "  %s(%s: %s)\n", viperEnumCtor(ed.Name, v.Name), viperEnumPayload(ed.Name, v.Name), g.viperType(v.Type))
			} else {
				fmt.Fprintf(buf, "  %s()\n", viperEnumCtor(ed.Name, v.Name))
			}
		}
		buf.WriteString("}\n\n")
	}

	for _, sn := range structNames {
		sd := g.structs[sn]
		if sd == nil {
			continue
		}
		var flds []string
		for _, fld := range sd.Fields {
			flds = append(flds, fmt.Sprintf("%s: %s", viperADTField(sd.Name, fld.Name), g.viperType(fld.Type)))
		}
		g.markVprLineAt(buf, "decl", sd.File, sd.Span, "struct", sd.Name, "", 0, sd)
		fmt.Fprintf(buf, "adt %s {\n  %s(%s)\n}\n", viperTypeIdent(sd.Name), viperADTCtor(sd.Name), strings.Join(flds, ", "))

		if len(sd.Invariants) > 0 {
			savedVars := g.varTypes
			savedRef := g.refVars
			var parts []string
			for _, inv := range sd.Invariants {
				g.varTypes = map[string]TypeRef{inv.Binder: {Name: sd.Name}}
				g.refVars = map[string]string{}
				g.inSpec = true
				invExpr, okInv := g.specClause(inv.Expr)
				g.inSpec = false
				if !okInv {
					g.refuse(inv.Span, "invariant of struct "+sd.Name+" has no translation")
				}
				bId := viperVarIdent(inv.Binder)
				invExpr = replaceWholeIdent(invExpr, bId, "_self")
				parts = append(parts, "("+invExpr+")")
			}
			g.varTypes = savedVars
			g.refVars = savedRef
			g.markVprLineAt(buf, "decl", sd.File, sd.Invariants[0].Span, "struct_inv", sd.Name, "", 0, sd)
			fmt.Fprintf(buf, "function %s(_self: %s): Bool {\n  %s\n}\n", viperStructInvFn(sd.Name), viperTypeIdent(sd.Name), strings.Join(parts, " && "))
		}
		buf.WriteString("\n")
	}
}

func (g *vipergen) emitStrLitFns(buf *bytes.Buffer) {
	if len(g.strLitOrder) == 0 {
		return
	}
	buf.WriteString("// === String Literal Constants ===\n")
	for _, raw := range g.strLitOrder {
		fnName := g.strLits[raw]
		fmt.Fprintf(buf, "function %s(): Seq[Int]\n", fnName)
		if g.needDecreases {
			buf.WriteString("  decreases\n")
		}
		fmt.Fprintf(buf, "  ensures |result| == %d\n", len(raw))
		fmt.Fprintf(buf, "  ensures (forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))\n")
		if len(raw) <= 16 {
			for i := 0; i < len(raw); i++ {
				fmt.Fprintf(buf, "  ensures result[%d] == %d\n", i, raw[i])
			}
		}
		buf.WriteString("\n")
	}
}

// emitPureBodyExpr lowers a pure expression-oriented function body (if/else, let/var, return)
// into a Viper pure function expression suitable for `function pfn_<name>(...): T { <expr> }`.
func (g *vipergen) emitPureBodyExpr(stmts []Stmt) (string, bool) {
	if len(stmts) == 0 {
		return "", false
	}
	st := stmts[0]
	rest := stmts[1:]
	switch s := st.(type) {
	case *ReturnStmt:
		if s.Value == nil {
			return "", false
		}
		return g.specExpr(s.Value), true
	case *VarDeclStmt:
		if len(rest) == 0 || s.Init == nil {
			return "", false
		}
		initExpr := g.specExpr(s.Init)
		vn := viperVarIdent(s.Name)
		prevTy, hadTy := g.varTypes[s.Name]
		if s.Type != nil {
			g.varTypes[s.Name] = *s.Type
		} else if ty, ok := g.file.ExprTypes[s.Init]; ok {
			g.varTypes[s.Name] = ty
		}
		prevSub, hadSub := g.quantSubst[s.Name]
		if g.quantSubst == nil {
			g.quantSubst = map[string]string{}
		}
		g.quantSubst[s.Name] = vn
		bodyExpr, ok := g.emitPureBodyExpr(rest)
		if hadSub {
			g.quantSubst[s.Name] = prevSub
		} else {
			delete(g.quantSubst, s.Name)
		}
		if hadTy {
			g.varTypes[s.Name] = prevTy
		} else {
			delete(g.varTypes, s.Name)
		}
		if !ok {
			return "", false
		}
		return fmt.Sprintf("(let %s == (%s) in (%s))", vn, initExpr, bodyExpr), true
	case *IfStmt:
		condExpr := g.specExpr(s.Cond)
		var thenExpr, elseExpr string
		var okT, okE bool
		if refVar, refStruct, eqNil, isNilChk := g.isNilCheckOnRef(s.Cond); isNilChk {
			if sd, okSD := g.structs[refStruct]; okSD && g.refUsesPredicate(sd) {
				vRef := viperVarIdent(refVar)
				if g.refUnfoldedInScope == nil {
					g.refUnfoldedInScope = map[string]bool{}
				}
				perm := "1/2"
				if g.persistentRefStructs[sd.Name] {
					perm = "wildcard"
				}
				if eqNil {
					thenExpr, okT = g.emitPureBodyExpr(s.Then)
					g.refUnfoldedInScope[refVar] = true
					if len(s.Else) > 0 {
						elseExpr, okE = g.emitPureBodyExpr(s.Else)
					} else if len(rest) > 0 {
						elseExpr, okE = g.emitPureBodyExpr(rest)
					}
					delete(g.refUnfoldedInScope, refVar)
					if okT && okE {
						return fmt.Sprintf("((%s) ? (%s) : (unfolding acc(%s(%s), %s) in (%s)))", condExpr, thenExpr, viperRefInvName(sd.Name), vRef, perm, elseExpr), true
					}
					return "", false
				}
				g.refUnfoldedInScope[refVar] = true
				thenExpr, okT = g.emitPureBodyExpr(s.Then)
				delete(g.refUnfoldedInScope, refVar)
				if len(s.Else) > 0 {
					elseExpr, okE = g.emitPureBodyExpr(s.Else)
				} else if len(rest) > 0 {
					elseExpr, okE = g.emitPureBodyExpr(rest)
				}
				if okT && okE {
					return fmt.Sprintf("((%s) ? (unfolding acc(%s(%s), %s) in (%s)) : (%s))", condExpr, viperRefInvName(sd.Name), vRef, perm, thenExpr, elseExpr), true
				}
				return "", false
			}
		}
		thenExpr, okT = g.emitPureBodyExpr(s.Then)
		if !okT {
			return "", false
		}
		if len(s.Else) > 0 {
			elseExpr, okE = g.emitPureBodyExpr(s.Else)
		} else if len(rest) > 0 {
			elseExpr, okE = g.emitPureBodyExpr(rest)
		}
		if !okE {
			return "", false
		}
		return fmt.Sprintf("((%s) ? (%s) : (%s))", condExpr, thenExpr, elseExpr), true
	}
	return "", false
}

func viperFloatToIntFn(intTy string) string {
	switch intTy {
	case "i8":
		return "fToI8"
	case "i16":
		return "fToI16"
	case "i32":
		return "fToI32"
	case "i64":
		return "fToI64"
	case "u8":
		return "fToU8"
	case "u16":
		return "fToU16"
	case "u32":
		return "fToU32"
	case "u64":
		return "fToU64"
	}
	return "fToI64"
}

func computeRecursiveFns(f *File) map[string]bool {
	adj := map[string]map[string]bool{}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 || fn.ExternABI != "" || fn.Imported {
			continue
		}
		edges := map[string]bool{}
		walkCalls(fn.Body, func(ce *CallExpr) {
			if target, ok := f.ResolvedCalls[ce]; ok && target != nil {
				edges[target.Name] = true
			} else {
				edges[ce.Callee] = true
			}
		})
		adj[fn.Name] = edges
	}
	rec := map[string]bool{}
	for start := range adj {
		seen := map[string]bool{}
		queue := []string{}
		for nxt := range adj[start] {
			queue = append(queue, nxt)
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur == start {
				rec[start] = true
				break
			}
			if seen[cur] {
				continue
			}
			seen[cur] = true
			for nxt := range adj[cur] {
				if !seen[nxt] {
					queue = append(queue, nxt)
				}
			}
		}
	}
	return rec
}

func fnFirstDecreases(fn *FnDecl) Expr {
	if fn == nil {
		return nil
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "decreases" && ct.Expr != nil {
			return ct.Expr
		}
	}
	return nil
}

// computeTerminationInfo detects whether any kept function or loop uses a `decreases`
// clause (which activates Viper's TerminationPlugin) and computes the set of non-recursive,
// loop-free helper methods that trivially terminate (emitting empty `decreases` so recursive
// methods with `decreases` can call them freely).
func (g *vipergen) computeTerminationInfo(f *File) {
	g.terminatingFns = map[string]bool{}
	var hasLoopWithoutDec func(ss []Stmt) bool
	hasLoopWithoutDec = func(ss []Stmt) bool {
		for _, st := range ss {
			switch s := st.(type) {
			case *WhileStmt:
				if len(s.Decreases) > 0 {
					g.needDecreases = true
				} else {
					return true
				}
				if hasLoopWithoutDec(s.Body) {
					return true
				}
			case *IfStmt:
				if hasLoopWithoutDec(s.Then) || hasLoopWithoutDec(s.Else) {
					return true
				}
			case *SwitchStmt:
				for _, c := range s.Cases {
					if hasLoopWithoutDec(c.Body) {
						return true
					}
				}
			case *MatchStmt:
				for _, a := range s.Arms {
					if hasLoopWithoutDec(a.Body) {
						return true
					}
				}
			case *RegionStmt:
				if hasLoopWithoutDec(s.Body) {
					return true
				}
			case *GhostBlockStmt:
				if hasLoopWithoutDec(s.Body) {
					return true
				}
			case *DeferStmt:
				if s.Stmt != nil && hasLoopWithoutDec([]Stmt{s.Stmt}) {
					return true
				}
			case *WithStmt:
				if hasLoopWithoutDec(s.Body) {
					return true
				}
			}
		}
		return false
	}

	hasExplicitDec := map[string]bool{}
	hasUnboundedLoop := map[string]bool{}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 || !g.keepFns[fn.Name] {
			continue
		}
		if fnFirstDecreases(fn) != nil {
			g.needDecreases = true
			hasExplicitDec[fn.Name] = true
		}
		if hasLoopWithoutDec(fn.Body) {
			hasUnboundedLoop[fn.Name] = true
		}
	}
	// Always compute terminatingFns (even when !g.needDecreases) so ghost blocks can verify
	// that any non-recursive, loop-free callee provably terminates.
	calleesOf := map[string][]string{}
	hasUnknownCall := map[string]bool{}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 || !g.keepFns[fn.Name] || fn.Imported || fn.ExternABI != "" || (fn.Ghost && fn.Attr == "pure") {
			continue
		}
		var cs []string
		walkCalls(fn.Body, func(c *CallExpr) {
			target := c.Callee
			if rc, ok := g.file.ResolvedCalls[c]; ok && rc != nil {
				target = rc.Name
			}
			if tgt, ok := g.funcs[target]; ok && tgt != nil {
				if tgt.Ghost && tgt.Attr == "pure" {
					return
				}
				if (tgt.Imported || tgt.ExternABI != "") && !tgt.Ghost && !tgt.IsLemma {
					hasUnknownCall[fn.Name] = true
					return
				}
				if !tgt.Imported && tgt.ExternABI == "" {
					cs = append(cs, tgt.Name)
				}
				return
			}
			if dot := strings.IndexByte(c.Callee, '.'); dot > 0 {
				if _, isEnum := g.enums[c.Callee[:dot]]; isEnum {
					return
				}
				hasUnknownCall[fn.Name] = true
				return
			}
			if !isViperTerminatingBuiltin(c.Callee) {
				hasUnknownCall[fn.Name] = true
			}
		})
		calleesOf[fn.Name] = cs
	}
	changed := true
	for changed {
		changed = false
		for name, cs := range calleesOf {
			if g.terminatingFns[name] || hasExplicitDec[name] || g.recursiveFns[name] || hasUnboundedLoop[name] || hasUnknownCall[name] {
				continue
			}
			allOK := true
			for _, callee := range cs {
				if !g.terminatingFns[callee] && (!hasExplicitDec[callee] || hasUnboundedLoop[callee] || hasUnknownCall[callee]) {
					allOK = false
					break
				}
			}
			if allOK {
				g.terminatingFns[name] = true
				changed = true
			}
		}
	}
}

// bodyTerminates reports whether a function is known to return: each loop and each recursive
// function has a `decreases`, and every call goes to such a function or to a terminating builtin.
func (g *vipergen) bodyTerminates(fn *FnDecl, active map[string]bool) bool {
	if fn.Ghost && fn.Attr == "pure" {
		return true // its body becomes the definition, with its own termination check
	}
	if fn.ExternABI != "" || active[fn.Name] {
		return fn.ExternABI == "" && fnFirstDecreases(fn) != nil
	}
	if fn.Imported && len(fn.Body) == 0 {
		return false
	}
	if g.recursiveFns[fn.Name] && fnFirstDecreases(fn) == nil {
		return false
	}
	active[fn.Name] = true
	defer delete(active, fn.Name)
	ok := true
	astWalk{stmt: func(st Stmt) {
		if w, isLoop := st.(*WhileStmt); isLoop && len(w.Decreases) == 0 {
			ok = false
		}
	}, expr: func(e Expr) {
		c, isCall := e.(*CallExpr)
		if !isCall || !ok {
			return
		}
		target := g.funcs[c.Callee]
		if rc := g.file.ResolvedCalls[c]; rc != nil {
			target = rc
		}
		if target != nil {
			ok = g.bodyTerminates(target, active)
			return
		}
		if dot := strings.IndexByte(c.Callee, '.'); dot > 0 {
			_, isEnum := g.enums[c.Callee[:dot]]
			ok = isEnum
			return
		}
		ok = isViperTerminatingBuiltin(c.Callee) || isPureBuiltin(c.Callee)
	}}.stmts(fn.Body)
	return ok
}

func isViperTerminatingBuiltin(name string) bool {
	switch name {
	case "proof_assert", "assume", "unfold", "fold",
		"len", "cap", "make", "new", "push", "pop", "copy", "append",
		"has", "map_has", "map_get", "map_set", "map_del", "map_keys",
		"is_nil", "ite",
		"str_eq", "str_cmp", "str_concat", "str_len", "sha256_hex",
		"bytes_to_str", "str_to_bytes",
		"wrap_add", "wrap_sub", "wrap_mul",
		"f64_is_nan", "f64_is_inf",
		"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool",
		"old", "unchanged", "view", "owns", "reads", "ownsAll", "readsAll":
		return true
	}
	return false
}

// isStructurallyRecedingRefPure reports whether a recursive @pure ghost function
// strictly recurses on a child field of a recursive Ref[T] predicate parameter
// (e.g. `chain_len(head.prev)` / `list_len(r.next)`), which is well-founded by
// Viper's predicate-unfolding termination order.
func (g *vipergen) isStructurallyRecedingRefPure(fn *FnDecl) bool {
	if fn == nil || !fn.Ghost || fn.Attr != "pure" {
		return false
	}
	refParamIdx := -1
	var refParam Param
	for i, p := range fn.Params {
		if p.Type.Name == "Ref" {
			if sd, ok := g.structs[p.Type.DType]; ok && g.refUsesPredicate(sd) {
				refParamIdx = i
				refParam = p
				break
			}
		}
	}
	if refParamIdx < 0 {
		return false
	}
	// Helper to check whether `start` can transitively reach `goal` (mutual recursion cycle).
	canReach := func(start, goal string) bool {
		visited := map[string]bool{}
		var dfs func(cur string) bool
		dfs = func(cur string) bool {
			if cur == goal {
				return true
			}
			if visited[cur] {
				return false
			}
			visited[cur] = true
			callee := g.funcs[cur]
			if callee == nil {
				return false
			}
			found := false
			walkCalls(callee.Body, func(ce *CallExpr) {
				if found {
					return
				}
				t := ce.Callee
				if rc, ok := g.file.ResolvedCalls[ce]; ok && rc != nil {
					t = rc.Name
				}
				if dfs(t) {
					found = true
				}
			})
			return found
		}
		return dfs(start)
	}
	sawRecCall := false
	allReceding := true
	walkCalls(fn.Body, func(ce *CallExpr) {
		target := ce.Callee
		if rc, ok := g.file.ResolvedCalls[ce]; ok && rc != nil {
			target = rc.Name
		}
		if target != fn.Name {
			// Only forbid mutual recursion cycles; calling an independent terminating helper
			// (e.g. `avl_balanced` calling `avl_height`) is structurally well-founded.
			if g.recursiveFns[target] && canReach(target, fn.Name) {
				allReceding = false
			}
			return
		}
		sawRecCall = true
		if refParamIdx >= len(ce.Args) {
			allReceding = false
			return
		}
		fe, ok := ce.Args[refParamIdx].Expr.(*FieldExpr)
		if !ok {
			allReceding = false
			return
		}
		id, ok2 := fe.X.(*IdentExpr)
		if !ok2 || id.Name != refParam.Name {
			allReceding = false
			return
		}
		sd := g.structs[refParam.Type.DType]
		isSelfRefFld := false
		if sd != nil {
			for _, fld := range sd.Fields {
				if fld.Name == fe.Field && fld.Type.Name == "Ref" && fld.Type.DType == sd.Name {
					isSelfRefFld = true
					break
				}
			}
		}
		if !isSelfRefFld {
			allReceding = false
		}
	})
	return sawRecCall && allReceding
}

func collectDeferNodes(stmts []Stmt, out *[]*DeferStmt) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *DeferStmt:
			*out = append(*out, s)
		case *IfStmt:
			collectDeferNodes(s.Then, out)
			collectDeferNodes(s.Else, out)
		case *WhileStmt:
			collectDeferNodes(s.Body, out)
		case *RegionStmt:
			collectDeferNodes(s.Body, out)
		case *WithStmt:
			collectDeferNodes(s.Body, out)
		case *SwitchStmt:
			for _, sc := range s.Cases {
				collectDeferNodes(sc.Body, out)
			}
		case *MatchStmt:
			for _, arm := range s.Arms {
				collectDeferNodes(arm.Body, out)
			}
		}
	}
}

// stmtIdentNames lists every variable a statement reads or writes.
func stmtIdentNames(st Stmt) []string {
	set := map[string]bool{}
	walkIdentRefs([]Stmt{st}, func(nm string) { set[nm] = true })
	collectAssigned([]Stmt{st}, set)
	walkCalls([]Stmt{st}, func(ce *CallExpr) {
		set[strings.SplitN(ce.Callee, ".", 2)[0]] = true
	})
	switch s := st.(type) {
	case *AssignStmt:
		set[s.Name] = true
	case *FieldAssignStmt:
		set[s.Base] = true
	case *IndexAssignStmt:
		set[s.Base] = true
	}
	return sortedFnNames(set)
}

func (g *vipergen) emitPureSpecFns(buf *bytes.Buffer, checkBuf *bytes.Buffer) {
	if len(g.pureSpecFns) == 0 {
		return
	}
	buf.WriteString("// === Pure Function Summaries Callable in Specifications ===\n")
	emitted := map[string]bool{}
	for {
		var names []string
		for nm := range g.pureSpecFns {
			if !emitted[nm] {
				names = append(names, nm)
			}
		}
		if len(names) == 0 {
			break
		}
		sort.Strings(names)
		for _, nm := range names {
			emitted[nm] = true
			fn := g.pureSpecFns[nm]
			if fn == nil {
				continue
			}
			isRec := g.recursiveFns[fn.Name]
			decExpr := fnFirstDecreases(fn)
			unboundedRec := isRec && decExpr == nil && !g.isStructurallyRecedingRefPure(fn)
			if unboundedRec && checkBuf != nil {
				// Fail closed on non-terminating recursive @pure functions: emit a failing check method
				// and suppress unsound `ensures` axioms on the Viper `function`.
				tname := "__term_check_" + viperSanitizeRaw(fn.Name)
				g.vprFnToAion[tname] = fn.Name
				g.markVprLine(checkBuf, "fn", fn.Span, "decreases", "", fn)
				fmt.Fprintf(checkBuf, "method %s()\n{\n", tname)
				g.markVprLine(checkBuf, "fn", fn.Span, "decreases", "", fn)
				fmt.Fprintf(checkBuf, "  assert false // recursive @pure function %q requires explicit decreases clause\n", fn.Name)
				fmt.Fprintf(checkBuf, "}\n\n")
			}
			vName := "pfn_" + viperSanitizeRaw(fn.Name)
			g.vprFnToAion[vName] = fn.Name
			retVTy := g.viperType(fn.RetType)
			if retVTy == "" {
				retVTy = "Int"
			}
			var ps []string
			g.curFn = fn
			g.curFnFile = fn.File
			if g.curFnFile == "" {
				g.curFnFile = g.rootFile
			}
			g.varTypes = map[string]TypeRef{}
			g.refVars = map[string]string{}
			g.mutParamIn = map[string]string{}
			g.mutParamOut = map[string]string{}
			g.scopes = []map[string]viperVarEntry{{}}
			for _, p := range fn.Params {
				vn := viperVarIdent(p.Name)
				ps = append(ps, fmt.Sprintf("%s: %s", vn, g.viperType(p.Type)))
				g.varTypes[p.Name] = p.Type
				g.scopes[0][p.Name] = viperVarEntry{
					aionName: p.Name,
					vName:    vn,
					ty:       p.Type,
					isRef:    p.Type.Name == "Ref",
					refType:  p.Type.DType,
				}
				if p.Type.Name == "Ref" {
					g.refVars[p.Name] = p.Type.DType
				}
			}
			g.markVprLine(buf, "decl", fn.Span, "fn", "", fn)
			fmt.Fprintf(buf, "function %s(%s): %s\n", vName, strings.Join(ps, ", "), retVTy)
			for _, p := range fn.Params {
				if p.Type.Name == "Ref" {
					for _, cl := range g.refParamPermClauses(Param{Name: p.Name, Type: p.Type, Mode: ModeBorrow}, viperVarIdent(p.Name)) {
						fmt.Fprintf(buf, "  requires %s\n", cl)
					}
					continue
				}
				// Pure ghost functions operate over exact mathematical Viper Int (no i64 overflow clamp on scalar params/results).
				if !fn.Ghost {
					if wp := viperIntWidthPred(p.Type.Name); wp != "" {
						fmt.Fprintf(buf, "  requires %s(%s)\n", wp, viperVarIdent(p.Name))
					}
				}
				if sd, ok := g.structs[p.Type.Name]; ok && len(sd.Invariants) > 0 {
					fmt.Fprintf(buf, "  requires %s(%s)\n", viperStructInvFn(sd.Name), viperVarIdent(p.Name))
				}
			}
			for _, ct := range fn.Contracts {
				if ct.Kind == "requires" {
					g.inSpec = true
					g.markVprLine(buf, "decl", ct.Span, "requires", "", ct.Expr)
					fmt.Fprintf(buf, "  requires %s\n", g.specExpr(ct.Expr))
					g.inSpec = false
				}
			}
			hasExplicitDec := false
			for _, ct := range fn.Contracts {
				if ct.Kind == "decreases" {
					hasExplicitDec = true
					g.needDecreases = true
					g.inSpec = true
					g.markVprLine(buf, "decl", ct.Span, "decreases", "", ct.Expr)
					fmt.Fprintf(buf, "  decreases %s\n", g.specExpr(ct.Expr))
					g.inSpec = false
				}
			}
			if !hasExplicitDec && g.needDecreases {
				if isRec && g.isStructurallyRecedingRefPure(fn) {
					for _, p := range fn.Params {
						if p.Type.Name == "Ref" {
							if sd, ok := g.structs[p.Type.DType]; ok && g.refUsesPredicate(sd) {
								vn := viperVarIdent(p.Name)
								if g.persistentRefStructs[sd.Name] {
									fmt.Fprintf(buf, "  decreases %s(%s)\n", viperRefInvName(sd.Name), vn)
								} else {
									fmt.Fprintf(buf, "  decreases (%s == null ? 0 : 1), %s(%s)\n", vn, viperRefInvName(sd.Name), vn)
								}
								break
							}
						}
					}
				} else if !isRec {
					fmt.Fprintf(buf, "  decreases\n")
				}
			}
			// Lower @pure ghost function bodies BEFORE emitting `ensures` so an unlowerable body
			// (e.g. containing `AssignStmt` or loops) NEVER becomes a bodiless global axiom!
			var bodyExpr string
			hasBody := false
			unlowerableBody := false
			if !unboundedRec && fn.Ghost && !fn.Imported && len(fn.Body) > 0 {
				g.inSpec = true
				g.inEnsures = false
				bodyExpr, hasBody = g.emitPureBodyExpr(fn.Body)
				g.inSpec = false
				if !hasBody {
					unlowerableBody = true
					if checkBuf != nil {
						cname := "__pure_body_check_" + viperSanitizeRaw(fn.Name)
						g.vprFnToAion[cname] = fn.Name
						g.markVprLine(checkBuf, "fn", fn.Span, "fn", "", fn)
						fmt.Fprintf(checkBuf, "method %s()\n{\n", cname)
						g.markVprLine(checkBuf, "fn", fn.Span, "fn", "", fn)
						fmt.Fprintf(checkBuf, "  assert false // @pure ghost function %q body cannot be lowered to a pure Viper expression\n", fn.Name)
						fmt.Fprintf(checkBuf, "}\n\n")
					}
				}
			}
			// A promise kept only by never returning is not a fact about the result.
			returns := g.bodyTerminates(fn, map[string]bool{})
			if !returns {
				fmt.Fprintf(buf, "  // ensures of %s left out: its body is not known to return (add decreases)\n", fn.Name)
			}
			if !unboundedRec && !unlowerableBody {
				if !fn.Ghost {
					if wp := viperIntWidthPred(fn.RetType.Name); wp != "" {
						fmt.Fprintf(buf, "  ensures %s(result)\n", wp)
					}
				}
				for _, ct := range fn.Contracts {
					if ct.Kind == "ensures" && returns {
						savedSub := g.quantSubst
						g.quantSubst = map[string]string{"result": "result"}
						g.inSpec = true
						g.inEnsures = true
						g.markVprLine(buf, "decl", ct.Span, "ensures", "", ct.Expr)
						fmt.Fprintf(buf, "  ensures %s\n", g.specExpr(ct.Expr))
						g.inSpec = false
						g.inEnsures = false
						g.quantSubst = savedSub
					}
				}
			}
			if hasBody {
				fmt.Fprintf(buf, "{\n  %s\n}\n\n", bodyExpr)
				if isRec && decExpr != nil && checkBuf != nil {
					g.emitPureTerminationCheckMethod(checkBuf, fn, decExpr)
				}
				g.curFn = nil
				continue
			}
			buf.WriteString("\n")
			g.curFn = nil
		}
	}
}

// emitPureTerminationCheckMethod verifies explicitly that a recursive @pure function's
// `decreases` measure is non-negative and strictly decreases at every recursive call.
func (g *vipergen) emitPureTerminationCheckMethod(buf *bytes.Buffer, fn *FnDecl, decExpr Expr) {
	tname := "__term_check_" + viperSanitizeRaw(fn.Name)
	g.vprFnToAion[tname] = fn.Name
	var ps []string
	for _, p := range fn.Params {
		ps = append(ps, fmt.Sprintf("%s: %s", viperVarIdent(p.Name), g.viperType(p.Type)))
	}
	fmt.Fprintf(buf, "method %s(%s)\n", tname, strings.Join(ps, ", "))
	for _, p := range fn.Params {
		if p.Type.Name == "Ref" {
			for _, cl := range g.refParamPermClauses(Param{Name: p.Name, Type: p.Type, Mode: ModeBorrow}, viperVarIdent(p.Name)) {
				fmt.Fprintf(buf, "  requires %s\n", cl)
			}
			continue
		}
		if !fn.Ghost {
			if wp := viperIntWidthPred(p.Type.Name); wp != "" {
				fmt.Fprintf(buf, "  requires %s(%s)\n", wp, viperVarIdent(p.Name))
			}
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" {
			g.inSpec = true
			fmt.Fprintf(buf, "  requires %s\n", g.specExpr(ct.Expr))
			g.inSpec = false
		}
	}
	fmt.Fprintf(buf, "{\n")
	g.inSpec = true
	entryDec := g.specExpr(decExpr)
	g.inSpec = false
	fmt.Fprintf(buf, "  var __dec_entry: Int\n")
	fmt.Fprintf(buf, "  __dec_entry := %s\n", entryDec)
	g.markVprLine(buf, "fn", fn.Span, "decreases", "", decExpr)
	fmt.Fprintf(buf, "  assert __dec_entry >= 0 // termination_measure\n")
	usedTermEnd := false
	var walkBody func(ss []Stmt, ind string)
	walkBody = func(ss []Stmt, ind string) {
		var checkCallsInExpr func(e Expr, ind string)
		checkCallsInExpr = func(e Expr, ind string) {
			if e == nil {
				return
			}
			switch x := e.(type) {
			case *BinaryExpr:
				checkCallsInExpr(x.Left, ind)
				checkCallsInExpr(x.Right, ind)
			case *UnaryExpr:
				checkCallsInExpr(x.X, ind)
			case *IndexExpr:
				checkCallsInExpr(x.BaseExpr, ind)
				checkCallsInExpr(x.Index, ind)
			case *FieldExpr:
				checkCallsInExpr(x.X, ind)
			case *CallExpr:
				for _, a := range x.Args {
					checkCallsInExpr(a.Expr, ind)
				}
				target := x.Callee
				if rc, ok := g.file.ResolvedCalls[x]; ok && rc != nil {
					target = rc.Name
				}
				if target == fn.Name && len(x.Args) == len(fn.Params) {
					savedSub := g.quantSubst
					sub := map[string]string{}
					g.inSpec = true
					for i, p := range fn.Params {
						sub[p.Name] = "(" + g.specExpr(x.Args[i].Expr) + ")"
					}
					g.quantSubst = sub
					nextDec := g.specExpr(decExpr)
					g.quantSubst = savedSub
					g.inSpec = false
					g.markVprLine(buf, "fn", x.Span, "decreases", "", x)
					fmt.Fprintf(buf, "%sassert (%s) >= 0 && (%s) < __dec_entry // termination_decreases\n", ind, nextDec, nextDec)
				}
			}
		}
		for _, st := range ss {
			switch s := st.(type) {
			case *ReturnStmt:
				checkCallsInExpr(s.Value, ind)
				usedTermEnd = true
				fmt.Fprintf(buf, "%sgoto __term_end\n", ind)
			case *IfStmt:
				checkCallsInExpr(s.Cond, ind)
				g.inSpec = true
				cStr := g.specExpr(s.Cond)
				g.inSpec = false
				fmt.Fprintf(buf, "%sif (%s) {\n", ind, cStr)
				walkBody(s.Then, ind+"  ")
				if len(s.Else) > 0 {
					fmt.Fprintf(buf, "%s} else {\n", ind)
					walkBody(s.Else, ind+"  ")
				}
				fmt.Fprintf(buf, "%s}\n", ind)
			case *ExprStmt:
				checkCallsInExpr(s.Expr, ind)
			case *VarDeclStmt:
				checkCallsInExpr(s.Init, ind)
			}
		}
	}
	walkBody(fn.Body, "  ")
	if usedTermEnd {
		fmt.Fprintf(buf, "  label __term_end\n")
	}
	fmt.Fprintf(buf, "}\n\n")
}

// isMutValueParam reports whether parameter p is lowered as an in/out Viper parameter.
// Plain value types (scalars, structs, slices, maps, enums) with `mut` use in/out parameters;
// `Ref[T]` uses Viper heap permissions unless reassigned directly.
func (g *vipergen) isMutValueParam(p Param) bool {
	return p.Mode == ModeMut && p.Type.Name != "Ref"
}

func (g *vipergen) emitFnSignature(buf *bytes.Buffer, fn *FnDecl, bodiless bool) (mutParams []Param, retSpecs []viperTypedParam) {
	clause := func(e Expr, isRequires bool) string {
		if bodiless {
			return g.calleeClause(e, isRequires)
		}
		return g.specExpr(e)
	}
	vFnName := viperFnIdent(fn.Name)
	g.vprFnToAion[vFnName] = fn.Name
	g.fnRules = nil
	if !bodiless {
		g.fnRules = g.rulesFor(fn)
	}

	g.curFn = fn
	g.curFnFile = fn.File
	if g.curFnFile == "" {
		g.curFnFile = g.rootFile
	}
	g.scopes = []map[string]viperVarEntry{{}}
	g.usedVNames = map[string]bool{}
	g.varTypes = map[string]TypeRef{}
	g.refVars = map[string]string{}
	g.mutParamIn = map[string]string{}
	g.mutParamOut = map[string]string{}
	g.fnLitBindings = map[string]*FnLitExpr{}
	g.fnLitCaptures = map[string]map[string]string{}
	g.freshResource = map[string]string{}
	g.byRefCaptured = map[string]bool{}
	collectByRefCaptures(fn.Body, g.byRefCaptured)
	g.curFnDecVar = ""
	g.curFnDecExpr = nil
	g.curFnUnsupportedSp = false
	g.tmpCounter = 0
	g.labelCounter = 0
	g.usedRetEnd = false
	g.defers = nil
	g.deferByNode = map[*DeferStmt]string{}
	g.deferSeen = map[*DeferStmt]bool{}
	g.writebacks = nil
	g.loopStack, g.breakStack = nil, nil

	// Reserve return names first so locals never collide with res0..resN / p_out.
	var ps []string
	var rs []string

	// Formal return values
	if len(fn.RetTypes) > 1 {
		for i, rt := range fn.RetTypes {
			vt := g.viperType(rt)
			if vt == "" {
				vt = "Int"
			}
			rn := fmt.Sprintf("res%d", i)
			g.usedVNames[rn] = true
			rs = append(rs, fmt.Sprintf("%s: %s", rn, vt))
			retSpecs = append(retSpecs, viperTypedParam{name: rn, vtype: vt})
		}
	} else if vt := g.viperType(fn.RetType); vt != "" {
		g.usedVNames["res0"] = true
		rs = append(rs, fmt.Sprintf("res0: %s", vt))
		retSpecs = append(retSpecs, viperTypedParam{name: "res0", vtype: vt})
		if fn.RetType.Name == "Ref" && fn.RetType.DType != "" {
			g.refVars["result"] = fn.RetType.DType
		}
	}

	// Parameters (and in/out return params for `mut` value params)
	for _, p := range fn.Params {
		vt := g.viperType(p.Type)
		if vt == "" {
			vt = "Int"
		}
		g.varTypes[p.Name] = p.Type
		if p.Type.Name == "Ref" {
			g.refVars[p.Name] = p.Type.DType
		}
		if g.isMutValueParam(p) {
			inName := g.allocUniqueVName(viperVarIdent(p.Name) + "_in")
			outName := g.allocUniqueVName(viperVarIdent(p.Name) + "_out")
			g.mutParamIn[p.Name] = inName
			g.mutParamOut[p.Name] = outName
			g.varToAion[inName] = p.Name
			g.varToAion[outName] = p.Name
			ps = append(ps, fmt.Sprintf("%s: %s", inName, vt))
			rs = append(rs, fmt.Sprintf("%s: %s", outName, vt))
			mutParams = append(mutParams, p)
		} else {
			vn := g.allocUniqueVName(viperVarIdent(p.Name))
			g.varToAion[vn] = p.Name
			g.scopes[0][p.Name] = viperVarEntry{
				aionName: p.Name,
				vName:    vn,
				ty:       p.Type,
				isRef:    p.Type.Name == "Ref",
				isGhost:  fn.Ghost || p.Ghost,
				refType:  p.Type.DType,
			}
			ps = append(ps, fmt.Sprintf("%s: %s", vn, vt))
		}
	}

	g.markVprLine(buf, "fn", fn.Span, "fn", "", fn)
	if len(rs) > 0 {
		fmt.Fprintf(buf, "method %s(%s) returns (%s)\n", vFnName, strings.Join(ps, ", "), strings.Join(rs, ", "))
	} else {
		fmt.Fprintf(buf, "method %s(%s)\n", vFnName, strings.Join(ps, ", "))
	}

	// Parameter preconditions: type width bounds, struct invariants, and Ref[T] permissions.
	for _, p := range fn.Params {
		inName := g.paramSpecInName(p.Name)
		if p.Type.Name == "Ref" {
			for _, cl := range g.refParamPermClauses(p, inName) {
				fmt.Fprintf(buf, "  requires %s\n", cl)
			}
		} else if fn.Ghost || p.Ghost {
			// Ghost/lemma parameters use exact mathematical Int (no i64 overflow clamp), preserving struct invariants.
			if sd, ok := g.structs[p.Type.Name]; ok && len(sd.Invariants) > 0 {
				fmt.Fprintf(buf, "  requires %s(%s)\n", viperStructInvFn(sd.Name), inName)
			}
		} else {
			for _, cl := range g.paramClauses(p, inName) {
				fmt.Fprintf(buf, "  requires %s\n", cl)
			}
			if p.Type.Name == "Slice" || p.Type.Name == "str" || p.Type.Name == "Map" {
				if fnParamNeedsLenBound(fn, p.Name) {
					fmt.Fprintf(buf, "  requires inI64(|%s|)\n", inName)
					if p.Type.Name == "Slice" && p.Type.DType == "str" && p.Mode != ModeMut && fnSliceElemNeedsLenBound(fn, p.Name) {
						fmt.Fprintf(buf, "  requires (forall __ti: Int :: { |%s[__ti]| } 0 <= __ti && __ti < |%s| ==> inI64(|%s[__ti]|))\n", inName, inName, inName)
					}
				}
			} else if sd, ok := g.structs[p.Type.Name]; ok {
				for _, fld := range sd.Fields {
					if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" {
						if fnStructFieldNeedsLenBound(fn, p.Name, fld.Name) {
							fmt.Fprintf(buf, "  requires inI64(|%s.%s|)\n", inName, viperADTField(sd.Name, fld.Name))
						}
					}
				}
			}
		}
	}

	// User `requires` / `preserves` / `decreases` contracts.
	hasExplicitDec := false
	gVarsPre := collectFnGhostVars(fn)
	for _, ct := range fn.Contracts {
		switch ct.Kind {
		case "requires":
			if g.opts.CheckOverflow && !fn.Ghost && !isSpecOnlyExpr(ct.Expr) && !exprHasGhostRef(ct.Expr, g.funcs, gVarsPre) {
				g.emitSpecRuntimeSafety(buf, ct.Expr, "requires", "requires", "  ", false)
			}
			g.inSpec = true
			g.inEnsures = false
			exprStr := clause(ct.Expr, true)
			g.inSpec = false
			g.markVprLine(buf, "fn", ct.Span, "requires", "", ct.Expr)
			fmt.Fprintf(buf, "  requires %s\n", exprStr)
		case "preserves":
			g.inSpec = true
			g.inEnsures = false
			preStr := clause(ct.Expr, true)
			g.inSpec = false
			g.markVprLine(buf, "fn", ct.Span, "preserves", "", ct.Expr)
			fmt.Fprintf(buf, "  requires %s\n", preStr)
		case "decreases":
			hasExplicitDec = true
			g.needDecreases = true
			g.inSpec = true
			g.inEnsures = false
			decStr := g.specExpr(ct.Expr)
			g.inSpec = false
			g.markVprLine(buf, "fn", ct.Span, "decreases", "", ct.Expr)
			fmt.Fprintf(buf, "  decreases %s\n", decStr)
		}
	}
	if !hasExplicitDec && g.needDecreases && g.terminatingFns[fn.Name] {
		fmt.Fprintf(buf, "  decreases\n")
	}

	// Postconditions: return type bounds, Ref[T] return predicates, mut out param bounds/invariants, Ref[T] preserved perms.
	if !fn.Ghost {
		if len(fn.RetTypes) > 1 {
			for i, rt := range fn.RetTypes {
				rn := fmt.Sprintf("res%d", i)
				if rt.Name == "Ref" {
					for _, cl := range g.refReturnPermClauses(fn, rt, rn) {
						fmt.Fprintf(buf, "  ensures %s\n", cl)
					}
				}
				for _, cl := range g.valueTypeBoundsClauses(rt, rn) {
					fmt.Fprintf(buf, "  ensures %s\n", cl)
				}
			}
		} else if fn.RetType.Name != "" && fn.RetType.Name != "void" {
			if fn.RetType.Name == "Ref" {
				for _, cl := range g.refReturnPermClauses(fn, fn.RetType, "res0") {
					fmt.Fprintf(buf, "  ensures %s\n", cl)
				}
				if g.alwaysNew(fn, map[string]bool{}) {
					fmt.Fprintf(buf, "  ensures res0 != null\n")
				}
			}
			for _, cl := range g.valueTypeBoundsClauses(fn.RetType, "res0") {
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
		}
	}
	for _, p := range fn.Params {
		if p.Type.Name == "Ref" {
			// `sink` transfers ownership away from caller; do NOT return permission on exit!
			if p.Mode == ModeSink {
				continue
			}
			inName := g.paramSpecInName(p.Name)
			for _, cl := range g.refParamPermClauses(p, inName) {
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
		} else if g.isMutValueParam(p) {
			outName := g.mutParamOut[p.Name]
			for _, cl := range g.paramClauses(p, outName) {
				if cl == fmt.Sprintf("%s(%s)", viperStructInvFn(p.Type.Name), outName) {
					g.markVprLine(buf, "fn", fn.Span, "exit_rule", "", nil)
				}
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
		}
	}

	// User `ensures` / `preserves` postconditions.
	for _, ct := range fn.Contracts {
		switch ct.Kind {
		case "ensures", "preserves":
			g.inSpec = true
			g.inEnsures = true
			exprStr := clause(ct.Expr, false)
			g.inSpec = false
			g.inEnsures = false
			g.markVprLine(buf, "fn", ct.Span, ct.Kind, "", ct.Expr)
			fmt.Fprintf(buf, "  ensures %s\n", exprStr)
		}
	}

	if bodiless {
		buf.WriteString("\n")
	}
	return mutParams, retSpecs
}

func (g *vipergen) emitImportedFnStub(buf *bytes.Buffer, fn *FnDecl) {
	g.emitFnSignature(buf, fn, true)
	g.curFn = nil
}

func (g *vipergen) emitFn(buf *bytes.Buffer, fn *FnDecl) {
	prevGhost := g.inGhost
	g.inGhost = fn.Ghost
	g.persistentUnfolded = map[string]bool{}
	defer func() { g.inGhost = prevGhost }()
	mutParams, retSpecs := g.emitFnSignature(buf, fn, false)
	buf.WriteString("{\n")
	g.refOrigins = nil
	originsAt := buf.Len()
	buf.WriteString("  // heap objects returned by calls\n")

	// Initialize default return values so partial/void paths are always well-typed in Viper.
	if len(fn.RetTypes) > 1 {
		for i, rt := range fn.RetTypes {
			fmt.Fprintf(buf, "  res%d := %s\n", i, g.viperDefaultVal(rt))
		}
	} else if len(retSpecs) == 1 && fn.RetType.Name != "" && fn.RetType.Name != "void" {
		fmt.Fprintf(buf, "  res0 := %s\n", g.viperDefaultVal(fn.RetType))
	}

	// Null-safe persistent Ref[T] predicates: fold `RefInv_T(null)` once so `nil` literals
	// and default return values hold duplicable wildcard permission everywhere in the method.
	if len(g.persistentRefStructs) > 0 {
		var pnames []string
		for nm := range g.persistentRefStructs {
			if sd, ok := g.structs[nm]; ok && g.refUsesPredicate(sd) {
				pnames = append(pnames, nm)
			}
		}
		sort.Strings(pnames)
		for _, nm := range pnames {
			fmt.Fprintf(buf, "  fold %s(null)\n", viperRefInvName(nm))
		}
	}

	// Declare mutable working locals for all `mut` value parameters.
	for _, p := range mutParams {
		vt := g.viperType(p.Type)
		localV := g.allocUniqueVName(viperVarIdent(p.Name))
		g.varToAion[localV] = p.Name
		g.scopes[0][p.Name] = viperVarEntry{
			aionName: p.Name,
			vName:    localV,
			ty:       p.Type,
		}
		fmt.Fprintf(buf, "  var %s: %s\n", localV, vt)
		fmt.Fprintf(buf, "  %s := %s\n", localV, g.mutParamIn[p.Name])
	}

	// Phase 12A: Auto-unfold RefInv_<T> predicates on entry for Ref[T] parameters whose fields
	// are directly accessed in fn.Body (unless explicitly managed via `unfold(p)` or passed whole to callees),
	// and auto-fold them back right before method exit.
	type autoUnfoldedRef struct {
		aionName string
		vName    string
		predName string
		perm     string
	}
	var autoUnfolded []autoUnfoldedRef
	g.refUnfoldedInScope = map[string]bool{}
	for _, p := range fn.Params {
		if p.Type.Name != "Ref" {
			continue
		}
		sd, ok := g.structs[p.Type.DType]
		if !ok || !g.refUsesPredicate(sd) || g.persistentRefStructs[sd.Name] {
			continue
		}
		if stmtsCallUnfoldOn(fn.Body, p.Name) || g.stmtsPassRefToCall(fn.Body, p.Name) || !stmtsAccessRefField(fn.Body, p.Name) {
			continue
		}
		vn := g.paramSpecInName(p.Name)
		perm := "1/2"
		if p.Mode == ModeMut {
			perm = "write"
		}
		predName := viperRefInvName(sd.Name)
		if perm == "write" {
			fmt.Fprintf(buf, "  if (%s != null) { unfold %s(%s) }\n", vn, predName, vn)
		} else {
			fmt.Fprintf(buf, "  if (%s != null) { unfold acc(%s(%s), %s) }\n", vn, predName, vn, perm)
		}
		g.refUnfoldedInScope[p.Name] = true
		autoUnfolded = append(autoUnfolded, autoUnfoldedRef{aionName: p.Name, vName: vn, predName: predName, perm: perm})
	}

	// Pre-declare armed flags for all defer statements so conditional `if cond { defer ... }`
	// executes at return/exit iff control flow actually reached the defer site.
	var deferNodes []*DeferStmt
	collectDeferNodes(fn.Body, &deferNodes)
	for i, dn := range deferNodes {
		av := fmt.Sprintf("__defer_armed_%d", i+1)
		g.deferByNode[dn] = av
		g.defers = append(g.defers, viperDeferEntry{node: dn, stmt: dn.Stmt, armedVar: av})
		fmt.Fprintf(buf, "  var %s: Bool\n", av)
		fmt.Fprintf(buf, "  %s := false\n", av)
	}

	// Enforce mandatory termination for recursive ghost functions and lemmas so non-terminating
	// ghost recursion cannot prove `false` (ex falso quodlibet).
	if (fn.Ghost || fn.IsLemma) && g.recursiveFns[fn.Name] {
		decExpr := fnFirstDecreases(fn)
		if decExpr == nil {
			g.markVprLine(buf, "fn", fn.Span, "decreases", "", fn)
			fmt.Fprintf(buf, "  assert false // recursive ghost function/lemma %q requires explicit decreases clause\n", fn.Name)
		} else {
			g.inSpec = true
			decStr := g.specExpr(decExpr)
			g.inSpec = false
			dv := g.freshTmp("fndec")
			g.curFnDecVar = dv
			g.curFnDecExpr = decExpr
			fmt.Fprintf(buf, "  var %s: Int\n", dv)
			fmt.Fprintf(buf, "  %s := %s\n", dv, decStr)
			g.markVprLine(buf, "fn", fn.Span, "decreases", "", decExpr)
			fmt.Fprintf(buf, "  assert %s >= 0 // termination_measure\n", dv)
		}
	}

	g.emitBlock(buf, fn.Body, "  ")

	// Emit normal fall-through defers + final return label + auto-fold RefInv + mut parameter writeback.
	if len(g.defers) > 0 {
		g.emitPendingDefers(buf, "  ")
	}
	if g.usedRetEnd {
		buf.WriteString("  label __ret_end\n")
	}
	for _, au := range autoUnfolded {
		if au.perm == "write" {
			fmt.Fprintf(buf, "  if (%s != null) { fold %s(%s) }\n", au.vName, au.predName, au.vName)
		} else {
			fmt.Fprintf(buf, "  if (%s != null) { fold acc(%s(%s), %s) }\n", au.vName, au.predName, au.vName, au.perm)
		}
	}
	g.refUnfoldedInScope = nil
	for _, p := range mutParams {
		localV := g.scopes[0][p.Name].vName
		fmt.Fprintf(buf, "  %s := %s\n", g.mutParamOut[p.Name], localV)
	}
	// Verify that runtime-checked postconditions do not trap on integer overflow / div0 when
	// CheckOverflow is enabled (so --viper-opt never elides an overflowing runtime `ensures`!).
	if g.opts.CheckOverflow && !fn.Ghost && !fn.IsLemma {
		g.emitPostcondRuntimeSafetyChecks(buf, fn)
	}
	if g.curFnUnsupportedSp {
		if n := len(g.skippedFns); n == 0 || g.skippedFns[n-1].Func != fn.Name {
			g.refuse(fn.Span, "a contract or invariant has no translation")
		}
		g.markVprLine(buf, "fn", fn.Span, "ensures", "", fn)
		fmt.Fprintf(buf, "  assert false // unsupported specification expression in %q\n", fn.Name)
	}
	buf.WriteString("}\n\n")
	g.declareRefOrigins(buf, originsAt)
	g.curFn, g.fnRules = nil, nil
}

// declareRefOrigins fills in the line reserved at the top of the method, keeping the line count.
func (g *vipergen) declareRefOrigins(buf *bytes.Buffer, at int) {
	rest := append([]byte(nil), buf.Bytes()[at:]...)
	nl := bytes.IndexByte(rest, '\n')
	var decl strings.Builder
	for _, o := range g.refOrigins {
		fmt.Fprintf(&decl, "  var %s: Ref; %s := null;", o.vName, o.vName)
	}
	buf.Truncate(at)
	buf.WriteString(decl.String())
	buf.Write(rest[nl:])
}

// emitSpecRuntimeSafety emits Viper clauses (`assert`, `invariant`, or `requires`)
// proving that evaluating a runtime-checked contract/invariant expression cannot trap
// on integer overflow, unsigned unary negation, div/mod by zero, out-of-range shift,
// or slice/string out-of-bounds indexing.
func (g *vipergen) emitSpecRuntimeSafety(buf *bytes.Buffer, expr Expr, keyword, kind, ind string, inEnsures bool) {
	savedInSpec := g.inSpec
	savedInEns := g.inEnsures
	savedInOld := g.inOld
	savedQuant := g.quantSubst
	g.inSpec = true
	g.inEnsures = inEnsures
	defer func() {
		g.inSpec = savedInSpec
		g.inEnsures = savedInEns
		g.inOld = savedInOld
		g.quantSubst = savedQuant
	}()
	specInCtx := func(e Expr) string {
		if g.inOld {
			return g.specExpr(&CallExpr{Callee: "old", Args: []CallArg{{Expr: e}}, Span: e.exprSpan()})
		}
		return g.specExpr(e)
	}
	resolveIntTy := func(x *BinaryExpr) string {
		if g.meaning != nil && g.meaning.Arith != nil {
			if am := g.meaning.Arith[x]; am != nil && isViperIntType(am.IntType) {
				return am.IntType
			}
		}
		lty := g.inferSpecExprType(x.Left)
		rty := g.inferSpecExprType(x.Right)
		// If one side is an untyped integer literal (inferred as i64) and the other is a
		// narrow/unsigned typed expression, follow the typed operand (matching C/meaning).
		_, lLit := x.Left.(*IntLitExpr)
		_, rLit := x.Right.(*IntLitExpr)
		if lLit && !rLit && isViperIntType(rty.Name) {
			return rty.Name
		}
		if rLit && !lLit && isViperIntType(lty.Name) {
			return lty.Name
		}
		if isViperIntType(lty.Name) {
			return lty.Name
		}
		if isViperIntType(rty.Name) {
			return rty.Name
		}
		return "i64"
	}

	type guardedCheck struct {
		cond string
		span Span
		ty   string
		node any
		note string
	}
	var checks []guardedCheck
	var guards []string
	emitCheck := func(sp Span, ty string, node any, cond, note string) {
		full := cond
		for i := len(guards) - 1; i >= 0; i-- {
			full = fmt.Sprintf("((%s) ==> (%s))", guards[i], full)
		}
		checks = append(checks, guardedCheck{cond: full, span: sp, ty: ty, node: node, note: note})
	}

	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IdentExpr:
			if entry, ok := g.lookupVarEntry(x.Name); ok && entry.okVar != "" {
				emitCheck(x.Span, "", x, entry.okVar, kind+"_uninit_enum")
			}
		case *UnaryExpr:
			walk(x.X)
			if x.Op == "-" {
				ty := g.inferSpecExprType(x.X)
				if g.meaning != nil && g.meaning.Arith != nil {
					if am := g.meaning.Arith[x]; am != nil && isViperIntType(am.IntType) {
						ty.Name = am.IntType
					}
				}
				v := specInCtx(x.X)
				if isViperSignedInt(ty.Name) {
					emitCheck(x.Span, ty.Name, x, fmt.Sprintf("(%s) != %s", v, viperIntMinLit(ty.Name)), kind+"_unary_neg_overflow")
				} else if isViperIntType(ty.Name) {
					// Unsigned unary negation traps on every non-zero value in Aion (SPEC §3.1).
					emitCheck(x.Span, ty.Name, x, fmt.Sprintf("(%s) == 0", v), kind+"_unary_neg_unsigned")
				}
			}
		case *BinaryExpr:
			if x.Op == "&&" || x.Op == "||" || x.Op == "==>" {
				walk(x.Left)
				lStr := specInCtx(x.Left)
				guard := lStr
				if x.Op == "||" {
					guard = fmt.Sprintf("!(%s)", lStr)
				}
				guards = append(guards, guard)
				walk(x.Right)
				guards = guards[:len(guards)-1]
				return
			}
			walk(x.Left)
			walk(x.Right)
			if x.Op == "+" || x.Op == "-" || x.Op == "*" || x.Op == "/" || x.Op == "%" {
				lty := g.inferSpecExprType(x.Left)
				rty := g.inferSpecExprType(x.Right)
				if x.Op == "+" && (lty.Name == "str" || rty.Name == "str") {
					return
				}
				if isViperFloatType(lty.Name) || isViperFloatType(rty.Name) {
					return
				}
				intTy := resolveIntTy(x)
				lv := specInCtx(x.Left)
				rv := specInCtx(x.Right)
				switch x.Op {
				case "+", "-", "*":
					if wp := viperIntWidthPred(intTy); wp != "" {
						emitCheck(x.Span, intTy, x, fmt.Sprintf("%s((%s) %s (%s))", wp, lv, x.Op, rv), kind+"_overflow")
					}
				case "/":
					emitCheck(x.Span, intTy, x, fmt.Sprintf("(%s) != 0", rv), kind+"_div0")
					if isViperSignedInt(intTy) {
						emitCheck(x.Span, intTy, x, fmt.Sprintf("!((%s) == %s && (%s) == -1)", lv, viperIntMinLit(intTy), rv), kind+"_div_overflow")
					}
				case "%":
					emitCheck(x.Span, intTy, x, fmt.Sprintf("(%s) != 0", rv), kind+"_div0")
				}
			} else if x.Op == "<<" || x.Op == ">>" {
				intTy := resolveIntTy(x)
				bits := viperIntBitWidth(intTy)
				if bits <= 0 {
					bits = 64
				}
				rv := specInCtx(x.Right)
				emitCheck(x.Span, intTy, x, fmt.Sprintf("(%s) >= 0 && (%s) < %d", rv, rv, bits), kind+"_shift_range")
			}
		case *CallExpr:
			if x.Callee == "old" {
				if len(x.Args) == 1 {
					prevOld := g.inOld
					g.inOld = true
					walk(x.Args[0].Expr)
					g.inOld = prevOld
				}
				return
			}
			for _, a := range x.Args {
				walk(a.Expr)
			}
			if x.Callee == "str_byte" && len(x.Args) == 2 {
				sv := specInCtx(x.Args[0].Expr)
				iv := specInCtx(x.Args[1].Expr)
				emitCheck(x.Span, "str", x, fmt.Sprintf("0 <= (%s) && (%s) < |%s|", iv, iv, sv), kind+"_str_bounds")
			}
			if x.Callee == "map_get" && len(x.Args) == 2 {
				mty, ok := g.exprType(x.Args[0].Expr)
				if !ok {
					mty = g.inferSpecExprType(x.Args[0].Expr)
				}
				if mty.Name == "Map" {
					_, vty := g.mapKeyValTypeRefs(mty)
					if !g.typeHasZero(vty) {
						mv := specInCtx(x.Args[0].Expr)
						kv := specInCtx(x.Args[1].Expr)
						emitCheck(x.Span, "", x, fmt.Sprintf("(%s in domain(%s))", kv, mv), kind+"_map_get")
					}
				}
			}
		case *FieldExpr:
			walk(x.X)
		case *IndexExpr:
			base := x.BaseExpr
			if base == nil && x.Base != "" {
				base = &IdentExpr{Name: x.Base, Span: x.Span}
			}
			walk(base)
			walk(x.Index)
			if len(x.Rest) == 0 && base != nil {
				bv := specInCtx(base)
				iv := specInCtx(x.Index)
				emitCheck(x.Span, "", x, fmt.Sprintf("0 <= (%s) && (%s) < |%s|", iv, iv, bv), kind+"_index_bounds")
			}
		}
	}

	walk(expr)
	for _, c := range checks {
		g.markVprLine(buf, "fn", c.span, kind, c.ty, c.node)
		fmt.Fprintf(buf, "%s%s %s // %s\n", ind, keyword, c.cond, c.note)
	}
}

// emitPostcondRuntimeSafetyChecks asserts that every runtime-checked `ensures` clause's
// operations cannot trap at runtime, so `--viper-opt` eliding `CheckEnsures` or `nopanic`
// can never silence a runtime trap.
func (g *vipergen) emitPostcondRuntimeSafetyChecks(buf *bytes.Buffer, fn *FnDecl) {
	gVars := collectFnGhostVars(fn)
	for _, ct := range fn.Contracts {
		if ct.Kind != "ensures" && ct.Kind != "preserves" {
			continue
		}
		if isSpecOnlyExpr(ct.Expr) || exprHasGhostRef(ct.Expr, g.funcs, gVars) {
			continue
		}
		g.emitSpecRuntimeSafety(buf, ct.Expr, "assert", "ensures", "  ", true)
	}
}

func (g *vipergen) valueTypeBoundsClauses(t TypeRef, expr string) []string {
	return g.valueTypeBoundsClausesSeen(t, expr, map[string]bool{})
}

func (g *vipergen) valueTypeBoundsClausesSeen(t TypeRef, expr string, seen map[string]bool) []string {
	var out []string
	if wp := viperIntWidthPred(t.Name); wp != "" {
		out = append(out, fmt.Sprintf("%s(%s)", wp, expr))
		return out
	}
	if t.Name == "str" {
		out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> inU8(%s[__ti]))", expr, expr, expr))
		return out
	}
	if t.Name == "Slice" {
		if wp := viperIntWidthPred(t.DType); wp != "" {
			out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> %s(%s[__ti]))", expr, expr, wp, expr))
		} else if t.DType == "str" {
			out = append(out, fmt.Sprintf("(forall __ti: Int, __tj: Int :: { %s[__ti][__tj] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s[__ti]| ==> inU8(%s[__ti][__tj]))", expr, expr, expr, expr))
		} else if t.DType == "Slice:str" {
			out = append(out, fmt.Sprintf("(forall __ti: Int, __tj: Int, __tk: Int :: { %s[__ti][__tj][__tk] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s[__ti]| && 0 <= __tk && __tk < |%s[__ti][__tj]| ==> inU8(%s[__ti][__tj][__tk]))", expr, expr, expr, expr, expr))
		} else if elemSD, ok := g.structs[t.DType]; ok {
			for _, fld := range elemSD.Fields {
				fe := fmt.Sprintf("%s[__ti].%s", expr, viperADTField(elemSD.Name, fld.Name))
				if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
					out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s } 0 <= __ti && __ti < |%s| ==> %s(%s))", fe, expr, wp, fe))
				} else if fld.Type.Name == "str" {
					out = append(out, fmt.Sprintf("(forall __ti: Int, __tj: Int :: { %s[__tj] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s| ==> inU8(%s[__tj]))", fe, expr, fe, fe))
				} else if fld.Type.Name == "Slice" {
					if wp := viperIntWidthPred(fld.Type.DType); wp != "" {
						out = append(out, fmt.Sprintf("(forall __ti: Int, __tj: Int :: { %s[__tj] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s| ==> %s(%s[__tj]))", fe, expr, fe, wp, fe))
					} else if fld.Type.DType == "str" {
						out = append(out, fmt.Sprintf("(forall __ti: Int, __tj: Int, __tk: Int :: { %s[__tj][__tk] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s| && 0 <= __tk && __tk < |%s[__tj]| ==> inU8(%s[__tj][__tk]))", fe, expr, fe, fe, fe))
					}
				}
			}
		} else if elemED, ok := g.enums[t.DType]; ok {
			for _, v := range elemED.Variants {
				if !v.HasType {
					continue
				}
				ctor := viperEnumCtor(elemED.Name, v.Name)
				pe := fmt.Sprintf("%s[__ti].%s", expr, viperEnumPayload(elemED.Name, v.Name))
				if wp := viperIntWidthPred(v.Type.Name); wp != "" {
					out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| && %s[__ti].is%s ==> %s(%s))", expr, expr, expr, ctor, wp, pe))
				} else if v.Type.Name == "str" {
					out = append(out, fmt.Sprintf("(forall __ti: Int, __tj: Int :: { %s[__tj] } 0 <= __ti && __ti < |%s| && %s[__ti].is%s && 0 <= __tj && __tj < |%s| ==> inU8(%s[__tj]))", pe, expr, expr, ctor, pe, pe))
				}
			}
		}
		return out
	}
	if t.Name == "Map" {
		kTy, vTy := g.mapKeyValTypeRefs(t)
		vk := g.viperType(kTy)
		if wp := viperIntWidthPred(vTy.Name); wp != "" {
			out = append(out, fmt.Sprintf("(forall __mk: %s :: { %s[__mk] } (__mk in domain(%s)) ==> %s(%s[__mk]))", vk, expr, expr, wp, expr))
		} else if vTy.Name == "str" {
			out = append(out, fmt.Sprintf("(forall __mk: %s, __tj: Int :: { %s[__mk][__tj] } (__mk in domain(%s)) && 0 <= __tj && __tj < |%s[__mk]| ==> inU8(%s[__mk][__tj]))", vk, expr, expr, expr, expr))
		} else if elemED, ok := g.enums[vTy.Name]; ok {
			for _, v := range elemED.Variants {
				if !v.HasType {
					continue
				}
				ctor := viperEnumCtor(elemED.Name, v.Name)
				pe := fmt.Sprintf("%s[__mk].%s", expr, viperEnumPayload(elemED.Name, v.Name))
				if wp := viperIntWidthPred(v.Type.Name); wp != "" {
					out = append(out, fmt.Sprintf("(forall __mk: %s :: { %s[__mk] } (__mk in domain(%s)) && %s[__mk].is%s ==> %s(%s))", vk, expr, expr, expr, ctor, wp, pe))
				} else if v.Type.Name == "str" {
					out = append(out, fmt.Sprintf("(forall __mk: %s, __tj: Int :: { %s[__tj] } (__mk in domain(%s)) && %s[__mk].is%s && 0 <= __tj && __tj < |%s| ==> inU8(%s[__tj]))", vk, pe, expr, expr, ctor, pe, pe))
				}
			}
		} else if elemSD, ok := g.structs[vTy.Name]; ok {
			for _, fld := range elemSD.Fields {
				fe := fmt.Sprintf("%s[__mk].%s", expr, viperADTField(elemSD.Name, fld.Name))
				if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
					out = append(out, fmt.Sprintf("(forall __mk: %s :: { %s } (__mk in domain(%s)) ==> %s(%s))", vk, fe, expr, wp, fe))
				}
			}
			if len(elemSD.Invariants) > 0 {
				out = append(out, fmt.Sprintf("(forall __mk: %s :: { %s[__mk] } (__mk in domain(%s)) ==> %s(%s[__mk]))", vk, expr, expr, viperStructInvFn(elemSD.Name), expr))
			}
		}
		return out
	}
	if sd, ok := g.structs[t.Name]; ok {
		if seen["S:"+sd.Name] {
			return out
		}
		seen["S:"+sd.Name] = true
		defer delete(seen, "S:"+sd.Name)
		for _, fld := range sd.Fields {
			fe := fmt.Sprintf("%s.%s", expr, viperADTField(sd.Name, fld.Name))
			if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
				out = append(out, fmt.Sprintf("%s(%s)", wp, fe))
			} else if fld.Type.Name == "str" {
				out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> inU8(%s[__ti]))", fe, fe, fe))
			} else if fld.Type.Name == "Slice" || fld.Type.Name == "Map" {
				out = append(out, g.valueTypeBoundsClausesSeen(fld.Type, fe, seen)...)
			} else if _, isSub := g.structs[fld.Type.Name]; isSub {
				out = append(out, g.valueTypeBoundsClausesSeen(fld.Type, fe, seen)...)
			} else if _, isEnum := g.enums[fld.Type.Name]; isEnum {
				out = append(out, g.valueTypeBoundsClausesSeen(fld.Type, fe, seen)...)
			}
		}
		if len(sd.Invariants) > 0 {
			out = append(out, fmt.Sprintf("%s(%s)", viperStructInvFn(sd.Name), expr))
		}
		return out
	}
	if ed, ok := g.enums[t.Name]; ok {
		if seen["E:"+ed.Name] {
			return out
		}
		seen["E:"+ed.Name] = true
		defer delete(seen, "E:"+ed.Name)
		for _, v := range ed.Variants {
			if !v.HasType {
				continue
			}
			ctor := viperEnumCtor(ed.Name, v.Name)
			pe := fmt.Sprintf("%s.%s", expr, viperEnumPayload(ed.Name, v.Name))
			for _, sub := range g.valueTypeBoundsClausesSeen(v.Type, pe, seen) {
				out = append(out, fmt.Sprintf("(%s.is%s ==> %s)", expr, ctor, sub))
			}
		}
	}
	return out
}

// fnParamNeedsLenBound reports whether `fn` may compute `len(pName)` or pass `pName`
// to a callee/builtin that may need `inI64(|pName|)`. Functions that only store `pName`
// in a struct or only `push` onto a slice without calling `len(pName)` (e.g., `errors.Err`,
// `utf8.AppendRune`) do not require `inI64(|pName|)`.
func fnParamNeedsLenBound(fn *FnDecl, pName string) bool {
	return fnParamNeedsLenBoundVisited(fn, pName, map[string]bool{})
}

func fnParamNeedsLenBoundVisited(fn *FnDecl, pName string, seen map[string]bool) bool {
	if fn == nil {
		return true
	}
	if fn.Imported && len(fn.Body) == 0 {
		return true
	}
	if seen[pName] {
		return false
	}
	seen[pName] = true
	needs := false
	walkCalls(fn.Body, func(c *CallExpr) {
		if needs {
			return
		}
		if c.Callee == "push" && len(c.Args) == 2 {
			// `push(mut p, val)` does NOT need `inI64(|p|)`; only check `val`.
			if exprMentionsIdent(c.Args[1].Expr, pName) {
				needs = true
			}
			return
		}
		// Pure sequence/hash builtins operate on arbitrary Seq[Int] without checking `inI64(|arg|)`.
		if c.Callee == "sha256_hex" || c.Callee == "str_eq" || c.Callee == "str_cmp" || c.Callee == "str_concat" {
			return
		}
		for _, a := range c.Args {
			if exprMentionsIdent(a.Expr, pName) {
				needs = true
				return
			}
		}
	})
	if !needs {
		var checkAlias func(ss []Stmt)
		checkAlias = func(ss []Stmt) {
			for _, st := range ss {
				if needs {
					return
				}
				switch s := st.(type) {
				case *VarDeclStmt:
					if id, ok := s.Init.(*IdentExpr); ok && id.Name == pName && fnParamNeedsLenBoundVisited(fn, s.Name, seen) {
						needs = true
					}
				case *AssignStmt:
					if id, ok := s.Value.(*IdentExpr); ok && id.Name == pName && fnParamNeedsLenBoundVisited(fn, s.Name, seen) {
						needs = true
					}
				case *IfStmt:
					checkAlias(s.Then)
					checkAlias(s.Else)
				case *WhileStmt:
					checkAlias(s.Body)
				case *SwitchStmt:
					for _, c := range s.Cases {
						checkAlias(c.Body)
					}
				case *MatchStmt:
					for _, a := range s.Arms {
						checkAlias(a.Body)
					}
				case *RegionStmt:
					checkAlias(s.Body)
				case *WithStmt:
					checkAlias(s.Body)
				}
			}
		}
		checkAlias(fn.Body)
	}
	var contractNeedsLen func(Expr) bool
	contractNeedsLen = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *CallExpr:
			if (x.Callee == "len" || x.Callee == "cap") && len(x.Args) == 1 && exprMentionsIdent(x.Args[0].Expr, pName) {
				return true
			}
			for _, a := range x.Args {
				if contractNeedsLen(a.Expr) {
					return true
				}
			}
		case *UnaryExpr:
			return contractNeedsLen(x.X)
		case *BinaryExpr:
			return contractNeedsLen(x.Left) || contractNeedsLen(x.Right)
		case *FieldExpr:
			return contractNeedsLen(x.X)
		case *IndexExpr:
			return contractNeedsLen(x.BaseExpr) || contractNeedsLen(x.Index)
		case *QuantExpr:
			return contractNeedsLen(x.Collection) || contractNeedsLen(x.Where) || contractNeedsLen(x.Body)
		}
		return false
	}
	for _, ct := range fn.Contracts {
		if contractNeedsLen(ct.Expr) {
			return true
		}
	}
	return needs
}

// fnSliceElemNeedsLenBound reports whether `fn` indexes `pName[...]` and passes
// that element (directly or via a local variable alias) to `len`/calls requiring `inI64(|elem|)`.
func fnSliceElemNeedsLenBound(fn *FnDecl, pName string) bool {
	if fn == nil || (fn.Imported && len(fn.Body) == 0) {
		return false
	}
	isIdxOfParam := func(e Expr) bool {
		ix, ok := e.(*IndexExpr)
		if !ok {
			return false
		}
		if id, ok := ix.BaseExpr.(*IdentExpr); ok && id.Name == pName {
			return true
		}
		return ix.Base == pName
	}
	var exprHasIdxOfParam func(e Expr) bool
	exprHasIdxOfParam = func(e Expr) bool {
		if e == nil {
			return false
		}
		if isIdxOfParam(e) {
			return true
		}
		switch ex := e.(type) {
		case *UnaryExpr:
			return exprHasIdxOfParam(ex.X)
		case *BinaryExpr:
			return exprHasIdxOfParam(ex.Left) || exprHasIdxOfParam(ex.Right)
		case *CallExpr:
			for _, a := range ex.Args {
				if exprHasIdxOfParam(a.Expr) {
					return true
				}
			}
		case *IndexExpr:
			return exprHasIdxOfParam(ex.BaseExpr) || exprHasIdxOfParam(ex.Index)
		case *SliceExpr:
			return exprHasIdxOfParam(ex.Lo) || exprHasIdxOfParam(ex.Hi)
		}
		return false
	}
	needs := false
	walkCalls(fn.Body, func(c *CallExpr) {
		if needs {
			return
		}
		if c.Callee == "push" || c.Callee == "str_cmp" {
			return
		}
		for _, a := range c.Args {
			if exprHasIdxOfParam(a.Expr) {
				needs = true
				return
			}
		}
	})
	if !needs {
		var checkStmts func(ss []Stmt)
		checkStmts = func(ss []Stmt) {
			for _, st := range ss {
				if needs {
					return
				}
				switch s := st.(type) {
				case *VarDeclStmt:
					if isIdxOfParam(s.Init) && fnParamNeedsLenBound(fn, s.Name) {
						needs = true
					}
				case *AssignStmt:
					if isIdxOfParam(s.Value) && fnParamNeedsLenBound(fn, s.Name) {
						needs = true
					}
				case *IfStmt:
					checkStmts(s.Then)
					checkStmts(s.Else)
				case *WhileStmt:
					checkStmts(s.Body)
				case *SwitchStmt:
					for _, c := range s.Cases {
						checkStmts(c.Body)
					}
				case *MatchStmt:
					for _, a := range s.Arms {
						checkStmts(a.Body)
					}
				case *RegionStmt:
					checkStmts(s.Body)
				case *WithStmt:
					checkStmts(s.Body)
				}
			}
		}
		checkStmts(fn.Body)
	}
	return needs
}

// fnStructFieldNeedsLenBound reports whether `fn` accesses `pName.fldName` in a way that
// may require `inI64(|pName.fldName|)` (ignoring pure capability method args and pure push aliases).
func fnStructFieldNeedsLenBound(fn *FnDecl, pName, fldName string) bool {
	if fn == nil || (fn.Imported && len(fn.Body) == 0) {
		return true
	}
	paramTypes := make(map[string]string, len(fn.Params))
	for _, p := range fn.Params {
		paramTypes[p.Name] = p.Type.Name
	}
	isTargetField := func(e Expr) bool {
		fe, ok := e.(*FieldExpr)
		if !ok {
			return false
		}
		id, ok := fe.X.(*IdentExpr)
		return ok && id.Name == pName && fe.Field == fldName
	}
	var checkExpr func(e Expr) bool
	var checkStmts func(ss []Stmt) bool
	checkExpr = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch ex := e.(type) {
		case *FieldExpr:
			if isTargetField(ex) {
				return true
			}
			return checkExpr(ex.X)
		case *UnaryExpr:
			return checkExpr(ex.X)
		case *BinaryExpr:
			return checkExpr(ex.Left) || checkExpr(ex.Right)
		case *IndexExpr:
			return checkExpr(ex.BaseExpr) || checkExpr(ex.Index)
		case *SliceExpr:
			return checkExpr(ex.Lo) || checkExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				if checkExpr(f.Value) {
					return true
				}
			}
		case *CallExpr:
			if recv, meth, ok := strings.Cut(ex.Callee, "."); ok {
				if capTy, okP := paramTypes[recv]; okP {
					if _, okCap := capMethodLookup(capTy, meth, Span{}); okCap {
						return false
					}
				}
			}
			if ex.Callee == "push" && len(ex.Args) == 2 {
				return checkExpr(ex.Args[1].Expr)
			}
			for _, a := range ex.Args {
				if id, ok := a.Expr.(*IdentExpr); ok && id.Name == pName {
					return true
				}
				if checkExpr(a.Expr) {
					return true
				}
			}
		case *FnLitExpr:
			return checkStmts(ex.Body)
		}
		return false
	}
	checkStmts = func(ss []Stmt) bool {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				if isTargetField(s.Init) {
					if fnParamNeedsLenBound(fn, s.Name) {
						return true
					}
					continue
				}
				if checkExpr(s.Init) {
					return true
				}
			case *MultiVarDeclStmt:
				if checkExpr(s.Init) {
					return true
				}
			case *AssignStmt:
				if checkExpr(s.Value) {
					return true
				}
			case *MultiAssignStmt:
				if checkExpr(s.Init) {
					return true
				}
			case *FieldAssignStmt:
				if checkExpr(s.Value) {
					return true
				}
			case *IndexAssignStmt:
				if checkExpr(s.Index) || checkExpr(s.Value) {
					return true
				}
			case *ExprStmt:
				if checkExpr(s.Expr) {
					return true
				}
			case *ReturnStmt:
				if checkExpr(s.Value) {
					return true
				}
				for _, v := range s.Values {
					if checkExpr(v) {
						return true
					}
				}
			case *IfStmt:
				if checkExpr(s.Cond) || checkStmts(s.Then) || checkStmts(s.Else) {
					return true
				}
			case *WhileStmt:
				if checkExpr(s.Cond) || checkStmts(s.Body) {
					return true
				}
			case *SwitchStmt:
				if checkExpr(s.Expr) {
					return true
				}
				for _, c := range s.Cases {
					if checkStmts(c.Body) {
						return true
					}
				}
			case *MatchStmt:
				if checkExpr(s.Expr) {
					return true
				}
				for _, a := range s.Arms {
					if checkStmts(a.Body) {
						return true
					}
				}
			case *RegionStmt:
				if checkStmts(s.Body) {
					return true
				}
			case *WithStmt:
				if checkExpr(s.Target) || checkStmts(s.Body) {
					return true
				}
			case *DeferStmt:
				if checkStmts([]Stmt{s.Stmt}) {
					return true
				}
			}
		}
		return false
	}
	for _, ct := range fn.Contracts {
		if checkExpr(ct.Expr) {
			return true
		}
	}
	return checkStmts(fn.Body)
}

func exprMentionsIdent(e Expr, name string) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *IdentExpr:
		return ex.Name == name
	case *UnaryExpr:
		return exprMentionsIdent(ex.X, name)
	case *BinaryExpr:
		return exprMentionsIdent(ex.Left, name) || exprMentionsIdent(ex.Right, name)
	case *FieldExpr:
		return exprMentionsIdent(ex.X, name)
	case *IndexExpr:
		return exprMentionsIdent(ex.BaseExpr, name) || exprMentionsIdent(ex.Index, name)
	case *SliceExpr:
		return exprMentionsIdent(ex.Lo, name) || exprMentionsIdent(ex.Hi, name)
	case *StructLitExpr:
		for _, f := range ex.Fields {
			if exprMentionsIdent(f.Value, name) {
				return true
			}
		}
	case *CallExpr:
		for _, a := range ex.Args {
			if exprMentionsIdent(a.Expr, name) {
				return true
			}
		}
	}
	return false
}

func (g *vipergen) emitBlock(buf *bytes.Buffer, stmts []Stmt, ind string) {
	for _, st := range stmts {
		g.emitStmt(buf, st, ind)
	}
}

// emitPendingDefers runs the defers that may be armed at an exit. One written further down never is
// (no `defer` stands in a loop), and its variables do not exist yet.
func (g *vipergen) emitPendingDefers(buf *bytes.Buffer, ind string) {
	if len(g.defers) == 0 {
		return
	}
	saved := append([]viperDeferEntry(nil), g.defers...)
	g.defers = nil
	for i := len(saved) - 1; i >= 0; i-- {
		d := saved[i]
		if !g.deferSeen[d.node] {
			continue
		}
		fmt.Fprintf(buf, "%sif (%s) {\n", ind, d.armedVar)
		g.emitStmt(buf, d.stmt, ind+"  ")
		fmt.Fprintf(buf, "%s}\n", ind)
	}
	g.defers = saved
}

func cloneFnLitBindings(m map[string]*FnLitExpr) map[string]*FnLitExpr {
	cp := make(map[string]*FnLitExpr, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

func cloneFnLitCaptures(m map[string]map[string]string) map[string]map[string]string {
	cp := make(map[string]map[string]string, len(m))
	for k, sub := range m {
		s := make(map[string]string, len(sub))
		for ck, cv := range sub {
			s[ck] = cv
		}
		cp[k] = s
	}
	return cp
}

func (g *vipergen) snapshotClosureByValCaptures(buf *bytes.Buffer, ind, varName string, fl *FnLitExpr) {
	if fl == nil {
		delete(g.fnLitCaptures, varName)
		return
	}
	snaps := map[string]string{}
	for _, ci := range fl.Captures {
		if ci.ByRef {
			continue
		}
		if entry, ok := g.lookupVarEntry(ci.Name); ok {
			vt := g.viperType(entry.ty)
			if vt == "" {
				vt = "Int"
			}
			sv := g.freshTmp("cap")
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, sv, vt)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, sv, entry.vName)
			snaps[ci.Name] = sv
		}
	}
	g.fnLitCaptures[varName] = snaps
}

func (g *vipergen) havocByRefCapturedVars(buf *bytes.Buffer, ind string) {
	if len(g.byRefCaptured) == 0 {
		return
	}
	names := make([]string, 0, len(g.byRefCaptured))
	for nm := range g.byRefCaptured {
		names = append(names, nm)
	}
	sort.Strings(names)
	for _, nm := range names {
		entry, ok := g.lookupVarEntry(nm)
		if !ok {
			continue
		}
		if entry.isRef && g.curFn != nil && !g.closureReassigns(nm) {
			continue // only the object's fields change, see forgetAfterIndirect
		}
		vt := g.viperType(entry.ty)
		if vt == "" {
			vt = "Int"
		}
		sname := "__aion_havoc_" + viperTypeTag(vt)
		var enss []string
		if !entry.isGhost && !g.inGhost {
			enss = g.sharedClauses(nm, entry.ty, "_r")
		}
		g.ensureStub(viperStubDecl{
			name:    sname,
			returns: []viperTypedParam{{name: "_r", vtype: vt}},
			ensures: enss,
		})
		fmt.Fprintf(buf, "%s%s := %s()\n", ind, entry.vName, sname)
	}
}

// closureReassigns reports whether a closure in the current function assigns the named variable.
func (g *vipergen) closureReassigns(name string) bool {
	hit := false
	astWalk{expr: func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok {
			hit = hit || bodyReassigns(fl.Body, name)
		}
	}}.stmts(g.curFn.Body)
	return hit
}

// resourceInvClauses returns Viper invariant predicates for the value stored in a Mutex[T] or Chan[T]:
// both the element type's own bounds/struct invariants AND any explicit `Mutex[T] invariant (v) P` clause!
func (g *vipergen) resourceInvClauses(resTy TypeRef, elemTy TypeRef, valExpr string) []string {
	out := g.valueTypeBoundsClauses(elemTy, valExpr)
	if resTy.ResourceInv != nil {
		inv := resTy.ResourceInv
		savedSubst := g.quantSubst
		savedTypes := g.quantTypes
		g.quantSubst = map[string]string{inv.Binder: valExpr}
		g.quantTypes = map[string]TypeRef{inv.Binder: elemTy}
		prevSpec := g.inSpec
		g.inSpec = true
		cl := g.specExpr(inv.Expr)
		g.inSpec = prevSpec
		g.quantSubst = savedSubst
		g.quantTypes = savedTypes
		out = append(out, "("+cl+")")
	}
	return out
}

func (g *vipergen) resourceElemType(t TypeRef) TypeRef {
	if len(t.Inner) > 0 && t.Inner[0] != nil {
		return *t.Inner[0]
	}
	return parseElemKeyToTypeRef(t.DType)
}

// resourceShape writes out every Mutex/Chan promise inside a type, with the bound name normalised.
// It is empty when the type holds no promise.
func (g *vipergen) resourceShape(t TypeRef) string {
	var sb strings.Builder
	if t.ResourceInv != nil {
		savedSubst, savedTypes, savedSpec := g.quantSubst, g.quantTypes, g.inSpec
		g.quantSubst = map[string]string{t.ResourceInv.Binder: "_v"}
		g.quantTypes = map[string]TypeRef{t.ResourceInv.Binder: g.resourceElemType(t)}
		g.inSpec = true
		sb.WriteString("{" + g.specExpr(t.ResourceInv.Expr) + "}")
		g.quantSubst, g.quantTypes, g.inSpec = savedSubst, savedTypes, savedSpec
	}
	for i, in := range t.Inner {
		if in != nil {
			if sh := g.resourceShape(*in); sh != "" {
				fmt.Fprintf(&sb, "i%d(%s)", i, sh)
			}
		}
	}
	for i, p := range t.FnParams {
		if sh := g.resourceShape(p); sh != "" {
			fmt.Fprintf(&sb, "p%d(%s)", i, sh)
		}
	}
	if t.FnRet != nil {
		if sh := g.resourceShape(*t.FnRet); sh != "" {
			fmt.Fprintf(&sb, "r(%s)", sh)
		}
	}
	return sb.String()
}

func (g *vipergen) assertResourceInit(buf *bytes.Buffer, ind string, sp Span, resTy TypeRef, initVal string) {
	for _, cl := range g.resourceInvClauses(resTy, g.resourceElemType(resTy), initVal) {
		g.markVprLine(buf, "fn", sp, "invariant", "", nil)
		fmt.Fprintf(buf, "%sassert %s // mutex_init_inv\n", ind, cl)
	}
}

// checkResourceFlow rejects storing a Mutex/Chan under a different promise than the one it already
// carries. A just-made one has no promise yet: its initial value must satisfy the new one.
func (g *vipergen) checkResourceFlow(buf *bytes.Buffer, ind string, sp Span, v string, srcTy, dstTy TypeRef) {
	if srcTy.Name == "nil" || srcTy.Name == "" || buf == nil {
		return
	}
	if srcTy.Name == "Func" && dstTy.Name == "Func" && len(dstTy.FnContracts) == 0 && hasRequires(srcTy.FnContracts) {
		g.markVprLine(buf, "fn", sp, "requires", "", nil)
		fmt.Fprintf(buf, "%sassert false // a function with a requires is stored where its callers cannot see it\n", ind)
		return
	}
	srcSh, dstSh := g.resourceShape(srcTy), g.resourceShape(dstTy)
	if srcSh == dstSh {
		return
	}
	if init, fresh := g.freshResource[v]; fresh && srcSh == "" && dstTy.ResourceInv != nil {
		if dstTy.Name == "Mutex" {
			g.assertResourceInit(buf, ind, sp, dstTy, init)
		}
		return
	}
	g.markVprLine(buf, "fn", sp, "invariant", "", nil)
	fmt.Fprintf(buf, "%sassert false // %s used with a different invariant than it was declared with\n", ind, dstTy.Name)
}

// emitActiveWritebacks ends the open `with mut` blocks; at is the statement that leaves them.
func (g *vipergen) emitActiveWritebacks(buf *bytes.Buffer, ind string, at Span, fromIdx int) {
	for i := len(g.writebacks) - 1; i >= fromIdx; i-- {
		wb := g.writebacks[i]
		if wb.isMutex {
			for _, cl := range g.resourceInvClauses(wb.mutexType, wb.mutexElem, wb.varVName) {
				g.markVprLine(buf, "fn", at, "invariant", "", nil)
				fmt.Fprintf(buf, "%sassert %s // mutex_inv\n", ind, cl)
			}
			vt := g.viperType(wb.mutexElem)
			if vt == "" {
				vt = "Int"
			}
			sname := "__aion_mutex_unlock_" + viperTypeTag(vt)
			g.ensureStub(viperStubDecl{
				name: sname,
				params: []viperTypedParam{
					{name: "_mu", vtype: "AionMutex"},
					{name: "_v", vtype: vt},
				},
			})
			fmt.Fprintf(buf, "%s%s(%s, %s)\n", ind, sname, wb.mutexExpr, wb.varVName)
			continue
		}
		if g.checksRules(buf) && wb.stmt != nil && g.fnRules.vars[wb.stmt.Name].written {
			if sd := g.structs[wb.ty.Name]; sd != nil {
				g.assertStructInv(buf, ind, at, sd, wb.varVName)
			}
		}
		g.emitWritebackWithSavedIdx(buf, ind, wb.placeExpr, wb.varVName, wb.savedIdx)
		if wb.stmt != nil {
			g.assertAround(buf, ind, at, wb.placeExpr)
		}
	}
}

func (g *vipergen) emitStmt(buf *bytes.Buffer, st Stmt, ind string) {
	if st == nil {
		return
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		if fl, isFl := s.Init.(*FnLitExpr); isFl {
			g.fnLitBindings[s.Name] = fl
			g.snapshotClosureByValCaptures(buf, ind, s.Name, fl)
		} else {
			delete(g.fnLitBindings, s.Name)
			delete(g.fnLitCaptures, s.Name)
		}
		var valExpr string
		var initTy TypeRef
		prevGhostDecl := g.inGhost
		if s.Ghost {
			g.inGhost = true
		}
		if s.Init != nil {
			valExpr, initTy = g.evalExpr(buf, ind, s.Init)
		}
		g.inGhost = prevGhostDecl
		ty := initTy
		if ty.Name == viperFloatLitTy {
			ty = TypeRef{Name: "f32"}
		}
		if s.Type != nil && s.Type.Name != "" {
			ty = *s.Type
		}
		if ty.Name == "" {
			ty = TypeRef{Name: "i64"}
		}
		if s.Init == nil {
			valExpr = g.viperDefaultVal(ty)
			if !s.Ghost {
				g.assertZero(buf, ind, s.Span, ty, "")
			}
		} else {
			valExpr = g.flowInto(buf, ind, s.Span, s.Init, valExpr, initTy, ty)
		}
		if s.Name == "_" {
			return
		}
		vt := g.viperType(ty)
		if vt == "" {
			vt = "Int"
		}
		vn := g.declareLocal(s.Name, ty)
		if s.Ghost || g.inGhost {
			sc := g.scopes[len(g.scopes)-1]
			e := sc[s.Name]
			e.isGhost = true
			sc[s.Name] = e
		}
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)

	case *ConstDeclStmt:
		for _, cd := range s.Decls {
			if cd.Init == nil {
				continue
			}
			valExpr, initTy := g.evalExpr(buf, ind, cd.Init)
			ty := initTy
			if cd.Type != nil && cd.Type.Name != "" {
				ty = *cd.Type
			}
			if ty.Name == "" {
				ty = TypeRef{Name: "i64"}
			}
			valExpr = g.coerceNarrowInt(cd.Init, valExpr, initTy.Name, ty.Name)
			vt := g.viperType(ty)
			if vt == "" {
				vt = "Int"
			}
			vn := g.declareLocal(cd.Name, ty)
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)
		}

	case *MultiVarDeclStmt:
		vals, tys := g.evalMultiExpr(buf, ind, s.Init, len(s.Names))
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		okGuard := ""
		if ce, isCall := s.Init.(*CallExpr); isCall &&
			(ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout") &&
			len(s.Names) == 2 && s.Names[0] != "_" && len(vals) >= 2 && len(tys) >= 1 && !g.typeHasZero(tys[0]) {
			okGuard = vals[1]
		}
		for i, nm := range s.Names {
			if nm == "_" || i >= len(vals) {
				continue
			}
			delete(g.fnLitBindings, nm)
			delete(g.fnLitCaptures, nm)
			ty := TypeRef{Name: "i64"}
			if i < len(tys) && tys[i].Name != "" {
				ty = tys[i]
			}
			vt := g.viperType(ty)
			if vt == "" {
				vt = "Int"
			}
			vn := g.declareLocal(nm, ty)
			if i == 0 && okGuard != "" {
				entry := g.scopes[len(g.scopes)-1][nm]
				entry.okVar = okGuard
				g.scopes[len(g.scopes)-1][nm] = entry
			}
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, vals[i])
		}

	case *MultiAssignStmt:
		vals, valTys := g.evalMultiExpr(buf, ind, s.Init, len(s.Names))
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		for i, nm := range s.Names {
			if nm == "_" || i >= len(vals) {
				continue
			}
			delete(g.fnLitBindings, nm)
			delete(g.fnLitCaptures, nm)
			vn := g.lookupVarVName(nm)
			delete(g.persistentUnfolded, vn)
			vExpr := vals[i]
			if entry, ok := g.lookupVarEntry(nm); ok && i < len(valTys) {
				vExpr = g.flowInto(buf, ind, s.Span, nil, vExpr, valTys[i], entry.ty)
			}
			fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, vExpr)
		}

	case *AssignStmt:
		if fl, isFl := s.Value.(*FnLitExpr); isFl {
			g.fnLitBindings[s.Name] = fl
			g.snapshotClosureByValCaptures(buf, ind, s.Name, fl)
		} else {
			delete(g.fnLitBindings, s.Name)
			delete(g.fnLitCaptures, s.Name)
		}
		valExpr, rhsTy := g.evalExpr(buf, ind, s.Value)
		if s.Name == "_" {
			return
		}
		if entry, ok := g.lookupVarEntry(s.Name); ok {
			valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, rhsTy, entry.ty)
		}
		vn := g.lookupVarVName(s.Name)
		delete(g.persistentUnfolded, vn)
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)

	case *FieldAssignStmt:
		valExpr, valTy := g.evalExpr(buf, ind, s.Value)
		entry, ok := g.lookupVarEntry(s.Base)
		if !ok {
			g.refuse(s.Span, "assignment into unknown variable "+s.Base)
			return
		}
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		if entry.isRef {
			if sd, okS := g.structs[entry.refType]; okS {
				for _, fld := range sd.Fields {
					if fld.Name == s.Field {
						valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, fld.Type)
						break
					}
				}
			}
			if g.opts.CheckOverflow {
				g.markVprLine(buf, "fn", s.Span, "nil_ref", "", s)
				fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, entry.vName)
			}
			g.storeRefField(buf, ind, entry.vName, entry.refType, s.Field, valExpr)
			g.assertRefRun(buf, ind, s)
		} else if sd, ok2 := g.structs[entry.ty.Name]; ok2 {
			for _, fld := range sd.Fields {
				if fld.Name == s.Field {
					valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, fld.Type)
					break
				}
			}
			updated := g.structWithFieldUpdated(sd, entry.vName, s.Field, valExpr)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, entry.vName, updated)
		} else {
			g.refuse(s.Span, "field assignment to a value that is not a struct")
		}

	case *IndexAssignStmt:
		idxExpr, idxTy := g.evalExpr(buf, ind, s.Index)
		if g.exprMayMutate(s.Value) {
			idxExpr = g.snapshotExprVal(buf, ind, "idx", idxExpr, idxTy)
		}
		valExpr, valTy := g.evalExpr(buf, ind, s.Value)
		entry, ok := g.lookupVarEntry(s.Base)
		if !ok {
			g.refuse(s.Span, "assignment into unknown variable "+s.Base)
			return
		}
		if entry.ty.Name == "Map" {
			_, vty := g.mapKeyValTypeRefs(entry.ty)
			valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, vty)
			g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
			fmt.Fprintf(buf, "%s%s := %s[%s := %s]\n", ind, entry.vName, entry.vName, idxExpr, valExpr)
			return
		}
		elemTy := g.sliceElemTypeRef(entry.ty)
		valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, elemTy)
		if g.opts.CheckOverflow {
			g.markVprLine(buf, "fn", s.Span, "bounds", "", s)
			fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, idxExpr, idxExpr, entry.vName)
		}
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		setFn := g.ensureSeqSetHelper(entry.ty)
		fmt.Fprintf(buf, "%s%s := %s(%s, %s, %s)\n", ind, entry.vName, setFn, entry.vName, idxExpr, valExpr)

	case *ReturnStmt:
		if len(s.Values) > 0 {
			evald := make([]string, len(s.Values))
			for i, v := range s.Values {
				ev, evTy := g.evalExpr(buf, ind, v)
				if g.curFn != nil && i < len(g.curFn.RetTypes) {
					rt := g.curFn.RetTypes[i]
					ev = g.flowInto(buf, ind, s.Span, v, ev, evTy, rt)
				}
				for j := i + 1; j < len(s.Values); j++ {
					if g.exprMayMutate(s.Values[j]) {
						ev = g.snapshotExprVal(buf, ind, "rv", ev, evTy)
						break
					}
				}
				evald[i] = ev
			}
			for i, ev := range evald {
				fmt.Fprintf(buf, "%sres%d := %s\n", ind, i, ev)
			}
		} else if s.Value != nil {
			ev, evTy := g.evalExpr(buf, ind, s.Value)
			if g.curFn != nil && g.curFn.RetType.Name != "" && g.curFn.RetType.Name != "void" {
				ev = g.flowInto(buf, ind, s.Span, s.Value, ev, evTy, g.curFn.RetType)
				fmt.Fprintf(buf, "%sres0 := %s\n", ind, ev)
			}
		}
		// Flush active with-mut writebacks & LIFO defers before jumping to __ret_end.
		g.emitActiveWritebacks(buf, ind, s.Span, 0)
		g.emitPendingDefers(buf, ind)
		g.usedRetEnd = true
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%sgoto __ret_end\n", ind)

	case *IfStmt:
		condExpr, condTy := g.evalExpr(buf, ind, s.Cond)
		condExpr = g.ensureBoolExpr(condExpr, condTy)
		savedLits := cloneFnLitBindings(g.fnLitBindings)
		savedCaps := cloneFnLitCaptures(g.fnLitCaptures)
		savedUnf := cloneBoolMap(g.persistentUnfolded)
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%sif (%s) {\n", ind, condExpr)
		g.pushScope()
		g.fnLitBindings = cloneFnLitBindings(savedLits)
		g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
		g.persistentUnfolded = cloneBoolMap(savedUnf)
		g.emitBlock(buf, s.Then, ind+"  ")
		g.popScope()
		if len(s.Else) > 0 {
			fmt.Fprintf(buf, "%s} else {\n", ind)
			g.pushScope()
			g.fnLitBindings = cloneFnLitBindings(savedLits)
			g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
			g.persistentUnfolded = cloneBoolMap(savedUnf)
			g.emitBlock(buf, s.Else, ind+"  ")
			g.popScope()
		}
		fmt.Fprintf(buf, "%s}\n", ind)
		g.fnLitBindings = savedLits
		g.fnLitCaptures = savedCaps
		g.persistentUnfolded = savedUnf
		mod := map[string]bool{}
		collectAssigned(s.Then, mod)
		collectAssigned(s.Else, mod)
		for nm := range mod {
			delete(g.fnLitBindings, nm)
			delete(g.fnLitCaptures, nm)
			delete(g.persistentUnfolded, g.lookupVarVName(nm))
		}

	case *WhileStmt:
		savedUnf := g.persistentUnfolded
		g.persistentUnfolded = map[string]bool{}
		g.emitWhileStmt(buf, s, ind)
		g.persistentUnfolded = savedUnf
		mod := map[string]bool{}
		collectAssigned(s.Body, mod)
		for nm := range mod {
			delete(g.persistentUnfolded, g.lookupVarVName(nm))
		}

	case *SwitchStmt:
		savedUnf := g.persistentUnfolded
		g.persistentUnfolded = map[string]bool{}
		g.emitSwitchStmt(buf, s, ind)
		g.persistentUnfolded = savedUnf

	case *MatchStmt:
		savedUnf := g.persistentUnfolded
		g.persistentUnfolded = map[string]bool{}
		g.emitMatchStmt(buf, s, ind)
		g.persistentUnfolded = savedUnf

	case *RegionStmt:
		g.pushScope()
		g.emitBlock(buf, s.Body, ind)
		g.popScope()

	case *GhostBlockStmt:
		prevGhost := g.inGhost
		g.inGhost = true
		g.pushScope()
		g.emitBlock(buf, s.Body, ind)
		g.popScope()
		g.inGhost = prevGhost

	case *WithStmt:
		g.emitWithStmt(buf, s, ind)

	case *BreakStmt:
		if len(g.breakStack) > 0 {
			lp := g.breakStack[len(g.breakStack)-1]
			g.emitActiveWritebacks(buf, ind, s.Span, lp.wbMark)
			lp.usedBreak = true
			g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
			fmt.Fprintf(buf, "%sgoto %s\n", ind, lp.breakLabel)
		}

	case *ContinueStmt:
		if len(g.loopStack) > 0 {
			lp := g.loopStack[len(g.loopStack)-1]
			g.emitActiveWritebacks(buf, ind, s.Span, lp.wbMark)
			if lp.decVar != "" && lp.decExpr != nil {
				g.inSpec = true
				decNext := g.specExpr(lp.decExpr)
				g.inSpec = false
				fmt.Fprintf(buf, "%sassert (%s) < %s // loop_termination_decreases\n", ind, decNext, lp.decVar)
			}
			lp.usedCont = true
			g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
			fmt.Fprintf(buf, "%sgoto %s\n", ind, lp.contLabel)
		}

	case *DeferStmt:
		if len(g.loopStack) > 0 {
			g.refuse(s.Span, "defer inside a loop (it runs once per pass, the translation has one flag)")
			return
		}
		// The deferred statement is lowered at the exit, where inner-block variables are out of scope.
		for _, nm := range stmtIdentNames(s.Stmt) {
			if cur, ok := g.lookupVarEntry(nm); ok && g.scopes[0][nm].vName != cur.vName {
				g.refuse(s.Span, "defer uses variable "+nm+" of an inner block")
				return
			}
		}
		if av, ok := g.deferByNode[s]; ok {
			g.deferSeen[s] = true
			fmt.Fprintf(buf, "%s%s := true\n", ind, av)
		}

	case *ExprStmt:
		_, _ = g.evalExpr(buf, ind, s.Expr)

	default:
		g.refuse(st.stmtSpan(), fmt.Sprintf("statement form %T", st))
	}
}

func (g *vipergen) emitWhileStmt(buf *bytes.Buffer, s *WhileStmt, ind string) {
	// Any closure binding reassigned in the loop body cannot be statically inlined inside or after the loop.
	loopMod := map[string]bool{}
	collectAssigned(s.Body, loopMod)
	for nm := range loopMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
	if g.inGhost && len(s.Decreases) == 0 {
		g.markVprLine(buf, "fn", s.Span, "decreases", "", s)
		fmt.Fprintf(buf, "%sassert false // ghost loop requires explicit decreases clause for termination\n", ind)
	}
	loopID := g.freshLabelID()
	lctx := &viperLoopCtx{
		breakLabel: fmt.Sprintf("__loop_break_%d", loopID),
		contLabel:  fmt.Sprintf("__loop_cont_%d", loopID),
		wbMark:     len(g.writebacks),
	}
	g.loopStack = append(g.loopStack, lctx)
	g.breakStack = append(g.breakStack, lctx)

	// If loop condition requires statement-level checks/calls, use `while (true)` + guarded break.
	condIsPure := !g.exprNeedsStmts(s.Cond)
	var condStr string
	if condIsPure {
		var cty TypeRef
		condStr, cty = g.evalExpr(buf, ind, s.Cond)
		condStr = g.ensureBoolExpr(condStr, cty)
	} else {
		condStr = "true"
	}

	// Automatically preserve `|s|` across loop iterations for slices mutated ONLY via
	// in-place element writes (`s[i] = v` or `with mut e := s[i]`), never resized/reassigned.
	type lenKeep struct {
		vName  string
		lenTmp string
	}
	var lenKeeps []lenKeep
	visibleVars := g.visibleVarsSorted()
	for _, entry := range g.loopLengthPreservingSlices(s.Body, visibleVars) {
		lt := g.freshTmp("llen")
		fmt.Fprintf(buf, "%svar %s: Int\n", ind, lt)
		fmt.Fprintf(buf, "%s%s := |%s|\n", ind, lt, entry.vName)
		lenKeeps = append(lenKeeps, lenKeep{vName: entry.vName, lenTmp: lt})
	}

	heldPerms, forgetOutside := g.loopHeldPerms(buf, ind, s, loopMod)
	g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
	fmt.Fprintf(buf, "%swhile (%s)\n", ind, condStr)

	// Carry integer width bounds, length-preserving slice invariants, and Ref[T] permissions across loop iterations!
	for _, entry := range visibleVars {
		if cls, ok := heldPerms[entry.vName]; ok {
			for _, cl := range cls {
				fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
			}
			continue
		}
		if entry.isRef {
			if sd, ok := g.structs[entry.refType]; ok && len(sd.Fields) > 0 {
				p := Param{Name: entry.aionName, Type: entry.ty, Mode: ModeBorrow}
				if g.curFn != nil {
					for _, fp := range g.curFn.Params {
						if fp.Name == entry.aionName {
							p.Mode = fp.Mode
							break
						}
					}
				}
				cls := g.refParamPermClauses(p, entry.vName)
				if cl := g.openRefClause(entry.vName, sd); cl != "" {
					cls = []string{cl}
				}
				for _, cl := range cls {
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			}
		} else if !entry.isGhost && !g.inGhost {
			if wp := viperIntWidthPred(entry.ty.Name); wp != "" {
				fmt.Fprintf(buf, "%s  invariant %s(%s)\n", ind, wp, entry.vName)
			} else if entry.ty.Name == "str" {
				fmt.Fprintf(buf, "%s  invariant (forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> inU8(%s[__ti]))\n", ind, entry.vName, entry.vName, entry.vName)
			} else if entry.ty.Name == "Slice" {
				if wp := viperIntWidthPred(entry.ty.DType); wp != "" {
					fmt.Fprintf(buf, "%s  invariant (forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> %s(%s[__ti]))\n", ind, entry.vName, entry.vName, wp, entry.vName)
				} else if entry.ty.DType == "str" {
					fmt.Fprintf(buf, "%s  invariant (forall __ti: Int, __tj: Int :: { %s[__ti][__tj] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s[__ti]| ==> inU8(%s[__ti][__tj]))\n", ind, entry.vName, entry.vName, entry.vName, entry.vName)
				} else if _, isStruct := g.structs[entry.ty.DType]; isStruct {
					for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
						fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
					}
				}
			} else if entry.ty.Name == "Map" {
				for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			} else if _, isStruct := g.structs[entry.ty.Name]; isStruct {
				for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
					if entry.okVar != "" {
						cl = fmt.Sprintf("(%s ==> (%s))", entry.okVar, cl)
					}
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			}
		}
	}
	if len(g.persistentRefStructs) > 0 {
		var pnames []string
		for nm := range g.persistentRefStructs {
			if sd, ok := g.structs[nm]; ok && g.refUsesPredicate(sd) {
				pnames = append(pnames, nm)
			}
		}
		sort.Strings(pnames)
		for _, nm := range pnames {
			fmt.Fprintf(buf, "%s  invariant acc(%s(null), wildcard)\n", ind, viperRefInvName(nm))
		}
	}
	for _, lk := range lenKeeps {
		fmt.Fprintf(buf, "%s  invariant |%s| == %s\n", ind, lk.vName, lk.lenTmp)
	}
	for _, inv := range g.autoSoundLoopInvariants(s, visibleVars) {
		fmt.Fprintf(buf, "%s  invariant %s\n", ind, inv)
	}

	for _, fact := range g.rangeInvariants(s) {
		g.inSpec = true
		fmt.Fprintf(buf, "%s  invariant %s\n", ind, g.specExpr(fact))
		g.inSpec = false
	}

	var loopGhostVars map[string]bool
	if g.curFn != nil {
		loopGhostVars = collectFnGhostVars(g.curFn)
	}
	for invIdx, inv := range s.Invariants {
		if g.opts.CheckOverflow && !g.inGhost && !isSpecOnlyExpr(inv.Expr) && !exprHasGhostRef(inv.Expr, g.funcs, loopGhostVars) {
			g.emitSpecRuntimeSafety(buf, inv.Expr, "invariant", "invariant", ind+"  ", false)
		}
		g.inSpec = true
		invStr := g.specExpr(inv.Expr)
		g.inSpec = false
		g.markVprLineAt(buf, "fn", g.curFnFile, inv.Span, "invariant", g.curFnName(), "", invIdx, s)
		fmt.Fprintf(buf, "%s  invariant %s\n", ind, invStr)
	}
	for _, dec := range s.Decreases {
		g.inSpec = true
		decStr := g.specExpr(dec.Expr)
		g.inSpec = false
		g.markVprLine(buf, "fn", dec.Span, "decreases", "", dec.Expr)
		fmt.Fprintf(buf, "%s  decreases %s\n", ind, decStr)
	}

	fmt.Fprintf(buf, "%s{\n", ind)
	g.pushScope()
	if !condIsPure {
		cv, cty := g.evalExpr(buf, ind+"  ", s.Cond)
		cv = g.ensureBoolExpr(cv, cty)
		lctx.usedBreak = true
		fmt.Fprintf(buf, "%s  if (!(%s)) { goto %s }\n", ind, cv, lctx.breakLabel)
	} else {
		g.readCondLengths(buf, ind+"  ", s.Cond)
	}
	if g.inGhost && len(s.Decreases) > 0 && s.Decreases[0].Expr != nil {
		g.inSpec = true
		decInit := g.specExpr(s.Decreases[0].Expr)
		g.inSpec = false
		dv := g.freshTmp("ldec")
		lctx.decVar = dv
		lctx.decExpr = s.Decreases[0].Expr
		fmt.Fprintf(buf, "%s  var %s: Int\n", ind, dv)
		fmt.Fprintf(buf, "%s  %s := %s\n", ind, dv, decInit)
		g.markVprLine(buf, "fn", s.Decreases[0].Span, "decreases", "", s.Decreases[0].Expr)
		fmt.Fprintf(buf, "%s  assert %s >= 0 // loop_termination_measure\n", ind, dv)
	}
	g.emitBlock(buf, s.Body, ind+"  ")
	if lctx.decVar != "" && lctx.decExpr != nil {
		g.inSpec = true
		decNext := g.specExpr(lctx.decExpr)
		g.inSpec = false
		g.markVprLine(buf, "fn", s.Decreases[0].Span, "decreases", "", lctx.decExpr)
		fmt.Fprintf(buf, "%s  assert (%s) < %s // loop_termination_decreases\n", ind, decNext, lctx.decVar)
	}
	g.popScope()
	if lctx.usedCont {
		fmt.Fprintf(buf, "%s  label %s\n", ind, lctx.contLabel)
	}
	fmt.Fprintf(buf, "%s}\n", ind)
	if lctx.usedBreak {
		fmt.Fprintf(buf, "%slabel %s\n", ind, lctx.breakLabel)
	}
	if condIsPure {
		g.readCondLengths(buf, ind, s.Cond)
	}
	forgetOutside()
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.breakStack = g.breakStack[:len(g.breakStack)-1]
	for nm := range loopMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
}

// loopLengthPreservingSlices returns visible Slice variables whose ONLY mutations inside
// `body` are in-place element writes (`s[i] = v` / `with mut e := s[i]`), so `|s|` is
// guaranteed invariant across every loop iteration.
func (g *vipergen) loopLengthPreservingSlices(body []Stmt, visible []viperVarEntry) []viperVarEntry {
	sliceSet := map[string]bool{}
	for _, e := range visible {
		if e.ty.Name == "Slice" {
			sliceSet[e.aionName] = true
		}
	}
	if len(sliceSet) == 0 {
		return nil
	}
	elemWritten := map[string]bool{}
	wholeMut := map[string]bool{}

	var scanExpr func(e Expr)
	var scanStmts func(ss []Stmt)
	scanExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *UnaryExpr:
			scanExpr(ex.X)
		case *BinaryExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *FieldExpr:
			scanExpr(ex.X)
		case *IndexExpr:
			scanExpr(ex.BaseExpr)
			scanExpr(ex.Index)
		case *SliceExpr:
			scanExpr(ex.Lo)
			scanExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value)
			}
		case *CallExpr:
			callee := g.file.ResolvedCalls[ex]
			if callee == nil {
				callee = g.funcs[ex.Callee]
			}
			for i, a := range ex.Args {
				isMut := a.Mode == ModeMut || (callee != nil && i < len(callee.Params) && callee.Params[i].Mode == ModeMut)
				if isMut {
					if id, ok := a.Expr.(*IdentExpr); ok && sliceSet[id.Name] {
						wholeMut[id.Name] = true
					}
				}
				scanExpr(a.Expr)
			}
		}
	}
	scanStmts = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				scanExpr(s.Init)
			case *AssignStmt:
				if sliceSet[s.Name] {
					wholeMut[s.Name] = true
				}
				scanExpr(s.Value)
			case *MultiVarDeclStmt:
				scanExpr(s.Init)
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					if sliceSet[nm] {
						wholeMut[nm] = true
					}
				}
				scanExpr(s.Init)
			case *FieldAssignStmt:
				scanExpr(s.Value)
			case *IndexAssignStmt:
				if sliceSet[s.Base] {
					elemWritten[s.Base] = true
				}
				scanExpr(s.Index)
				scanExpr(s.Value)
			case *ExprStmt:
				scanExpr(s.Expr)
			case *ReturnStmt:
				scanExpr(s.Value)
				for _, v := range s.Values {
					scanExpr(v)
				}
			case *IfStmt:
				scanExpr(s.Cond)
				scanStmts(s.Then)
				scanStmts(s.Else)
			case *WhileStmt:
				scanExpr(s.Cond)
				scanStmts(s.Body)
			case *SwitchStmt:
				scanExpr(s.Expr)
				for _, c := range s.Cases {
					scanStmts(c.Body)
				}
			case *MatchStmt:
				scanExpr(s.Expr)
				for _, arm := range s.Arms {
					scanStmts(arm.Body)
				}
			case *RegionStmt:
				scanStmts(s.Body)
			case *WithStmt:
				if s.IsMut {
					if ix, ok := s.Target.(*IndexExpr); ok {
						base := ix.Base
						if base == "" {
							if id, ok2 := ix.BaseExpr.(*IdentExpr); ok2 {
								base = id.Name
							}
						}
						if sliceSet[base] {
							elemWritten[base] = true
						}
					} else if id, ok := s.Target.(*IdentExpr); ok && sliceSet[id.Name] {
						wholeMut[id.Name] = true
					}
				}
				scanExpr(s.Target)
				scanStmts(s.Body)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt})
			}
		}
	}
	scanStmts(body)

	var out []viperVarEntry
	for _, e := range visible {
		if e.ty.Name == "Slice" && elemWritten[e.aionName] && !wholeMut[e.aionName] {
			out = append(out, e)
		}
	}
	return out
}

// autoSoundLoopInvariants emits 100%-sound (Silicon-checked, zero `assume`) loop invariants
// for trivial idiomatic patterns:
//  1. Local `i64` counters initialized to a non-negative literal (or `len(...)`) whose ONLY
//     mutations in the enclosing function are non-negative literals or `v = v + pos_lit` -> `v >= 0`.
//  2. Local `str` cursors initialized from a `str` param or literal whose ONLY loop-body updates
//     are `str_slice(v, ...)` or string literals -> `inI64(|v|)`.
func (g *vipergen) autoSoundLoopInvariants(ws *WhileStmt, visible []viperVarEntry) []string {
	if g.curFn == nil || g.inGhost {
		return nil
	}
	initNonNeg := map[string]bool{}
	badNonNeg := map[string]bool{}
	// Local i64 vars initialized to `len(seq)` or `len(seq) - 1` and ONLY decremented in the function.
	type decInitSpec struct {
		seqAion string
		offset  int64 // 0 for `len(s)`, -1 for `len(s) - 1`
	}
	initDec := map[string]decInitSpec{}
	badDec := map[string]bool{}
	strInitBounded := map[string]bool{}
	paramStr := map[string]bool{}
	paramSeq := map[string]bool{}
	for _, p := range g.curFn.Params {
		if p.Type.Name == "str" {
			paramStr[p.Name] = true
			paramSeq[p.Name] = true
		} else if p.Type.Name == "Slice" && p.Mode != ModeMut {
			paramSeq[p.Name] = true
		}
		badNonNeg[p.Name] = true
		badDec[p.Name] = true
	}
	matchLenInit := func(e Expr) (decInitSpec, bool) {
		if ce, ok := e.(*CallExpr); ok && ce.Callee == "len" && len(ce.Args) == 1 {
			if id, ok1 := ce.Args[0].Expr.(*IdentExpr); ok1 && paramSeq[id.Name] {
				return decInitSpec{seqAion: id.Name, offset: 0}, true
			}
		}
		if be, ok := e.(*BinaryExpr); ok && be.Op == "-" {
			if ce, ok1 := be.Left.(*CallExpr); ok1 && ce.Callee == "len" && len(ce.Args) == 1 {
				if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 && paramSeq[id.Name] {
					if il, ok3 := be.Right.(*IntLitExpr); ok3 && !il.Unsigned && il.Val == 1 {
						return decInitSpec{seqAion: id.Name, offset: -1}, true
					}
				}
			}
		}
		return decInitSpec{}, false
	}
	isSafeDec := func(name string, e Expr) bool {
		if be, ok := e.(*BinaryExpr); ok && be.Op == "-" {
			if id, ok1 := be.Left.(*IdentExpr); ok1 && id.Name == name {
				if il, ok2 := be.Right.(*IntLitExpr); ok2 && !il.Unsigned && il.Val > 0 {
					return true
				}
			}
		}
		return false
	}
	isNonNegInit := func(e Expr) bool {
		if il, ok := e.(*IntLitExpr); ok && !il.Unsigned && il.Val >= 0 {
			return true
		}
		if ce, ok := e.(*CallExpr); ok && ce.Callee == "len" {
			return true
		}
		return false
	}
	isSafeInc := func(name string, e Expr) bool {
		if il, ok := e.(*IntLitExpr); ok && !il.Unsigned && il.Val >= 0 {
			return true
		}
		if be, ok := e.(*BinaryExpr); ok && be.Op == "+" {
			if id, ok1 := be.Left.(*IdentExpr); ok1 && id.Name == name {
				if il, ok2 := be.Right.(*IntLitExpr); ok2 && !il.Unsigned && il.Val > 0 {
					return true
				}
			}
		}
		return false
	}
	var scanFn func(stmts []Stmt)
	scanFn = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Ghost {
					continue
				}
				if s.Init != nil && isNonNegInit(s.Init) {
					initNonNeg[s.Name] = true
				} else {
					badNonNeg[s.Name] = true
				}
				if s.Init != nil {
					if sp, okDec := matchLenInit(s.Init); okDec {
						initDec[s.Name] = sp
					} else {
						badDec[s.Name] = true
					}
				} else {
					badDec[s.Name] = true
				}
				if s.Init != nil {
					if _, isLit := s.Init.(*StrLitExpr); isLit {
						strInitBounded[s.Name] = true
					} else if id, ok := s.Init.(*IdentExpr); ok && paramStr[id.Name] {
						strInitBounded[s.Name] = true
					}
				}
			case *MultiVarDeclStmt:
				for _, nm := range s.Names {
					badNonNeg[nm] = true
					badDec[nm] = true
				}
			case *AssignStmt:
				if !isSafeInc(s.Name, s.Value) {
					badNonNeg[s.Name] = true
				}
				if !isSafeDec(s.Name, s.Value) {
					badDec[s.Name] = true
				}
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					badNonNeg[nm] = true
					badDec[nm] = true
				}
			case *ExprStmt:
				if ce, ok := s.Expr.(*CallExpr); ok {
					for _, a := range ce.Args {
						if a.Mode == ModeMut {
							if id, ok2 := a.Expr.(*IdentExpr); ok2 {
								badNonNeg[id.Name] = true
								badDec[id.Name] = true
							}
						}
					}
				}
			case *IfStmt:
				scanFn(s.Then)
				scanFn(s.Else)
			case *WhileStmt:
				scanFn(s.Body)
			case *SwitchStmt:
				for _, c := range s.Cases {
					scanFn(c.Body)
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					scanFn(arm.Body)
				}
			case *RegionStmt:
				scanFn(s.Body)
			case *WithStmt:
				if s.IsMut {
					if id, ok := s.Target.(*IdentExpr); ok {
						badNonNeg[id.Name] = true
					}
				}
				scanFn(s.Body)
			}
		}
	}
	scanFn(g.curFn.Body)

	mutInLoop := map[string]bool{}
	strShrinkOnly := map[string]bool{}
	for k := range strInitBounded {
		strShrinkOnly[k] = true
	}
	var scanLoop func(stmts []Stmt)
	scanLoop = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *AssignStmt:
				mutInLoop[s.Name] = true
				if strShrinkOnly[s.Name] {
					okShrink := false
					if _, isLit := s.Value.(*StrLitExpr); isLit {
						okShrink = true
					} else if ce, ok := s.Value.(*CallExpr); ok && ce.Callee == "str_slice" && len(ce.Args) == 3 {
						if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 && id.Name == s.Name {
							okShrink = true
						}
					}
					if !okShrink {
						strShrinkOnly[s.Name] = false
					}
				}
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					mutInLoop[nm] = true
					strShrinkOnly[nm] = false
				}
			case *IfStmt:
				scanLoop(s.Then)
				scanLoop(s.Else)
			case *WhileStmt:
				scanLoop(s.Body)
			case *SwitchStmt:
				for _, c := range s.Cases {
					scanLoop(c.Body)
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					scanLoop(arm.Body)
				}
			case *RegionStmt:
				scanLoop(s.Body)
			case *WithStmt:
				scanLoop(s.Body)
			}
		}
	}
	scanLoop(ws.Body)

	var invs []string
	for _, e := range visible {
		if e.isGhost || !mutInLoop[e.aionName] {
			continue
		}
		if e.ty.Name == "i64" && initNonNeg[e.aionName] && !badNonNeg[e.aionName] {
			invs = append(invs, fmt.Sprintf("%s >= 0", e.vName))
		}
		if e.ty.Name == "i64" && !badDec[e.aionName] {
			if sp, okDec := initDec[e.aionName]; okDec {
				seqV := g.lookupVarVName(sp.seqAion)
				if sp.offset == 0 {
					invs = append(invs, fmt.Sprintf("%s <= |%s|", e.vName, seqV))
				} else {
					invs = append(invs, fmt.Sprintf("%s <= |%s| - 1", e.vName, seqV))
				}
			}
		}
		if e.ty.Name == "str" && strShrinkOnly[e.aionName] {
			invs = append(invs, fmt.Sprintf("inI64(|%s|)", e.vName))
		}
	}
	return invs
}

func (g *vipergen) emitSwitchStmt(buf *bytes.Buffer, s *SwitchStmt, ind string) {
	var scrut, sv string
	var sty TypeRef
	hasScrut := s.Expr != nil
	if hasScrut {
		sv, sty = g.evalExpr(buf, ind, s.Expr)
		vt := g.viperType(sty)
		if vt == "" {
			vt = "Int"
		}
		scrut = g.freshTmp("sw")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, scrut, vt)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, scrut, sv)
	}

	out := &viperLoopCtx{breakLabel: fmt.Sprintf("__switch_break_%d", g.freshLabelID()), wbMark: len(g.writebacks)}
	g.breakStack = append(g.breakStack, out)

	var defaultCase *SwitchCase
	var nonDefault []SwitchCase
	for _, c := range s.Cases {
		if c.Default {
			cc := c
			defaultCase = &cc
		} else {
			nonDefault = append(nonDefault, c)
		}
	}

	savedLits := cloneFnLitBindings(g.fnLitBindings)
	savedCaps := cloneFnLitCaptures(g.fnLitCaptures)
	var emitChain func(idx int, curInd string)
	emitChain = func(idx int, curInd string) {
		if idx >= len(nonDefault) {
			if defaultCase != nil {
				g.pushScope()
				g.fnLitBindings = cloneFnLitBindings(savedLits)
				g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
				g.emitBlock(buf, defaultCase.Body, curInd)
				g.popScope()
			}
			return
		}
		c := nonDefault[idx]
		var conds []string
		for _, v := range c.Values {
			vv, vty := g.evalExpr(buf, curInd, v)
			if hasScrut {
				same := g.compareStructs(&BinaryExpr{Op: "=="}, scrut, vv, sty)
				if isViperFloatType(sty.Name) || isViperFloatType(vty.Name) {
					g.needFloat = true
					same, _, _ = viperFloatBinary("==", scrut, sty.Name, vv, vty.Name)
				}
				if same == "" {
					same = fmt.Sprintf("(%s == %s)", scrut, vv)
				}
				conds = append(conds, same)
			} else {
				conds = append(conds, g.ensureBoolExpr(vv, vty))
			}
		}
		cond := "false"
		if len(conds) > 0 {
			cond = strings.Join(conds, " || ")
		}
		fmt.Fprintf(buf, "%sif (%s) {\n", curInd, cond)
		g.pushScope()
		g.fnLitBindings = cloneFnLitBindings(savedLits)
		g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
		g.emitBlock(buf, c.Body, curInd+"  ")
		g.popScope()
		if idx+1 < len(nonDefault) || defaultCase != nil {
			fmt.Fprintf(buf, "%s} else {\n", curInd)
			emitChain(idx+1, curInd+"  ")
		}
		fmt.Fprintf(buf, "%s}\n", curInd)
	}
	emitChain(0, ind)
	g.breakStack = g.breakStack[:len(g.breakStack)-1]
	if out.usedBreak {
		fmt.Fprintf(buf, "%slabel %s\n", ind, out.breakLabel)
	}
	g.fnLitBindings = savedLits
	g.fnLitCaptures = savedCaps
	swMod := map[string]bool{}
	for _, sc := range s.Cases {
		collectAssigned(sc.Body, swMod)
	}
	for nm := range swMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
}

func (g *vipergen) emitMatchStmt(buf *bytes.Buffer, s *MatchStmt, ind string) {
	sv, sty := g.evalExpr(buf, ind, s.Expr)
	var ed *EnumDecl
	if e, ok := g.enums[sty.Name]; ok {
		ed = e
	}
	if ed == nil {
		for _, arm := range s.Arms {
			if arm.EnumName != "" {
				if e, ok := g.enums[arm.EnumName]; ok {
					ed = e
					break
				}
			}
		}
	}
	if ed == nil {
		g.refuse(s.Span, "match on a value of unknown enum type")
		return
	}
	scrut := g.freshTmp("m")
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, scrut, viperTypeIdent(ed.Name))
	fmt.Fprintf(buf, "%s%s := %s\n", ind, scrut, sv)

	var wildArm *MatchArm
	var namedArms []MatchArm
	for _, arm := range s.Arms {
		if arm.Wildcard {
			a := arm
			wildArm = &a
		} else {
			namedArms = append(namedArms, arm)
		}
	}

	savedLits := cloneFnLitBindings(g.fnLitBindings)
	savedCaps := cloneFnLitCaptures(g.fnLitCaptures)
	var emitChain func(idx int, curInd string)
	emitChain = func(idx int, curInd string) {
		if idx >= len(namedArms) {
			if wildArm != nil {
				g.pushScope()
				g.fnLitBindings = cloneFnLitBindings(savedLits)
				g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
				g.emitBlock(buf, wildArm.Body, curInd)
				g.popScope()
			}
			return
		}
		arm := namedArms[idx]
		ctor := viperEnumCtor(ed.Name, arm.Variant)
		fmt.Fprintf(buf, "%sif (%s.is%s) {\n", curInd, scrut, ctor)
		g.pushScope()
		g.fnLitBindings = cloneFnLitBindings(savedLits)
		g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
		if arm.Binding != "" && arm.Binding != "_" {
			var pTy TypeRef
			for _, v := range ed.Variants {
				if v.Name == arm.Variant && v.HasType {
					pTy = v.Type
					break
				}
			}
			if pTy.Name != "" {
				vt := g.viperType(pTy)
				vn := g.declareLocal(arm.Binding, pTy)
				fmt.Fprintf(buf, "%s  var %s: %s\n", curInd, vn, vt)
				fmt.Fprintf(buf, "%s  %s := %s.%s\n", curInd, vn, scrut, viperEnumPayload(ed.Name, arm.Variant))
			}
		}
		g.emitBlock(buf, arm.Body, curInd+"  ")
		g.popScope()
		if idx+1 < len(namedArms) || wildArm != nil {
			fmt.Fprintf(buf, "%s} else {\n", curInd)
			emitChain(idx+1, curInd+"  ")
		}
		fmt.Fprintf(buf, "%s}\n", curInd)
	}
	emitChain(0, ind)
	g.fnLitBindings = savedLits
	g.fnLitCaptures = savedCaps
	mMod := map[string]bool{}
	for _, arm := range s.Arms {
		collectAssigned(arm.Body, mMod)
	}
	for nm := range mMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
}

func (g *vipergen) emitWithStmt(buf *bytes.Buffer, s *WithStmt, ind string) {
	// Check if target is `Mutex[T]` without eagerly double-evaluating an IndexExpr target.
	targetTy, hasTargetTy := g.exprType(s.Target)
	if !hasTargetTy {
		targetTy = g.inferSpecExprType(s.Target)
	}
	if targetTy.Name == "Mutex" {
		tExpr, tTy := g.evalExpr(buf, ind, s.Target)
		elemTy := parseElemKeyToTypeRef(tTy.DType)
		vt := g.viperType(elemTy)
		if vt == "" {
			vt = "Int"
		}
		lockFn := "__aion_mutex_lock_" + viperTypeTag(vt)
		var enss []string
		for _, cl := range g.resourceInvClauses(tTy, elemTy, "_val") {
			enss = append(enss, cl)
		}
		if tTy.ResourceInv != nil {
			lockFn = fmt.Sprintf("__aion_mutex_lock_%s_%d", viperTypeTag(vt), len(g.stubs)+1)
		}
		g.ensureStub(viperStubDecl{
			name:    lockFn,
			params:  []viperTypedParam{{name: "_mu", vtype: "AionMutex"}},
			returns: []viperTypedParam{{name: "_val", vtype: vt}},
			ensures: enss,
		})
		g.pushScope()
		vn := g.declareLocal(s.Name, elemTy)
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, vn, lockFn, tExpr)
		wbMark := len(g.writebacks)
		if s.IsMut {
			g.writebacks = append(g.writebacks, viperWriteback{
				isMutex:   true,
				mutexExpr: tExpr,
				mutexElem: elemTy,
				mutexType: tTy,
				varVName:  vn,
			})
		}
		g.emitBlock(buf, s.Body, ind)
		if s.IsMut {
			g.emitActiveWritebacks(buf, ind, s.Span, wbMark)
			g.writebacks = g.writebacks[:wbMark]
		}
		g.popScope()
		return
	}

	// Normal value / field / slice-element projection: capture index once so writeback is exact!
	savedIdx := ""
	var valExpr string
	var valTy TypeRef
	target := s.Target
	if s.IsMut && (g.placeNeedsFreeze(target) || g.exprMayMutate(target)) {
		target = g.freezePlace(buf, ind, target)
	}
	if ix, isIdx := target.(*IndexExpr); isIdx && s.IsMut {
		// Evaluate base & index once, bounds-check once, save index in temp for writeback.
		var baseExpr string
		var baseTy TypeRef
		if ix.BaseExpr != nil {
			baseExpr, baseTy = g.evalExpr(buf, ind, ix.BaseExpr)
		} else {
			baseExpr = g.lookupVarVName(ix.Base)
			if e, ok := g.lookupVarEntry(ix.Base); ok {
				baseTy = e.ty
			}
		}
		idxV, _ := g.evalExpr(buf, ind, ix.Index)
		savedIdx = g.freshTmp("widx")
		fmt.Fprintf(buf, "%svar %s: Int\n", ind, savedIdx)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, savedIdx, idxV)
		if baseTy.Name == "Map" {
			_, vty := g.mapKeyValTypeRefs(baseTy)
			valTy = vty
			valExpr = fmt.Sprintf("((%s in domain(%s)) ? %s[%s] : %s)", savedIdx, baseExpr, baseExpr, savedIdx, g.viperDefaultVal(vty))
		} else {
			if g.opts.CheckOverflow {
				g.markVprLine(buf, "fn", ix.Span, "bounds", "", ix)
				fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, savedIdx, savedIdx, baseExpr)
			}
			valTy = g.sliceElemTypeRef(baseTy)
			valExpr = fmt.Sprintf("%s[%s]", baseExpr, savedIdx)
		}
	} else {
		valExpr, valTy = g.evalExpr(buf, ind, target)
	}

	if valTy.Name == "" {
		valTy = TypeRef{Name: "i64"}
	}
	g.assertWhole(buf, ind, s.Target, valExpr, valTy)
	vt := g.viperType(valTy)
	if vt == "" {
		vt = "Int"
	}
	g.pushScope()
	vn := g.declareLocal(s.Name, valTy)
	g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
	fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)
	wbMark := len(g.writebacks)
	if s.IsMut {
		g.writebacks = append(g.writebacks, viperWriteback{
			varVName:  vn,
			placeExpr: target,
			ty:        valTy,
			stmt:      s,
			savedIdx:  savedIdx,
		})
	}
	g.emitBlock(buf, s.Body, ind)
	if s.IsMut {
		g.emitActiveWritebacks(buf, ind, s.Span, wbMark)
		g.writebacks = g.writebacks[:wbMark]
	}
	g.popScope()
}

// emitWritebackPlace writes `newVal` back to an addressable Aion place (`x`, `s.f`, `xs[i]`, `s.xs[i]`).
func (g *vipergen) emitWritebackPlace(buf *bytes.Buffer, ind string, place Expr, newVal string) {
	g.emitWritebackWithSavedIdx(buf, ind, place, newVal, "")
}

func (g *vipergen) emitWritebackWithSavedIdx(buf *bytes.Buffer, ind string, place Expr, newVal string, savedIdx string) {
	switch p := place.(type) {
	case *IdentExpr:
		if p.Name == "_" {
			return
		}
		vn := g.lookupVarVName(p.Name)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, newVal)
	case *FieldExpr:
		baseExpr, baseTy := g.evalExpr(buf, ind, p.X)
		if baseTy.Name == "Ref" {
			g.storeRefField(buf, ind, baseExpr, baseTy.DType, p.Field, newVal)
			return
		}
		if sd, ok := g.structs[baseTy.Name]; ok {
			updated := g.structWithFieldUpdated(sd, baseExpr, p.Field, newVal)
			g.emitWritebackWithSavedIdx(buf, ind, p.X, updated, "")
			return
		}
		g.refuseExpr("write to field ." + p.Field + " of a value that is not a struct")
	case *IndexExpr:
		idxV := savedIdx
		if idxV == "" {
			idxV, _ = g.evalExpr(buf, ind, p.Index)
		}
		if p.BaseExpr != nil {
			baseExpr, baseTy := g.evalExpr(buf, ind, p.BaseExpr)
			var updated string
			if baseTy.Name == "Map" {
				updated = fmt.Sprintf("(%s[%s := %s])", baseExpr, idxV, newVal)
			} else {
				setFn := g.ensureSeqSetHelper(baseTy)
				updated = fmt.Sprintf("%s(%s, %s, %s)", setFn, baseExpr, idxV, newVal)
			}
			g.emitWritebackWithSavedIdx(buf, ind, p.BaseExpr, updated, "")
		} else if p.Base != "" {
			if entry, ok := g.lookupVarEntry(p.Base); ok && entry.ty.Name != "Map" {
				setFn := g.ensureSeqSetHelper(entry.ty)
				fmt.Fprintf(buf, "%s%s := %s(%s, %s, %s)\n", ind, entry.vName, setFn, entry.vName, idxV, newVal)
			} else {
				vn := g.lookupVarVName(p.Base)
				fmt.Fprintf(buf, "%s%s := %s[%s := %s]\n", ind, vn, vn, idxV, newVal)
			}
		}
	}
}

func (g *vipergen) structWithFieldUpdated(sd *StructDecl, baseExpr, fieldName, newVal string) string {
	args := make([]string, 0, len(sd.Fields))
	for _, fld := range sd.Fields {
		if fld.Name == fieldName {
			args = append(args, newVal)
		} else {
			args = append(args, fmt.Sprintf("%s.%s", baseExpr, viperADTField(sd.Name, fld.Name)))
		}
	}
	return fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(args, ", "))
}

// exprNeedsStmts reports whether lowering `e` emits Viper statements (calls, assertions, or allocations).
func (g *vipergen) exprNeedsStmts(e Expr) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *IdentExpr:
		if entry, ok := g.lookupVarEntry(ex.Name); ok && entry.okVar != "" {
			return true
		}
		return false
	case *UnaryExpr:
		if ex.Op == "-" && g.opts.CheckOverflow && !g.inGhost {
			return true
		}
		return g.exprNeedsStmts(ex.X)
	case *BinaryExpr:
		if g.opts.CheckOverflow {
			switch ex.Op {
			case "+", "-", "*", "/", "%", "<<", ">>":
				return true
			}
		}
		return g.exprNeedsStmts(ex.Left) || g.exprNeedsStmts(ex.Right)
	case *IndexExpr:
		return g.opts.CheckOverflow || g.exprNeedsStmts(ex.BaseExpr) || g.exprNeedsStmts(ex.Index)
	case *FieldExpr:
		if g.opts.CheckOverflow {
			if ty, ok := g.exprType(ex.X); ok && ty.Name == "Ref" {
				return true
			}
		}
		return g.exprNeedsStmts(ex.X)
	case *SliceExpr:
		return g.exprNeedsStmts(ex.Lo) || g.exprNeedsStmts(ex.Hi)
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			if g.exprNeedsStmts(fld.Value) {
				return true
			}
		}
		return false
	case *CallExpr:
		switch ex.Callee {
		case "map_get":
			if len(ex.Args) == 2 {
				mty, ok := g.exprType(ex.Args[0].Expr)
				if !ok {
					mty = g.inferSpecExprType(ex.Args[0].Expr)
				}
				if mty.Name == "Map" {
					_, vty := g.mapKeyValTypeRefs(mty)
					if !g.typeHasZero(vty) {
						return true
					}
				}
			}
			for _, a := range ex.Args {
				if g.exprNeedsStmts(a.Expr) {
					return true
				}
			}
			return false
		case "len", "cap", "is_nil", "has", "map_has", "str_eq", "str_cmp", "str_concat",
			"str_to_bytes", "bytes_to_str", "ite", "wrap_add", "wrap_sub", "wrap_mul",
			"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
			"f64_is_nan", "f64_is_inf", "f32_to_bits", "f64_to_bits", "f32_from_bits", "f64_from_bits":
			for _, a := range ex.Args {
				if g.exprNeedsStmts(a.Expr) {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

// exprMayMutate reports whether evaluating `e` may mutate any local variable or heap location
// (i.e. contains a potentially effectful call). Pure assertions/indexing cannot mutate state,
// so only expressions with `exprMayMutate == true` require snapshotting earlier operands.
func (g *vipergen) exprMayMutate(e Expr) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *UnaryExpr:
		return g.exprMayMutate(ex.X)
	case *BinaryExpr:
		return g.exprMayMutate(ex.Left) || g.exprMayMutate(ex.Right)
	case *IndexExpr:
		if g.exprMayMutate(ex.BaseExpr) || g.exprMayMutate(ex.Index) {
			return true
		}
		for _, r := range ex.Rest {
			if g.exprMayMutate(r) {
				return true
			}
		}
		return false
	case *FieldExpr:
		return g.exprMayMutate(ex.X)
	case *SliceExpr:
		return g.exprMayMutate(ex.Lo) || g.exprMayMutate(ex.Hi)
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			if g.exprMayMutate(fld.Value) {
				return true
			}
		}
		return false
	case *CallExpr:
		switch ex.Callee {
		case "len", "cap", "has", "map_has", "map_get", "is_nil",
			"str_eq", "str_cmp", "str_len", "str_concat", "sha256_hex",
			"ite", "wrap_add", "wrap_sub", "wrap_mul",
			"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
			"f64_is_nan", "f64_is_inf", "f32_to_bits", "f64_to_bits", "f32_from_bits", "f64_from_bits":
			for _, a := range ex.Args {
				if g.exprMayMutate(a.Expr) {
					return true
				}
			}
			return false
		}
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if _, isEnum := g.enums[ex.Callee[:dot]]; isEnum {
				for _, a := range ex.Args {
					if g.exprMayMutate(a.Expr) {
						return true
					}
				}
				return false
			}
		}
		if fn, ok := g.funcs[ex.Callee]; ok && fn != nil && fn.Ghost && fn.Attr == "pure" {
			for _, a := range ex.Args {
				if g.exprMayMutate(a.Expr) {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

// evalExpr evaluates an Aion expression into a pure Viper expression string, emitting any
// prerequisite statements/assertions/calls into `buf` at indentation `ind`.
func (g *vipergen) evalExpr(buf *bytes.Buffer, ind string, e Expr) (string, TypeRef) {
	if e == nil {
		return g.refuseExpr("missing expression"), TypeRef{Name: "i64"}
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return strconv.FormatUint(ex.UVal, 10), TypeRef{Name: "u64"}
		}
		return strconv.FormatInt(ex.Val, 10), TypeRef{Name: "i64"}

	case *FloatLitExpr:
		return g.floatLitExpr(ex), TypeRef{Name: viperFloatLitTy}

	case *BoolLitExpr:
		if ex.Val {
			return "true", TypeRef{Name: "bool"}
		}
		return "false", TypeRef{Name: "bool"}

	case *NilLitExpr:
		return g.nilValue(ex), TypeRef{Name: "nil"}

	case *StrLitExpr:
		g.needStr = true
		return g.emitStrLitExpr(ex.Val), TypeRef{Name: "str"}

	case *IdentExpr:
		if entry, ok := g.lookupVarEntry(ex.Name); ok {
			if entry.okVar != "" && buf != nil && !g.inGhost {
				g.markVprLine(buf, "fn", ex.Span, "uninit_enum", "", ex)
				fmt.Fprintf(buf, "%sassert %s // uninit_enum\n", ind, entry.okVar)
			}
			return entry.vName, entry.ty
		}
		if cv, ok := g.constVals[ex.Name]; ok {
			return g.constValToViper(cv)
		}
		if _, isFn := g.funcs[ex.Name]; isFn {
			return g.someFunc(), fnDeclAsType(g.funcs[ex.Name])
		}
		return viperVarIdent(ex.Name), g.exprTypeOrI64(ex)

	case *FnLitExpr:
		g.recordClosureBody(buf, ind, ex)
		return g.someFunc(), fnLitAsType(ex)

	case *UnaryExpr:
		xv, xty := g.evalExpr(buf, ind, ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", g.ensureBoolExpr(xv, xty)), TypeRef{Name: "bool"}
		}
		if ex.Op == "-" {
			if isViperFloatType(xty.Name) {
				g.needFloat = true
				return fmt.Sprintf("fNeg(%s)", xv), xty
			}
			am := g.meaning.Arith[ex]
			intTy := g.resolvedIntType(ex, xty)
			if am != nil && isViperIntType(am.IntType) {
				intTy = am.IntType
			}
			if g.opts.CheckOverflow && !g.inGhost && (am == nil || (am.Mode == ArithChecked && am.OverflowCheck != nil)) {
				g.markVprLine(buf, "fn", ex.Span, "unary_neg", intTy, ex)
				if isViperSignedInt(intTy) {
					fmt.Fprintf(buf, "%sassert %s != %s // overflow: unary neg\n", ind, xv, viperIntMinLit(intTy))
				} else {
					fmt.Fprintf(buf, "%sassert %s == 0 // overflow: unsigned unary neg\n", ind, xv)
				}
			}
			return fmt.Sprintf("(-(%s))", xv), TypeRef{Name: intTy}
		}
		if ex.Op == "^" || ex.Op == "~" {
			g.needBitwise = true
			return fmt.Sprintf("aionBitXor(%s, -1)", xv), xty
		}
		return xv, xty

	case *BinaryExpr:
		return g.evalBinaryExpr(buf, ind, ex)

	case *FieldExpr:
		// Enum unit variant `Enum.Variant`
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, isE := g.enums[id.Name]; isE {
				g.keepEnums[ed.Name] = true
				return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, ex.Field)), TypeRef{Name: ed.Name}
			}
		}
		baseExpr, baseTy := g.evalExpr(buf, ind, ex.X)
		if baseTy.Name == "Ref" {
			if g.persistentRefStructs[baseTy.DType] && !g.inSpec {
				predName := viperRefInvName(baseTy.DType)
				fldTy := g.structFieldType(baseTy.DType, ex.Field)
				hf := viperHeapField(baseTy.DType, ex.Field)
				// Unfold-once wildcard strategy: persistent Ref[T] is immutable, so unfolding
				// `acc(RefInv_T(r), wildcard)` once per variable splits a sub-wildcard while leaving
				// `acc(RefInv_T(r), k - p)` intact (zero fold needed, zero duplicate chunks, exact snapshots!).
				if _, isID := ex.X.(*IdentExpr); isID {
					if g.persistentUnfolded[baseExpr] {
						return g.readRefField(buf, ind, fmt.Sprintf("%s.%s", baseExpr, hf), baseTy.DType, ex.Field), fldTy
					}
					if fldTy.Name != "Ref" {
						if g.opts.CheckOverflow {
							g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
							fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, baseExpr)
						}
						rfn := fmt.Sprintf("__aion_pread_%s_%s", viperSanitizeRaw(baseTy.DType), viperSanitizeRaw(ex.Field))
						return g.readRefField(buf, ind, fmt.Sprintf("%s(%s)", rfn, baseExpr), baseTy.DType, ex.Field), fldTy
					}
					if g.opts.CheckOverflow {
						g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
						fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, baseExpr)
					}
					fmt.Fprintf(buf, "%sunfold acc(%s(%s), wildcard)\n", ind, predName, baseExpr)
					g.persistentUnfolded[baseExpr] = true
					return fmt.Sprintf("%s.%s", baseExpr, hf), fldTy
				}
				refTmp := g.freshTmp("pref")
				fmt.Fprintf(buf, "%svar %s: Ref\n", ind, refTmp)
				fmt.Fprintf(buf, "%s%s := %s\n", ind, refTmp, baseExpr)
				if g.opts.CheckOverflow {
					g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
					fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, refTmp)
				}
				if fldTy.Name != "Ref" {
					rfn := fmt.Sprintf("__aion_pread_%s_%s", viperSanitizeRaw(baseTy.DType), viperSanitizeRaw(ex.Field))
					return g.readRefField(buf, ind, fmt.Sprintf("%s(%s)", rfn, refTmp), baseTy.DType, ex.Field), fldTy
				}
				fmt.Fprintf(buf, "%sunfold acc(%s(%s), wildcard)\n", ind, predName, refTmp)
				valTmp := g.freshTmp("pfld")
				fmt.Fprintf(buf, "%svar %s: %s\n", ind, valTmp, g.viperType(fldTy))
				fmt.Fprintf(buf, "%s%s := %s.%s\n", ind, valTmp, refTmp, hf)
				return valTmp, fldTy
			}
			if g.opts.CheckOverflow {
				g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
				fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, baseExpr)
			}
			fldTy := g.structFieldType(baseTy.DType, ex.Field)
			place := fmt.Sprintf("%s.%s", baseExpr, viperHeapField(baseTy.DType, ex.Field))
			return g.readRefField(buf, ind, place, baseTy.DType, ex.Field), fldTy
		}
		if sd, ok := g.structs[baseTy.Name]; ok {
			fldTy := g.structFieldType(sd.Name, ex.Field)
			return fmt.Sprintf("%s.%s", baseExpr, viperADTField(sd.Name, ex.Field)), fldTy
		}
		return g.refuseExpr("field ." + ex.Field + " of a value that is not a struct"), g.exprTypeOrI64(ex)

	case *IndexExpr:
		// An indexed variable is located after its index; any other base is a value, read first.
		if g.exprMayMutate(ex.Index) && rootIdent(ex) != nil {
			ex = g.freezeIndexes(buf, ind, ex).(*IndexExpr)
		}
		var baseExpr string
		var baseTy TypeRef
		if ex.BaseExpr != nil {
			baseExpr, baseTy = g.evalExpr(buf, ind, ex.BaseExpr)
		} else {
			baseExpr = g.lookupVarVName(ex.Base)
			if e, ok := g.lookupVarEntry(ex.Base); ok {
				baseTy = e.ty
			}
		}
		if g.exprMayMutate(ex.Index) {
			baseExpr = g.snapshotExprVal(buf, ind, "base", baseExpr, baseTy)
		}
		idxExpr, _ := g.evalExpr(buf, ind, ex.Index)
		if baseTy.Name == "Map" {
			_, vty := g.mapKeyValTypeRefs(baseTy)
			defV := g.viperDefaultVal(vty)
			return fmt.Sprintf("((%s in domain(%s)) ? %s[%s] : %s)", idxExpr, baseExpr, baseExpr, idxExpr, defV), vty
		}
		if im := g.meaning.Indexes[ex]; g.opts.CheckOverflow && (im == nil || im.Check != nil) {
			g.markVprLine(buf, "fn", ex.Span, "bounds", "", ex)
			fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, idxExpr, idxExpr, baseExpr)
		}
		if baseTy.Name == "str" {
			return fmt.Sprintf("%s[%s]", baseExpr, idxExpr), TypeRef{Name: "u8"}
		}
		elemTy := g.sliceElemTypeRef(baseTy)
		return fmt.Sprintf("%s[%s]", baseExpr, idxExpr), elemTy

	case *SliceExpr:
		baseEntry, ok := g.lookupVarEntry(ex.Base)
		baseExpr := g.lookupVarVName(ex.Base)
		baseTy := TypeRef{Name: "Slice", DType: "i64"}
		if ok {
			baseTy = baseEntry.ty
		}
		loExpr := "0"
		if ex.Lo != nil {
			var loTy TypeRef
			loExpr, loTy = g.evalExpr(buf, ind, ex.Lo)
			if g.exprMayMutate(ex.Hi) {
				loExpr = g.snapshotExprVal(buf, ind, "slo", loExpr, loTy)
			}
		}
		hiExpr := fmt.Sprintf("|%s|", baseExpr)
		if ex.Hi != nil {
			hiExpr, _ = g.evalExpr(buf, ind, ex.Hi)
		}
		// SPEC.md §2.2: s[lo:hi] clamps out-of-range bounds cleanly.
		clampedLo := fmt.Sprintf("((%s) < 0 ? 0 : ((%s) > |%s| ? |%s| : (%s)))", loExpr, loExpr, baseExpr, baseExpr, loExpr)
		clampedHi := fmt.Sprintf("((%s) < (%s) ? (%s) : ((%s) > |%s| ? |%s| : (%s)))", hiExpr, clampedLo, clampedLo, hiExpr, baseExpr, baseExpr, hiExpr)
		return fmt.Sprintf("%s[%s..%s]", baseExpr, clampedLo, clampedHi), baseTy

	case *StructLitExpr:
		sd := g.structs[ex.TypeName]
		if sd == nil {
			return g.refuseExpr("literal of unknown struct " + ex.TypeName), TypeRef{Name: ex.TypeName}
		}
		g.keepStructs[sd.Name] = true
		vals := g.evalStructLitFieldVals(buf, ind, sd, ex)
		val := fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(vals, ", "))
		g.assertStructInv(buf, ind, ex.Span, sd, val)
		return val, TypeRef{Name: sd.Name}

	case *CallExpr:
		return g.evalCallExpr(buf, ind, ex)

	case *QuantExpr:
		return g.specQuantExpr(ex), TypeRef{Name: "bool"}
	}
	return g.refuseExpr(fmt.Sprintf("expression form %T", e)), TypeRef{Name: "i64"}
}

// coerceNarrowInt converts a value to the number type it is stored in: wraps ints, rounds to f32.
func (g *vipergen) coerceNarrowInt(srcExpr Expr, valExpr, srcTy, dstTy string) string {
	if isViperFloatType(dstTy) && (isViperFloatType(srcTy) || isViperIntType(srcTy)) {
		g.needFloat = true
		return viperToFloat(valExpr, srcTy, dstTy)
	}
	if isViperFloatType(srcTy) && isViperIntType(dstTy) {
		return fmt.Sprintf("%s(%s)", viperFloatToIntFn(dstTy), valExpr)
	}
	if g.inGhost || !isViperIntType(dstTy) {
		return valExpr
	}
	if srcTy != "" && (srcTy == dstTy || viperIsWideningIntCast(srcTy, dstTy)) {
		return valExpr
	}
	if lit, ok := srcExpr.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, dstTy) {
		return valExpr
	}
	g.needWrap = true
	return fmt.Sprintf("%s(%s)", viperIntWrapFn(dstTy), valExpr)
}

// flowInto converts a value to the type of the variable, field, element, parameter or result it is
// stored in, and checks that a Mutex/Chan promise is the same on both sides.
func (g *vipergen) flowInto(buf *bytes.Buffer, ind string, sp Span, src Expr, v string, srcTy, dstTy TypeRef) string {
	if dstTy.Name == "" {
		dstTy = srcTy
	}
	g.assertWhole(buf, ind, src, v, srcTy)
	g.checkResourceFlow(buf, ind, sp, v, srcTy, dstTy)
	if dstTy.Name == "Func" && len(dstTy.FnContracts) > 0 && src != nil {
		g.checkFuncFlow(buf, ind, sp, src, dstTy, "value")
	}
	if _, isIface := g.ifaces[dstTy.Name]; isIface && srcTy.Name != "" && srcTy.Name != dstTy.Name {
		if srcTy.Name == "nil" {
			return g.viperDefaultVal(dstTy)
		}
		return g.boxInterfaceVal(v, srcTy, dstTy.Name)
	}
	return g.coerceNarrowInt(src, v, srcTy.Name, dstTy.Name)
}

func (g *vipergen) snapshotExprVal(buf *bytes.Buffer, ind, prefix, exprStr string, ty TypeRef) string {
	vt := g.viperType(ty)
	if vt == "" {
		vt = "Int"
	}
	tmp := g.freshTmp(prefix)
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, vt)
	fmt.Fprintf(buf, "%s%s := %s\n", ind, tmp, exprStr)
	return tmp
}

// evalArgsInOrder evaluates arguments strictly left to right: a value is saved to a temporary
// whenever a later argument could change what it was read from.
func (g *vipergen) evalArgsInOrder(buf *bytes.Buffer, ind string, args []CallArg) ([]string, []TypeRef) {
	vals, tys := make([]string, len(args)), make([]TypeRef, len(args))
	for i, a := range args {
		vals[i], tys[i] = g.evalExpr(buf, ind, a.Expr)
		if !isLiteralExpr(a.Expr) && g.anyArgMayMutate(args[i+1:]) {
			vals[i] = g.snapshotExprVal(buf, ind, "arg", vals[i], tys[i])
		}
	}
	return vals, tys
}

func isLiteralExpr(e Expr) bool {
	switch e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr, *FnLitExpr:
		return true
	}
	return false
}

func (g *vipergen) anyArgMayMutate(args []CallArg) bool {
	for _, a := range args {
		if g.exprMayMutate(a.Expr) {
			return true
		}
	}
	return false
}

// placeNeedsFreeze reports whether re-evaluating a place at write-back could hit another location.
func (g *vipergen) placeNeedsFreeze(place Expr) bool {
	switch p := place.(type) {
	case *FieldExpr:
		return g.placeNeedsFreeze(p.X)
	case *IndexExpr:
		return p.BaseExpr != nil
	case *IdentExpr:
		return false
	}
	return true
}

// holdExpr evaluates e once into a temporary and returns an expression that names it.
func (g *vipergen) holdExpr(buf *bytes.Buffer, ind, prefix string, e Expr) Expr {
	if isLiteralExpr(e) {
		return e
	}
	if id, ok := e.(*IdentExpr); ok {
		if entry, found := g.lookupVarEntry(id.Name); found && entry.isTemp {
			return e
		}
	}
	v, ty := g.evalExpr(buf, ind, e)
	tmp := g.snapshotExprVal(buf, ind, prefix, v, ty)
	g.scopes[len(g.scopes)-1][tmp] = viperVarEntry{aionName: tmp, vName: tmp, ty: ty, isRef: ty.Name == "Ref", refType: ty.DType, isTemp: true}
	return &IdentExpr{Name: tmp, Span: e.exprSpan()}
}

// freezeIndexes evaluates only the index expressions of a place, in source order. The place
// itself is located later, after the remaining operands have run.
func (g *vipergen) freezeIndexes(buf *bytes.Buffer, ind string, place Expr) Expr {
	switch p := place.(type) {
	case *FieldExpr:
		np := *p
		np.X = g.freezeIndexes(buf, ind, p.X)
		return &np
	case *IndexExpr:
		np := *p
		if p.BaseExpr != nil {
			np.BaseExpr = g.freezeIndexes(buf, ind, p.BaseExpr)
		}
		np.Index = g.holdExpr(buf, ind, "pidx", p.Index)
		return &np
	}
	return place
}

// freezePlace evaluates the index and Ref parts of an assignable place once and returns an
// equivalent place over temporaries, so reading it and writing it back hit the same location.
func (g *vipergen) freezePlace(buf *bytes.Buffer, ind string, place Expr) Expr {
	hold := func(prefix string, e Expr) Expr { return g.holdExpr(buf, ind, prefix, e) }
	switch p := place.(type) {
	case *FieldExpr:
		x := p.X
		ty, ok := g.exprType(p.X)
		if !ok {
			ty = g.inferSpecExprType(p.X)
		}
		if _, isID := p.X.(*IdentExpr); ty.Name == "Ref" && !isID {
			x = hold("pbase", p.X)
		} else {
			x = g.freezePlace(buf, ind, p.X)
		}
		return &FieldExpr{X: x, Field: p.Field, Span: p.Span, FieldSpan: p.FieldSpan}
	case *IndexExpr:
		np := *p
		if p.BaseExpr != nil {
			np.BaseExpr = g.freezePlace(buf, ind, p.BaseExpr)
		}
		np.Index = hold("pidx", p.Index)
		return &np
	}
	return place
}

func (g *vipergen) evalStructLitFieldVals(buf *bytes.Buffer, ind string, sd *StructDecl, sl *StructLitExpr) []string {
	vals := make([]string, len(sd.Fields))
	set := make([]bool, len(sd.Fields))
	idxByName := map[string]int{}
	for i, fld := range sd.Fields {
		idxByName[fld.Name] = i
	}
	for i, litFld := range sl.Fields {
		val, valTy := g.evalExpr(buf, ind, litFld.Value)
		targetIdx := -1
		if litFld.Name != "" {
			if idx, ok := idxByName[litFld.Name]; ok {
				targetIdx = idx
			}
		} else if i < len(sd.Fields) {
			targetIdx = i
		}
		if targetIdx >= 0 {
			fldTy := sd.Fields[targetIdx].Type
			val = g.flowInto(buf, ind, sl.Span, litFld.Value, val, valTy, fldTy)
			for j := i + 1; j < len(sl.Fields); j++ {
				if g.exprMayMutate(sl.Fields[j].Value) {
					val = g.snapshotExprVal(buf, ind, "sf", val, fldTy)
					break
				}
			}
			vals[targetIdx] = val
			set[targetIdx] = true
		}
	}
	for i, fld := range sd.Fields {
		if !set[i] {
			vals[i] = g.viperDefaultVal(fld.Type)
			g.assertZero(buf, ind, sl.Span, fld.Type, "")
			// A Mutex left out of the literal reads as the zero value, so zero must keep its promise.
			if fld.Type.Name == "Mutex" && fld.Type.ResourceInv != nil {
				g.assertResourceInit(buf, ind, sl.Span, fld.Type, g.viperDefaultVal(g.resourceElemType(fld.Type)))
			}
		}
	}
	return vals
}

// assertStructInv checks a struct's declared invariant where a value of it is built.
func (g *vipergen) assertStructInv(buf *bytes.Buffer, ind string, sp Span, sd *StructDecl, val string) {
	if len(sd.Invariants) == 0 || buf == nil {
		return
	}
	g.markVprLine(buf, "fn", sp, "invariant", "", nil)
	fmt.Fprintf(buf, "%sassert %s(%s) // struct_inv\n", ind, viperStructInvFn(sd.Name), val)
}

// someFunc is a function that is not nil; the zero value of a function type is nil.
func (g *vipergen) someFunc() string {
	g.needDomains["AionFunc"] = true
	g.needDefaultFns["AionFunc"] = true
	return "__aion_some_AionFunc()"
}

// nilValue is `nil` as a value of the type it is stored in or compared with.
func (g *vipergen) nilValue(ex *NilLitExpr) string {
	if ty := g.file.ExprTypes[ex]; ty.Name == "Slice" || ty.Name == "Map" || ty.Name == "Chan" || ty.Name == "Mutex" || ty.Name == "Func" {
		return g.viperDefaultVal(ty)
	}
	return "null"
}

// nilTest is `x == nil` or `x != nil` for a type that is no Viper reference, or "".
// An empty slice and a nil one are the same sequence here: code gets an open answer, a contract none.
func (g *vipergen) nilTest(buf *bytes.Buffer, ind string, ex *BinaryExpr, v string) string {
	lit, ok := ex.Right.(*NilLitExpr)
	if !ok {
		lit, ok = ex.Left.(*NilLitExpr)
	}
	if !ok || ex.Op != "==" && ex.Op != "!=" {
		return ""
	}
	not := strings.TrimSuffix(ex.Op, "=")
	if not == "=" {
		not = ""
	}
	name := g.file.ExprTypes[lit].Name
	if g.ifaces[name] != nil {
		name = "interface"
	}
	switch name {
	case "Func":
		g.someFunc()
		return fmt.Sprintf("(%saionFuncIsNil(%s))", not, v)
	case "Slice", "Map", "Chan", "Mutex", "interface":
		if buf == nil {
			return g.opaqueSpec()
		}
		tmp := g.freshTmp("nil")
		fmt.Fprintf(buf, "%svar %s: Bool\n", ind, tmp)
		return tmp
	}
	return ""
}

// compareStructs is `l == r` or `l != r` of two structs, else "".
func (g *vipergen) compareStructs(ex *BinaryExpr, l, r string, ty TypeRef) string {
	if g.structs[ty.Name] == nil || ex.Op != "==" && ex.Op != "!=" {
		return ""
	}
	eq := g.structEq(l, r, ty.Name)
	if ex.Op == "!=" {
		return "(!" + eq + ")"
	}
	return eq
}

func (g *vipergen) evalBinaryExpr(buf *bytes.Buffer, ind string, ex *BinaryExpr) (string, TypeRef) {
	// Short-circuit logical operators (SPEC.md §3.5): guard RHS checks under LHS outcome!
	if ex.Op == "&&" || ex.Op == "||" || ex.Op == "==>" {
		lv, lty := g.evalExpr(buf, ind, ex.Left)
		lb := g.ensureBoolExpr(lv, lty)
		if !g.exprNeedsStmts(ex.Right) {
			rv, rty := g.evalExpr(buf, ind, ex.Right)
			rb := g.ensureBoolExpr(rv, rty)
			return fmt.Sprintf("((%s) %s (%s))", lb, ex.Op, rb), TypeRef{Name: "bool"}
		}
		tmp := g.freshTmp("sc")
		fmt.Fprintf(buf, "%svar %s: Bool\n", ind, tmp)
		switch ex.Op {
		case "&&":
			fmt.Fprintf(buf, "%sif (%s) {\n", ind, lb)
			rv, rty := g.evalExpr(buf, ind+"  ", ex.Right)
			fmt.Fprintf(buf, "%s  %s := %s\n", ind, tmp, g.ensureBoolExpr(rv, rty))
			fmt.Fprintf(buf, "%s} else {\n%s  %s := false\n%s}\n", ind, ind, tmp, ind)
		case "||":
			fmt.Fprintf(buf, "%sif (%s) {\n%s  %s := true\n%s} else {\n", ind, lb, ind, tmp, ind)
			rv, rty := g.evalExpr(buf, ind+"  ", ex.Right)
			fmt.Fprintf(buf, "%s  %s := %s\n%s}\n", ind, tmp, g.ensureBoolExpr(rv, rty), ind)
		case "==>":
			fmt.Fprintf(buf, "%sif (%s) {\n", ind, lb)
			rv, rty := g.evalExpr(buf, ind+"  ", ex.Right)
			fmt.Fprintf(buf, "%s  %s := %s\n", ind, tmp, g.ensureBoolExpr(rv, rty))
			fmt.Fprintf(buf, "%s} else {\n%s  %s := true\n%s}\n", ind, ind, tmp, ind)
		}
		return tmp, TypeRef{Name: "bool"}
	}

	lv, lty := g.evalExpr(buf, ind, ex.Left)
	// Preserve strict left-to-right evaluation order when RHS may mutate locals/heap:
	// snapshot LHS into a fresh temporary BEFORE evaluating RHS!
	if g.exprMayMutate(ex.Right) {
		lv = g.snapshotExprVal(buf, ind, "lhs", lv, lty)
	}
	rv, rty := g.evalExpr(buf, ind, ex.Right)
	side := lv
	if lty.Name == "nil" {
		side = rv
	}
	if t := g.nilTest(buf, ind, ex, side); t != "" {
		return t, TypeRef{Name: "bool"}
	}

	// String concatenation (`a + b`) and comparisons
	if lty.Name == "str" || rty.Name == "str" {
		g.needStr = true
		switch ex.Op {
		case "+":
			return fmt.Sprintf("strCat(%s, %s)", lv, rv), TypeRef{Name: "str"}
		case "==", "!=":
			return fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv), TypeRef{Name: "bool"}
		case "<":
			return fmt.Sprintf("strLt(%s, %s)", lv, rv), TypeRef{Name: "bool"}
		case "<=":
			return fmt.Sprintf("(strLt(%s, %s) || %s == %s)", lv, rv, lv, rv), TypeRef{Name: "bool"}
		case ">":
			return fmt.Sprintf("strLt(%s, %s)", rv, lv), TypeRef{Name: "bool"}
		case ">=":
			return fmt.Sprintf("(strLt(%s, %s) || %s == %s)", rv, lv, lv, rv), TypeRef{Name: "bool"}
		}
	}

	// Floating-point ops (SPEC.md §3.4 NaN-safe Flt domain)
	if isViperFloatType(lty.Name) || isViperFloatType(rty.Name) {
		g.needFloat = true
		if res, ty, ok := viperFloatBinary(ex.Op, lv, lty.Name, rv, rty.Name); ok {
			return res, TypeRef{Name: ty}
		}
		return g.refuseExpr("float operator " + ex.Op), TypeRef{Name: "bool"}
	}

	if t := g.compareStructs(ex, lv, rv, lty); t != "" {
		return t, TypeRef{Name: "bool"}
	}

	// Comparisons over ints / bools / Refs / ADTs
	switch ex.Op {
	case "==", "!=", "<", "<=", ">", ">=":
		return fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv), TypeRef{Name: "bool"}
	}

	// Checked trapping integer arithmetic & shifts (SPEC.md §3.1 & §3.3), read from f.Meaning.
	am := g.meaning.Arith[ex]
	intTy := g.resolvedIntType(ex, lty, rty)
	shift := ex.Op == "<<" || ex.Op == ">>"
	if am != nil && isViperIntType(am.IntType) && !shift {
		intTy = am.IntType
	}
	wPred := viperIntWidthPred(intTy)
	if wPred == "" {
		wPred = "inI64"
		intTy = "i64"
	}

	switch ex.Op {
	case "+", "-", "*":
		exprStr := fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv)
		if g.opts.CheckOverflow && !g.inGhost && (am == nil || (am.Mode == ArithChecked && am.OverflowCheck != nil)) {
			g.markVprLine(buf, "fn", ex.Span, "overflow", intTy, ex)
			fmt.Fprintf(buf, "%sassert %s(%s) // overflow\n", ind, wPred, exprStr)
		}
		return exprStr, TypeRef{Name: intTy}
	case "/":
		g.needDiv = true
		if g.opts.CheckOverflow {
			if am == nil || am.DivZeroCheck != nil {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert (%s) != 0 // div0\n", ind, rv)
			}
			if (am == nil && isViperSignedInt(intTy)) || (am != nil && am.OverflowCheck != nil) {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert !((%s) == %s && (%s) == -1) // overflow: MIN / -1\n", ind, lv, viperIntMinLit(intTy), rv)
			}
		}
		return fmt.Sprintf("aionDiv(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "%":
		g.needDiv = true
		if g.opts.CheckOverflow {
			if am == nil || am.DivZeroCheck != nil {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert (%s) != 0 // div0\n", ind, rv)
			}
			if am != nil && am.OverflowCheck != nil {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert !((%s) == %s && (%s) == -1) // overflow: MIN %% -1\n", ind, lv, viperIntMinLit(intTy), rv)
			}
		}
		return fmt.Sprintf("aionRem(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "<<":
		shiftTy := intTy
		g.needBitwise = true
		if g.opts.CheckOverflow && (am == nil || am.ShiftCheck != nil) {
			g.markVprLine(buf, "fn", ex.Span, "shift", shiftTy, ex)
			fmt.Fprintf(buf, "%sassert 0 <= (%s) && (%s) < 64 // shift\n", ind, rv, rv)
		}
		g.needWrap = true
		return fmt.Sprintf("%s(aionShl(%s, %s))", viperIntWrapFn(shiftTy), lv, rv), TypeRef{Name: shiftTy}
	case ">>":
		shiftTy := intTy
		g.needBitwise = true
		if g.opts.CheckOverflow && (am == nil || am.ShiftCheck != nil) {
			g.markVprLine(buf, "fn", ex.Span, "shift", shiftTy, ex)
			fmt.Fprintf(buf, "%sassert 0 <= (%s) && (%s) < 64 // shift\n", ind, rv, rv)
		}
		return fmt.Sprintf("aionShr(%s, %s)", lv, rv), TypeRef{Name: shiftTy}
	case "&":
		g.needBitwise = true
		return fmt.Sprintf("aionBitAnd(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "|":
		g.needBitwise = true
		return fmt.Sprintf("aionBitOr(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "^":
		g.needBitwise = true
		return fmt.Sprintf("aionBitXor(%s, %s)", lv, rv), TypeRef{Name: intTy}
	}
	return fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv), TypeRef{Name: intTy}
}

func (g *vipergen) evalCallExpr(buf *bytes.Buffer, ind string, ex *CallExpr) (string, TypeRef) {
	// 1. Enum payload constructor `Enum.Variant(val)`
	if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
		ename := ex.Callee[:dot]
		vname := ex.Callee[dot+1:]
		if ed, ok := g.enums[ename]; ok {
			g.keepEnums[ed.Name] = true
			if len(ex.Args) == 1 {
				av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
				for _, v := range ed.Variants {
					if v.Name == vname && v.HasType {
						av = g.flowInto(buf, ind, ex.Span, ex.Args[0].Expr, av, aty, v.Type)
					}
				}
				return fmt.Sprintf("%s(%s)", viperEnumCtor(ed.Name, vname), av), TypeRef{Name: ed.Name}
			}
			return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, vname)), TypeRef{Name: ed.Name}
		}
	}

	// 2. Capability ticket or interface dot-calls (`r.range(1, 7)`, `os.io()`, `iface.area()`)
	if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
		if _, isDirectFn := g.funcs[ex.Callee]; !isDirectFn {
			recvName := ex.Callee[:dot]
			methName := ex.Callee[dot+1:]
			if entry, ok := g.lookupVarEntry(recvName); ok {
				if isCapType(entry.ty.Name) {
					if g.inGhost {
						g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
						fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke capability method %q\n", ind, ex.Callee)
					}
					if res, ty, ok2 := g.emitCapMethodCall(buf, ind, recvName, entry.ty.Name, methName, ex.Args, ex.Span); ok2 {
						return res, ty
					}
				}
				if iface, isIface := g.ifaces[entry.ty.Name]; isIface {
					if g.inGhost {
						g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
						fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke potentially non-terminating interface method %q\n", ind, ex.Callee)
					}
					if res, ty, ok2 := g.emitIfaceMethodCall(buf, ind, recvName, iface, methName, ex.Args, ex.Span); ok2 {
						return res, ty
					}
				}
			}
		}
	}

	// 3. Builtins; a package's own function of that name wins
	if g.funcs[ex.Callee] == nil {
		if res, ty, ok := g.emitBuiltinCall(buf, ind, ex); ok {
			return res, ty
		}
	}

	// 4. Known local/imported Aion function or method
	var callee *FnDecl
	if fn, ok := g.file.ResolvedCalls[ex]; ok && fn != nil {
		callee = fn
	} else {
		callee = g.funcs[ex.Callee]
	}
	if callee != nil && callee.Pkg == preludeOriginPkg {
		return g.refuseExprAt(ex.Span, "Weak[T]"), callee.RetType
	}
	if callee != nil {
		g.recordClosureArgChecks(buf, ind, callee, ex)
		if callee.Ghost && callee.Attr == "pure" {
			g.pureSpecFns[callee.Name] = callee
			evalArgs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			return fmt.Sprintf("pfn_%s(%s)", viperSanitizeRaw(callee.Name), strings.Join(evalArgs, ", ")), callee.RetType
		}
		vals, tys := g.emitFnCallMulti(buf, ind, callee, ex)
		if len(vals) == 0 {
			return "", TypeRef{Name: "void"}
		}
		return vals[0], tys[0]
	}

	// 5. Indirect call via local closure / function value variable (`cb(x)`)
	if entry, ok := g.lookupVarEntry(ex.Callee); ok && entry.ty.Name == "Func" {
		// If statically bound to a known pure single-return FnLitExpr (no ByRef captures), inline it
		// using ByVal capture values snapshotted at closure creation time!
		if fl, hasLit := g.fnLitBindings[ex.Callee]; hasLit && len(fl.Params) == len(ex.Args) {
			hasByRef := false
			for _, ci := range fl.Captures {
				if ci.ByRef {
					hasByRef = true
					break
				}
			}
			if !hasByRef {
				if rv, rty, okInline := g.tryInlineClosureCall(buf, ind, fl, ex.Args, g.fnLitCaptures[ex.Callee]); okInline {
					return rv, rty
				}
			}
		}
		// Phase 12C: If the Func type carries `requires`/`ensures` contracts, emit contract-bearing indirect stub!
		if g.inGhost {
			g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
			fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke potentially non-terminating indirect call %q\n", ind, ex.Callee)
		}
		if len(entry.ty.FnContracts) > 0 {
			rv, rty := g.emitContractedClosureCallStub(buf, ind, entry, ex)
			g.forgetAfterIndirect(buf, ind)
			return rv, rty
		}
		// Conservative abstract indirect call stub.
		evalArgs := []string{entry.vName}
		params := []viperTypedParam{{name: "_fn", vtype: "AionFunc"}}
		var sigParts []string
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			pt := atys[i]
			if i < len(entry.ty.FnParams) && entry.ty.FnParams[i].Name != "" {
				pt = entry.ty.FnParams[i]
				av = g.flowInto(buf, ind, ex.Span, ex.Args[i].Expr, av, atys[i], pt)
			}
			evalArgs = append(evalArgs, av)
			vt := g.viperType(pt)
			if vt == "" {
				vt = "Int"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
			sigParts = append(sigParts, viperTypeTag(vt))
		}
		retTy := TypeRef{Name: "i64"}
		if entry.ty.FnRet != nil {
			retTy = *entry.ty.FnRet
		}
		retVTy := g.viperType(retTy)
		sname := "__aion_call_fn_" + strings.Join(sigParts, "_") + "_R_" + viperTypeTag(retVTy) + "_" + viperSanitizeRaw(retTy.Name)
		var stubRets []viperTypedParam
		var enss []string
		if retVTy != "" {
			stubRets = []viperTypedParam{{name: "_res", vtype: retVTy}}
			if wp := viperIntWidthPred(retTy.Name); wp != "" {
				enss = append(enss, fmt.Sprintf("%s(_res)", wp))
			}
		}
		g.ensureStub(viperStubDecl{
			name:    sname,
			params:  params,
			returns: stubRets,
			ensures: enss,
		})
		if retVTy == "" {
			fmt.Fprintf(buf, "%s%s(%s)\n", ind, sname, strings.Join(evalArgs, ", "))
			g.forgetAfterIndirect(buf, ind)
			return "", TypeRef{Name: "void"}
		}
		tmp := g.freshTmp("fn")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, retVTy)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
		g.forgetAfterIndirect(buf, ind)
		return tmp, retTy
	}

	// 6. Ambient / runtime / extern fallback stub (never undeclared!)
	if g.inGhost {
		g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
		fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke opaque/unknown function %q\n", ind, ex.Callee)
	}
	v, ty := g.emitOpaqueCallStub(buf, ind, ex)
	if strings.Contains(ex.Callee, ".") {
		g.forgetAfterIndirect(buf, ind) // a function held in a struct field
	}
	return v, ty
}

func (g *vipergen) tryInlineClosureCall(buf *bytes.Buffer, ind string, fl *FnLitExpr, args []CallArg, byValSnaps map[string]string) (string, TypeRef, bool) {
	if len(fl.Body) != 1 {
		return "", TypeRef{}, false
	}
	rs, ok := fl.Body[0].(*ReturnStmt)
	if !ok || rs.Value == nil {
		return "", TypeRef{}, false
	}
	evald, tys := g.evalArgsInOrder(buf, ind, args)
	g.pushScope()
	// Bind snapshotted ByVal captures from closure creation site (not live mutated outer vars!).
	for cname, snapVName := range byValSnaps {
		var cty TypeRef
		if outer, okO := g.lookupVarEntry(cname); okO {
			cty = outer.ty
		}
		g.scopes[len(g.scopes)-1][cname] = viperVarEntry{
			aionName: cname,
			vName:    snapVName,
			ty:       cty,
			isRef:    cty.Name == "Ref",
			refType:  cty.DType,
		}
	}
	for i, p := range fl.Params {
		ty := p.Type
		if ty.Name == "" {
			ty = tys[i]
		}
		evald[i] = g.flowInto(buf, ind, fl.Span, args[i].Expr, evald[i], tys[i], ty)
		vt := g.viperType(ty)
		if vt == "" {
			vt = "Int"
		}
		vn := g.declareLocal(p.Name, ty)
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, evald[i])
	}
	for _, ct := range fl.Contracts { // the body is used in place of the call, so ask what a call would
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			g.markVprLine(buf, "fn", ct.Span, "requires", "", ct.Expr)
			fmt.Fprintf(buf, "%sassert %s\n", ind, g.specExpr(ct.Expr))
		}
	}
	rv, rty := g.evalExpr(buf, ind, rs.Value)
	g.popScope()
	if fl.RetType.Name != "" {
		rv = g.flowInto(buf, ind, rs.Span, rs.Value, rv, rty, fl.RetType)
		rty = fl.RetType
	}
	return rv, rty, true
}

func (g *vipergen) evalMultiExpr(buf *bytes.Buffer, ind string, e Expr, wantN int) ([]string, []TypeRef) {
	cx, ok := e.(*CallExpr)
	if !ok {
		v, ty := g.evalExpr(buf, ind, e)
		return []string{v}, []TypeRef{ty}
	}
	// Multi-return channel receive: `v, ok := chan_recv(ch)` -> `(T, bool)`
	if (cx.Callee == "chan_recv" || cx.Callee == "chan_try_recv" || cx.Callee == "chan_recv_timeout") && wantN == 2 {
		if g.inGhost {
			g.markVprLine(buf, "fn", cx.Span, "decreases", "", cx)
			fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke blocking channel op %q\n", ind, cx.Callee)
		}
		v, okTmp, ty := g.emitChanRecv(buf, ind, cx)
		return []string{v, okTmp}, []TypeRef{ty, {Name: "bool"}}
	}
	var callee *FnDecl
	if fn, ok2 := g.file.ResolvedCalls[cx]; ok2 && fn != nil {
		callee = fn
	} else {
		callee = g.funcs[cx.Callee]
	}
	if callee != nil {
		return g.emitFnCallMulti(buf, ind, callee, cx)
	}
	// Interface multi-return call
	if dot := strings.IndexByte(cx.Callee, '.'); dot > 0 {
		recvName := cx.Callee[:dot]
		methName := cx.Callee[dot+1:]
		if entry, ok2 := g.lookupVarEntry(recvName); ok2 {
			if iface, isIf := g.ifaces[entry.ty.Name]; isIf {
				for idx := range iface.Methods {
					im := &iface.Methods[idx]
					if im.Name == methName && len(im.RetTypes) > 1 {
						if g.inGhost {
							g.markVprLine(buf, "fn", cx.Span, "decreases", "", cx)
							fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke potentially non-terminating interface method %q\n", ind, cx.Callee)
						}
						tmps, _ := g.emitIfaceCallMulti(buf, ind, recvName, iface, im, cx.Args, cx.Span)
						return tmps, im.RetTypes
					}
				}
			}
		}
	}
	v, ty := g.evalExpr(buf, ind, cx)
	return []string{v}, []TypeRef{ty}
}

// emitFnCallMulti invokes a local or certified imported Aion function/method,
// unpacking formal returns and writing back all `mut` value out-parameters!
func (g *vipergen) emitFnCallMulti(buf *bytes.Buffer, ind string, callee *FnDecl, ex *CallExpr) ([]string, []TypeRef) {
	if callee.Imported || callee.ExternABI != "" {
		g.keepImportedFns[callee.Name] = true
	} else {
		g.keepFns[callee.Name] = true
	}
	if g.inGhost {
		if callee.Imported || callee.ExternABI != "" {
			if !callee.Ghost && !callee.IsLemma {
				g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
				fmt.Fprintf(buf, "%sassert false // ghost code cannot call potentially non-terminating imported/extern function %q\n", ind, callee.Name)
			}
		} else if !g.terminatingFns[callee.Name] && fnFirstDecreases(callee) == nil {
			g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
			fmt.Fprintf(buf, "%sassert false // ghost code cannot call non-terminating function %q\n", ind, callee.Name)
		}
	}

	evalArgs := make([]string, 0, len(callee.Params))
	savedMutIdx := map[int]string{}
	type refAutoDerefInfo struct {
		refExpr string
		sd      *StructDecl
	}
	refAutoDeref := map[int]refAutoDerefInfo{}
	// Calls write `mut` arguments back through the same place they were read from.
	places := make([]Expr, len(ex.Args))
	laterHasStmt := make([]bool, len(ex.Args))
	seenStmt := false
	for j := len(ex.Args) - 1; j >= 0; j-- {
		laterHasStmt[j] = seenStmt
		if g.exprMayMutate(ex.Args[j].Expr) {
			seenStmt = true
		}
	}
	evalArg := func(i int, p Param) string {
		argExpr := places[i]
		if g.isMutValueParam(p) && (laterHasStmt[i] || g.placeNeedsFreeze(argExpr)) {
			argExpr = g.freezePlace(buf, ind, argExpr)
		}
		places[i] = argExpr
		// Capture index for `f(mut xs[i])` so writeback uses exact index!
		if g.isMutValueParam(p) {
			if ix, isIdx := argExpr.(*IndexExpr); isIdx {
				var baseExpr string
				var baseTy TypeRef
				if ix.BaseExpr != nil {
					baseExpr, baseTy = g.evalExpr(buf, ind, ix.BaseExpr)
				} else {
					baseExpr = g.lookupVarVName(ix.Base)
					if e, ok := g.lookupVarEntry(ix.Base); ok {
						baseTy = e.ty
					}
				}
				idxV, _ := g.evalExpr(buf, ind, ix.Index)
				idxTmp := g.freshTmp("cidx")
				fmt.Fprintf(buf, "%svar %s: Int\n", ind, idxTmp)
				fmt.Fprintf(buf, "%s%s := %s\n", ind, idxTmp, idxV)
				savedMutIdx[i] = idxTmp
				if baseTy.Name != "Map" && g.opts.CheckOverflow {
					g.markVprLine(buf, "fn", ix.Span, "bounds", "", ix)
					fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, idxTmp, idxTmp, baseExpr)
				}
				return fmt.Sprintf("%s[%s]", baseExpr, idxTmp)
			}
		}
		av, aty := g.evalExpr(buf, ind, argExpr)
		// Auto-deref `Ref[T]` receiver when calling a value/`mut T` method (`h.write(...)`, `h.sum32()`)!
		if aty.Name == "Ref" && aty.DType == p.Type.Name {
			if sd, ok := g.structs[p.Type.Name]; ok {
				g.refStructs[sd.Name] = true
				g.keepStructs[sd.Name] = true
				if g.opts.CheckOverflow {
					g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
					fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, av)
				}
				fExprs := make([]string, len(sd.Fields))
				for fi, fld := range sd.Fields {
					place := fmt.Sprintf("%s.%s", av, viperHeapField(sd.Name, fld.Name))
					fExprs[fi] = g.readRefField(buf, ind, place, sd.Name, fld.Name)
				}
				refAutoDeref[i] = refAutoDerefInfo{refExpr: av, sd: sd}
				av = fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(fExprs, ", "))
			}
		}
		// Coerce concrete struct/Ref into interface domain if parameter expects an interface.
		if _, isIf := g.ifaces[p.Type.Name]; isIf && aty.Name != p.Type.Name {
			g.assertWhole(buf, ind, argExpr, av, aty)
			av = g.boxInterfaceVal(av, aty, p.Type.Name)
		}
		g.checkResourceFlow(buf, ind, ex.Span, av, aty, p.Type)
		// Narrow-int truncation when passing wider/differently-signed int to narrow formal param.
		if !g.isMutValueParam(p) && !p.Ghost && !callee.Ghost {
			av = g.coerceNarrowInt(argExpr, av, aty.Name, p.Type.Name)
		}
		// Keep the value an earlier argument had before later arguments changed its source.
		if laterHasStmt[i] && !g.isMutValueParam(p) {
			snapTy := p.Type
			if snapTy.Name == "" {
				snapTy = aty
			}
			av = g.snapshotExprVal(buf, ind, "arg", av, snapTy)
		}
		return av
	}
	// Values first, left to right; a `mut` place is located after them, only its indexes are not.
	for i, p := range callee.Params {
		if i >= len(ex.Args) {
			evalArgs = append(evalArgs, g.viperDefaultVal(p.Type))
			continue
		}
		places[i] = ex.Args[i].Expr
		if g.isMutValueParam(p) && laterHasStmt[i] {
			places[i] = g.freezeIndexes(buf, ind, places[i])
			evalArgs = append(evalArgs, "")
			continue
		}
		evalArgs = append(evalArgs, evalArg(i, p))
	}
	for i, p := range callee.Params {
		if i < len(ex.Args) && g.isMutValueParam(p) && laterHasStmt[i] {
			evalArgs[i] = evalArg(i, p)
		}
	}

	// Explicit termination measure check for recursive ghost functions & lemmas.
	if g.curFn != nil && callee == g.curFn && g.curFnDecVar != "" && g.curFnDecExpr != nil && len(evalArgs) == len(callee.Params) {
		savedSub := g.quantSubst
		sub := map[string]string{}
		for i, p := range callee.Params {
			sub[p.Name] = "(" + evalArgs[i] + ")"
		}
		g.quantSubst = sub
		g.inSpec = true
		nextDec := g.specExpr(g.curFnDecExpr)
		g.inSpec = false
		g.quantSubst = savedSub
		g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
		fmt.Fprintf(buf, "%sassert (%s) >= 0 && (%s) < %s // termination_decreases\n", ind, nextDec, nextDec, g.curFnDecVar)
	}

	var retTmps []string
	var retTys []TypeRef
	var allLhs []string

	if len(callee.RetTypes) > 1 {
		for _, rt := range callee.RetTypes {
			vt := g.viperType(rt)
			if vt == "" {
				vt = "Int"
			}
			t := g.freshTmp("r")
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, t, vt)
			retTmps = append(retTmps, t)
			retTys = append(retTys, rt)
			allLhs = append(allLhs, t)
		}
	} else if vt := g.viperType(callee.RetType); vt != "" {
		t := g.freshTmp("r")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, t, vt)
		retTmps = append(retTmps, t)
		retTys = append(retTys, callee.RetType)
		allLhs = append(allLhs, t)
	}

	type mutOutBinding struct {
		argIdx int
		tmp    string
	}
	var mutOuts []mutOutBinding
	for i, p := range callee.Params {
		if g.isMutValueParam(p) {
			vt := g.viperType(p.Type)
			if vt == "" {
				vt = "Int"
			}
			t := g.freshTmp("mout")
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, t, vt)
			allLhs = append(allLhs, t)
			mutOuts = append(mutOuts, mutOutBinding{argIdx: i, tmp: t})
		}
	}

	for i, p := range callee.Params {
		if i < len(ex.Args) && !p.Ghost && !callee.Ghost {
			g.readArgLengths(buf, ind, callee, p, evalArgs[i])
		}
	}
	g.markVprLine(buf, "fn", ex.Span, "callee_pre", "", ex)
	vFnName := viperFnIdent(callee.Name)
	if len(allLhs) > 0 {
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, strings.Join(allLhs, ", "), vFnName, strings.Join(evalArgs, ", "))
	} else {
		fmt.Fprintf(buf, "%s%s(%s)\n", ind, vFnName, strings.Join(evalArgs, ", "))
	}

	// Write back every `mut` value out-parameter to its call-site place!
	for _, mo := range mutOuts {
		if rd, isRef := refAutoDeref[mo.argIdx]; isRef {
			for _, fld := range rd.sd.Fields {
				g.storeRefField(buf, ind, rd.refExpr, rd.sd.Name, fld.Name, fmt.Sprintf("%s.%s", mo.tmp, viperADTField(rd.sd.Name, fld.Name)))
			}
			continue
		}
		if mo.argIdx < len(ex.Args) {
			g.emitWritebackWithSavedIdx(buf, ind, places[mo.argIdx], mo.tmp, savedMutIdx[mo.argIdx])
		}
	}
	for _, mo := range mutOuts {
		if mo.argIdx < len(ex.Args) {
			g.assertAround(buf, ind, ex.Span, places[mo.argIdx])
		}
	}
	for i, t := range retTmps {
		g.trackRefOrigin(buf, ind, t, retTys[i])
	}
	if g.mayCallIndirect[callee.Name] {
		g.forgetAfterIndirect(buf, ind)
	}
	return retTmps, retTys
}

func (g *vipergen) boxInterfaceVal(val string, srcTy TypeRef, ifaceName string) string {
	srcVTy := g.viperType(srcTy)
	if srcVTy == "" {
		srcVTy = "Int"
	}
	dstVTy := viperIfaceType(ifaceName)
	g.needDomains[dstVTy] = true
	sname := fmt.Sprintf("__aion_box_%s_to_%s", viperTypeTag(srcVTy), viperSanitizeRaw(ifaceName))
	var requires []string
	if srcVTy == "Ref" && g.ifaceReadsStruct(srcTy.DType, g.ifaces[ifaceName]) {
		sname, requires = "__aion_box_set_Ref_to_"+viperSanitizeRaw(ifaceName), []string{"_v != null"} // the call would stop
	}
	g.ensureStub(viperStubDecl{
		name:     sname,
		isPureFn: true,
		requires: requires,
		params:   []viperTypedParam{{name: "_v", vtype: srcVTy}},
		returns:  []viperTypedParam{{name: "_r", vtype: dstVTy}},
	})
	return fmt.Sprintf("%s(%s)", sname, val)
}

// specExpr lowers pure specification expressions inside `requires`, `ensures`, `invariant`,
// `decreases`, `struct invariant`, and `proof_assert`.
func (g *vipergen) specExpr(e Expr) string {
	if e == nil {
		return "true"
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return strconv.FormatUint(ex.UVal, 10)
		}
		return strconv.FormatInt(ex.Val, 10)
	case *FloatLitExpr:
		return g.floatLitExpr(ex)
	case *BoolLitExpr:
		if ex.Val {
			return "true"
		}
		return "false"
	case *NilLitExpr:
		return g.nilValue(ex)
	case *StrLitExpr:
		g.needStr = true
		return g.emitStrLitExpr(ex.Val)
	case *IdentExpr:
		if g.quantSubst != nil {
			if rep, ok := g.quantSubst[ex.Name]; ok {
				return rep
			}
		}
		if g.inEnsures && g.curFn != nil {
			if len(g.curFn.RetTypes) > 1 {
				switch ex.Name {
				case "r0":
					return "res0"
				case "r1":
					return "res1"
				case "r2":
					return "res2"
				case "r3":
					return "res3"
				}
			} else if ex.Name == "result" {
				return "res0"
			}
		}
		if ex.Name == "result" && g.curFn == nil {
			return "result"
		}
		if g.inOld {
			if inN, ok := g.mutParamIn[ex.Name]; ok {
				return inN
			}
		}
		if g.inEnsures {
			if outN, ok := g.mutParamOut[ex.Name]; ok {
				return outN
			}
		} else {
			if inN, ok := g.mutParamIn[ex.Name]; ok {
				// Inside a loop invariant or proof_assert (body), use the live local variable;
				// inside method `requires`/`decreases`, use `p_in`!
				if entry, ok2 := g.lookupVarEntry(ex.Name); ok2 {
					return entry.vName
				}
				return inN
			}
		}
		if entry, ok := g.lookupVarEntry(ex.Name); ok {
			return entry.vName
		}
		if cv, ok := g.constVals[ex.Name]; ok {
			s, _ := g.constValToViper(cv)
			return s
		}
		return viperVarIdent(ex.Name)

	case *UnaryExpr:
		x := g.specExpr(ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", x)
		}
		if ex.Op == "-" {
			xty := g.inferSpecExprType(ex.X)
			if isViperFloatType(xty.Name) {
				g.needFloat = true
				return fmt.Sprintf("fNeg(%s)", x)
			}
		}
		return fmt.Sprintf("(%s(%s))", ex.Op, x)

	case *BinaryExpr:
		l := g.specExpr(ex.Left)
		r := g.specExpr(ex.Right)
		lty := g.inferSpecExprType(ex.Left)
		rty := g.inferSpecExprType(ex.Right)
		side := l
		if _, ok := ex.Left.(*NilLitExpr); ok {
			side = r
		}
		if t := g.nilTest(nil, "", ex, side); t != "" {
			return t
		}
		if isViperFloatType(lty.Name) || isViperFloatType(rty.Name) {
			g.needFloat = true
			if res, _, ok := viperFloatBinary(ex.Op, l, lty.Name, r, rty.Name); ok {
				return res
			}
		}
		if t := g.compareStructs(ex, l, r, lty); t != "" {
			return t
		}
		switch ex.Op {
		case "+":
			if lty.Name == "str" || rty.Name == "str" {
				g.needStr = true
				return fmt.Sprintf("strCat(%s, %s)", l, r)
			}
		case "==>":
			return fmt.Sprintf("((%s) ==> (%s))", l, r)
		case "/":
			g.needDiv = true
			return fmt.Sprintf("aionDiv(%s, %s)", l, r)
		case "%":
			g.needDiv = true
			return fmt.Sprintf("aionRem(%s, %s)", l, r)
		case "<<":
			g.needBitwise = true
			g.needWrap = true
			shiftTy := bitType(ex.Op, ex.Left, ex.Right, g.inferSpecExprType(ex.Left).Name, "i64")
			return fmt.Sprintf("%s(aionShl(%s, %s))", viperIntWrapFn(shiftTy), l, r)
		case ">>":
			g.needBitwise = true
			return fmt.Sprintf("aionShr(%s, %s)", l, r)
		case "&":
			g.needBitwise = true
			return fmt.Sprintf("aionBitAnd(%s, %s)", l, r)
		case "|":
			g.needBitwise = true
			return fmt.Sprintf("aionBitOr(%s, %s)", l, r)
		case "^":
			g.needBitwise = true
			return fmt.Sprintf("aionBitXor(%s, %s)", l, r)
		}
		return fmt.Sprintf("((%s) %s (%s))", l, ex.Op, r)

	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, isE := g.enums[id.Name]; isE {
				g.keepEnums[ed.Name] = true
				return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, ex.Field))
			}
		}
		if g.inSpec && !g.inRefPredDef {
			if raw, hops, ok := g.specPersistentRefChain(ex); ok {
				return wrapPersistentUnfolding(hops, raw)
			}
		}
		if id, ok := ex.X.(*IdentExpr); ok {
			if refT, isRef := g.refVars[id.Name]; isRef {
				base := g.specExpr(ex.X)
				fldAccess := fmt.Sprintf("%s.%s", base, viperHeapField(refT, ex.Field))
				if g.inSpec && !g.inRefPredDef && !g.refUnfoldedInScope[id.Name] {
					if sd, ok := g.structs[refT]; ok && g.refUsesPredicate(sd) {
						perm := "1/2"
						if g.persistentRefStructs[refT] {
							perm = "wildcard"
						}
						return fmt.Sprintf("(unfolding acc(%s(%s), %s) in (%s))", viperRefInvName(refT), base, perm, fldAccess)
					}
				}
				return fldAccess
			}
		}
		base := g.specExpr(ex.X)
		baseTy := g.inferSpecExprType(ex.X)
		if baseTy.Name == "Ref" {
			fldAccess := fmt.Sprintf("%s.%s", base, viperHeapField(baseTy.DType, ex.Field))
			if g.inSpec && !g.inRefPredDef {
				if sd, ok := g.structs[baseTy.DType]; ok && g.refUsesPredicate(sd) {
					perm := "1/2"
					if g.persistentRefStructs[baseTy.DType] {
						perm = "wildcard"
					}
					return fmt.Sprintf("(unfolding acc(%s(%s), %s) in (%s))", viperRefInvName(baseTy.DType), base, perm, fldAccess)
				}
			}
			return fldAccess
		}
		if sd, ok := g.structs[baseTy.Name]; ok {
			return fmt.Sprintf("%s.%s", base, viperADTField(sd.Name, ex.Field))
		}
		return g.opaqueSpec()

	case *IndexExpr:
		var base string
		var baseTy TypeRef
		if ex.BaseExpr != nil {
			base = g.specExpr(ex.BaseExpr)
			baseTy = g.inferSpecExprType(ex.BaseExpr)
		} else {
			base = g.specExpr(&IdentExpr{Name: ex.Base, Span: ex.Span})
			baseTy = g.inferSpecExprType(&IdentExpr{Name: ex.Base, Span: ex.Span})
		}
		idx := g.specExpr(ex.Index)
		if baseTy.Name == "Map" {
			return fmt.Sprintf("%s[%s]", base, idx)
		}
		return fmt.Sprintf("%s[%s]", base, idx)

	case *QuantExpr:
		return g.specQuantExpr(ex)

	case *CallExpr:
		return g.specCallExpr(ex)
	}
	return g.opaqueSpec()
}

// opaqueSpec stands for a spec term that has no translation; the clause must then not be trusted.
func (g *vipergen) opaqueSpec() string {
	g.needOpaqueSpec = true
	g.opaqueSpecID++
	g.curFnUnsupportedSp = true
	return fmt.Sprintf("__aion_opaque_bool(%d)", g.opaqueSpecID)
}

// specClause lowers a contract clause and reports whether every part of it was translated.
func (g *vipergen) specClause(e Expr) (string, bool) {
	saved := g.curFnUnsupportedSp
	g.curFnUnsupportedSp = false
	s := g.specExpr(e)
	ok := !g.curFnUnsupportedSp
	g.curFnUnsupportedSp = saved
	return s, ok
}

// calleeClause lowers a clause of code that is only called here. A requires that cannot be stated
// makes the call fail; an ensures that cannot be stated promises nothing.
func (g *vipergen) calleeClause(e Expr, isRequires bool) string {
	s, ok := g.specClause(e)
	switch {
	case ok:
		return s
	case isRequires:
		return "false"
	}
	return "true"
}

func (g *vipergen) specQuantExpr(q *QuantExpr) string {
	// Collection form: `forall k, x in s [where W]: P` -> pure Viper `Seq`/`Map` quantifier (ZERO view(s) heap perms!)
	if q.Collection != nil {
		col := g.specExpr(q.Collection)
		colTy := g.inferSpecExprType(q.Collection)
		kVar := viperVarIdent(q.KeyVar)
		valAion := q.ValVar
		if valAion == "" {
			valAion = q.KeyVar
			kVar = "_qk"
		}
		savedSubst := g.quantSubst
		savedTypes := g.quantTypes
		g.quantSubst = map[string]string{}
		g.quantTypes = map[string]TypeRef{}
		for sk, sv := range savedSubst {
			g.quantSubst[sk] = sv
		}
		for sk, sv := range savedTypes {
			g.quantTypes[sk] = sv
		}
		defer func() {
			g.quantSubst = savedSubst
			g.quantTypes = savedTypes
		}()

		if colTy.Name == "Map" {
			kStr, vStr := splitMapKeyVal(colTy.DType)
			kTyRef := parseElemKeyToTypeRef(kStr)
			vTyRef := parseElemKeyToTypeRef(vStr)
			vkTy := g.viperType(kTyRef)
			elemExpr := fmt.Sprintf("%s[%s]", col, kVar)
			g.quantSubst[q.KeyVar] = kVar
			g.quantTypes[q.KeyVar] = kTyRef
			g.quantSubst[valAion] = elemExpr
			g.quantTypes[valAion] = vTyRef
			guard := fmt.Sprintf("%s in domain(%s)", kVar, col)
			if q.Where != nil {
				guard = fmt.Sprintf("(%s) && (%s)", guard, g.specExpr(q.Where))
			}
			body := g.specExpr(q.Body)
			if q.Kind == "exists" {
				return fmt.Sprintf("(exists %s: %s :: { %s } (%s) && (%s))", kVar, vkTy, elemExpr, guard, body)
			}
			return fmt.Sprintf("(forall %s: %s :: { %s } (%s) ==> (%s))", kVar, vkTy, elemExpr, guard, body)
		}

		elemExpr := fmt.Sprintf("%s[%s]", col, kVar)
		elemTy := TypeRef{Name: "i64"}
		if colTy.Name == "Slice" && colTy.DType != "" {
			elemTy = parseElemKeyToTypeRef(colTy.DType)
		} else if colTy.Name == "str" {
			elemTy = TypeRef{Name: "u8"}
		}
		g.quantSubst[q.KeyVar] = kVar
		g.quantTypes[q.KeyVar] = TypeRef{Name: "i64"}
		g.quantSubst[valAion] = elemExpr
		g.quantTypes[valAion] = elemTy
		guard := fmt.Sprintf("0 <= %s && %s < |%s|", kVar, kVar, col)
		if q.Where != nil {
			guard = fmt.Sprintf("(%s) && (%s)", guard, g.specExpr(q.Where))
		}
		body := g.specExpr(q.Body)
		if q.Kind == "exists" {
			return fmt.Sprintf("(exists %s: Int :: { %s } (%s) && (%s))", kVar, elemExpr, guard, body)
		}
		return fmt.Sprintf("(forall %s: Int :: { %s } (%s) ==> (%s))", kVar, elemExpr, guard, body)
	}

	// Typed form: `forall k: T [where W]: P`
	vTy := "Int"
	if q.VarType != nil {
		if vt := g.viperType(*q.VarType); vt != "" {
			vTy = vt
		}
	}
	kv := viperVarIdent(q.KeyVar)
	savedSubst := g.quantSubst
	savedTypes := g.quantTypes
	g.quantSubst = map[string]string{}
	g.quantTypes = map[string]TypeRef{}
	for sk, sv := range savedSubst {
		g.quantSubst[sk] = sv
	}
	for sk, sv := range savedTypes {
		g.quantTypes[sk] = sv
	}
	defer func() {
		g.quantSubst = savedSubst
		g.quantTypes = savedTypes
	}()
	g.quantSubst[q.KeyVar] = kv
	if q.VarType != nil {
		g.quantTypes[q.KeyVar] = *q.VarType
	} else {
		g.quantTypes[q.KeyVar] = TypeRef{Name: "i64"}
	}

	// Matching-loop elimination for shifted sequence quantifiers (e.g. `xs[a] <= xs[a + 1]`):
	// Emitting `{ xs[a] }` when the body also contains `xs[a + 1]` creates an unbounded SMT
	// E-matching loop (`xs[a] -> xs[a+1] -> xs[a+2] -> ...`) that OOMs Z3 4.13/4.16.
	// Rewriting to the logically equivalent two-binder form:
	//   `forall a, __adj_a :: { xs[a], xs[__adj_a] } (__adj_a == a + c && W) ==> P[a+c / __adj_a]`
	// keeps triggers arithmetic-free and 100% loop-free across all Z3 versions.
	if q.Kind == "forall" && vTy == "Int" {
		if delta, loopBases, ok := g.detectShiftedQuantLoop(q.KeyVar, q.Body, q.Where); ok {
			adjAion := "__adj_" + q.KeyVar
			adjVpr := "__adj_" + kv
			g.quantSubst[adjAion] = adjVpr
			g.quantTypes[adjAion] = TypeRef{Name: "i64"}
			rwBody := rewriteShiftedQuantExpr(q.Body, q.KeyVar, delta, adjAion)
			var rwWhere Expr
			if q.Where != nil {
				rwWhere = rewriteShiftedQuantExpr(q.Where, q.KeyVar, delta, adjAion)
			}
			var trigGroups []string
			for _, b := range loopBases {
				trigGroups = append(trigGroups, fmt.Sprintf("{ %s[%s], %s[%s] }", b, kv, b, adjVpr))
			}
			trigStr := strings.Join(trigGroups, " ") + " "
			var adjGuard string
			if delta > 0 {
				adjGuard = fmt.Sprintf("((%s) == (((%s) + (%d))))", adjVpr, kv, delta)
			} else {
				adjGuard = fmt.Sprintf("((%s) == (((%s) - (%d))))", adjVpr, kv, -delta)
			}
			body := g.specExpr(rwBody)
			if rwWhere != nil {
				w := g.specExpr(rwWhere)
				return fmt.Sprintf("(forall %s: Int, %s: Int :: %s((%s) && (%s)) ==> (%s))", kv, adjVpr, trigStr, adjGuard, w, body)
			}
			return fmt.Sprintf("(forall %s: Int, %s: Int :: %s(%s) ==> (%s))", kv, adjVpr, trigStr, adjGuard, body)
		}
	}

	trigs := g.findViperQuantTriggers(q.KeyVar, q.Body, q.Where)
	trigStr := ""
	if len(trigs) > 0 {
		trigStr = "{ " + strings.Join(trigs, ", ") + " } "
	}
	body := g.specExpr(q.Body)
	var out string
	if q.Where != nil {
		w := g.specExpr(q.Where)
		if q.Kind == "exists" {
			out = fmt.Sprintf("(exists %s: %s :: %s(%s) && (%s))", kv, vTy, trigStr, w, body)
		} else {
			out = fmt.Sprintf("(forall %s: %s :: %s(%s) ==> (%s))", kv, vTy, trigStr, w, body)
		}
	} else {
		out = fmt.Sprintf("(%s %s: %s :: %s(%s))", q.Kind, kv, vTy, trigStr, body)
	}
	return out
}

func matchQuantVarOffset(e Expr, aionVar string) (int64, bool) {
	be, ok := e.(*BinaryExpr)
	if !ok {
		return 0, false
	}
	switch be.Op {
	case "+":
		if id, ok := be.Left.(*IdentExpr); ok && id.Name == aionVar {
			if lit, ok := be.Right.(*IntLitExpr); ok && lit.Val != 0 {
				return lit.Val, true
			}
		}
		if id, ok := be.Right.(*IdentExpr); ok && id.Name == aionVar {
			if lit, ok := be.Left.(*IntLitExpr); ok && lit.Val != 0 {
				return lit.Val, true
			}
		}
	case "-":
		if id, ok := be.Left.(*IdentExpr); ok && id.Name == aionVar {
			if lit, ok := be.Right.(*IntLitExpr); ok && lit.Val != 0 {
				return -lit.Val, true
			}
		}
	}
	return 0, false
}

func (g *vipergen) detectShiftedQuantLoop(aionVar string, exprs ...Expr) (int64, []string, bool) {
	directBases := map[string]bool{}
	shiftedBases := map[string]map[int64]bool{}
	var baseOrder []string
	seenOrder := map[string]bool{}

	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IndexExpr:
			var baseStr string
			var baseTy TypeRef
			if x.BaseExpr != nil {
				baseStr = g.specExpr(x.BaseExpr)
				baseTy = g.inferSpecExprType(x.BaseExpr)
			} else {
				baseStr = g.specExpr(&IdentExpr{Name: x.Base})
				baseTy = g.inferSpecExprType(&IdentExpr{Name: x.Base})
			}
			if baseStr != "" && baseTy.Name != "Map" {
				if id, ok := x.Index.(*IdentExpr); ok && id.Name == aionVar {
					directBases[baseStr] = true
					if !seenOrder[baseStr] {
						seenOrder[baseStr] = true
						baseOrder = append(baseOrder, baseStr)
					}
				} else if d, ok := matchQuantVarOffset(x.Index, aionVar); ok {
					if shiftedBases[baseStr] == nil {
						shiftedBases[baseStr] = map[int64]bool{}
					}
					shiftedBases[baseStr][d] = true
				}
			}
			walk(x.BaseExpr)
			walk(x.Index)
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *FieldExpr:
			walk(x.X)
		case *CallExpr:
			for _, a := range x.Args {
				walk(a.Expr)
			}
		}
	}
	for _, e := range exprs {
		walk(e)
	}

	var foundDelta int64
	hasDelta := false
	var loopBases []string
	for _, b := range baseOrder {
		if !directBases[b] || len(shiftedBases[b]) == 0 {
			continue
		}
		for d := range shiftedBases[b] {
			if !hasDelta {
				foundDelta = d
				hasDelta = true
			} else if d != foundDelta {
				// Multiple distinct shifts in one quantifier — leave untouched.
				return 0, nil, false
			}
		}
		loopBases = append(loopBases, b)
	}
	if !hasDelta || len(loopBases) == 0 {
		return 0, nil, false
	}
	return foundDelta, loopBases, true
}

func rewriteShiftedQuantExpr(e Expr, aionVar string, delta int64, adjName string) Expr {
	if e == nil {
		return nil
	}
	if d, ok := matchQuantVarOffset(e, aionVar); ok && d == delta {
		return &IdentExpr{Name: adjName}
	}
	switch x := e.(type) {
	case *BinaryExpr:
		nl := rewriteShiftedQuantExpr(x.Left, aionVar, delta, adjName)
		nr := rewriteShiftedQuantExpr(x.Right, aionVar, delta, adjName)
		if nl == x.Left && nr == x.Right {
			return x
		}
		cp := *x
		cp.Left = nl
		cp.Right = nr
		return &cp
	case *UnaryExpr:
		nx := rewriteShiftedQuantExpr(x.X, aionVar, delta, adjName)
		if nx == x.X {
			return x
		}
		cp := *x
		cp.X = nx
		return &cp
	case *FieldExpr:
		nx := rewriteShiftedQuantExpr(x.X, aionVar, delta, adjName)
		if nx == x.X {
			return x
		}
		cp := *x
		cp.X = nx
		return &cp
	case *IndexExpr:
		nb := rewriteShiftedQuantExpr(x.BaseExpr, aionVar, delta, adjName)
		ni := rewriteShiftedQuantExpr(x.Index, aionVar, delta, adjName)
		if nb == x.BaseExpr && ni == x.Index {
			return x
		}
		cp := *x
		cp.BaseExpr = nb
		cp.Index = ni
		return &cp
	case *CallExpr:
		changed := false
		args := make([]CallArg, len(x.Args))
		for i, a := range x.Args {
			ne := rewriteShiftedQuantExpr(a.Expr, aionVar, delta, adjName)
			if ne != a.Expr {
				changed = true
			}
			args[i] = a
			args[i].Expr = ne
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Args = args
		return &cp
	}
	return e
}

func (g *vipergen) findViperQuantTriggers(aionVar string, exprs ...Expr) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	var mentions func(e Expr) bool
	mentions = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *IdentExpr:
			return x.Name == aionVar
		case *UnaryExpr:
			return mentions(x.X)
		case *BinaryExpr:
			return mentions(x.Left) || mentions(x.Right)
		case *FieldExpr:
			return mentions(x.X)
		case *IndexExpr:
			return mentions(x.BaseExpr) || mentions(x.Index)
		case *CallExpr:
			for _, a := range x.Args {
				if mentions(a.Expr) {
					return true
				}
			}
		}
		return false
	}
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IndexExpr:
			// Viper forbids arithmetic inside quantifier triggers (e.g. `xs[a + 1]` is rejected);
			// only emit direct variable-indexed triggers `xs[a]`!
			if id, isIdent := x.Index.(*IdentExpr); isIdent && id.Name == aionVar {
				var base string
				var baseTy TypeRef
				if x.BaseExpr != nil {
					base = g.specExpr(x.BaseExpr)
					baseTy = g.inferSpecExprType(x.BaseExpr)
				} else {
					base = g.specExpr(&IdentExpr{Name: x.Base})
					baseTy = g.inferSpecExprType(&IdentExpr{Name: x.Base})
				}
				idx := g.specExpr(x.Index)
				if baseTy.Name == "Map" {
					add(fmt.Sprintf("%s in domain(%s)", idx, base))
				} else {
					add(fmt.Sprintf("%s[%s]", base, idx))
				}
				return
			}
			walk(x.BaseExpr)
			walk(x.Index)
		case *CallExpr:
			if (x.Callee == "has" || x.Callee == "map_has" || x.Callee == "map_get") && len(x.Args) == 2 && mentions(x.Args[1].Expr) {
				add(fmt.Sprintf("%s in domain(%s)", g.specExpr(x.Args[1].Expr), g.specExpr(x.Args[0].Expr)))
				return
			}
			for _, a := range x.Args {
				walk(a.Expr)
			}
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *FieldExpr:
			walk(x.X)
		}
	}
	for _, e := range exprs {
		walk(e)
	}
	return out
}

func (g *vipergen) specCallExpr(ex *CallExpr) string {
	switch ex.Callee {
	case "old":
		if len(ex.Args) == 1 {
			// Both halves of the entry state: `mut` values through their p_in copy, heap fields through old().
			savedOld := g.inOld
			g.inOld = true
			res := g.specExpr(ex.Args[0].Expr)
			g.inOld = savedOld
			if g.specTouchesHeap(ex.Args[0].Expr) {
				return fmt.Sprintf("old(%s)", res)
			}
			return res
		}
	case "unchanged":
		if len(ex.Args) == 1 {
			cur := g.specExpr(ex.Args[0].Expr)
			old := g.specCallExpr(&CallExpr{Callee: "old", Args: ex.Args, Span: ex.Span})
			return fmt.Sprintf("((%s) == (%s))", cur, old)
		}
	case "len":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("|%s|", g.specExpr(ex.Args[0].Expr))
		}
	case "cap":
		if len(ex.Args) == 1 {
			g.needCap = true
			g.capSpecID++
			return fmt.Sprintf("aionCap(%d, |%s|)", g.capSpecID, g.specExpr(ex.Args[0].Expr))
		}
	case "f64_is_nan":
		if len(ex.Args) == 1 {
			g.needFloat = true
			return fmt.Sprintf("fIsNaN(%s)", g.specExpr(ex.Args[0].Expr))
		}
	case "f64_is_inf":
		if len(ex.Args) == 1 {
			g.needFloat = true
			return fmt.Sprintf("fIsInf(%s)", g.specExpr(ex.Args[0].Expr))
		}
	case "has":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("(%s in domain(%s))", g.specExpr(ex.Args[1].Expr), g.specExpr(ex.Args[0].Expr))
		}
	case "map_has":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("(%s in domain(%s))", g.specExpr(ex.Args[1].Expr), g.specExpr(ex.Args[0].Expr))
		}
	case "map_get":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("%s[%s]", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr))
		}
	case "ite":
		if len(ex.Args) == 3 {
			return fmt.Sprintf("((%s) ? (%s) : (%s))", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr), g.specExpr(ex.Args[2].Expr))
		}
	case "is_nil":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("(%s == null)", g.specExpr(ex.Args[0].Expr))
		}
	case "str_eq":
		if len(ex.Args) == 2 {
			g.needStr = true
			return fmt.Sprintf("((%s) == (%s))", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr))
		}
	case "str_cmp":
		if len(ex.Args) == 2 {
			g.needStr = true
			av := g.specExpr(ex.Args[0].Expr)
			bv := g.specExpr(ex.Args[1].Expr)
			return fmt.Sprintf("(((%s) == (%s)) ? 0 : (strLt(%s, %s) ? -1 : 1))", av, bv, av, bv)
		}
	case "str_concat":
		if len(ex.Args) == 2 {
			g.needStr = true
			return fmt.Sprintf("strCat(%s, %s)", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr))
		}
	case "sha256_hex":
		if len(ex.Args) == 1 {
			g.needStr = true
			av := g.specExpr(ex.Args[0].Expr)
			sname := "__aion_sha256_hex"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_s", vtype: "Seq[Int]"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
				ensures:  []string{"|result| == 64", "(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))"},
			})
			return fmt.Sprintf("%s(%s)", sname, av)
		}
	case "f32", "f64":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av := g.specExpr(ex.Args[0].Expr)
			aty := g.inferSpecExprType(ex.Args[0].Expr)
			return viperToFloat(av, aty.Name, ex.Callee)
		}
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		if len(ex.Args) == 1 {
			av := g.specExpr(ex.Args[0].Expr)
			aty := g.inferSpecExprType(ex.Args[0].Expr)
			if isViperFloatType(aty.Name) {
				g.needFloat = true
				return fmt.Sprintf("%s(%s)", viperFloatToIntFn(ex.Callee), av)
			}
			if viperIsWideningIntCast(aty.Name, ex.Callee) {
				return av
			}
			g.needWrap = true
			return fmt.Sprintf("%s(%s)", viperIntWrapFn(ex.Callee), av)
		}
	case "owns", "reads", "ownsAll", "readsAll":
		// Pure value types don't need explicit heap permissions in native Viper mode;
		// keep `true` so migrated gnoprove specs remain valid without double-exhale!
		return "true"
	case "view":
		if len(ex.Args) == 1 {
			return g.specExpr(ex.Args[0].Expr)
		}
	case "wrap_add", "wrap_sub", "wrap_mul":
		if len(ex.Args) == 2 {
			g.needWrap = true
			op := "+"
			if ex.Callee == "wrap_sub" {
				op = "-"
			} else if ex.Callee == "wrap_mul" {
				op = "*"
			}
			return fmt.Sprintf("wrapI64((%s) %s (%s))", g.specExpr(ex.Args[0].Expr), op, g.specExpr(ex.Args[1].Expr))
		}
	}
	// Pure Aion function invoked inside a spec: emit pure Viper `pfn_<name>` summary!
	if fn, ok := g.funcs[ex.Callee]; ok {
		g.pureSpecFns[fn.Name] = fn
		args := make([]string, 0, len(ex.Args))
		var outerHops []persistentRefHop
		for _, a := range ex.Args {
			if g.inSpec && !g.inRefPredDef {
				if raw, hops, pok := g.specPersistentRefChain(a.Expr); pok {
					outerHops = append(outerHops, hops...)
					args = append(args, raw)
					continue
				}
			}
			args = append(args, g.specExpr(a.Expr))
		}
		callStr := fmt.Sprintf("pfn_%s(%s)", viperSanitizeRaw(fn.Name), strings.Join(args, ", "))
		if len(outerHops) > 0 {
			return wrapPersistentUnfolding(outerHops, callStr)
		}
		return callStr
	}
	return g.opaqueSpec()
}

// --- Scope, Type & Helper Utilities ---

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type persistentRefHop struct {
	refExpr  string
	structTy string
}

// specPersistentRefChain recognizes a non-empty chain of field accesses rooted at a
// persistent Ref[T] expression (e.g. `y.left`, `y.left.left`, `y.left.right`, `result.height`),
// returning the raw unfolded Viper field path and the outer-to-inner list of predicate hops
// that must be unfolded around any expression (including `pfn_*` calls!) that dereferences
// or requires predicate permission on the leaf.
func (g *vipergen) specPersistentRefChain(e Expr) (rawExpr string, hops []persistentRefHop, ok bool) {
	fe, isFE := e.(*FieldExpr)
	if !isFE {
		return "", nil, false
	}
	if parentRaw, parentHops, pok := g.specPersistentRefChain(fe.X); pok {
		parentTy := g.inferSpecExprType(fe.X)
		if parentTy.Name == "Ref" && g.persistentRefStructs[parentTy.DType] {
			if sd, okS := g.structs[parentTy.DType]; okS && g.refUsesPredicate(sd) {
				hops = append(parentHops, persistentRefHop{refExpr: parentRaw, structTy: parentTy.DType})
				rawExpr = fmt.Sprintf("%s.%s", parentRaw, viperHeapField(parentTy.DType, fe.Field))
				return rawExpr, hops, true
			}
		}
		return "", nil, false
	}
	baseTy := g.inferSpecExprType(fe.X)
	if baseTy.Name != "Ref" || !g.persistentRefStructs[baseTy.DType] {
		return "", nil, false
	}
	sd, okS := g.structs[baseTy.DType]
	if !okS || !g.refUsesPredicate(sd) {
		return "", nil, false
	}
	baseExpr := g.specExpr(fe.X)
	if id, isID := fe.X.(*IdentExpr); !(isID && g.refUnfoldedInScope[id.Name]) {
		hops = append(hops, persistentRefHop{refExpr: baseExpr, structTy: baseTy.DType})
	}
	rawExpr = fmt.Sprintf("%s.%s", baseExpr, viperHeapField(baseTy.DType, fe.Field))
	return rawExpr, hops, true
}

func wrapPersistentUnfolding(hops []persistentRefHop, inner string) string {
	seen := map[string]bool{}
	var uniq []persistentRefHop
	for _, h := range hops {
		key := h.structTy + "|" + h.refExpr
		if !seen[key] {
			seen[key] = true
			uniq = append(uniq, h)
		}
	}
	res := inner
	for i := len(uniq) - 1; i >= 0; i-- {
		h := uniq[i]
		res = fmt.Sprintf("(unfolding acc(%s(%s), wildcard) in (%s))", viperRefInvName(h.structTy), h.refExpr, res)
	}
	return res
}

func (g *vipergen) emitStrLitExpr(raw string) string {
	if len(raw) == 0 {
		return "Seq[Int]()"
	}
	if len(raw) == 1 {
		return fmt.Sprintf("Seq(%d)", raw[0])
	}
	if fn, ok := g.strLits[raw]; ok {
		return fn + "()"
	}
	fn := fmt.Sprintf("__aion_str_%d", len(g.strLitOrder))
	g.strLits[raw] = fn
	g.strLitOrder = append(g.strLitOrder, raw)
	return fn + "()"
}

func (g *vipergen) floatLitExpr(ex *FloatLitExpr) string {
	g.needFloat = true
	if ex.Val == 0 {
		return "fZero()"
	}
	id, ok := g.fltLits[ex.Text]
	if !ok {
		id = len(g.fltLits) + 1
		g.fltLits[ex.Text] = id
	}
	return fmt.Sprintf("fLit(%d)", id)
}

func (g *vipergen) constValToViper(cv constVal) (string, TypeRef) {
	switch cv.kind {
	case ckInt:
		return strconv.FormatInt(cv.ival, 10), TypeRef{Name: "i64"}
	case ckBool:
		if cv.bval {
			return "true", TypeRef{Name: "bool"}
		}
		return "false", TypeRef{Name: "bool"}
	case ckStr:
		g.needStr = true
		return g.emitStrLitExpr(cv.sval), TypeRef{Name: "str"}
	case ckFloat:
		ex, ty := cv.toExpr(Span{}), viperFloatLitTy
		if ce, ok := ex.(*CallExpr); ok {
			ex, ty = ce.Args[0].Expr, ce.Callee
		}
		return viperToFloat(g.floatLitExpr(ex.(*FloatLitExpr)), viperFloatLitTy, ty), TypeRef{Name: ty}
	}
	return g.refuseExpr("constant of unknown kind"), TypeRef{Name: "i64"}
}

// refuse records that the current function (or the unit, outside any function) has no faithful
// translation. runViperBatch then reports it as dropped instead of verified.
func (g *vipergen) refuse(sp Span, reason string) {
	fn, file := g.curFnName(), g.curFnFile
	if g.curFn != nil && sp.Line <= 0 {
		sp = g.curFn.Span
	}
	g.curFnUnsupportedSp = true
	for _, s := range g.skippedFns {
		if s.Func == fn && s.Reason == reason {
			return
		}
	}
	g.skippedFns = append(g.skippedFns, ViperSkippedFn{Func: fn, Reason: reason, File: file, Line: sp.Line, Col: sp.Col})
}

// refuseExpr is refuse for a value position; the returned term only keeps the output well formed.
func (g *vipergen) refuseExpr(reason string) string { return g.refuseExprAt(Span{}, reason) }

func (g *vipergen) refuseExprAt(sp Span, reason string) string {
	g.refuse(sp, reason)
	return "0"
}

func (g *vipergen) pushScope() {
	g.scopes = append(g.scopes, map[string]viperVarEntry{})
}

func (g *vipergen) popScope() {
	if len(g.scopes) > 1 {
		g.scopes = g.scopes[:len(g.scopes)-1]
	}
}

func (g *vipergen) allocUniqueVName(base string) string {
	if !g.usedVNames[base] {
		g.usedVNames[base] = true
		return base
	}
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if !g.usedVNames[cand] {
			g.usedVNames[cand] = true
			return cand
		}
	}
}

func (g *vipergen) declareLocal(aionName string, ty TypeRef) string {
	vn := g.allocUniqueVName(viperVarIdent(aionName))
	g.varToAion[vn] = aionName
	entry := viperVarEntry{
		aionName: aionName,
		vName:    vn,
		ty:       ty,
		isRef:    ty.Name == "Ref",
		refType:  ty.DType,
	}
	g.scopes[len(g.scopes)-1][aionName] = entry
	g.varTypes[aionName] = ty
	if entry.isRef {
		g.refVars[aionName] = entry.refType
	}
	return vn
}

func (g *vipergen) lookupVarEntry(aionName string) (viperVarEntry, bool) {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if e, ok := g.scopes[i][aionName]; ok {
			return e, true
		}
	}
	return viperVarEntry{}, false
}

func (g *vipergen) lookupVarVName(aionName string) string {
	if e, ok := g.lookupVarEntry(aionName); ok {
		return e.vName
	}
	return viperVarIdent(aionName)
}

func (g *vipergen) visibleVarsSorted() []viperVarEntry {
	seen := map[string]bool{}
	var out []viperVarEntry
	for i := len(g.scopes) - 1; i >= 0; i-- {
		for nm, e := range g.scopes[i] {
			if e.isTemp {
				continue
			}
			if !seen[nm] {
				seen[nm] = true
				out = append(out, e)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].vName < out[j].vName })
	return out
}

func (g *vipergen) paramSpecInName(aionName string) string {
	if inN, ok := g.mutParamIn[aionName]; ok {
		return inN
	}
	if e, ok := g.lookupVarEntry(aionName); ok {
		return e.vName
	}
	return viperVarIdent(aionName)
}

func (g *vipergen) freshTmp(prefix string) string {
	g.tmpCounter++
	return fmt.Sprintf("__%s_%d", prefix, g.tmpCounter)
}

func (g *vipergen) freshLabelID() int {
	g.labelCounter++
	return g.labelCounter
}

func (g *vipergen) curFnName() string {
	if g.curFn != nil {
		return g.curFn.Name
	}
	return ""
}

func (g *vipergen) markVprLine(buf *bytes.Buffer, section string, sp Span, kind, intTy string, node any) {
	g.markVprLineAt(buf, section, g.curFnFile, sp, kind, g.curFnName(), intTy, 0, node)
}

func (g *vipergen) markVprLineAt(buf *bytes.Buffer, section, file string, sp Span, kind, fnName, intTy string, invIdx int, node any) {
	if sp.Line <= 0 {
		return
	}
	if file == "" {
		file = g.rootFile
	}
	rawLine := bytes.Count(buf.Bytes(), []byte{'\n'}) + 1
	g.rawLocs = append(g.rawLocs, rawViperLocEntry{
		section: section,
		rawLine: rawLine,
		loc: ViperSourceLoc{
			File:    file,
			Line:    sp.Line,
			Col:     maxInt(1, sp.Col),
			EndCol:  sp.EndCol,
			Kind:    kind,
			Func:    fnName,
			IntType: intTy,
			InvIdx:  invIdx,
			ASTNode: node,
		},
	})
}

func (g *vipergen) exprType(e Expr) (TypeRef, bool) {
	if g.file != nil && g.file.ExprTypes != nil {
		if ty, ok := g.file.ExprTypes[e]; ok && ty.Name != "" {
			return ty, true
		}
	}
	return TypeRef{}, false
}

func (g *vipergen) exprTypeOrI64(e Expr) TypeRef {
	if ty, ok := g.exprType(e); ok {
		return ty
	}
	return TypeRef{Name: "i64"}
}

func (g *vipergen) resolvedIntType(e Expr, fallbacks ...TypeRef) string {
	if ty, ok := g.exprType(e); ok && isViperIntType(ty.Name) {
		return ty.Name
	}
	for _, fb := range fallbacks {
		if isViperIntType(fb.Name) {
			return fb.Name
		}
	}
	return "i64"
}

func (g *vipergen) ensureBoolExpr(expr string, ty TypeRef) string {
	if ty.Name == "bool" {
		return expr
	}
	return fmt.Sprintf("((%s) != 0)", expr)
}

func (g *vipergen) structFieldType(structName, fieldName string) TypeRef {
	if sd, ok := g.structs[structName]; ok {
		for _, fld := range sd.Fields {
			if fld.Name == fieldName {
				return fld.Type
			}
		}
	}
	return TypeRef{Name: "i64"}
}

func (g *vipergen) inferSpecExprType(e Expr) TypeRef {
	if id, ok := e.(*IdentExpr); ok && g.quantTypes != nil {
		if ty, ok2 := g.quantTypes[id.Name]; ok2 {
			return ty
		}
	}
	// The checker calls every float literal f32; keep literals adaptable so `x64 + 0.1` stays f64.
	switch x := e.(type) {
	case *FloatLitExpr:
		return TypeRef{Name: viperFloatLitTy}
	case *UnaryExpr:
		if x.Op == "-" {
			return g.inferSpecExprType(x.X)
		}
	case *BinaryExpr:
		if x.Op == "+" || x.Op == "-" || x.Op == "*" || x.Op == "/" {
			lt, rt := g.inferSpecExprType(x.Left), g.inferSpecExprType(x.Right)
			if isViperFloatType(lt.Name) || isViperFloatType(rt.Name) {
				return TypeRef{Name: viperUnifyFloat(lt.Name, rt.Name)}
			}
		}
	}
	if ty, ok := g.exprType(e); ok {
		return ty
	}
	switch x := e.(type) {
	case *StrLitExpr:
		return TypeRef{Name: "str"}
	case *BoolLitExpr:
		return TypeRef{Name: "bool"}
	case *UnaryExpr:
		if x.Op == "!" {
			return TypeRef{Name: "bool"}
		}
		return g.inferSpecExprType(x.X)
	case *BinaryExpr:
		lt := g.inferSpecExprType(x.Left)
		rt := g.inferSpecExprType(x.Right)
		if x.Op == "+" && (lt.Name == "str" || rt.Name == "str") {
			return TypeRef{Name: "str"}
		}
	case *IdentExpr:
		if x.Name == "result" && g.curFn != nil && g.curFn.RetType.Name != "" {
			return g.curFn.RetType
		}
		if len(x.Name) >= 2 && x.Name[0] == 'r' && g.curFn != nil && len(g.curFn.RetTypes) > 0 {
			if idx, err := strconv.Atoi(x.Name[1:]); err == nil && idx >= 0 && idx < len(g.curFn.RetTypes) {
				return g.curFn.RetTypes[idx]
			}
		}
		if e2, ok := g.lookupVarEntry(x.Name); ok {
			return e2.ty
		}
		if ty, ok := g.varTypes[x.Name]; ok {
			return ty
		}
		if cv, ok := g.constVals[x.Name]; ok {
			switch cv.kind {
			case ckFloat:
				if cv.typ != "" {
					return TypeRef{Name: cv.typ}
				}
				return TypeRef{Name: viperFloatLitTy}
			case ckStr:
				return TypeRef{Name: "str"}
			case ckBool:
				return TypeRef{Name: "bool"}
			}
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return g.inferSpecExprType(x.Args[0].Expr)
		}
		if x.Callee == "f32" || x.Callee == "f64" {
			return TypeRef{Name: x.Callee}
		}
		if x.Callee == "sha256_hex" || x.Callee == "str_concat" || x.Callee == "bytes_to_str" {
			return TypeRef{Name: "str"}
		}
		if rc, ok := g.file.ResolvedCalls[x]; ok && rc != nil && rc.RetType.Name != "" {
			return rc.RetType
		}
		if fn, ok := g.funcs[x.Callee]; ok && fn != nil && fn.RetType.Name != "" {
			return fn.RetType
		}
	case *FieldExpr:
		bt := g.inferSpecExprType(x.X)
		if bt.Name == "Ref" {
			return g.structFieldType(bt.DType, x.Field)
		}
		return g.structFieldType(bt.Name, x.Field)
	case *IndexExpr:
		var bt TypeRef
		if x.BaseExpr != nil {
			bt = g.inferSpecExprType(x.BaseExpr)
		} else {
			bt = g.inferSpecExprType(&IdentExpr{Name: x.Base})
		}
		if bt.Name == "Map" {
			_, vt := g.mapKeyValTypeRefs(bt)
			return vt
		}
		if bt.Name == "Slice" {
			return g.sliceElemTypeRef(bt)
		}
		if bt.Name == "str" {
			return TypeRef{Name: "u8"}
		}
	}
	return TypeRef{Name: "i64"}
}

// specTouchesHeap reports whether a spec expression may read a Ref; unknown forms count as yes.
func (g *vipergen) specTouchesHeap(e Expr) bool {
	if e == nil {
		return false
	}
	if g.inferSpecExprType(e).Name == "Ref" {
		return true
	}
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *NilLitExpr, *StrLitExpr:
		return false
	case *IdentExpr:
		_, ok := g.refVars[x.Name]
		return ok
	case *UnaryExpr:
		return g.specTouchesHeap(x.X)
	case *BinaryExpr:
		return g.specTouchesHeap(x.Left) || g.specTouchesHeap(x.Right)
	case *FieldExpr:
		return g.specTouchesHeap(x.X)
	case *IndexExpr:
		return g.specTouchesHeap(x.BaseExpr) || g.specTouchesHeap(x.Index)
	case *CallExpr:
		for _, a := range x.Args {
			if g.specTouchesHeap(a.Expr) {
				return true
			}
		}
		return false
	}
	return true
}

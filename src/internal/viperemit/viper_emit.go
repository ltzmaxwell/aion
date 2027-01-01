package viperemit

import (
	"bytes"
	"fmt"
	"sort"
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
	// StubOtherLocalFns, when true with non-empty OnlyFns, emits transitive same-package
	// non-@pure callees outside OnlyFns as bodiless stubs with their exact signature and
	// contracts (used by internal whole-package batching and per-function incremental
	// re-verification where every local function is verified in its own batch/cache entry).
	StubOtherLocalFns bool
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
	isTemp       bool // compiler-made temporary: never reassigned, so loops carry no invariant for it
	aionName     string
	vName        string
	ty           TypeRef
	isRef        bool
	isGhost      bool
	refType      string
	okVar        string // Viper Bool local guarding !hasZero channel receive
	refFieldBase string // when initialized from `outer.field` (flat Ref field alias), outer's Viper var name
	refFieldHeap string // Viper heap field name on refFieldBase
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
	if fileUsesArrays(f) {
		return nil, fmt.Errorf("emit-vpr: fixed-size arrays [N]T are not yet supported by the Viper backend")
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
			if !g.opts.StubOtherLocalFns || len(g.opts.OnlyFns) == 0 || g.opts.OnlyFns[fn.Name] {
				g.emittedFns = append(g.emittedFns, fn.Name)
			}
			continue
		}
		if g.opts.StubOtherLocalFns && len(g.opts.OnlyFns) > 0 && !g.opts.OnlyFns[fn.Name] {
			g.emitLocalFnStub(&fnBuf, fn)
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
	for _, mb := range f.MonoBounds {
		for _, b := range mb.Bounds {
			if _, ok := g.ifaces[b.Name]; ok {
				g.keepIfaces[b.Name] = true
			}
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

		if g.isRecursiveStruct(sd.Name) {
			g.emitRecursiveStructWFDomain(buf, sd)
		}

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
		rv := g.specExpr(s.Value)
		if g.curFn != nil && isViperFloatType(g.curFn.RetType.Name) {
			g.needFloat = true
			rv = viperToFloat(rv, g.inferSpecExprType(s.Value).Name, g.curFn.RetType.Name)
		}
		return rv, true
	case *VarDeclStmt:
		if len(rest) == 0 || s.Init == nil {
			return "", false
		}
		initExpr := g.specExpr(s.Init)
		vn := viperVarIdent(s.Name)
		prevTy, hadTy := g.varTypes[s.Name]
		var declTy TypeRef
		if s.Type != nil {
			declTy = *s.Type
		} else if ty, ok := g.file.ExprTypes[s.Init]; ok {
			declTy = ty
		}
		if declTy.Name != "" {
			g.varTypes[s.Name] = declTy
			if isViperFloatType(declTy.Name) {
				g.needFloat = true
				initExpr = viperToFloat(initExpr, g.inferSpecExprType(s.Init).Name, declTy.Name)
			}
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
				if _, _, isVar := g.enumVariantCall(c.Callee); isVar {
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
			_, _, ok = g.enumVariantCall(c.Callee)
			return
		}
		ok = isViperTerminatingBuiltin(c.Callee) || isPureBuiltin(c.Callee)
	}}.stmts(fn.Body)
	return ok
}

// enumVariantCall returns the enum declaration and matching variant if callee is
// an enum variant constructor `Enum.Variant` (and NOT a method declared on that enum).
func (g *vipergen) enumVariantCall(callee string) (*EnumDecl, EnumVariant, bool) {
	dot := strings.IndexByte(callee, '.')
	if dot <= 0 {
		return nil, EnumVariant{}, false
	}
	ed, ok := g.enums[callee[:dot]]
	if !ok || ed == nil {
		return nil, EnumVariant{}, false
	}
	vname := callee[dot+1:]
	for _, v := range ed.Variants {
		if v.Name == vname {
			return ed, v, true
		}
	}
	return nil, EnumVariant{}, false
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
				for _, cl := range g.valueStructRefFieldPermClauses(p, inName) {
					fmt.Fprintf(buf, "  requires %s\n", cl)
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

	// Postconditions: return type bounds, Ref[T] (and enum-wrapped Ref[T]) return predicates, mut out param bounds/invariants, Ref[T] preserved perms.
	if !fn.Ghost {
		if len(fn.RetTypes) > 1 {
			for i, rt := range fn.RetTypes {
				rn := fmt.Sprintf("res%d", i)
				if rt.Name == "Ref" || g.enums[rt.Name] != nil {
					for _, cl := range g.refReturnPermClauses(fn, rt, rn) {
						fmt.Fprintf(buf, "  ensures %s\n", cl)
					}
					for _, cl := range g.refReturnNonNullClauses(fn, rt, rn) {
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
			} else if g.enums[fn.RetType.Name] != nil {
				for _, cl := range g.refReturnPermClauses(fn, fn.RetType, "res0") {
					fmt.Fprintf(buf, "  ensures %s\n", cl)
				}
				for _, cl := range g.refReturnNonNullClauses(fn, fn.RetType, "res0") {
					fmt.Fprintf(buf, "  ensures %s\n", cl)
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
			for _, cl := range g.refParamFrameClauses(fn, p, inName) {
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
		} else if g.isMutValueParam(p) {
			inName := g.paramSpecInName(p.Name)
			outName := g.mutParamOut[p.Name]
			for _, cl := range g.paramClauses(p, outName) {
				if cl == fmt.Sprintf("%s(%s)", viperStructInvFn(p.Type.Name), outName) {
					g.markVprLine(buf, "fn", fn.Span, "exit_rule", "", nil)
				}
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
			for _, cl := range g.valueStructRefFieldPermClauses(p, outName) {
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
			for _, cl := range g.valueStructRefFieldFrameClauses(fn, p, inName, outName) {
				fmt.Fprintf(buf, "  ensures %s\n", cl)
			}
		} else if p.Mode != ModeSink && g.structs[p.Type.Name] != nil {
			inName := g.paramSpecInName(p.Name)
			for _, cl := range g.valueStructRefFieldPermClauses(p, inName) {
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

// emitLocalFnStub emits a same-package function as a bodiless Viper method using the exact
// non-bodiless signature & contract clauses (matching its verified body character-for-character).
func (g *vipergen) emitLocalFnStub(buf *bytes.Buffer, fn *FnDecl) {
	prevGhost := g.inGhost
	g.inGhost = fn.Ghost
	defer func() {
		g.inGhost = prevGhost
		g.curFn = nil
	}()
	g.emitFnSignature(buf, fn, false)
	buf.WriteString("\n")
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
			return g.specExpr(&CallExpr{Callee: "old", Args: []CallArg{{Expr: e}}, Span: e.ExprSpan()})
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

// isRecursiveStruct reports whether struct `name` references itself directly or transitively
// through struct fields, slices, maps, or enum payloads (e.g. `JsonVal`).
func (g *vipergen) isRecursiveStruct(name string) bool {
	visited := map[string]bool{}
	var reaches func(t TypeRef) bool
	reaches = func(t TypeRef) bool {
		switch t.Name {
		case name:
			return true
		case "Slice":
			if t.DType != "" {
				if strings.HasPrefix(t.DType, "Slice:") {
					return reaches(TypeRef{Name: "Slice", DType: strings.TrimPrefix(t.DType, "Slice:")})
				}
				return reaches(TypeRef{Name: t.DType})
			}
			return false
		case "Array":
			if idx := strings.IndexByte(t.DType, ':'); idx >= 0 {
				ek := t.DType[idx+1:]
				if strings.HasPrefix(ek, "Slice:") {
					return reaches(TypeRef{Name: "Slice", DType: strings.TrimPrefix(ek, "Slice:")})
				}
				return reaches(TypeRef{Name: ek})
			}
			return false
		case "Map":
			kTy, vTy := g.mapKeyValTypeRefs(t)
			return reaches(kTy) || reaches(vTy)
		}
		if sd, ok := g.structs[t.Name]; ok {
			if visited["S:"+sd.Name] {
				return false
			}
			visited["S:"+sd.Name] = true
			for _, fld := range sd.Fields {
				if reaches(fld.Type) {
					return true
				}
			}
		}
		if ed, ok := g.enums[t.Name]; ok {
			if visited["E:"+ed.Name] {
				return false
			}
			visited["E:"+ed.Name] = true
			for _, v := range ed.Variants {
				if v.HasType && reaches(v.Type) {
					return true
				}
			}
		}
		return false
	}
	sd := g.structs[name]
	if sd == nil {
		return false
	}
	for _, fld := range sd.Fields {
		if reaches(fld.Type) {
			return true
		}
	}
	return false
}

// emitRecursiveStructWFDomain emits a sound inductive well-formedness predicate `wf_T_<S>`
// for a self-recursive ADT struct so arbitrary-depth `Slice[S]` / `Map[K, S]` extractions
// preserve pure machine/type bounds without finite unrolling loss.
// User `struct invariant` rules are deliberately EXCLUDED from `wf_T_<S>` and emitted as
// separate `inv_<S>(...)` clauses so `sharedClauses` can drop broken invariants safely.
func (g *vipergen) emitRecursiveStructWFDomain(buf *bytes.Buffer, sd *StructDecl) {
	tId := viperTypeIdent(sd.Name)
	ctor := viperADTCtor(sd.Name)
	wfFn := "wf_" + tId

	fieldBounds := func(exprForField func(idx int, fld StructField) string) []string {
		var parts []string
		for i, fld := range sd.Fields {
			fe := exprForField(i, fld)
			parts = append(parts, g.valueTypeBoundsClausesOpts(fld.Type, fe, map[string]bool{}, false)...)
		}
		if len(parts) == 0 {
			return []string{"true"}
		}
		return parts
	}

	elimParts := fieldBounds(func(idx int, fld StructField) string {
		if idx < 0 {
			return "_v"
		}
		return "_v." + viperADTField(sd.Name, fld.Name)
	})
	var ctorParams []string
	var ctorArgs []string
	for i, fld := range sd.Fields {
		pn := fmt.Sprintf("_f%d", i)
		ctorParams = append(ctorParams, fmt.Sprintf("%s: %s", pn, g.viperType(fld.Type)))
		ctorArgs = append(ctorArgs, pn)
	}
	ctorCall := fmt.Sprintf("%s(%s)", ctor, strings.Join(ctorArgs, ", "))
	introParts := fieldBounds(func(idx int, fld StructField) string {
		if idx < 0 {
			return ctorCall
		}
		return fmt.Sprintf("_f%d", idx)
	})

	fmt.Fprintf(buf, "domain WF_%s {\n", tId)
	fmt.Fprintf(buf, "  function %s(_v: %s): Bool\n", wfFn, tId)
	fmt.Fprintf(buf, "  axiom ax_%s_elim {\n    forall _v: %s :: { %s(_v) } %s(_v) ==> (%s)\n  }\n",
		wfFn, tId, wfFn, wfFn, strings.Join(elimParts, " && "))
	if len(ctorParams) > 0 {
		fmt.Fprintf(buf, "  axiom ax_%s_intro {\n    forall %s :: { %s } (%s) ==> %s(%s)\n  }\n",
			wfFn, strings.Join(ctorParams, ", "), ctorCall, strings.Join(introParts, " && "), wfFn, ctorCall)
	} else {
		fmt.Fprintf(buf, "  axiom ax_%s_intro {\n    %s(%s)\n  }\n", wfFn, wfFn, ctorCall)
	}
	buf.WriteString("}\n")
}

func (g *vipergen) valueTypeBoundsClauses(t TypeRef, expr string) []string {
	return g.valueTypeBoundsClausesOpts(t, expr, map[string]bool{}, true)
}

func (g *vipergen) valueTypeBoundsClausesSeen(t TypeRef, expr string, seen map[string]bool) []string {
	return g.valueTypeBoundsClausesOpts(t, expr, seen, true)
}

func (g *vipergen) valueTypeBoundsClausesOpts(t TypeRef, expr string, seen map[string]bool, includeInvs bool) []string {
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
		} else if strings.HasPrefix(t.DType, "Slice:") {
			elem := fmt.Sprintf("%s[__ti]", expr)
			guard := fmt.Sprintf("0 <= __ti && __ti < |%s|", expr)
			innerTy := TypeRef{Name: "Slice", DType: strings.TrimPrefix(t.DType, "Slice:")}
			out = append(out, g.quantifiedTypeBounds("__ti: Int", elem, guard, innerTy, elem, seen, includeInvs, 0)...)
		} else if strings.HasPrefix(t.DType, "Map:") {
			elem := fmt.Sprintf("%s[__ti]", expr)
			guard := fmt.Sprintf("0 <= __ti && __ti < |%s|", expr)
			innerTy := TypeRef{Name: "Map", DType: strings.TrimPrefix(t.DType, "Map:")}
			out = append(out, g.quantifiedTypeBounds("__ti: Int", elem, guard, innerTy, elem, seen, includeInvs, 0)...)
		} else if elemSD, ok := g.structs[t.DType]; ok {
			if g.isRecursiveStruct(elemSD.Name) {
				out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> wf_%s(%s[__ti]))", expr, expr, viperTypeIdent(elemSD.Name), expr))
				if includeInvs && len(elemSD.Invariants) > 0 {
					out = append(out, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> %s(%s[__ti]))", expr, expr, viperStructInvFn(elemSD.Name), expr))
				}
				return out
			}
			elem := fmt.Sprintf("%s[__ti]", expr)
			guard := fmt.Sprintf("0 <= __ti && __ti < |%s|", expr)
			out = append(out, g.quantifiedTypeBounds("__ti: Int", elem, guard, TypeRef{Name: elemSD.Name}, elem, seen, includeInvs, 0)...)
		} else if elemED, ok := g.enums[t.DType]; ok {
			elem := fmt.Sprintf("%s[__ti]", expr)
			guard := fmt.Sprintf("0 <= __ti && __ti < |%s|", expr)
			out = append(out, g.quantifiedTypeBounds("__ti: Int", elem, guard, TypeRef{Name: elemED.Name}, elem, seen, includeInvs, 0)...)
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
		} else if vTy.Name == "Slice" || vTy.Name == "Map" {
			elem := fmt.Sprintf("%s[__mk]", expr)
			guard := fmt.Sprintf("(__mk in domain(%s))", expr)
			out = append(out, g.quantifiedTypeBounds("__mk: "+vk, elem, guard, vTy, elem, seen, includeInvs, 0)...)
		} else if elemED, ok := g.enums[vTy.Name]; ok {
			elem := fmt.Sprintf("%s[__mk]", expr)
			guard := fmt.Sprintf("(__mk in domain(%s))", expr)
			out = append(out, g.quantifiedTypeBounds("__mk: "+vk, elem, guard, TypeRef{Name: elemED.Name}, elem, seen, includeInvs, 0)...)
		} else if elemSD, ok := g.structs[vTy.Name]; ok {
			if g.isRecursiveStruct(elemSD.Name) {
				out = append(out, fmt.Sprintf("(forall __mk: %s :: { %s[__mk] } (__mk in domain(%s)) ==> wf_%s(%s[__mk]))", vk, expr, expr, viperTypeIdent(elemSD.Name), expr))
				if includeInvs && len(elemSD.Invariants) > 0 {
					out = append(out, fmt.Sprintf("(forall __mk: %s :: { %s[__mk] } (__mk in domain(%s)) ==> %s(%s[__mk]))", vk, expr, expr, viperStructInvFn(elemSD.Name), expr))
				}
				return out
			}
			elem := fmt.Sprintf("%s[__mk]", expr)
			guard := fmt.Sprintf("(__mk in domain(%s))", expr)
			out = append(out, g.quantifiedTypeBounds("__mk: "+vk, elem, guard, TypeRef{Name: elemSD.Name}, elem, seen, includeInvs, 0)...)
		}
		return out
	}
	if sd, ok := g.structs[t.Name]; ok {
		if g.isRecursiveStruct(sd.Name) {
			out = append(out, fmt.Sprintf("wf_%s(%s)", viperTypeIdent(sd.Name), expr))
			if includeInvs && len(sd.Invariants) > 0 {
				out = append(out, fmt.Sprintf("%s(%s)", viperStructInvFn(sd.Name), expr))
			}
			return out
		}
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
				out = append(out, g.valueTypeBoundsClausesOpts(fld.Type, fe, seen, includeInvs)...)
			} else if _, isSub := g.structs[fld.Type.Name]; isSub {
				out = append(out, g.valueTypeBoundsClausesOpts(fld.Type, fe, seen, includeInvs)...)
			} else if _, isEnum := g.enums[fld.Type.Name]; isEnum {
				out = append(out, g.valueTypeBoundsClausesOpts(fld.Type, fe, seen, includeInvs)...)
			}
		}
		if includeInvs && len(sd.Invariants) > 0 {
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
			for _, sub := range g.valueTypeBoundsClausesOpts(v.Type, pe, seen, includeInvs) {
				out = append(out, fmt.Sprintf("(%s.is%s ==> %s)", expr, ctor, sub))
			}
		}
	}
	return out
}

// quantifiedTypeBounds recursively emits Viper value-type bound clauses for `elem` of type `t`
// inside an outer quantifier (`qVars`, trigger `trig`, antecedent `guard`), uniformly covering
// ints, strings, slices, maps, structs, and enums (including nested payloads like `[]Enum` with
// struct or `[]str` or nested-enum variants).
func (g *vipergen) quantifiedTypeBounds(qVars, trig, guard string, t TypeRef, elem string, seen map[string]bool, includeInvs bool, depth int) []string {
	if depth > 4 {
		return nil
	}
	var out []string
	if wp := viperIntWidthPred(t.Name); wp != "" {
		out = append(out, fmt.Sprintf("(forall %s :: { %s } %s ==> %s(%s))", qVars, trig, guard, wp, elem))
		return out
	}
	if t.Name == "str" {
		iv := fmt.Sprintf("__tq%d", depth)
		out = append(out, fmt.Sprintf("(forall %s, %s: Int :: { %s[%s] } %s && 0 <= %s && %s < |%s| ==> inU8(%s[%s]))",
			qVars, iv, elem, iv, guard, iv, iv, elem, elem, iv))
		return out
	}
	if t.Name == "Slice" {
		iv := fmt.Sprintf("__tq%d", depth)
		subElem := fmt.Sprintf("%s[%s]", elem, iv)
		subVars := fmt.Sprintf("%s, %s: Int", qVars, iv)
		subGuard := fmt.Sprintf("%s && 0 <= %s && %s < |%s|", guard, iv, iv, elem)
		elemTy := TypeRef{Name: t.DType}
		if strings.HasPrefix(t.DType, "Slice:") {
			elemTy = TypeRef{Name: "Slice", DType: strings.TrimPrefix(t.DType, "Slice:")}
		} else if strings.HasPrefix(t.DType, "Map:") {
			elemTy = TypeRef{Name: "Map", DType: strings.TrimPrefix(t.DType, "Map:")}
		}
		return g.quantifiedTypeBounds(subVars, subElem, subGuard, elemTy, subElem, seen, includeInvs, depth+1)
	}
	if t.Name == "Map" {
		kTy, vTy := g.mapKeyValTypeRefs(t)
		vk := g.viperType(kTy)
		kv := fmt.Sprintf("__tm%d", depth)
		subElem := fmt.Sprintf("%s[%s]", elem, kv)
		subVars := fmt.Sprintf("%s, %s: %s", qVars, kv, vk)
		subGuard := fmt.Sprintf("%s && (%s in domain(%s))", guard, kv, elem)
		return g.quantifiedTypeBounds(subVars, subElem, subGuard, vTy, subElem, seen, includeInvs, depth+1)
	}
	if sd, ok := g.structs[t.Name]; ok {
		if g.isRecursiveStruct(sd.Name) {
			out = append(out, fmt.Sprintf("(forall %s :: { %s } %s ==> wf_%s(%s))", qVars, trig, guard, viperTypeIdent(sd.Name), elem))
			if includeInvs && len(sd.Invariants) > 0 {
				out = append(out, fmt.Sprintf("(forall %s :: { %s } %s ==> %s(%s))", qVars, trig, guard, viperStructInvFn(sd.Name), elem))
			}
			return out
		}
		if seen["S:"+sd.Name] {
			return out
		}
		seen["S:"+sd.Name] = true
		defer delete(seen, "S:"+sd.Name)
		for _, fld := range sd.Fields {
			fe := fmt.Sprintf("%s.%s", elem, viperADTField(sd.Name, fld.Name))
			out = append(out, g.quantifiedTypeBounds(qVars, trig, guard, fld.Type, fe, seen, includeInvs, depth+1)...)
		}
		if includeInvs && len(sd.Invariants) > 0 {
			out = append(out, fmt.Sprintf("(forall %s :: { %s } %s ==> %s(%s))", qVars, trig, guard, viperStructInvFn(sd.Name), elem))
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
			pe := fmt.Sprintf("%s.%s", elem, viperEnumPayload(ed.Name, v.Name))
			subGuard := fmt.Sprintf("%s && %s.is%s", guard, elem, ctor)
			out = append(out, g.quantifiedTypeBounds(qVars, trig, subGuard, v.Type, pe, seen, includeInvs, depth+1)...)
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
		if g.checksRules(buf) && wb.stmt != nil && g.fnRules.Vars[wb.stmt.Name].Written {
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

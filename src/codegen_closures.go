package main

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

func sanitizeCIdent(s string) string {
	r := strings.NewReplacer(":", "_", "-", "_", ">", "_", ",", "__", ".", "__")
	return r.Replace(s)
}

func fnSigKey(paramTys []string, retTy string) string {
	return "fn:" + strings.Join(paramTys, ",") + "->" + retTy
}

func parseFnSig(ty string) ([]string, string) {
	body := strings.TrimPrefix(ty, "fn:")
	idx := strings.Index(body, "->")
	if idx < 0 {
		return nil, "i64"
	}
	pstr := body[:idx]
	rty := body[idx+2:]
	if pstr == "" {
		return nil, rty
	}
	return strings.Split(pstr, ","), rty
}

func fnCType(ty string) string {
	return "AionFn_" + sanitizeCIdent(strings.TrimPrefix(ty, "fn:"))
}

func mapCType(ty string) string {
	switch ty {
	case "map:str:i64":
		return "AionMapStrI64"
	case "map:str:str":
		return "AionMapStrStr"
	}
	return "AionMap_" + sanitizeCIdent(strings.TrimPrefix(ty, "map:"))
}

func chanCType(ty string) string {
	return "AionChan_" + sanitizeCIdent(strings.TrimPrefix(ty, "chan:"))
}

func mutexCType(ty string) string {
	return "AionMutex_" + sanitizeCIdent(strings.TrimPrefix(ty, "mutex:"))
}

func (g *cgen) elemValTyFromKey(v string) string {
	if strings.HasPrefix(v, "Ref:") {
		return "ref:" + strings.TrimPrefix(v, "Ref:")
	}
	if strings.HasPrefix(v, "Slice:") {
		inner := strings.TrimPrefix(v, "Slice:")
		if strings.HasPrefix(inner, "Ref:") {
			return "slice:ref:" + strings.TrimPrefix(inner, "Ref:")
		}
		if strings.HasPrefix(inner, "Chan:") {
			return "slice:chan:" + strings.TrimPrefix(inner, "Chan:")
		}
		if strings.HasPrefix(inner, "Mutex:") {
			return "slice:mutex:" + strings.TrimPrefix(inner, "Mutex:")
		}
		return "slice:" + inner
	}
	if strings.HasPrefix(v, "Map:") {
		return "map:" + strings.TrimPrefix(v, "Map:")
	}
	if strings.HasPrefix(v, "Chan:") {
		return "chan:" + strings.TrimPrefix(v, "Chan:")
	}
	if strings.HasPrefix(v, "Mutex:") {
		return "mutex:" + strings.TrimPrefix(v, "Mutex:")
	}
	if _, ok := g.structs[v]; ok {
		return "struct:" + v
	}
	if _, ok := g.enums[v]; ok {
		return "enum:" + v
	}
	if _, ok := g.ifaces[v]; ok {
		return "iface:" + v
	}
	return v
}

func (g *cgen) mapKeyValTy(mapTy string) (string, string) {
	body := strings.TrimPrefix(mapTy, "map:")
	colon := strings.IndexByte(body, ':')
	if colon < 0 {
		return "str", "i64"
	}
	return body[:colon], g.elemValTyFromKey(body[colon+1:])
}

func (g *cgen) zeroExprFor(ty string) string {
	switch {
	case ty == "i64" || ty == "bool":
		return "0"
	case ty == "f32":
		return "0.0f"
	case ty == "f64":
		return "0.0"
	case ty == "str":
		return `aion_str_lit("")`
	case strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:") || strings.HasPrefix(ty, "chan:") || strings.HasPrefix(ty, "mutex:") || ty == "cap:Dir" || ty == "cap:Rand":
		return "NULL"
	default:
		return fmt.Sprintf("((%s){0})", cType(ty))
	}
}

func (g *cgen) fnValTyOf(t TypeRef) string {
	var ps []string
	for _, pt := range t.FnParams {
		ps = append(ps, g.valTy(pt))
	}
	rt := "i64"
	if t.FnRet != nil {
		rt = g.valTy(*t.FnRet)
	}
	return fnSigKey(ps, rt)
}

func (g *cgen) fnValTyOfDecl(fn *FnDecl) string {
	var ps []string
	for _, p := range fn.Params {
		ps = append(ps, g.valTy(p.Type))
	}
	return fnSigKey(ps, g.valTy(fn.RetType))
}

func (g *cgen) fnValTyOfLit(fl *FnLitExpr) string {
	var ps []string
	for _, p := range fl.Params {
		ps = append(ps, g.valTy(p.Type))
	}
	return fnSigKey(ps, g.valTy(fl.RetType))
}

// collectMapsAndClosures discovers every custom Map[K,V], Chan[T], Mutex[T], custom Slice,
// every distinct fn: signature, every FnLitExpr, and every top-level function referenced as a first-class value.
func (g *cgen) collectMapsAndClosures(f *File, reach map[string]bool) ([]string, []string, []string, []string, []string, []*FnLitExpr, []string) {
	mapSet := map[string]bool{}
	chanSet := map[string]bool{}
	mutexSet := map[string]bool{}
	sliceSet := map[string]bool{}
	sigSet := map[string]bool{}
	wrapSet := map[string]bool{}
	var lits []*FnLitExpr
	g.closID = map[*FnLitExpr]int{}

	addSliceValTy := func(st string) {
		for strings.HasPrefix(st, "slice:") {
			dt := strings.TrimPrefix(st, "slice:")
			isBuiltin := dt == "u8" || dt == "i64" || dt == "f32" || dt == "str" ||
				strings.HasPrefix(dt, "ref:") || strings.HasPrefix(dt, "chan:") || strings.HasPrefix(dt, "mutex:")
			if !isBuiltin {
				if _, isS := g.structs[dt]; !isS {
					if _, isE := g.enums[dt]; !isE {
						if _, isI := g.ifaces[dt]; !isI {
							sliceSet[st] = true
						}
					}
				}
			}
			if strings.HasPrefix(dt, "slice:") {
				st = dt
			} else {
				break
			}
		}
	}

	var addType func(t TypeRef)
	addType = func(t TypeRef) {
		if t.Name == "Slice" {
			addSliceValTy(g.valTy(t))
		}
		if t.Name == "Map" && t.DType != "" && t.DType != "str:i64" && t.DType != "str:str" {
			mapSet["map:"+t.DType] = true
		}
		if t.Name == "Chan" && t.DType != "" {
			chanSet["chan:"+t.DType] = true
		}
		if t.Name == "Mutex" && t.DType != "" {
			mutexSet["mutex:"+t.DType] = true
		}
		if t.Name == "Func" {
			sigSet[g.fnValTyOf(t)] = true
			for _, fp := range t.FnParams {
				addType(fp)
			}
			if t.FnRet != nil {
				addType(*t.FnRet)
			}
		}
		for _, in := range t.Inner {
			if in != nil {
				addType(*in)
			}
		}
	}

	for _, sd := range f.Structs {
		for _, fld := range sd.Fields {
			addType(fld.Type)
		}
	}
	for _, ed := range f.Enums {
		for _, v := range ed.Variants {
			if v.HasType {
				addType(v.Type)
			}
		}
	}
	for _, id := range f.Interfaces {
		for _, m := range id.Methods {
			for _, p := range m.Params {
				addType(p.Type)
			}
			addType(m.RetType)
			for _, rt := range m.RetTypes {
				addType(rt)
			}
		}
	}

	var scanExpr func(e Expr, locals map[string]bool)
	var scanStmts func(stmts []Stmt, locals map[string]bool)
	scanExpr = func(e Expr, locals map[string]bool) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !locals[ex.Name] {
				if fn, ok := g.funcs[ex.Name]; ok && fn.ExternABI == "" && reach[ex.Name] && len(fn.RetTypes) == 0 {
					wrapSet[ex.Name] = true
					sigSet[g.fnValTyOfDecl(fn)] = true
				}
			}
		case *BinaryExpr:
			scanExpr(ex.Left, locals)
			scanExpr(ex.Right, locals)
		case *UnaryExpr:
			scanExpr(ex.X, locals)
		case *FieldExpr:
			scanExpr(ex.X, locals)
		case *IndexExpr:
			scanExpr(ex.BaseExpr, locals)
			scanExpr(ex.Index, locals)
			for _, r := range ex.Rest {
				scanExpr(r, locals)
			}
		case *SliceExpr:
			scanExpr(ex.Lo, locals)
			scanExpr(ex.Hi, locals)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				scanExpr(fld.Value, locals)
			}
		case *CallExpr:
			if strings.HasPrefix(ex.Callee, "make_slice_") {
				dt := strings.TrimPrefix(ex.Callee, "make_slice_")
				addSliceValTy(g.sliceValTyFromDType(dt))
			}
			if strings.HasPrefix(ex.Callee, "make_map:") {
				dt := strings.TrimPrefix(ex.Callee, "make_map:")
				if dt != "str:i64" && dt != "str:str" {
					mapSet["map:"+dt] = true
				}
			}
			if strings.HasPrefix(ex.Callee, "make_chan:") {
				chanSet["chan:"+strings.TrimPrefix(ex.Callee, "make_chan:")] = true
			}
			if strings.HasPrefix(ex.Callee, "make_mutex:") {
				mutexSet["mutex:"+strings.TrimPrefix(ex.Callee, "make_mutex:")] = true
			}
			if ex.MakeType != nil {
				addType(*ex.MakeType)
			}
			for _, a := range ex.Args {
				scanExpr(a.Expr, locals)
			}
		case *FnLitExpr:
			if _, seen := g.closID[ex]; !seen {
				g.closID[ex] = len(lits)
				lits = append(lits, ex)
				sigSet[g.fnValTyOfLit(ex)] = true
				inner := map[string]bool{}
				for k, v := range locals {
					inner[k] = v
				}
				for _, p := range ex.Params {
					addType(p.Type)
					inner[p.Name] = true
				}
				addType(ex.RetType)
				scanStmts(ex.Body, inner)
			}
		}
	}
	scanStmts = func(stmts []Stmt, locals map[string]bool) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					addType(*s.Type)
				}
				scanExpr(s.Init, locals)
				locals[s.Name] = true
			case *MultiVarDeclStmt:
				scanExpr(s.Init, locals)
				for _, nm := range s.Names {
					locals[nm] = true
				}
			case *AssignStmt:
				scanExpr(s.Value, locals)
			case *MultiAssignStmt:
				scanExpr(s.Init, locals)
			case *FieldAssignStmt:
				scanExpr(s.Value, locals)
			case *IndexAssignStmt:
				scanExpr(s.Index, locals)
				for _, r := range s.Rest {
					scanExpr(r, locals)
				}
				scanExpr(s.Value, locals)
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						scanExpr(v, locals)
					}
				} else {
					scanExpr(s.Value, locals)
				}
			case *ExprStmt:
				scanExpr(s.Expr, locals)
			case *IfStmt:
				scanExpr(s.Cond, locals)
				scanStmts(s.Then, locals)
				scanStmts(s.Else, locals)
			case *WhileStmt:
				scanExpr(s.Cond, locals)
				scanStmts(s.Body, locals)
			case *SwitchStmt:
				scanExpr(s.Expr, locals)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v, locals)
					}
					scanStmts(sc.Body, locals)
				}
			case *MatchStmt:
				scanExpr(s.Expr, locals)
				for _, arm := range s.Arms {
					scanStmts(arm.Body, locals)
				}
			case *RegionStmt:
				scanStmts(s.Body, locals)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt}, locals)
			case *WithStmt:
				scanExpr(s.Target, locals)
				scanStmts(s.Body, locals)
			}
		}
	}

	for _, fn := range f.Funcs {
		if !reach[fn.Name] {
			continue
		}
		locals := map[string]bool{}
		for _, p := range fn.Params {
			addType(p.Type)
			locals[p.Name] = true
		}
		addType(fn.RetType)
		for _, rt := range fn.RetTypes {
			addType(rt)
		}
		scanStmts(fn.Body, locals)
	}

	var maps, chans, mutexes, slices, sigs, wraps []string
	for m := range mapSet {
		maps = append(maps, m)
	}
	for ch := range chanSet {
		chans = append(chans, ch)
	}
	for mu := range mutexSet {
		mutexes = append(mutexes, mu)
	}
	for sl := range sliceSet {
		slices = append(slices, sl)
	}
	for s := range sigSet {
		sigs = append(sigs, s)
	}
	for w := range wrapSet {
		wraps = append(wraps, w)
	}
	sort.Strings(maps)
	sort.Strings(chans)
	sort.Strings(mutexes)
	sort.Slice(slices, func(i, j int) bool {
		di := strings.Count(slices[i], "slice:")
		dj := strings.Count(slices[j], "slice:")
		if di != dj {
			return di < dj
		}
		return slices[i] < slices[j]
	})
	sort.Strings(sigs)
	sort.Strings(wraps)
	return maps, chans, mutexes, slices, sigs, lits, wraps
}

func (g *cgen) emitCustomSliceDef(out *bytes.Buffer, sliceTy string) {
	et := g.sliceElemValTy(sliceTy)
	cname := cType(sliceTy)
	elemC := cType(et)
	z := g.zeroExprFor(et)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(et) {
		inc = g.rcInc("_e", et)
		dec = g.rcDec("_e", et)
	}
	fmt.Fprintf(out, "AION_DEFINE_SLICE(%s, %s, %s, %s, %s)\n\n", cname, elemC, z, inc, dec)
}

func (g *cgen) emitChanDef(out *bytes.Buffer, chanTy string) {
	et := g.elemValTyFromKey(strings.TrimPrefix(chanTy, "chan:"))
	cname := chanCType(chanTy)
	ct := cType(et)
	z := g.zeroExprFor(et)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(et) {
		inc = g.rcInc("_v", et)
		dec = g.rcDec("_v", et)
	}
	fmt.Fprintf(out, `struct %sBody {
    AionChanHeader hdr;
    %s* buf;
};
typedef struct { %s r0; int r1; } %s_RecvRes;
static %s %s_new(int64_t cap) {
    if (cap <= 0) cap = 1;
    size_t _buf_sz = aion_checked_mul_size(cap, sizeof(%s), "channel allocation size overflow");
    aion_mem_track_add((int64_t)_buf_sz);
    %s c = (%s)aion_rc_alloc((int64_t)sizeof(struct %sBody));
    aion_chan_hdr_init(&c->hdr, cap);
    c->buf = (%s*)aion_xmalloc(_buf_sz);
    return c;
}
static inline void %s_inc(%s c) { if (c != NULL) aion_rc_inc(c); }
static void %s_dec(%s c) {
    if (c != NULL && aion_rc_dec_check(c)) {
        pthread_mutex_lock(&c->hdr.mu);
        while (c->hdr.count > 0) {
            %s _v = c->buf[c->hdr.head];
            (void)_v;
            %s;
            c->hdr.head = (c->hdr.head + 1) %% c->hdr.cap;
            c->hdr.count--;
        }
        pthread_mutex_unlock(&c->hdr.mu);
        aion_mem_track_sub((int64_t)((size_t)c->hdr.cap * sizeof(%s)));
        free(c->buf);
        aion_chan_hdr_destroy(&c->hdr);
        aion_rc_free_header(c);
    }
}
static int64_t %s_send(%s c, %s val) {
    if (!c) return -1;
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count == c->hdr.cap && !c->hdr.closed) {
        pthread_cond_wait(&c->hdr.not_full, &c->hdr.mu);
    }
    if (c->hdr.closed) {
        pthread_mutex_unlock(&c->hdr.mu);
        return -1;
    }
    %s _v = val; (void)_v; %s;
    c->buf[c->hdr.tail] = val;
    c->hdr.tail = (c->hdr.tail + 1) %% c->hdr.cap;
    c->hdr.count++;
    pthread_cond_signal(&c->hdr.not_empty);
    aion_chan_notify_waiters_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return 0;
}
static int64_t %s_try_send(%s c, %s val) {
    if (!c) return -1;
    pthread_mutex_lock(&c->hdr.mu);
    if (c->hdr.closed) {
        pthread_mutex_unlock(&c->hdr.mu);
        return -1;
    }
    if (c->hdr.count == c->hdr.cap) {
        pthread_mutex_unlock(&c->hdr.mu);
        return 0;
    }
    %s _v = val; (void)_v; %s;
    c->buf[c->hdr.tail] = val;
    c->hdr.tail = (c->hdr.tail + 1) %% c->hdr.cap;
    c->hdr.count++;
    pthread_cond_signal(&c->hdr.not_empty);
    aion_chan_notify_waiters_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return 1;
}
static %s_RecvRes %s_recv(%s c) {
    if (!c) return (%s_RecvRes){ %s, 0 };
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count == 0 && !c->hdr.closed) {
        pthread_cond_wait(&c->hdr.not_empty, &c->hdr.mu);
    }
    if (c->hdr.count == 0) {
        pthread_mutex_unlock(&c->hdr.mu);
        return (%s_RecvRes){ %s, 0 };
    }
    %s val = c->buf[c->hdr.head];
    c->hdr.head = (c->hdr.head + 1) %% c->hdr.cap;
    c->hdr.count--;
    pthread_cond_signal(&c->hdr.not_full);
    pthread_mutex_unlock(&c->hdr.mu);
    return (%s_RecvRes){ val, 1 };
}
static %s_RecvRes %s_try_recv(%s c) {
    if (!c) return (%s_RecvRes){ %s, 0 };
    pthread_mutex_lock(&c->hdr.mu);
    if (c->hdr.count == 0) {
        pthread_mutex_unlock(&c->hdr.mu);
        return (%s_RecvRes){ %s, 0 };
    }
    %s val = c->buf[c->hdr.head];
    c->hdr.head = (c->hdr.head + 1) %% c->hdr.cap;
    c->hdr.count--;
    pthread_cond_signal(&c->hdr.not_full);
    pthread_mutex_unlock(&c->hdr.mu);
    return (%s_RecvRes){ val, 1 };
}
static %s_RecvRes %s_recv_timeout(%s c, int64_t timeout_ms) {
    if (!c) return (%s_RecvRes){ %s, 0 };
    if (timeout_ms == 0) return %s_try_recv(c);
    if (timeout_ms < 0) return %s_recv(c);
    struct timespec dl = aion_deadline_from_ms(timeout_ms);
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count == 0 && !c->hdr.closed) {
        int rc = pthread_cond_timedwait(&c->hdr.not_empty, &c->hdr.mu, &dl);
        if (rc == ETIMEDOUT) break;
    }
    if (c->hdr.count == 0) {
        pthread_mutex_unlock(&c->hdr.mu);
        return (%s_RecvRes){ %s, 0 };
    }
    %s val = c->buf[c->hdr.head];
    c->hdr.head = (c->hdr.head + 1) %% c->hdr.cap;
    c->hdr.count--;
    pthread_cond_signal(&c->hdr.not_full);
    pthread_mutex_unlock(&c->hdr.mu);
    return (%s_RecvRes){ val, 1 };
}
static int64_t %s_close(%s c) {
    if (!c) return 0;
    pthread_mutex_lock(&c->hdr.mu);
    c->hdr.closed = 1;
    pthread_cond_broadcast(&c->hdr.not_empty);
    pthread_cond_broadcast(&c->hdr.not_full);
    aion_chan_notify_waiters_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return 0;
}
static int64_t %s_len(%s c) {
    if (!c) return 0;
    pthread_mutex_lock(&c->hdr.mu);
    int64_t n = c->hdr.count;
    pthread_mutex_unlock(&c->hdr.mu);
    return n;
}
AION_DEFINE_SLICE(AionSlice_%s, %s, NULL, %s_inc(_e), %s_dec(_e))
`,
		cname, ct,
		ct, cname,
		cname, cname,
		ct,
		cname, cname, cname,
		ct,
		cname, cname,
		cname, cname,
		ct, dec, ct,
		cname, cname, ct,
		ct, inc,
		cname, cname, ct,
		ct, inc,
		cname, cname, cname,
		cname, z,
		cname, z,
		ct,
		cname,
		cname, cname, cname,
		cname, z,
		cname, z,
		ct,
		cname,
		cname, cname, cname,
		cname, z,
		cname, cname,
		cname, z,
		ct,
		cname,
		cname, cname,
		cname, cname,
		cname, cname, cname, cname,
	)
}

func (g *cgen) emitMutexDef(out *bytes.Buffer, mutexTy string) {
	et := g.elemValTyFromKey(strings.TrimPrefix(mutexTy, "mutex:"))
	cname := mutexCType(mutexTy)
	ct := cType(et)
	z := g.zeroExprFor(et)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(et) {
		inc = g.rcInc("_v", et)
		dec = g.rcDec("_v", et)
	}
	fmt.Fprintf(out, `struct %sBody {
    pthread_mutex_t mu;
    %s val;
};
static %s %s_new(%s init) {
    %s m = (%s)aion_rc_alloc((int64_t)sizeof(struct %sBody));
    pthread_mutex_init(&m->mu, NULL);
    %s _v = init; (void)_v; %s;
    m->val = init;
    return m;
}
static inline void %s_inc(%s m) { if (m != NULL) aion_rc_inc(m); }
static void %s_dec(%s m) {
    if (m != NULL && aion_rc_dec_check(m)) {
        %s _v = m->val; (void)_v; %s;
        pthread_mutex_destroy(&m->mu);
        aion_rc_free_header(m);
    }
}
static %s %s_get(%s m) {
    if (!m) return %s;
    pthread_mutex_lock(&m->mu);
    %s _v = m->val;
    (void)_v;
    %s;
    pthread_mutex_unlock(&m->mu);
    return _v;
}
static int64_t %s_set(%s m, %s val) {
    if (!m) return -1;
    pthread_mutex_lock(&m->mu);
    %s _nv = val; (void)_nv;
    { %s _v = _nv; (void)_v; %s; }
    { %s _v = m->val; (void)_v; %s; }
    m->val = _nv;
    pthread_mutex_unlock(&m->mu);
    return 0;
}
AION_DEFINE_SLICE(AionSlice_%s, %s, NULL, %s_inc(_e), %s_dec(_e))
`,
		cname, ct,
		cname, cname, ct,
		cname, cname, cname,
		ct, inc,
		cname, cname,
		cname, cname,
		ct, dec,
		ct, cname, cname, z,
		ct, inc,
		cname, cname, ct,
		ct, ct, inc,
		ct, dec,
		cname, cname, cname, cname,
	)
}

func (g *cgen) emitCustomMap(out *bytes.Buffer, mapTy string) {
	kt, vt := g.mapKeyValTy(mapTy)
	cname := mapCType(mapTy)
	z := g.zeroExprFor(vt)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(vt) {
		inc = g.rcInc("_v", vt)
		dec = g.rcDec("_v", vt)
	}
	macro := "AION_DEFINE_MAP"
	if kt == "i64" {
		macro = "AION_DEFINE_MAP_I64"
	}
	fmt.Fprintf(out, "%s(%s, %s, %s, %s, %s)\n", macro, cname, cType(vt), z, inc, dec)
}

func (g *cgen) emitFnSigType(out *bytes.Buffer, sigTy string) {
	ps, rt := parseFnSig(sigTy)
	cname := fnCType(sigTy)
	cparams := []string{"void*"}
	for _, p := range ps {
		cparams = append(cparams, cType(p))
	}
	fmt.Fprintf(out, "typedef struct {\n    %s (*fn)(%s);\n    void* env;\n    void (*inc)(void*);\n    void (*dec)(void*);\n} %s;\n",
		cType(rt), strings.Join(cparams, ", "), cname)
	fmt.Fprintf(out, "static inline void %s_inc(%s f) { if (f.env != NULL && f.inc != NULL) f.inc(f.env); }\n", cname, cname)
	fmt.Fprintf(out, "static inline void %s_dec(%s f) { if (f.env != NULL && f.dec != NULL) f.dec(f.env); }\n\n", cname, cname)
}

func (g *cgen) emitFnWrap(out *bytes.Buffer, fnName string) {
	fn := g.funcs[fnName]
	var ps, args []string
	ps = append(ps, "void* _env")
	for _, p := range fn.Params {
		pt := g.paramValTy(p)
		ps = append(ps, cType(g.valTy(p.Type))+" "+p.Name)
		if isMutHandleParam(p, pt) || strings.HasPrefix(pt, "structptr:") {
			args = append(args, "&"+p.Name)
		} else {
			args = append(args, p.Name)
		}
	}
	fmt.Fprintf(out, "static %s aion_fnwrap_%s(%s) { (void)_env; return %s(%s); }\n",
		cType(g.valTy(fn.RetType)), mangleIdent(fnName), strings.Join(ps, ", "), cFuncName(fnName), strings.Join(args, ", "))
}

func (g *cgen) emitClosure(out *bytes.Buffer, fl *FnLitExpr, cid int) {
	sigTy := g.fnValTyOfLit(fl)
	cname := fnCType(sigTy)
	hasByRef := false
	for _, capInfo := range fl.Captures {
		if capInfo.ByRef {
			hasByRef = true
		}
	}
	if len(fl.Captures) > 0 {
		fmt.Fprintf(out, "typedef struct {\n")
		for _, capInfo := range fl.Captures {
			ct := cType(g.valTy(capInfo.Ty))
			if capInfo.ByRef {
				fmt.Fprintf(out, "    %s* %s;\n", ct, capInfo.Name)
			} else {
				fmt.Fprintf(out, "    %s %s;\n", ct, capInfo.Name)
			}
		}
		fmt.Fprintf(out, "} AionClosEnv_%d;\n", cid)
	}

	// Emit thunk body
	var ps []string
	ps = append(ps, "void* _env")
	for _, p := range fl.Params {
		ps = append(ps, cType(g.valTy(p.Type))+" "+p.Name)
	}
	rt := g.valTy(fl.RetType)
	var bodyBuf bytes.Buffer
	fmt.Fprintf(&bodyBuf, "static %s aion_clos_fn_%d(%s) {\n    int _aion_cg __attribute__((cleanup(aion_call_guard_exit))) = aion_call_guard_enter(); (void)_aion_cg;\n    (void)_env;\n", cType(rt), cid, strings.Join(ps, ", "))
	if len(fl.Captures) > 0 {
		fmt.Fprintf(&bodyBuf, "    AionClosEnv_%d* _e = (AionClosEnv_%d*)_env;\n", cid, cid)
	}

	savedFn := g.fn
	savedBuf := g.buf
	savedScopes := g.scopes
	savedMutRefs := g.curMutRefParams
	savedMutHandles := g.mutHandleParams
	savedProjPtrs := g.projPtrVars
	g.curMutRefParams = map[string]bool{}
	g.mutHandleParams = map[string]bool{}
	g.projPtrVars = map[string]bool{}
	savedLoops := g.loopScopes
	savedDefers := g.defers
	savedDeferSeq := g.deferSeq
	savedInDefer := g.inDefer
	savedByRef := g.byRefVars
	savedTrace := g.traceActive

	closFile := "<closure>"
	if savedFn != nil && savedFn.File != "" {
		closFile = savedFn.File
	}
	g.fn = &FnDecl{Name: fmt.Sprintf("clos_%d", cid), Params: fl.Params, RetType: fl.RetType, File: closFile, Span: fl.Span}
	g.traceActive = true
	fmt.Fprintf(&bodyBuf, "    aion_trace_push(%s, %s, %dLL);\n", fmt.Sprintf("\"closure#%d\"", cid), fmt.Sprintf("%q", closFile), fl.Span.Line)
	g.buf = &bodyBuf
	g.scopes = nil
	g.loopScopes = nil
	g.defers = nil
	g.deferSeq = 0
	g.inDefer = false
	g.byRefVars = map[string]bool{}
	collectDefers(fl.Body, &g.defers)
	g.push()
	for i := range g.defers {
		fmt.Fprintf(&bodyBuf, "    int _def_%d = 0;\n", i)
	}
	for _, capInfo := range fl.Captures {
		cty := g.valTy(capInfo.Ty)
		g.declare(capInfo.Name, cty)
		if capInfo.ByRef {
			g.byRefVars[capInfo.Name] = true
		} else {
			fmt.Fprintf(&bodyBuf, "    %s %s = _e->%s;\n", cType(cty), capInfo.Name, capInfo.Name)
		}
	}
	for _, p := range fl.Params {
		g.declare(p.Name, g.valTy(p.Type))
	}
	g.block(fl.Body, "    ", "", false)
	g.emitDefers("    ")
	g.emitScopeCleanup(&bodyBuf, "    ", g.scopes[0])
	if g.traceActive {
		bodyBuf.WriteString("    aion_trace_pop();\n")
	}
	fmt.Fprintf(&bodyBuf, "    return %s;\n}\n", g.zeroExprFor(rt))
	out.Write(bodyBuf.Bytes())

	g.fn = savedFn
	g.buf = savedBuf
	g.scopes = savedScopes
	g.curMutRefParams = savedMutRefs
	g.mutHandleParams = savedMutHandles
	g.projPtrVars = savedProjPtrs
	g.loopScopes = savedLoops
	g.defers = savedDefers
	g.deferSeq = savedDeferSeq
	g.inDefer = savedInDefer
	g.byRefVars = savedByRef
	g.traceActive = savedTrace

	if len(fl.Captures) > 0 && !hasByRef {
		fmt.Fprintf(out, "static void aion_clos_env_%d_inc(void* _p) { if (_p != NULL) aion_rc_inc(_p); }\n", cid)
		fmt.Fprintf(out, "static void aion_clos_env_%d_dec(void* _p) {\n    if (_p != NULL && aion_rc_dec_check(_p)) {\n        AionClosEnv_%d* _e = (AionClosEnv_%d*)_p;\n        (void)_e;\n", cid, cid, cid)
		for _, capInfo := range fl.Captures {
			cty := g.valTy(capInfo.Ty)
			if g.isManagedRC(cty) {
				fmt.Fprintf(out, "        %s;\n", g.rcDec("_e->"+capInfo.Name, cty))
			}
		}
		fmt.Fprintf(out, "        aion_rc_free_header(_p);\n    }\n}\n")
		var cparams []string
		for _, capInfo := range fl.Captures {
			cparams = append(cparams, cType(g.valTy(capInfo.Ty))+" "+capInfo.Name)
		}
		fmt.Fprintf(out, "static %s aion_clos_new_%d(%s) {\n", cname, cid, strings.Join(cparams, ", "))
		fmt.Fprintf(out, "    AionClosEnv_%d* _e = (AionClosEnv_%d*)aion_rc_alloc((int64_t)sizeof(AionClosEnv_%d));\n", cid, cid, cid)
		for _, capInfo := range fl.Captures {
			cty := g.valTy(capInfo.Ty)
			fmt.Fprintf(out, "    _e->%s = %s;\n", capInfo.Name, capInfo.Name)
			if g.isManagedRC(cty) {
				fmt.Fprintf(out, "    %s;\n", g.rcInc("_e->"+capInfo.Name, cty))
			}
		}
		fmt.Fprintf(out, "    return (%s){ aion_clos_fn_%d, (void*)_e, aion_clos_env_%d_inc, aion_clos_env_%d_dec };\n}\n\n", cname, cid, cid, cid)
	}
}

func (g *cgen) emitSwitch(s *SwitchStmt, indent, arena string) {
	buf := g.buf
	fmt.Fprintf(buf, "%sdo {\n", indent)
	innerInd := indent + "    "
	g.push()
	g.loopScopes = append(g.loopScopes, len(g.scopes)-1)

	swVar := ""
	swTy := ""
	if s.Expr != nil {
		sc, st := g.expr(s.Expr)
		g.flushPre(innerInd)
		g.tempSeq++
		swVar = fmt.Sprintf("_sw_%d", g.tempSeq)
		swTy = st
		fmt.Fprintf(buf, "%s%s %s = %s;\n", innerInd, cType(st), swVar, sc)
		if g.isManagedRC(st) {
			fmt.Fprintf(buf, "%s%s;\n", innerInd, g.rcInc(swVar, st))
			g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: swVar, ty: st})
		}
		g.flushTemps(innerInd)
	}

	var defCase *SwitchCase
	first := true
	for i := range s.Cases {
		sc := &s.Cases[i]
		if sc.Default {
			defCase = sc
			continue
		}
		var conds []string
		for _, v := range sc.Values {
			vc, vt := g.expr(v)
			if s.Expr == nil {
				conds = append(conds, fmt.Sprintf("(%s)", g.val(vc, vt, vt)))
			} else if swTy == "str" {
				conds = append(conds, fmt.Sprintf("(aion_str_eq_s(%s, %s) != 0)", swVar, vc))
			} else {
				conds = append(conds, fmt.Sprintf("(%s == %s)", swVar, g.val(vc, vt, swTy)))
			}
		}
		condExpr := strings.Join(conds, " || ")
		// Evaluate case condition cleanly with temp cleanup if needed
		if g.stmtPre.Len() > 0 || len(g.stmtTemps) > 0 {
			if first {
				g.flushPre(innerInd)
				g.tempSeq++
				cv := fmt.Sprintf("_swc_%d", g.tempSeq)
				fmt.Fprintf(buf, "%sint %s = (%s) ? 1 : 0;\n", innerInd, cv, condExpr)
				g.flushTemps(innerInd)
				fmt.Fprintf(buf, "%sif (%s) {\n", innerInd, cv)
			} else {
				fmt.Fprintf(buf, "%s} else {\n", innerInd)
				g.flushPre(innerInd + "    ")
				g.tempSeq++
				cv := fmt.Sprintf("_swc_%d", g.tempSeq)
				fmt.Fprintf(buf, "%s    int %s = (%s) ? 1 : 0;\n", innerInd, cv, condExpr)
				g.flushTemps(innerInd + "    ")
				fmt.Fprintf(buf, "%s    if (%s) {\n", innerInd, cv)
				g.block(sc.Body, innerInd+"        ", arena, true)
				fmt.Fprintf(buf, "%s        break;\n%s    }\n", innerInd, innerInd)
				continue
			}
		} else {
			if first {
				fmt.Fprintf(buf, "%sif (%s) {\n", innerInd, condExpr)
			} else {
				fmt.Fprintf(buf, "%s} else if (%s) {\n", innerInd, condExpr)
			}
		}
		first = false
		g.block(sc.Body, innerInd+"    ", arena, true)
	}
	if defCase != nil {
		if first {
			fmt.Fprintf(buf, "%s{\n", innerInd)
		} else {
			fmt.Fprintf(buf, "%s} else {\n", innerInd)
		}
		g.block(defCase.Body, innerInd+"    ", arena, true)
		fmt.Fprintf(buf, "%s}\n", innerInd)
	} else if !first {
		fmt.Fprintf(buf, "%s}\n", innerInd)
	}

	g.loopScopes = g.loopScopes[:len(g.loopScopes)-1]
	top := g.scopes[len(g.scopes)-1]
	for i := len(top.ownedRC) - 1; i >= 0; i-- {
		rc := top.ownedRC[i]
		fmt.Fprintf(buf, "%s%s;\n", innerInd, g.rcDec(rc.name, rc.ty))
	}
	g.scopes = g.scopes[:len(g.scopes)-1]
	fmt.Fprintf(buf, "%s} while (0);\n", indent)
}

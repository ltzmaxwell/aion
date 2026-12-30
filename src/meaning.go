package main

import (
	"bytes"
	"fmt"
	"strings"
)

// ArithMode describes how an integer operation handles overflow and width.
type ArithMode uint8

const (
	ArithNone ArithMode = iota
	ArithChecked        // stop on overflow / div0 / MIN/-1 (SPEC §3.1)
	ArithWrapping       // wrap mod 2^W (wrap_*, narrowing casts; SPEC §3.1, §3.4)
	ArithExact          // exact math in struct invariants (__int128 / Z; SPEC §7.1)
)

// DivModMode records division and remainder edge-case rules (SPEC §3.1).
type DivModMode uint8

const (
	DivModNone DivModMode = iota
	DivChecked            // b==0 stops; signed MIN/-1 stops
	ModMinNeg1Zero        // b==0 stops; signed MIN%-1 yields 0
	DivExact              // struct invariant exact division: b==0 stops; b==-1 negates
	ModExact              // struct invariant exact remainder: b==0 stops; b==-1 yields 0
)

// CastMode records how a numeric conversion behaves (SPEC §3.4, §7.1).
type CastMode uint8

const (
	CastNone CastMode = iota
	CastIntWidening    // value-preserving int -> wider/same int
	CastIntWrapping    // narrowing or sign-changing int cast wraps mod 2^W
	CastFloatToIntZero // float -> int: NaN, +/-Inf, or out-of-range yields 0
	CastIntToFloat     // int -> float
	CastFloatToFloat   // f32 <-> f64
	CastExactFit       // struct invariant exact cast: stops on out-of-range
)

// CopyKind marks an explicit copy-on-write mutation site (SPEC §2.2, §5).
type CopyKind uint8

const (
	CopyNone CopyKind = iota
	CopySliceCoW
	CopyMapCoW
)

// CheckCategory classifies a stop from docs/adr/stops.md §1–§3.
type CheckCategory uint8

const (
	CheckCatCore CheckCategory = iota
	CheckCatRuntime
	CheckCatDomain
)

// CheckKind names one row of the single shared stop table.
type CheckKind uint16

const (
	CheckInvalid CheckKind = iota

	// §1.1 Integer arithmetic overflow & division by zero
	CheckIntOverflow
	CheckDivZero
	CheckStructInvTooLarge
	CheckStructInvDivZero
	CheckStructInvNarrow

	// §1.2 Bitwise shifts
	CheckShiftRange

	// §1.3 Indexing, slice creation & SIMD bounds
	CheckSliceBounds
	CheckStrBounds
	CheckMakeSliceLen
	CheckSimdLoadU8x16
	CheckSimdLoadU8x32
	CheckSimdLoadF32x4
	CheckSimdLoadI32x4
	CheckSimdLoadStrU8x16
	CheckSimdLoadStrU8x32
	CheckSimdStoreU8x16
	CheckSimdStoreU8x32
	CheckSimdStoreF32x4
	CheckSimdStoreI32x4

	// §1.4 Nil dereferences & nil calls
	CheckNilRef
	CheckNilInterface
	CheckNilFunc
	CheckNilMutex
	CheckMapGetMissing
	CheckUninitializedEnum
	CheckInvalidEnumTag

	// §1.5 Borrow / exclusivity locks
	CheckBorrowDouble
	CheckBorrowRead
	CheckBorrowMutate
	CheckAliasedRef
	CheckAliasedMut

	// §1.6 Call depth & stack exhaustion
	CheckRecursionLimit
	CheckThreadStack

	// §1.7 Contracts, loop invariants, struct rules & assertions
	CheckRequires
	CheckEnsures
	CheckLoopInvEntry
	CheckLoopInvBody
	CheckStructRule
	CheckAssert
	CheckAssertMsg

	// §2 Defensive & system runtime stops
	CheckFallthroughReturn
	CheckPushNilSlice
	CheckMapSetNilMap
	CheckIdMapNilMap
	CheckIdMapNilKey
	CheckIdMapAllocOverflow
	CheckIdMapGrowthOverflow
	CheckAllocNegSize
	CheckAllocOverflow
	CheckSliceAllocOverflow
	CheckSliceGrowthOverflow
	CheckMapGrowthOverflow
	CheckOutOfMemory
	CheckSandboxMemLimit
	CheckLeakDetected
	CheckThreadJoinInvalid
	CheckThreadSpawnFailed
	CheckSandboxThreadLimit
	CheckHandleInvalid
	CheckChanCapacity
	CheckSendClosed
	CheckCloseClosed
	CheckDeadlock
	CheckArgsGetOOB
	CheckFileIOFail
	CheckSandboxSignalDenied
	CheckSandboxEnvDenied

	// §3 Domain-module runtime stops (caps, net, sandbox OS, crypto, GPU, sim)
	CheckCapRuntime
	CheckNetRuntime
	CheckSandboxOS
	CheckCryptoRuntime
	CheckGpuRuntime
	CheckSimRuntime
)

// CheckKindInfo is one row in the single shared stop table.
type CheckKindInfo struct {
	Kind         CheckKind
	Name         string
	CMacro       string // C preprocessor macro emitted for aion_fail(...), when fixed
	Message      string // C stop message word for word (or summary label when Summary=true)
	Spec         string // SPEC.md section or milestone
	Category     CheckCategory
	Summary      bool // true for grouped §2/§3 domain rows whose runtime emits multiple messages
	Arith        ArithMode
	ViperLeftOut bool
	LeanLeftOut  bool
}

// checkKindTable is the single source of truth for stop messages and tool coverage.
// Order of ViperLeftOut entries matches the emitted emit-vpr header verbatim.
var checkKindTable = []CheckKindInfo{
	// §1.1
	{Kind: CheckIntOverflow, Name: "int_overflow", CMacro: "AION_MSG_INT_OVERFLOW", Message: "integer overflow", Spec: "§3.1", Category: CheckCatCore, Arith: ArithChecked},
	{Kind: CheckDivZero, Name: "div_zero", CMacro: "AION_MSG_DIV_ZERO", Message: "division by zero", Spec: "§3.1", Category: CheckCatCore, Arith: ArithChecked},
	{Kind: CheckStructInvDivZero, Name: "struct_inv_div_zero", CMacro: "AION_MSG_STRUCT_INV_DIV_ZERO", Message: "division by zero", Spec: "§7.1", Category: CheckCatCore, Arith: ArithExact},
	{Kind: CheckStructInvNarrow, Name: "struct_inv_narrow", CMacro: "AION_MSG_STRUCT_INV_NARROW", Message: "integer overflow in a struct invariant", Spec: "§7.1", Category: CheckCatCore, Arith: ArithExact},

	// §1.2
	{Kind: CheckShiftRange, Name: "shift_range", CMacro: "AION_MSG_SHIFT_RANGE", Message: "shift count out of range", Spec: "§3.3", Category: CheckCatCore, Arith: ArithChecked},

	// §1.3
	{Kind: CheckSliceBounds, Name: "slice_bounds", CMacro: "AION_MSG_SLICE_BOUNDS", Message: "slice index %lld out of bounds (len %lld)", Spec: "§2.2", Category: CheckCatCore},
	{Kind: CheckStrBounds, Name: "str_bounds", CMacro: "AION_MSG_STR_BOUNDS", Message: "str index %lld out of bounds (len %lld)", Spec: "§2.2", Category: CheckCatCore},
	{Kind: CheckMakeSliceLen, Name: "make_slice_len", CMacro: "AION_MSG_MAKE_SLICE_LEN", Message: "slice length must be >= 0", Spec: "§2.2", Category: CheckCatCore},
	{Kind: CheckSimdLoadU8x16, Name: "simd_load_u8x16", CMacro: "AION_MSG_SIMD_LOAD_U8X16", Message: "simd_load_u8x16 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdLoadU8x32, Name: "simd_load_u8x32", CMacro: "AION_MSG_SIMD_LOAD_U8X32", Message: "simd_load_u8x32 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdLoadF32x4, Name: "simd_load_f32x4", CMacro: "AION_MSG_SIMD_LOAD_F32X4", Message: "simd_load_f32x4 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdLoadI32x4, Name: "simd_load_i32x4", CMacro: "AION_MSG_SIMD_LOAD_I32X4", Message: "simd_load_i32x4 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdLoadStrU8x16, Name: "simd_load_str_u8x16", CMacro: "AION_MSG_SIMD_LOAD_STR_U8X16", Message: "simd_load_str_u8x16 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdLoadStrU8x32, Name: "simd_load_str_u8x32", CMacro: "AION_MSG_SIMD_LOAD_STR_U8X32", Message: "simd_load_str_u8x32 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdStoreU8x16, Name: "simd_store_u8x16", CMacro: "AION_MSG_SIMD_STORE_U8X16", Message: "simd_store_u8x16 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdStoreU8x32, Name: "simd_store_u8x32", CMacro: "AION_MSG_SIMD_STORE_U8X32", Message: "simd_store_u8x32 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdStoreF32x4, Name: "simd_store_f32x4", CMacro: "AION_MSG_SIMD_STORE_F32X4", Message: "simd_store_f32x4 bounds check failed", Spec: "M82", Category: CheckCatCore},
	{Kind: CheckSimdStoreI32x4, Name: "simd_store_i32x4", CMacro: "AION_MSG_SIMD_STORE_I32X4", Message: "simd_store_i32x4 bounds check failed", Spec: "M82", Category: CheckCatCore},

	// §1.4 & §1.5 & §1.6 (ViperLeftOut order preserved verbatim)
	{Kind: CheckNilRef, Name: "nil_ref", CMacro: "AION_MSG_NIL_REF", Message: "nil Ref[T] dereference", Spec: "§2.3", Category: CheckCatCore},
	{Kind: CheckBorrowDouble, Name: "borrow_double", CMacro: "AION_MSG_BORROW_DOUBLE", Message: "exclusivity violation: Ref[T] is already borrowed", Spec: "§5", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckBorrowRead, Name: "borrow_read", CMacro: "AION_MSG_BORROW_READ", Message: "exclusivity violation: cannot read Ref[T] while mutably borrowed", Spec: "§5", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckBorrowMutate, Name: "borrow_mutate", CMacro: "AION_MSG_BORROW_MUTATE", Message: "exclusivity violation: cannot mutate borrowed Ref[T]", Spec: "§5", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckRecursionLimit, Name: "recursion_limit", CMacro: "AION_MSG_RECURSION_LIMIT", Message: "stack overflow: recursion depth limit exceeded", Spec: "§4", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckThreadStack, Name: "thread_stack", CMacro: "AION_MSG_THREAD_STACK", Message: "stack overflow: thread stack exhausted", Spec: "§4", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckNilInterface, Name: "nil_interface", CMacro: "AION_MSG_NIL_INTERFACE", Message: "nil interface method call", Spec: "§2.3", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckNilFunc, Name: "nil_func", CMacro: "AION_MSG_NIL_FUNC", Message: "nil function value call", Spec: "§2.3", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckStructInvTooLarge, Name: "struct_inv_too_large", CMacro: "AION_MSG_STRUCT_INV_TOO_LARGE", Message: "number too large in a struct invariant", Spec: "§7.1", Category: CheckCatCore, Arith: ArithExact, ViperLeftOut: true, LeanLeftOut: true},
	{Kind: CheckNilMutex, Name: "nil_mutex", CMacro: "AION_MSG_NIL_MUTEX", Message: "nil Mutex[T] dereference", Spec: "§2.3", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckMapGetMissing, Name: "map_get_missing", CMacro: "AION_MSG_MAP_GET_MISSING", Message: "map key not found", Spec: "§2.2", Category: CheckCatCore},
	{Kind: CheckUninitializedEnum, Name: "uninit_enum", CMacro: "AION_MSG_UNINIT_ENUM", Message: "use of uninitialized enum value", Spec: "§2.2", Category: CheckCatCore},
	{Kind: CheckInvalidEnumTag, Name: "invalid_enum_tag", CMacro: "AION_MSG_INVALID_ENUM_TAG", Message: "invalid enum tag", Spec: "§2.2", Category: CheckCatCore, ViperLeftOut: true},
	{Kind: CheckAliasedRef, Name: "aliased_ref", Message: "exclusivity violation: aliased Ref[T] in call to %s", Spec: "§5", Category: CheckCatCore},
	{Kind: CheckAliasedMut, Name: "aliased_mut", Message: "exclusivity violation: aliased mut arguments in call to %s", Spec: "§5", Category: CheckCatCore},

	// §1.7
	{Kind: CheckRequires, Name: "requires", Message: "precondition failed in %s (line %d)", Spec: "§7.1", Category: CheckCatCore},
	{Kind: CheckEnsures, Name: "ensures", Message: "postcondition failed in %s (line %d)", Spec: "§7.1", Category: CheckCatCore},
	{Kind: CheckLoopInvEntry, Name: "loop_inv_entry", Message: "loop invariant failed at entry (line %d)", Spec: "§7.1", Category: CheckCatCore},
	{Kind: CheckLoopInvBody, Name: "loop_inv_body", Message: "loop invariant failed in body (line %d)", Spec: "§7.1", Category: CheckCatCore},
	{Kind: CheckStructRule, Name: "struct_rule", Message: "struct invariant of %s failed in %s (line %d)", Spec: "§7.1", Category: CheckCatCore},
	{Kind: CheckAssert, Name: "assert", Message: "assertion failed at line %d", Spec: "§7.1", Category: CheckCatCore},
	{Kind: CheckAssertMsg, Name: "assert_msg", Message: "%s", Spec: "§7.1", Category: CheckCatCore},

	// §2 Defensive & system runtime stops
	{Kind: CheckFallthroughReturn, Name: "fallthrough_return", Message: "%s ended without returning a value", Spec: "§4", Category: CheckCatRuntime},
	{Kind: CheckPushNilSlice, Name: "push_nil_slice", CMacro: "AION_MSG_PUSH_NIL_SLICE", Message: "push on nil slice", Spec: "§2.2", Category: CheckCatRuntime},
	{Kind: CheckMapSetNilMap, Name: "map_set_nil_map", CMacro: "AION_MSG_MAP_SET_NIL_MAP", Message: "map_set on nil map", Spec: "§2.2", Category: CheckCatRuntime},
	{Kind: CheckIdMapNilMap, Name: "idmap_nil_map", CMacro: "AION_MSG_IDMAP_NIL_MAP", Message: "idmap_put on nil IdMap", Spec: "§2.2", Category: CheckCatRuntime},
	{Kind: CheckIdMapNilKey, Name: "idmap_nil_key", CMacro: "AION_MSG_IDMAP_NIL_KEY", Message: "idmap_put: nil Ref key", Spec: "§2.2", Category: CheckCatRuntime},
	{Kind: CheckIdMapAllocOverflow, Name: "idmap_alloc_overflow", Message: "idmap allocation size overflow", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckIdMapGrowthOverflow, Name: "idmap_growth_overflow", Message: "idmap growth overflow", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckAllocNegSize, Name: "alloc_neg_size", Message: "negative allocation size", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckAllocOverflow, Name: "alloc_overflow", Message: "allocation size overflow", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckSliceAllocOverflow, Name: "slice_alloc_overflow", Message: "slice allocation size overflow", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckSliceGrowthOverflow, Name: "slice_growth_overflow", Message: "slice growth overflow", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckMapGrowthOverflow, Name: "map_growth_overflow", Message: "map growth overflow", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckOutOfMemory, Name: "out_of_memory", Message: "out of memory", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckSandboxMemLimit, Name: "sandbox_mem_limit", Message: "sandbox violation: memory limit exceeded (%lld > %lld bytes)", Spec: "sandbox", Category: CheckCatRuntime},
	{Kind: CheckLeakDetected, Name: "leak_detected", Message: "aion leak detected: %lld live allocs", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckThreadJoinInvalid, Name: "thread_join_invalid", Message: "invalid or already-joined thread handle", Spec: "§5", Category: CheckCatRuntime},
	{Kind: CheckThreadSpawnFailed, Name: "thread_spawn_failed", Message: "thread_spawn failed", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckSandboxThreadLimit, Name: "sandbox_thread_limit", Message: "sandbox violation: more than %d threads at once", Spec: "sandbox", Category: CheckCatRuntime},
	{Kind: CheckHandleInvalid, Name: "handle_invalid", Message: "invalid concurrency handle", Spec: "§5", Category: CheckCatRuntime, Summary: true},
	{Kind: CheckChanCapacity, Name: "chan_capacity", CMacro: "AION_MSG_CHAN_CAPACITY", Message: "negative channel capacity", Spec: "§2.2", Category: CheckCatRuntime},
	{Kind: CheckSendClosed, Name: "send_closed", CMacro: "AION_MSG_SEND_CLOSED", Message: "send on closed channel", Spec: "§2.2", Category: CheckCatRuntime, ViperLeftOut: true},
	{Kind: CheckCloseClosed, Name: "close_closed", CMacro: "AION_MSG_CLOSE_CLOSED", Message: "close of closed channel", Spec: "§2.2", Category: CheckCatRuntime, ViperLeftOut: true},
	{Kind: CheckDeadlock, Name: "deadlock", CMacro: "AION_MSG_DEADLOCK", Message: "deadlock: a channel waits and no other thread runs", Spec: "§2.2", Category: CheckCatRuntime, ViperLeftOut: true},
	{Kind: CheckArgsGetOOB, Name: "args_get_oob", Message: "args_get: index out of bounds", Spec: "runtime", Category: CheckCatRuntime},
	{Kind: CheckFileIOFail, Name: "file_io_fail", Message: "file_len: open failed", Spec: "runtime", Category: CheckCatRuntime, Summary: true},
	{Kind: CheckSandboxSignalDenied, Name: "sandbox_signal_denied", Message: "sandbox violation: signal trapping denied", Spec: "sandbox", Category: CheckCatRuntime},
	{Kind: CheckSandboxEnvDenied, Name: "sandbox_env_denied", Message: "sandbox violation: env capability denied", Spec: "sandbox", Category: CheckCatRuntime},

	// §3 Domain-module runtime stops
	{Kind: CheckCapRuntime, Name: "cap_runtime", Message: "capability runtime violation", Spec: "§6", Category: CheckCatDomain, Summary: true},
	{Kind: CheckNetRuntime, Name: "net_runtime", Message: "network runtime violation", Spec: "§6", Category: CheckCatDomain, Summary: true},
	{Kind: CheckSandboxOS, Name: "sandbox_os", Message: "sandbox OS confinement setup failed", Spec: "sandbox", Category: CheckCatDomain, Summary: true},
	{Kind: CheckCryptoRuntime, Name: "crypto_runtime", Message: "crypto runtime violation", Spec: "stdlib", Category: CheckCatDomain, Summary: true},
	{Kind: CheckGpuRuntime, Name: "gpu_runtime", Message: "GPU tensor runtime violation", Spec: "gpu", Category: CheckCatDomain, Summary: true},
	{Kind: CheckSimRuntime, Name: "sim_runtime", Message: "simulator runtime violation", Spec: "sim", Category: CheckCatDomain, Summary: true},
}

var checkKindIndex = func() map[CheckKind]CheckKindInfo {
	m := make(map[CheckKind]CheckKindInfo, len(checkKindTable))
	for _, info := range checkKindTable {
		if _, dup := m[info.Kind]; dup {
			panic(fmt.Sprintf("duplicate CheckKind %d (%s)", info.Kind, info.Name))
		}
		m[info.Kind] = info
	}
	return m
}()

func checkKindInfo(k CheckKind) CheckKindInfo {
	info, ok := checkKindIndex[k]
	if !ok {
		panic(fmt.Sprintf("unknown CheckKind %d", k))
	}
	return info
}

func checkKindMsg(k CheckKind) string {
	return checkKindInfo(k).Message
}

func checkKindMsgsFor(pred func(CheckKindInfo) bool) []string {
	var out []string
	for _, info := range checkKindTable {
		if pred(info) {
			out = append(out, info.Message)
		}
	}
	return out
}

func simdCheckKind(callee string) (CheckKind, bool) {
	switch callee {
	case "simd_load_u8x16":
		return CheckSimdLoadU8x16, true
	case "simd_load_u8x32":
		return CheckSimdLoadU8x32, true
	case "simd_load_f32x4":
		return CheckSimdLoadF32x4, true
	case "simd_load_i32x4":
		return CheckSimdLoadI32x4, true
	case "simd_load_str_u8x16":
		return CheckSimdLoadStrU8x16, true
	case "simd_load_str_u8x32":
		return CheckSimdLoadStrU8x32, true
	case "simd_store_u8x16":
		return CheckSimdStoreU8x16, true
	case "simd_store_u8x32":
		return CheckSimdStoreU8x32, true
	case "simd_store_f32x4":
		return CheckSimdStoreF32x4, true
	case "simd_store_i32x4":
		return CheckSimdStoreI32x4, true
	}
	return CheckInvalid, false
}

// emitCheckKindMacrosC writes #define AION_MSG_* macros from checkKindTable.
func emitCheckKindMacrosC(buf *bytes.Buffer, includeExact, includeSimd bool) {
	for _, info := range checkKindTable {
		if info.CMacro == "" {
			continue
		}
		if info.Arith == ArithExact && !includeExact {
			continue
		}
		if strings.HasPrefix(info.CMacro, "AION_MSG_SIMD_") && !includeSimd {
			continue
		}
		fmt.Fprintf(buf, "#define %s %s\n", info.CMacro, cStrLit(info.Message))
	}
}

// CheckID uniquely identifies a lowered CheckNode within a File's Meaning.
type CheckID uint32

// CheckNode is one explicit runtime stop site attached to its original AST node.
type CheckNode struct {
	ID          CheckID
	Kind        CheckKind
	Origin      any
	Fn          *FnDecl
	Span        Span
	Arith       ArithMode
	IntType     string
	Op          string
	ContractIdx int
	RuleKey     ruleKey
	SimdWidth   int
	CondExpr    Expr
	MsgExpr     Expr
	State       elisionState
	owner       *Meaning
}

// Mark records one prover path's verdict; any unproven path sticks as unsafe.
func (c *CheckNode) Mark(ok bool) {
	if ok {
		c.markAs(elisionProven)
	} else {
		c.markAs(elisionUnsafe)
	}
}

func (c *CheckNode) markAs(st elisionState) {
	if c != nil {
		c.State = max(c.State, st)
	}
}

// MarkProven sets the check proven (used when a Tier-2 prover verifies the whole function).
func (c *CheckNode) MarkProven() {
	if c != nil {
		c.State = elisionProven
	}
}

// IsProven reports whether this exact check node may be elided from generated C.
func (c *CheckNode) IsProven() bool {
	return c != nil && c.owner != nil && !c.owner.isNoProofOpt() && c.State == elisionProven
}

// ArithMeaning makes arithmetic width, overflow mode, div/mod edge rules, and checks explicit.
type ArithMeaning struct {
	Origin        Expr
	Op            string
	Mode          ArithMode
	DivMod        DivModMode
	IntType       string // resolved operation type (e.g. "i8".."u64", "f32", "f64", "flit", "wide")
	LeftType      string
	RightType     string
	Checks        []*CheckNode
	OverflowCheck *CheckNode
	DivZeroCheck  *CheckNode
	ShiftCheck    *CheckNode
}

// AllChecksProven reports whether every stop attached to this arithmetic op is proven.
func (am *ArithMeaning) AllChecksProven() bool {
	if am == nil || len(am.Checks) == 0 {
		return false
	}
	for _, c := range am.Checks {
		if !c.IsProven() {
			return false
		}
	}
	return true
}

// CastMeaning makes numeric conversion behavior explicit (wrapping, float->int 0, or exact fit).
type CastMeaning struct {
	Origin  *CallExpr
	Mode    CastMode
	SrcType string
	DstType string
	Check   *CheckNode // CheckStructInvNarrow when Mode == CastExactFit
}

// SliceMeaning makes sub-slice clamping explicit (SPEC §2.2).
type SliceMeaning struct {
	Origin   Expr
	BaseType string
	Clamps   bool
}

// MapMeaning makes map-miss-returns-zero and CoW mutation explicit (SPEC §2.2, §5).
type MapMeaning struct {
	Origin          *CallExpr
	Op              string // "map_get", "map_set", "map_del"
	MapType         string
	KeyType         string
	ValType         string
	MissReturnsZero bool
	MissCheck       *CheckNode
	CoW             bool
}

// CopyMeaning marks an explicit copy-on-write copy before mutation.
type CopyMeaning struct {
	Origin any
	Kind   CopyKind
	Target Expr
	Type   string
}

// IndexMeaning records bounds checks for indexing, str_byte, make_slice, and SIMD load/store.
type IndexMeaning struct {
	Origin   any
	BaseType string
	Width    int
	Check    *CheckNode
}

// RefMeaning records explicit Ref[T]/Mutex[T] nil and borrow-lock checks and write markers.
type RefMeaning struct {
	Origin      any
	StructName  string
	Field       string
	IsWrite     bool
	IsMutRef    bool
	IsMutex     bool
	NilCheck    *CheckNode
	BorrowCheck *CheckNode
}

// CallMeaning records checks attached to a call site (nil dispatch, aliasing, assert, Ref args).
type CallMeaning struct {
	Origin           *CallExpr
	MethodRecv       *IdentExpr // canonical receiver node for `x.m(...)` method calls
	NilIfaceCheck    *CheckNode
	NilFuncCheck     *CheckNode
	AliasRefCheck    *CheckNode
	AliasMutCheck    *CheckNode
	AssertCheck      *CheckNode
	RefValRecvChecks map[int]*RefMeaning
}

// FnMeaning holds function-level checks (call depth, requires, ensures, loop invariants, rules).
type FnMeaning struct {
	Fn             *FnDecl
	CallDepthCheck *CheckNode
	Requires       []*CheckNode
	Ensures        []*CheckNode
	LoopInvs       map[invKey][2]*CheckNode
	Rules          map[ruleKey]*CheckNode
	Checks         []*CheckNode
}

// Meaning holds the lowered shared semantics and explicit origin->check links for a File.
type Meaning struct {
	File            *File
	AllChecks       []*CheckNode
	ByID            map[CheckID]*CheckNode
	OriginChecks    map[any][]*CheckNode
	Fns             map[*FnDecl]*FnMeaning
	StructInvOwners map[*StructDecl]*FnDecl
	ClosureOwners   map[*FnLitExpr]*FnDecl
	Arith           map[Expr]*ArithMeaning
	Casts           map[*CallExpr]*CastMeaning
	Slices          map[Expr]*SliceMeaning
	Maps            map[*CallExpr]*MapMeaning
	Copies          map[any]*CopyMeaning
	Indexes         map[any]*IndexMeaning
	Refs            map[any]*RefMeaning
	Calls           map[*CallExpr]*CallMeaning
	InvLink         map[invKey][2]*CheckNode
	InvSpecOnly     map[invKey]bool
	RuleLink        map[ruleKey]*CheckNode
	FnEnsuresLink   map[*FnDecl][]*CheckNode
}

func newMeaning(f *File) *Meaning {
	return &Meaning{
		File:            f,
		ByID:            map[CheckID]*CheckNode{},
		OriginChecks:    map[any][]*CheckNode{},
		Fns:             map[*FnDecl]*FnMeaning{},
		StructInvOwners: map[*StructDecl]*FnDecl{},
		ClosureOwners:   map[*FnLitExpr]*FnDecl{},
		Arith:           map[Expr]*ArithMeaning{},
		Casts:           map[*CallExpr]*CastMeaning{},
		Slices:          map[Expr]*SliceMeaning{},
		Maps:            map[*CallExpr]*MapMeaning{},
		Copies:          map[any]*CopyMeaning{},
		Indexes:         map[any]*IndexMeaning{},
		Refs:            map[any]*RefMeaning{},
		Calls:           map[*CallExpr]*CallMeaning{},
		InvLink:         map[invKey][2]*CheckNode{},
		InvSpecOnly:     map[invKey]bool{},
		RuleLink:        map[ruleKey]*CheckNode{},
		FnEnsuresLink:   map[*FnDecl][]*CheckNode{},
	}
}

func (m *Meaning) isNoProofOpt() bool {
	return m != nil && m.File != nil && m.File.cfg().NoProofOpt
}

func (m *Meaning) addCheck(c *CheckNode) *CheckNode {
	c.ID = CheckID(len(m.AllChecks) + 1)
	c.owner = m
	m.AllChecks = append(m.AllChecks, c)
	m.ByID[c.ID] = c
	if c.Origin != nil {
		m.OriginChecks[c.Origin] = append(m.OriginChecks[c.Origin], c)
	}
	if c.Fn != nil {
		if fm := m.Fns[c.Fn]; fm != nil {
			fm.Checks = append(fm.Checks, c)
		}
	}
	return c
}

// addRuleCheck registers the CheckStructRule node linked to key during lowering.
func (m *Meaning) addRuleCheck(fn *FnDecl, key ruleKey, sp Span) *CheckNode {
	if c := m.RuleLink[key]; c != nil {
		return c
	}
	c := m.addCheck(&CheckNode{
		Kind:    CheckStructRule,
		Origin:  key.node,
		Fn:      fn,
		Span:    sp,
		RuleKey: key,
	})
	m.RuleLink[key] = c
	if fn != nil {
		if fm := m.Fns[fn]; fm != nil {
			fm.Rules[key] = c
		}
	}
	return c
}

// requireMeaning fails loudly if a switched tool receives an unlowered File.
func requireMeaning(f *File, tool string) (*Meaning, error) {
	if f == nil || f.Meaning == nil {
		path := "<nil>"
		if f != nil {
			path = f.Path
		}
		return nil, fmt.Errorf("internal: %s called on unlowered file %q (run checkAndLower first)", tool, path)
	}
	return f.Meaning, nil
}

// ChecksForOrigin returns all lowered CheckNodes linked to the original AST node.
func (m *Meaning) ChecksForOrigin(origin any) []*CheckNode {
	if m == nil {
		return nil
	}
	return m.OriginChecks[origin]
}

// ResetCheckStates clears per-check proof states before proving f.
func (m *Meaning) ResetCheckStates() {
	if m == nil {
		return
	}
	for _, c := range m.AllChecks {
		c.State = elisionUnseen
	}
}

// CommitMarks merges per-function prover marks onto CheckNodes (unsafe dominates).
func (m *Meaning) CommitMarks(marks map[CheckID]elisionState) {
	if m == nil {
		return
	}
	for id, st := range marks {
		m.ByID[id].markAs(st)
	}
}

// SummaryStats computes check-removal counts directly from lowered CheckNodes.
func (m *Meaning) SummaryStats() ProofElisionStats {
	var s ProofElisionStats
	if m == nil || m.isNoProofOpt() {
		return s
	}
	for _, im := range m.Indexes {
		if im == nil || im.Check == nil {
			continue
		}
		switch im.Check.Kind {
		case CheckSliceBounds, CheckStrBounds:
			if im.Check.State == elisionProven {
				s.BoundsElided++
			} else if im.Check.State.kept() {
				s.BoundsKept++
			}
		case CheckSimdLoadU8x16, CheckSimdLoadU8x32, CheckSimdLoadF32x4, CheckSimdLoadI32x4,
			CheckSimdLoadStrU8x16, CheckSimdLoadStrU8x32,
			CheckSimdStoreU8x16, CheckSimdStoreU8x32, CheckSimdStoreF32x4, CheckSimdStoreI32x4:
			if im.Check.State == elisionProven {
				s.SimdElided++
			} else if im.Check.State.kept() {
				s.SimdKept++
			}
		}
	}
	for _, am := range m.Arith {
		if am == nil || am.Mode != ArithChecked || len(am.Checks) == 0 {
			continue
		}
		switch am.Op {
		case "+", "-", "*", "neg":
			if am.OverflowCheck == nil {
				continue
			}
			if am.OverflowCheck.State == elisionProven {
				s.OverflowElided++
			} else if am.OverflowCheck.State.kept() {
				s.OverflowKept++
			}
		case "/", "%":
			allProven, anyUnsafe := true, false
			for _, c := range am.Checks {
				if c.State != elisionProven {
					allProven = false
				}
				if c.State.kept() {
					anyUnsafe = true
				}
			}
			if allProven {
				s.DivModElided++
			} else if anyUnsafe {
				s.DivModKept++
			}
		}
	}
	for _, pair := range m.InvLink {
		if pair[0] == nil || pair[1] == nil {
			continue
		}
		if pair[0].State == elisionProven && pair[1].State == elisionProven {
			s.InvariantsElided++
		} else if pair[0].State.kept() || pair[1].State.kept() {
			s.InvariantsKept++
		}
	}
	for _, rm := range m.Refs {
		if rm == nil || rm.NilCheck == nil {
			continue
		}
		if rm.NilCheck.State == elisionProven {
			s.NonNullElided++
		} else if rm.NilCheck.State.kept() {
			s.NonNullKept++
		}
	}
	for _, checks := range m.FnEnsuresLink {
		if len(checks) == 0 {
			continue
		}
		allProven, anyUnsafe := true, false
		for _, c := range checks {
			if c.State != elisionProven {
				allProven = false
			}
			if c.State.kept() {
				anyUnsafe = true
			}
		}
		if allProven {
			s.PostcondElided++
		} else if anyUnsafe {
			s.PostcondKept++
		}
	}
	for _, c := range m.RuleLink {
		if c == nil {
			continue
		}
		if c.State == elisionProven {
			s.StructRulesElided++
		} else if c.State.kept() {
			s.StructRulesKept++
		}
	}
	s.NotConfirmed = m.notConfirmed()
	return s
}

// notConfirmed counts the checks that stay only because the separate checker did not confirm the proof.
func (m *Meaning) notConfirmed() int {
	n := 0
	count := func(checks ...*CheckNode) {
		worst := elisionUnseen
		for _, c := range checks {
			if c != nil {
				worst = max(worst, c.State)
			}
		}
		if worst == elisionUnconfirmed {
			n++
		}
	}
	for _, im := range m.Indexes {
		if im != nil {
			count(im.Check)
		}
	}
	for _, am := range m.Arith {
		if am != nil {
			count(append([]*CheckNode{am.OverflowCheck}, am.Checks...)...)
		}
	}
	for _, pair := range m.InvLink {
		count(pair[0], pair[1])
	}
	for _, c := range m.RuleLink {
		count(c)
	}
	return n
}

// formatCheckFailC formats a C `aion_fail(...)` call from a CheckNode's table entry.
func formatCheckFailC(kind CheckKind, args ...any) string {
	info := checkKindInfo(kind)
	if info.CMacro != "" && len(args) == 0 {
		return fmt.Sprintf("aion_fail(%s)", info.CMacro)
	}
	msg := info.Message
	if len(args) > 0 {
		msg = fmt.Sprintf(msg, args...)
	}
	return fmt.Sprintf("aion_fail(%s)", cStrLit(messageText(msg)))
}

// isCastBuiltin reports whether callee is a scalar numeric conversion builtin.
func isCastBuiltin(callee string) bool {
	switch callee {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		return true
	}
	return false
}

// resolveBinArithType computes the unified type for +, -, *, /, % once for all tools.
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	if (op == "+" || op == "-" || op == "*" || op == "/") &&
		(lt == "flit" && isFloatMixIntLit(right) || rt == "flit" && isFloatMixIntLit(left)) {
		return "flit"
	}
	ty := unify(lt, rt)
	if op == "+" || op == "-" || op == "*" || op == "/" || op == "%" {
		if lit, ok := right.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && isNarrowOrUnsignedInt(lt) && intLitFitsType(lit.Val, lt) {
			ty = lt
		} else if lit, ok := left.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && isNarrowOrUnsignedInt(rt) && intLitFitsType(lit.Val, rt) {
			ty = rt
		}
	}
	return ty
}

// classifyCastMode decides how converting srcTy -> dstTy behaves under exactMode.
func classifyCastMode(srcTy, dstTy string, exactMode bool) CastMode {
	if isIntType(dstTy) {
		if exactMode && srcTy == "wide" {
			return CastExactFit
		}
		if srcTy == "f32" || srcTy == "f64" || srcTy == "flit" {
			return CastFloatToIntZero
		}
		if isIntType(srcTy) {
			if isWideningIntCast(srcTy, dstTy) {
				return CastIntWidening
			}
			return CastIntWrapping
		}
	}
	if dstTy == "f32" || dstTy == "f64" {
		if srcTy == "f32" || srcTy == "f64" || srcTy == "flit" {
			return CastFloatToFloat
		}
		return CastIntToFloat
	}
	return CastNone
}

// isSignedIntType reports whether t is a fixed-width signed integer type.
func isSignedIntType(t string) bool {
	return t == "i8" || t == "i16" || t == "i32" || t == "i64"
}

// refBaseOf returns whether a lowered value type is a Ref[T] and its struct name.
func refBaseOf(ty string) (string, bool) {
	if strings.HasPrefix(ty, "ref:") {
		return strings.TrimPrefix(ty, "ref:"), true
	}
	return "", false
}

package main

type PassMode string

const (
	ModeValue  PassMode = "value"
	ModeBorrow PassMode = "borrow"
	ModeMut    PassMode = "mut"
	ModeSink   PassMode = "sink"
)

type File struct {
	Path       string
	Package    string
	Imports    []Import
	Consts     []*ConstDecl
	Structs    []*StructDecl
	Enums      []*EnumDecl
	Interfaces []*InterfaceDecl
	Funcs      []*FnDecl
}

type ConstDecl struct {
	Name     string
	Type     *TypeRef // optional explicit type (e.g. `const X u8 = 1`)
	Init     Expr
	Iota     int64
	Span     Span
	File     string
	Pkg      string
	Imported bool
}

type IfaceMethod struct {
	Name     string
	Params   []Param
	RetType  TypeRef
	RetTypes []TypeRef
	Span     Span
}

type InterfaceDecl struct {
	Name     string
	Methods  []IfaceMethod
	Span     Span
	NameSpan Span
	EndSpan  Span
	File     string
	Pkg      string
	Imported bool
}

type EnumVariant struct {
	Name    string
	HasType bool
	Type    TypeRef
	Span    Span
}

type EnumDecl struct {
	Name       string
	TypeParams []string
	Variants   []EnumVariant
	Span       Span
	NameSpan   Span
	EndSpan    Span
	File       string
	Pkg        string
	Imported   bool
}

type StructField struct {
	Name string
	Type TypeRef
	Span Span
}

type StructDecl struct {
	Name       string
	TypeParams []string
	Fields     []StructField
	Span       Span
	NameSpan   Span
	EndSpan    Span
	File       string
	Pkg        string
	Imported   bool
}

// Import is `import "<path>"`; Name is the path's last segment (the call qualifier).
type Import struct {
	Path     string
	Name     string
	Span     Span
	PathSpan Span
}

type TypeRef struct {
	Name     string     // e.g. "i64", "f32", "Slice", "Map", "Ref", "Func"
	DType    string     // element/value type for Slice/Map/Ref
	Scoped   bool       // true for PR #6580-style non-escaping `scoped func(...)`
	FnParams []TypeRef  // parameter types when Name == "Func"
	FnRet    *TypeRef   // return type when Name == "Func"
	TypeArgs []TypeRef  // generic type arguments e.g. Pair[str, i64], Option[i64]
	Inner    []*TypeRef // child TypeRefs with exact spans (e.g. []T -> [T], Ref[T] -> [T], Map[K,V] -> [K,V])
	Span     Span
}

type Param struct {
	Mode     PassMode
	Name     string
	Type     TypeRef
	Span     Span
	NameSpan Span
}

type Contract struct {
	Kind string // "requires" or "ensures"
	Expr Expr
	Span Span
}

type FnDecl struct {
	Attr       string   // "", "pure"
	ExternABI  string   // e.g. "C" for extern "C" declarations
	Recv       *Param   // optional method receiver: func (v mut Vault) deposit(...)
	Name       string
	TypeParams []string // generic type parameters e.g. [T, U]
	Params     []Param
	RetType    TypeRef
	RetTypes   []TypeRef // non-empty for Go-style multi-return: func f() (T1, T2)
	Contracts  []Contract
	Body       []Stmt
	Span       Span
	NameSpan   Span
	EndSpan    Span
	File       string
	Pkg        string // owning package
	Imported   bool   // from a certified dependency: trusted, not re-checked or re-proved
}

type Stmt interface{ stmtSpan() Span }
type Expr interface{ exprSpan() Span }

type VarDeclStmt struct {
	Mutable  bool // true for var, false for let
	Name     string
	Type     *TypeRef
	Init     Expr
	Span     Span
	NameSpan Span
}

func (s *VarDeclStmt) stmtSpan() Span { return s.Span }

type ConstDeclStmt struct {
	Decls []*ConstDecl
	Span  Span
}

func (s *ConstDeclStmt) stmtSpan() Span { return s.Span }

type AssignStmt struct {
	Name  string
	Value Expr
	Span  Span
}

func (s *AssignStmt) stmtSpan() Span { return s.Span }

type ReturnStmt struct {
	Value  Expr
	Values []Expr // non-empty for multi-return: return a, b
	Span   Span
}

func (s *ReturnStmt) stmtSpan() Span { return s.Span }

type IfStmt struct {
	Cond Expr
	Then []Stmt
	Else []Stmt
	Span Span
}

func (s *IfStmt) stmtSpan() Span { return s.Span }

type WhileStmt struct {
	Cond       Expr
	Invariants []Contract
	Body       []Stmt
	Span       Span
}

func (s *WhileStmt) stmtSpan() Span { return s.Span }

type RegionStmt struct {
	Name string
	Body []Stmt
	Span Span
}

func (s *RegionStmt) stmtSpan() Span { return s.Span }

type ExprStmt struct {
	Expr Expr
	Span Span
}

func (s *ExprStmt) stmtSpan() Span { return s.Span }

type IntLitExpr struct {
	Val  int64
	Span Span
}

func (e *IntLitExpr) exprSpan() Span { return e.Span }

type IdentExpr struct {
	Name       string
	TypeArgs   []TypeRef // non-empty for generic enum/type ref e.g. Option[i64]
	Span       Span
	MemberSpan Span // non-zero for qualified `pkg.Sym`: Span is `pkg`, MemberSpan is `Sym`
}

func (e *IdentExpr) exprSpan() Span { return e.Span }

type BinaryExpr struct {
	Op    string
	Left  Expr
	Right Expr
	Span  Span
}

func (e *BinaryExpr) exprSpan() Span { return e.Span }

type CallArg struct {
	Mode PassMode
	Expr Expr
	Span Span
}

type CallExpr struct {
	Callee     string
	TypeArgs   []TypeRef // explicit generic type arguments e.g. sort_by[i64](...) or Option[i64].Some(x)
	Args       []CallArg
	Span       Span
	MemberSpan Span     // non-zero for `x.m(...)` or `pkg.fn(...)`: Span is `x`/`pkg`, MemberSpan is `m`/`fn`
	EndSpan    Span
	MakeType   *TypeRef // non-nil for `make([]T, n)` / `make(Map[K, V])`
}

func (e *CallExpr) exprSpan() Span { return e.Span }

type FloatLitExpr struct {
	Val  float64
	Text string // source spelling, reused verbatim by the C backend
	Span Span
}

func (e *FloatLitExpr) exprSpan() Span { return e.Span }

// StrLitExpr is a "..." literal (file paths for checkpoint IO).
type StrLitExpr struct {
	Val  string
	Span Span
}

func (e *StrLitExpr) exprSpan() Span { return e.Span }

type UnaryExpr struct {
	Op   string
	X    Expr
	Span Span
}

func (e *UnaryExpr) exprSpan() Span { return e.Span }

// IndexExpr is t[i] or expr[i] or t[i, j, ...]; Rest holds indices after the first (rank-N, row-major).
type IndexExpr struct {
	Base     string
	BaseExpr Expr
	Index    Expr
	Rest     []Expr
	Span     Span
}

func (e *IndexExpr) exprSpan() Span { return e.Span }

type IndexAssignStmt struct {
	Base  string
	Index Expr
	Rest  []Expr
	Value Expr
	Span  Span
}

func (s *IndexAssignStmt) stmtSpan() Span { return s.Span }

type FieldExpr struct {
	X         Expr
	Field     string
	Span      Span
	FieldSpan Span
}

func (e *FieldExpr) exprSpan() Span { return e.Span }

type FieldAssignStmt struct {
	Base      string
	Field     string
	Value     Expr
	Span      Span
	FieldSpan Span
}

func (s *FieldAssignStmt) stmtSpan() Span { return s.Span }

type StructLitField struct {
	Name     string // empty for positional field
	Value    Expr
	Span     Span
	NameSpan Span
}

type StructLitExpr struct {
	TypeName   string
	TypeArgs   []TypeRef // explicit generic type args e.g. Pair[str, i64]{...}
	Fields     []StructLitField
	Span       Span
	MemberSpan Span
}

func (e *StructLitExpr) exprSpan() Span { return e.Span }

type SliceExpr struct {
	Base string
	Lo   Expr // nil means 0
	Hi   Expr // nil means len(Base)
	Span Span
}

func (e *SliceExpr) exprSpan() Span { return e.Span }

type MatchArm struct {
	Wildcard     bool
	EnumName     string
	EnumTypeArgs []TypeRef
	Variant      string
	Binding      string
	Body         []Stmt
	Span         Span
	EnumSpan     Span
	VariantSpan  Span
	BindingSpan  Span
}

type MatchStmt struct {
	Expr Expr
	Arms []MatchArm
	Span Span
}

func (s *MatchStmt) stmtSpan() Span { return s.Span }

type BoolLitExpr struct {
	Val  bool
	Span Span
}

func (e *BoolLitExpr) exprSpan() Span { return e.Span }

type BreakStmt struct {
	Span Span
}

func (s *BreakStmt) stmtSpan() Span { return s.Span }

type ContinueStmt struct {
	Span Span
}

func (s *ContinueStmt) stmtSpan() Span { return s.Span }

type DeferStmt struct {
	Stmt Stmt
	Span Span
}

func (s *DeferStmt) stmtSpan() Span { return s.Span }

type WithStmt struct {
	Name     string
	IsMut    bool
	Target   Expr
	Body     []Stmt
	Span     Span
	NameSpan Span
}

func (s *WithStmt) stmtSpan() Span { return s.Span }

type MultiVarDeclStmt struct {
	Mutable   bool
	Names     []string
	NameSpans []Span
	Init      Expr
	Span      Span
}

func (s *MultiVarDeclStmt) stmtSpan() Span { return s.Span }

type MultiAssignStmt struct {
	Names     []string
	NameSpans []Span
	Init      Expr
	Span      Span
}

func (s *MultiAssignStmt) stmtSpan() Span { return s.Span }

type NilLitExpr struct {
	Span Span
}

func (e *NilLitExpr) exprSpan() Span { return e.Span }

type SwitchCase struct {
	Values  []Expr
	Default bool
	Body    []Stmt
	Span    Span
}

type SwitchStmt struct {
	Expr  Expr // nil for tagless `switch { ... }`
	Cases []SwitchCase
	Span  Span
}

func (s *SwitchStmt) stmtSpan() Span { return s.Span }

type CaptureInfo struct {
	Name  string
	Ty    TypeRef
	ByRef bool // true for mutating capture in `scoped func` (stack address, zero heap alloc)
}

type FnLitExpr struct {
	Params   []Param
	RetType  TypeRef
	Body     []Stmt
	Scoped   bool          // true if captures any outer var by ref (mutated) or captures a scoped binding
	Captures []CaptureInfo // populated by checker
	Span     Span
}

func (e *FnLitExpr) exprSpan() Span { return e.Span }

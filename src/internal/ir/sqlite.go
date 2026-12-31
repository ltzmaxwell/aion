package ir

// Track 8b: Internal compiler builtin table for capability-isolated `std/sqlite`.
// Only files inside `stdlib/sqlite` may invoke these low-level `sqlite_*` primitives directly;
// user packages must go through `import "std/sqlite"`.

type SqliteBuiltinSpec struct {
	Params     []string // "i64", "f64", "str", "slice:u8", "dir"
	Ret        string   // "i64", "f64", "str", "slice:u8"
	CFunc      string   // e.g. "aion_sqlite_open_mem"
	HoistOwned bool     // true when C return is owned AionStr / AionSliceU8
}

var SqliteBuiltins = map[string]SqliteBuiltinSpec{
	"sqlite_open_mem":         {Params: nil, Ret: "i64", CFunc: "aion_sqlite_open_mem"},
	"sqlite_open_bytes":       {Params: []string{"slice:u8"}, Ret: "i64", CFunc: "aion_sqlite_open_bytes"},
	"sqlite_open_dir":         {Params: []string{"dir", "str"}, Ret: "i64", CFunc: "aion_sqlite_open_dir"},
	"sqlite_open_dir_ro":      {Params: []string{"dir", "str"}, Ret: "i64", CFunc: "aion_sqlite_open_dir_ro"},
	"sqlite_open_dir_opts":    {Params: []string{"dir", "str", "i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_open_dir_opts"},
	"sqlite_checkpoint":       {Params: []string{"i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_checkpoint"},
	"sqlite_checkpoint_log":   {Params: nil, Ret: "i64", CFunc: "aion_sqlite_checkpoint_log"},
	"sqlite_checkpoint_done":  {Params: nil, Ret: "i64", CFunc: "aion_sqlite_checkpoint_done"},
	"sqlite_pragma_summary":   {Params: []string{"i64"}, Ret: "str", CFunc: "aion_sqlite_pragma_summary", HoistOwned: true},
	"sqlite_is_open_target":   {Params: []string{"dir", "str"}, Ret: "i64", CFunc: "aion_sqlite_is_open_target"},
	"sqlite_set_busy_timeout": {Params: []string{"i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_set_busy_timeout"},
	"sqlite_close":            {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_close"},
	"sqlite_last_err":         {Params: []string{"i64"}, Ret: "str", CFunc: "aion_sqlite_last_err", HoistOwned: true},
	"sqlite_last_busy":        {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_last_busy"},
	"sqlite_serialize":        {Params: []string{"i64"}, Ret: "slice:u8", CFunc: "aion_sqlite_serialize", HoistOwned: true},
	"sqlite_changes":          {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_changes"},
	"sqlite_prepare":          {Params: []string{"i64", "str"}, Ret: "i64", CFunc: "aion_sqlite_prepare"},
	"sqlite_param_count":      {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_param_count"},
	"sqlite_bind_null":        {Params: []string{"i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_bind_null"},
	"sqlite_bind_i64":         {Params: []string{"i64", "i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_bind_i64"},
	"sqlite_bind_f64":         {Params: []string{"i64", "i64", "f64"}, Ret: "i64", CFunc: "aion_sqlite_bind_f64"},
	"sqlite_bind_text":        {Params: []string{"i64", "i64", "str"}, Ret: "i64", CFunc: "aion_sqlite_bind_text"},
	"sqlite_bind_blob":        {Params: []string{"i64", "i64", "slice:u8"}, Ret: "i64", CFunc: "aion_sqlite_bind_blob"},
	"sqlite_step":             {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_step"},
	"sqlite_col_count":        {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_col_count"},
	"sqlite_col_name":         {Params: []string{"i64", "i64"}, Ret: "str", CFunc: "aion_sqlite_col_name", HoistOwned: true},
	"sqlite_col_type":         {Params: []string{"i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_col_type"},
	"sqlite_col_i64":          {Params: []string{"i64", "i64"}, Ret: "i64", CFunc: "aion_sqlite_col_i64"},
	"sqlite_col_f64":          {Params: []string{"i64", "i64"}, Ret: "f64", CFunc: "aion_sqlite_col_f64"},
	"sqlite_col_text":         {Params: []string{"i64", "i64"}, Ret: "str", CFunc: "aion_sqlite_col_text", HoistOwned: true},
	"sqlite_col_blob":         {Params: []string{"i64", "i64"}, Ret: "slice:u8", CFunc: "aion_sqlite_col_blob", HoistOwned: true},
	"sqlite_reset":            {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_reset"},
	"sqlite_finalize":         {Params: []string{"i64"}, Ret: "i64", CFunc: "aion_sqlite_finalize"},
}

func IsSqliteBuiltin(name string) bool {
	_, ok := SqliteBuiltins[name]
	return ok
}

func SqliteTypeRef(kind string, sp Span) TypeRef {
	if kind == "slice:u8" {
		return TypeRef{Name: "Slice", DType: "u8", Span: sp}
	}
	return TypeRef{Name: kind, Span: sp}
}

// FileUsesSqlite reports whether any function in `f` (including imported
// `std/sqlite` functions) invokes a `sqlite_*` runtime builtin.
func FileUsesSqlite(f *File, isStdSqlite func(string) bool) bool {
	if f == nil || isStdSqlite == nil {
		return false
	}
	found := false
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *IntLitExpr, *IdentExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
			// leaf expressions
		case *CallExpr:
			if IsSqliteBuiltin(x.Callee) {
				found = true
				return
			}
			for _, a := range x.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *UnaryExpr:
			walkExpr(x.X)
		case *TryExpr:
			walkExpr(x.X)
		case *CoalesceExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *IndexExpr:
			walkExpr(x.BaseExpr)
			walkExpr(x.Index)
			for _, r := range x.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			walkExpr(x.Lo)
			walkExpr(x.Hi)
		case *FieldExpr:
			walkExpr(x.X)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				walkExpr(fld.Value)
			}
		case *FnLitExpr:
			walkStmts(x.Body)
		case *QuantExpr:
			walkExpr(x.Collection)
			walkExpr(x.Where)
			walkExpr(x.Body)
		}
	}
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *BreakStmt, *ContinueStmt:
				// leaf statements
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *ConstDeclStmt:
				for _, d := range s.Decls {
					walkExpr(d.Init)
				}
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *ReturnStmt:
				walkExpr(s.Value)
				for _, v := range s.Values {
					walkExpr(v)
				}
			case *ExprStmt:
				walkExpr(s.Expr)
			case *DeferStmt:
				if s.Stmt != nil {
					walkStmts([]Stmt{s.Stmt})
				}
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, c := range s.Cases {
					for _, v := range c.Values {
						walkExpr(v)
					}
					walkStmts(c.Body)
				}
			}
		}
	}
	for _, fn := range f.Funcs {
		if !isStdSqlite(fn.File) {
			continue
		}
		walkStmts(fn.Body)
		if found {
			return true
		}
	}
	return false
}

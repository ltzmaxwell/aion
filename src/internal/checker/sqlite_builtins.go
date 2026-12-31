package checker

import "fmt"

func (c *Checker) checkSqliteBuiltinCall(ex *CallExpr, argTypes []TypeRef) (TypeRef, *Diagnostic) {
	spec, ok := sqliteBuiltins[ex.Callee]
	if !ok {
		return TypeRef{}, nil
	}
	if !isStdSqliteFile(c.file) {
		return TypeRef{}, &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          ex.Span,
			Message:       fmt.Sprintf("internal builtin %q is restricted to std/sqlite; import \"std/sqlite\" instead", ex.Callee),
			SuggestedEdit: "import \"std/sqlite\"",
		}
	}
	if len(argTypes) != len(spec.Params) {
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      ex.Span,
			Message:   fmt.Sprintf("%s expects %d argument(s), got %d", ex.Callee, len(spec.Params), len(argTypes)),
		}
	}
	for i, want := range spec.Params {
		got := argTypes[i]
		match := false
		switch want {
		case "slice:u8":
			match = got.Name == "Slice" && got.DType == "u8"
		case "i64":
			match = got.Name == "i64" || got.Name == "int"
		case "f64":
			match = got.Name == "f64" || got.Name == "flit"
		case "str":
			match = got.Name == "str"
		case "dir":
			match = got.Name == "Dir"
		}
		if !match {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Args[i].Expr.ExprSpan(),
				Message:   fmt.Sprintf("%s argument %d expects %s, got %s", ex.Callee, i+1, want, formatTypeRef(got)),
			}
		}
	}
	return sqliteTypeRef(spec.Ret, ex.Span), nil
}

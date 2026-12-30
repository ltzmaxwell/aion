package ast

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// IsIntType reports whether name is a built-in signed or unsigned integer type.
func IsIntType(name string) bool {
	switch name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return true
	}
	return false
}

// IsNumType reports whether name is a built-in integer or floating-point type.
func IsNumType(name string) bool {
	return IsIntType(name) || name == "f32" || name == "f64"
}

// ArrayDTypeParts splits an Array DType "<len>:<elemKey>" into its length string and element key.
func ArrayDTypeParts(dt string) (lenPart, elemKey string, ok bool) {
	lenPart, elemKey, ok = strings.Cut(dt, ":")
	return lenPart, elemKey, ok && lenPart != "" && elemKey != ""
}

// ParseArrayDType parses an Array DType "<N>:<elemKey>" into N and elemKey.
func ParseArrayDType(dt string) (n int64, elemKey string, ok bool) {
	lenPart, elemKey, has := ArrayDTypeParts(dt)
	if !has {
		return 0, "", false
	}
	v, err := strconv.ParseInt(lenPart, 10, 64)
	if err != nil || v < 0 {
		return 0, "", false
	}
	return v, elemKey, true
}

// ContainerElemKey encodes a TypeRef into the compact element key used in Slice/Array/Map/Chan/Mutex DTypes.
func ContainerElemKey(t TypeRef) string {
	switch t.Name {
	case "Ref":
		if t.DType != "" {
			return "Ref:" + t.DType
		}
	case "Slice":
		if t.DType != "" {
			return "Slice:" + t.DType
		}
	case "Array":
		if t.DType != "" {
			return "Array:" + t.DType
		}
	case "Map":
		if t.DType != "" {
			return "Map:" + t.DType
		}
	case "Chan":
		if t.DType != "" {
			return "Chan:" + t.DType
		}
	case "Mutex":
		if t.DType != "" {
			return "Mutex:" + t.DType
		}
	}
	return t.Name
}

// InnerKey builds the DType string for a container TypeRef from its parsed Inner children.
func InnerKey(t TypeRef) string {
	switch {
	case t.Name == "Map" && len(t.Inner) == 2:
		k, v := t.Inner[0], t.Inner[1]
		if (v.Name == "Ref" || v.Name == "Slice" || v.Name == "Array") && v.DType != "" {
			return k.Name + ":" + v.Name + ":" + v.DType
		}
		return k.Name + ":" + v.Name
	case t.Name == "Array" && len(t.Inner) == 1:
		lenPart := strconv.FormatInt(t.ArrayLen, 10)
		if t.ArrayLenName != "" {
			lenPart = t.ArrayLenName
		}
		return lenPart + ":" + ContainerElemKey(*t.Inner[0])
	case len(t.Inner) != 1:
		return t.DType
	case t.Name == "Ref":
		return t.Inner[0].Name
	}
	return ContainerElemKey(*t.Inner[0])
}

// ParseContainerElemKey decodes a compact container element key back into a TypeRef.
func ParseContainerElemKey(key string, sp Span) TypeRef {
	switch {
	case strings.HasPrefix(key, "Ref:"):
		inner := ParseContainerElemKey(strings.TrimPrefix(key, "Ref:"), sp)
		return TypeRef{Name: "Ref", DType: inner.Name, Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Slice:"):
		inner := ParseContainerElemKey(strings.TrimPrefix(key, "Slice:"), sp)
		return TypeRef{Name: "Slice", DType: ContainerElemKey(inner), Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Array:"):
		rest := strings.TrimPrefix(key, "Array:")
		if n, ek, ok := ParseArrayDType(rest); ok {
			inner := ParseContainerElemKey(ek, sp)
			arr := TypeRef{Name: "Array", ArrayLen: n, Inner: []*TypeRef{&inner}, Span: sp}
			arr.DType = InnerKey(arr)
			return arr
		}
	case strings.HasPrefix(key, "Chan:"):
		inner := ParseContainerElemKey(strings.TrimPrefix(key, "Chan:"), sp)
		return TypeRef{Name: "Chan", DType: ContainerElemKey(inner), Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Mutex:"):
		inner := ParseContainerElemKey(strings.TrimPrefix(key, "Mutex:"), sp)
		return TypeRef{Name: "Mutex", DType: ContainerElemKey(inner), Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Map:"):
		rest := strings.TrimPrefix(key, "Map:")
		if parts := strings.SplitN(rest, ":", 2); len(parts) == 2 {
			kt := TypeRef{Name: parts[0], Span: sp}
			vt := ParseContainerElemKey(parts[1], sp)
			return TypeRef{Name: "Map", DType: kt.Name + ":" + ContainerElemKey(vt), Inner: []*TypeRef{&kt, &vt}, Span: sp}
		}
	}
	return TypeRef{Name: key, Span: sp}
}

// FormatArrayTypeRef formats a fixed-size array TypeRef for diagnostics and LSP hover.
func FormatArrayTypeRef(t TypeRef, fmtElem func(TypeRef) string) string {
	lenStr := strconv.FormatInt(t.ArrayLen, 10)
	if t.ArrayLenName != "" {
		lenStr = t.ArrayLenName
	} else if t.DType != "" {
		if lp, _, ok := ArrayDTypeParts(t.DType); ok {
			lenStr = lp
		}
	}
	var elemStr string
	if len(t.Inner) == 1 && t.Inner[0] != nil {
		elemStr = fmtElem(*t.Inner[0])
	} else if _, ek, ok := ArrayDTypeParts(t.DType); ok {
		elemStr = fmtElem(ParseContainerElemKey(ek, t.Span))
	}
	return "[" + lenStr + "]" + elemStr
}

// MapValTypeFromDType parses the value TypeRef encoded in a Map DType string.
func MapValTypeFromDType(mapDType string) TypeRef {
	idx := strings.IndexByte(mapDType, ':')
	if idx < 0 {
		return TypeRef{Name: "i64"}
	}
	valSpec := mapDType[idx+1:]
	if strings.HasPrefix(valSpec, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(valSpec, "Ref:")}
	}
	if strings.HasPrefix(valSpec, "Slice:") {
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(valSpec, "Slice:")}
	}
	return TypeRef{Name: valSpec}
}

// FormatTypeRef formats ty in human-readable Aion source syntax.
func FormatTypeRef(ty TypeRef) string {
	if ty.Name == "" {
		return ""
	}
	switch ty.Name {
	case "Array":
		return FormatArrayTypeRef(ty, FormatTypeRef)
	case "Slice":
		if strings.HasPrefix(ty.DType, "Ref:") {
			return "[]Ref[" + strings.TrimPrefix(ty.DType, "Ref:") + "]"
		}
		return "[]" + ty.DType
	case "Ref":
		return "Ref[" + ty.DType + "]"
	case "Map":
		if idx := strings.IndexByte(ty.DType, ':'); idx >= 0 {
			kt := ty.DType[:idx]
			vt := FormatTypeRef(MapValTypeFromDType(ty.DType))
			return fmt.Sprintf("Map[%s, %s]", kt, vt)
		}
		return "Map[" + ty.DType + "]"
	case "Func":
		var ps []string
		for _, p := range ty.FnParams {
			ps = append(ps, FormatTypeRef(p))
		}
		prefix := "func"
		if ty.Scoped {
			prefix = "scoped func"
		}
		ret := ""
		if ty.FnRet != nil && ty.FnRet.Name != "" {
			ret = " " + FormatTypeRef(*ty.FnRet)
		}
		return fmt.Sprintf("%s(%s)%s", prefix, strings.Join(ps, ", "), ret)
	default:
		if len(ty.TypeArgs) > 0 {
			args := make([]string, len(ty.TypeArgs))
			for i, a := range ty.TypeArgs {
				args[i] = FormatTypeRef(a)
			}
			return fmt.Sprintf("%s[%s]", ty.Name, strings.Join(args, ", "))
		}
		return ty.Name
	}
}

// OpLevel orders the binary operators as the parser does: a higher level binds tighter.
func OpLevel(op string) int {
	for i, ops := range []string{"==>", "||", "&&", "== != < <= > >=", "|", "^", "&", "<< >>", "+ -", "* / %"} {
		if slices.Contains(strings.Fields(ops), op) {
			return i + 1
		}
	}
	return 0
}

// GoBitArithPrec maps operators in Go's precedence levels 4 and 5; all other ops return 0.
func GoBitArithPrec(op string) int {
	switch op {
	case "+", "-", "|", "^":
		return 4
	case "*", "/", "%", "<<", ">>", "&":
		return 5
	}
	return 0
}

// PrecConflict reports whether parent and an unparenthesized child in Go levels 4-5 group
// differently in Go and Aion (left child needs Go(child) >= Go(parent); right needs >).
func PrecConflict(parent, child string, isRight bool) bool {
	gp, gc := GoBitArithPrec(parent), GoBitArithPrec(child)
	if gp == 0 || gc == 0 {
		return false
	}
	if isRight {
		return gc <= gp
	}
	return gc < gp
}

// FormatExprShort writes e on one line, with the parentheses needed to read it back as e.
func FormatExprShort(e Expr) string {
	if e == nil {
		return ""
	}
	in := func(x Expr, level int, parentOp string, isRight bool) string { // an operand that must bind at least as tightly as level
		s := FormatExprShort(x)
		_, quant := x.(*QuantExpr)
		if b, ok := x.(*BinaryExpr); ok && (OpLevel(b.Op) < level || PrecConflict(parentOp, b.Op, isRight)) || quant {
			return "(" + s + ")"
		}
		return s
	}
	const tight = 11
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return fmt.Sprintf("%d", x.UVal)
		}
		if x.Typed {
			return fmt.Sprintf("i64(%d)", x.Val)
		}
		return fmt.Sprintf("%d", x.Val)
	case *FloatLitExpr:
		return x.Text
	case *StrLitExpr:
		return fmt.Sprintf("%q", x.Val)
	case *BoolLitExpr:
		return fmt.Sprintf("%v", x.Val)
	case *NilLitExpr:
		return "nil"
	case *IdentExpr:
		return x.Name
	case *UnaryExpr:
		if s := in(x.X, tight, "", false); x.Op != "-" || !strings.HasPrefix(s, "-") {
			return x.Op + s
		}
		return "-(" + FormatExprShort(x.X) + ")"
	case *BinaryExpr:
		l, r := OpLevel(x.Op), OpLevel(x.Op)+1
		if x.Op == "==>" { // groups to the right
			l, r = r, l
		}
		return fmt.Sprintf("%s %s %s", in(x.Left, l, x.Op, false), x.Op, in(x.Right, r, x.Op, true))
	case *FieldExpr:
		return in(x.X, tight, "", false) + "." + x.Field
	case *CallExpr:
		var args []string
		for _, a := range x.Args {
			args = append(args, FormatExprShort(a.Expr))
		}
		return fmt.Sprintf("%s(%s)", x.Callee, strings.Join(args, ", "))
	case *IndexExpr:
		base := x.Base
		if x.BaseExpr != nil {
			base = in(x.BaseExpr, tight, "", false)
		}
		at := []string{FormatExprShort(x.Index)}
		for _, i := range x.Rest {
			at = append(at, FormatExprShort(i))
		}
		return fmt.Sprintf("%s[%s]", base, strings.Join(at, ", "))
	case *SliceExpr:
		return fmt.Sprintf("%s[%s:%s]", x.Base, FormatExprShort(x.Lo), FormatExprShort(x.Hi))
	case *QuantExpr:
		s := x.Kind + " " + x.KeyVar
		if x.ValVar != "" {
			s += ", " + x.ValVar
		}
		if x.Collection != nil {
			s += " in " + FormatExprShort(x.Collection)
		} else if x.VarType != nil {
			s += ": " + FormatTypeRef(*x.VarType)
		}
		if x.Where != nil {
			s += " where " + FormatExprShort(x.Where)
		}
		return s + ": " + FormatExprShort(x.Body)
	default:
		return "..."
	}
}

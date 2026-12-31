package ast

import (
	"math"
	"math/big"
	"strconv"
)

// IntLitFitsType reports whether an untyped signed integer literal value fits in integer type ty.
func IntLitFitsType(val int64, ty string) bool {
	switch ty {
	case "i8":
		return val >= -128 && val <= 127
	case "u8":
		return val >= 0 && val <= 255
	case "i16":
		return val >= -32768 && val <= 32767
	case "u16":
		return val >= 0 && val <= 65535
	case "i32":
		return val >= -2147483648 && val <= 2147483647
	case "u32":
		return val >= 0 && val <= 4294967295
	case "u64":
		return val >= 0
	case "i64":
		return true
	}
	return false
}

// IsNarrowOrUnsignedInt reports whether ty is a fixed-width integer type other than i64.
func IsNarrowOrUnsignedInt(ty string) bool {
	switch ty {
	case "i8", "i16", "i32", "u8", "u16", "u32", "u64":
		return true
	}
	return false
}

// IntBits returns the bit width of a fixed-width integer type name (e.g. "i64" -> 64, "u8" -> 8).
func IntBits(typ string) uint {
	n, _ := strconv.Atoi(typ[1:])
	return uint(n)
}

// IntFits reports whether v is a representable value of fixed-width integer type typ.
func IntFits(v *big.Int, typ string) bool {
	if typ[0] == 'u' {
		return v.Sign() >= 0 && v.BitLen() <= int(IntBits(typ))
	}
	lim := new(big.Int).Lsh(big.NewInt(1), IntBits(typ)-1)
	return v.Cmp(lim) < 0 && v.Cmp(new(big.Int).Neg(lim)) >= 0
}

// WrapInt keeps the low bits of v that fit in typ, as an integer cast does.
func WrapInt(v *big.Int, typ string) *big.Int {
	mod := new(big.Int).Lsh(big.NewInt(1), IntBits(typ))
	r := new(big.Int).Mod(v, mod)
	if !IntFits(r, typ) {
		r.Sub(r, mod)
	}
	return r
}

// IntToFloat converts big integer n to float64 rounded to typ ("f32" or "f64").
func IntToFloat(n *big.Int, typ string) float64 {
	x := new(big.Float).SetInt(n)
	if typ == "f32" {
		f, _ := x.Float32()
		return float64(f)
	}
	f, _ := x.Float64()
	return f
}

// FloatHolds reports whether the float type typ ("f32" or "f64") represents n exactly.
func FloatHolds(n *big.Int, typ string) bool {
	f := IntToFloat(n, typ)
	return !math.IsInf(f, 0) && new(big.Float).SetInt(n).Cmp(big.NewFloat(f)) == 0
}

// MathBuiltinResultType returns the result float type ("f64" or "f32") of a
// math builtin from its argument type names, or ("", false) for other names.
func MathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	switch name {
	case "sqrt", "rsqrt", "exp", "log", "cos", "sin":
		if len(argTypes) >= 1 && argTypes[0] == "f64" {
			return "f64", true
		}
		return "f32", true
	case "pow":
		if len(argTypes) >= 1 && argTypes[0] == "f64" || len(argTypes) >= 2 && argTypes[1] == "f64" {
			return "f64", true
		}
		return "f32", true
	}
	return "", false
}

// Unify returns the common numeric type for two operand types.
func Unify(a, b string) string {
	switch {
	case a == "f64" || b == "f64":
		return "f64"
	case a == "f32" || b == "f32":
		return "f32"
	case a == "flit" && b == "flit":
		return "flit"
	case a == "flit" || b == "flit":
		return "f32"
	case a == b && (a == "i8" || a == "i16" || a == "i32" || a == "u8" || a == "u16" || a == "u32" || a == "u64"):
		return a
	}
	return "i64"
}

// ArithType is the type the generated code computes `l op r` in.
func ArithType(l, r Expr, lt, rt string) string {
	lf, rf := IsFloatLit(l), IsFloatLit(r)
	switch {
	case lt == "f64" || rt == "f64":
		return "f64"
	case lt == "f32" && !lf || rt == "f32" && !rf || lf || rf:
		return "f32"
	case lt == rt:
		return lt
	}
	if lit, ok := r.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && IntLitFitsType(lit.Val, lt) {
		return lt
	}
	if lit, ok := l.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && IntLitFitsType(lit.Val, rt) {
		return rt
	}
	return "i64"
}

// BitType is the type of `l op r` for `&`, `|`, `^`, `<<` and `>>`, as in Go:
// that of both sides, or of the left side of a shift.
func BitType(op string, l, r Expr, lt, rt string) string {
	switch {
	case IsIntType(lt) && (lt == "u64" || op == "<<" || op == ">>"):
		return lt
	case !IsIntType(lt) || !IsIntType(rt):
		return "i64"
	}
	return ArithType(l, r, lt, rt)
}

// ResolveBinArithType computes the unified type for +, -, *, /, % once for all tools.
func ResolveBinArithType(op string, left, right Expr, lt, rt string) string {
	if (op == "+" || op == "-" || op == "*" || op == "/") &&
		(lt == "flit" && IsFloatMixIntLit(right) || rt == "flit" && IsFloatMixIntLit(left)) {
		return "flit"
	}
	ty := Unify(lt, rt)
	if op == "+" || op == "-" || op == "*" || op == "/" || op == "%" {
		if lit, ok := right.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && IsNarrowOrUnsignedInt(lt) && IntLitFitsType(lit.Val, lt) {
			ty = lt
		} else if lit, ok := left.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && IsNarrowOrUnsignedInt(rt) && IntLitFitsType(lit.Val, rt) {
			ty = rt
		}
	}
	return ty
}

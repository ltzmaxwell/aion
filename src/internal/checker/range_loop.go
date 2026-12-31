package checker

// checkRange refuses `range e` when e is not a slice or fixed-size array.
func (c *Checker) checkRange(s *VarDeclStmt) *Diagnostic {
	src := s.Init.(*CallExpr).Args[0].Expr
	ty, err := c.checkExpr(src)
	if err != nil || ty.Name == "Slice" || ty.Name == "Array" || ty.Name == "" {
		return err
	}
	hint := ""
	switch {
	case ty.Name == "str":
		hint = "; for its bytes, write `range str_to_bytes(s)`"
	case ty.Name == "Map":
		hint = "; for its keys, write `range map_keys(m)`"
	case isIntType(ty.Name):
		hint = "; to count, write `var i = 0` and then `for i < n { … i++ }`"
	}
	return c.typeErr(s.Span, "`range` runs over a slice, not %s%s", formatTypeRefShort(ty), hint)
}

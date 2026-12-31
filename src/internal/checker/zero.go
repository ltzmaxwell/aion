package checker

import (
	"aionc/internal/ast"
	"fmt"
)

// zeroBuiltin is the synthetic call `zero[T]()` becomes after monomorphization:
// MakeType is the concrete type T, Args is empty. No source identifier can start with `#`.
const zeroBuiltin = ast.ZeroBuiltin

// checkZeroInitializable is the single canonical checker predicate shared by `zero[T]()`
// and zero-initialized fixed-size stack arrays `[N]T{}` (SPEC §2.2).
//
// Rejects:
//   - Unknown / invalid types (via checkTypeKnown)
//   - Any type containing a capability ticket at any nesting depth (E107_CAPABILITY_FORGE)
//   - Any type whose zero value constructs a struct (directly, nested, inside a non-empty array,
//     or as variant 0 of an enum) carrying a struct invariant, or an empty enum (E200_TYPE_ERROR).
func (c *Checker) checkZeroInitializable(t TypeRef, sp Span, where string) *Diagnostic {
	if err := c.checkTypeKnown(t, sp); err != nil {
		return err
	}
	if !c.lenient && c.typeContainsCap(t, nil) {
		return &Diagnostic{
			ErrorCode:     "E107_CAPABILITY_FORGE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("cannot zero-initialize %s of capability-bearing type %q: zero initialization would forge a capability ticket", where, formatTypeRefShort(t)),
			SuggestedEdit: "pass a legitimately obtained capability ticket instead of zero-initializing",
		}
	}
	if hasInv, why := c.typeHasInvariant(t, nil); hasInv {
		return c.typeErr(sp, "cannot zero-initialize %s: %s has a struct invariant (construct a valid value explicitly)", where, why)
	}
	if !c.typeHasZero(t) {
		return c.typeErr(sp, "cannot zero-initialize %s of type %q: type has no zero value", where, writtenType(t))
	}
	return nil
}

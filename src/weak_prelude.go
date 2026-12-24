package main

import "fmt"

// Weak[T] points to an object without keeping it alive. It is a built-in generic struct, so
// slices, maps, enums and fields hold it like any other value. No source can write a name that
// starts with `#`, so only the code below can pair a cell with the type of its object.
const (
	weakCell   = "#weak"     // type: the untyped pointer inside a Weak[T]
	weakNew    = "#weak_new" // (Ref[T]) -> cell
	weakGet    = "#weak_get" // (cell, Ref[T]) -> Ref[T]; the second argument only gives the type
	weakSource = `package prelude

type Weak[T any] struct {
    cell WeakCell
}

func Weak[T any](r Ref[T]) Weak[T] nopanic {
    return Weak[T]{cell: weak_new(r)}
}

func (w Weak[T]) Value() Ref[T] nopanic {
    var none Ref[T] = nil
    return weak_get(w.cell, none)
}
`
)

// weakPrelude parses weakSource anew: later passes change the tree.
func weakPrelude() (*File, *Diagnostic) {
	f, d := parseFile("prelude", weakSource)
	if d != nil {
		return nil, d
	}
	f.Structs[0].Fields[0].Type.Name = weakCell
	for _, fn := range f.Funcs {
		visitStmts(fn.Body, func(e Expr) {
			if ce, ok := e.(*CallExpr); ok {
				ce.Callee = "#" + ce.Callee
			}
		}, nil)
	}
	return f, nil
}

// addWeak gives f the built-in Weak, unless f has a type of that name.
func addWeak(f *File, own bool) *Diagnostic {
	if own {
		return nil
	}
	for _, fn := range f.Funcs {
		if fn.Name != "Weak" {
			continue
		}
		if f.preludeUses["Weak"] {
			d := diagAt(fileOr(fn.File, f), fn.NameSpan, "E312_TYPE_NAME_CLASH", fmt.Sprintf("local function %q hides the built-in one that an imported package uses", fn.Name))
			d.SuggestedEdit = "rename the function"
			return d
		}
		own = true
	}
	w, d := weakPrelude()
	if d != nil {
		return d
	}
	sd := w.Structs[0]
	sd.Pkg, sd.Imported, sd.WeakOf = preludeOriginPkg, true, &TypeRef{Name: sd.TypeParams[0]}
	f.Structs = append(f.Structs, sd)
	for _, fn := range w.Funcs {
		if fn.Recv == nil && own {
			continue
		}
		fn.Pkg, fn.Imported, fn.Ends = preludeOriginPkg, true, true
		f.Funcs = append(f.Funcs, fn)
	}
	return nil
}

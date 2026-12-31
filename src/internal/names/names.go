package names

import (
	"reflect"
	"regexp"
	"strings"
	"sync"
)

const (
	// ShadowMark marks compiler-generated shadowed variable names (`x__s3`).
	ShadowMark = "__s"
	// TypeMark marks settled imported type names (`T_in_pkg`).
	TypeMark = "_in_"
)

// InternalNames maps each internal name the compiler made to the one the user wrote,
// so a user's own `x__s3` is never shortened in a message.
var InternalNames sync.Map

// CopyTexts maps each copy of a generic type or function to what the source writes:
// `Box__i64` to `Box[i64]`, and the prefix of a method on a reference, `Ref_T` to `Ref[T]`.
var CopyTexts sync.Map

var (
	internalWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*` + ShadowMark + `[0-9]+\b`)
	longTypeWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*` + TypeMark + `[A-Za-z0-9_]*`)
	copyWord     = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*_[A-Za-z0-9_]+`)
)

// WordSet splits s on whitespace and returns the set of words.
func WordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// IsPublic is Go's visibility rule: other packages can use a name only if it starts with an ASCII capital letter.
func IsPublic(name string) bool { return name != "" && name[0] >= 'A' && name[0] <= 'Z' }

// IsTestName reports whether name matches the `test_*` or `Test*` test function convention.
func IsTestName(name string) bool {
	return strings.HasPrefix(name, "test_") || strings.HasPrefix(name, "Test")
}

// Head returns the leading package or variable segment before the first dot,
// or nm itself if there is no dot.
func Head(nm string) string {
	if i := strings.IndexByte(nm, '.'); i >= 0 {
		return nm[:i]
	}
	return nm
}

// SourceTypes restores `pkg.T` in the word w, which may be `T_in_pkg__i64` or `Ref_T_in_pkg`.
func SourceTypes(w string) string {
	for i := range w {
		if i > 0 && w[i-1] != '_' {
			continue
		}
		for j := len(w); j > i; j-- {
			if j < len(w) && w[j] != '_' {
				continue
			}
			if src, ok := InternalNames.Load(w[i:j]); ok {
				return w[:i] + src.(string) + SourceTypes(w[j:])
			}
		}
	}
	return w
}

// SourceNames restores the names the user wrote in a message.
func SourceNames(s string) string {
	if strings.Contains(s, TypeMark) {
		s = longTypeWord.ReplaceAllStringFunc(s, SourceTypes)
	}
	if !strings.Contains(s, ShadowMark) {
		return s
	}
	return internalWord.ReplaceAllStringFunc(s, func(w string) string {
		if src, ok := InternalNames.Load(w); ok {
			return src.(string)
		}
		return w
	})
}

// MessageText is SourceNames that also restores generic copies. Certificates keep the names of copies.
func MessageText(s string) string {
	if strings.Contains(s, "__") || strings.Contains(s, "Ref_") {
		s = copyWord.ReplaceAllStringFunc(s, func(w string) string {
			if src, ok := CopyTexts.Load(w); ok {
				return src.(string)
			}
			if in, isRef := strings.CutPrefix(w, "Ref_"); isRef { // the receiver of a method
				if src, ok := CopyTexts.Load(in); ok {
					return "Ref[" + src.(string) + "]"
				}
			}
			return w
		})
	}
	return SourceNames(s)
}

// WithSourceNames returns a deep copy of v with SourceNames applied to every string field/element.
func WithSourceNames[T any](v T) (out T) {
	copySourceNames(reflect.ValueOf(&out).Elem(), reflect.ValueOf(&v).Elem())
	return out
}

func copySourceNames(to, from reflect.Value) {
	to.Set(from)
	switch from.Kind() {
	case reflect.String:
		to.SetString(SourceNames(from.String()))
	case reflect.Pointer:
		if !from.IsNil() {
			to.Set(reflect.New(from.Type().Elem()))
			copySourceNames(to.Elem(), from.Elem())
		}
	case reflect.Slice:
		if !from.IsNil() {
			to.Set(reflect.MakeSlice(from.Type(), from.Len(), from.Len()))
			for i := 0; i < from.Len(); i++ {
				copySourceNames(to.Index(i), from.Index(i))
			}
		}
	case reflect.Map:
		if from.IsNil() || from.Type().Key().Kind() != reflect.String {
			return
		}
		to.Set(reflect.MakeMapWithSize(from.Type(), from.Len()))
		for _, own := range []bool{false, true} { // a name the user wrote wins over an internal one
			for _, k := range from.MapKeys() {
				if nm := SourceNames(k.String()); (nm == k.String()) == own {
					to.SetMapIndex(reflect.ValueOf(nm).Convert(k.Type()), from.MapIndex(k))
				}
			}
		}
	case reflect.Struct:
		for i := 0; i < from.NumField(); i++ {
			if from.Type().Field(i).IsExported() {
				copySourceNames(to.Field(i), from.Field(i))
			}
		}
	}
}

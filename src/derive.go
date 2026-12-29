package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// M83 Pillar 2: Built-in, auditable `@derive(Json, Debug)` and `aionc expand`.
//
// Security & soundness invariants:
//   - Closed allowlist: only `Json` and `Debug` are accepted (enforced in parser.go).
//   - Zero reflection, zero `unsafe`, zero arbitrary proc-macro TCB.
//   - Every derived method/function expands into ordinary, readable pure-Aion source
//     parsed into standard AST nodes and verified by the full downstream pipeline
//     (`checkFileRaw` including `E107_CAPABILITY_FORGE` and `E109_SECRET_FLOW_LEAK`,
//     `lowerTry`, Tier-1 prover, Viper, and C11 codegen).
//   - `@derive(Json)` parses into locals, rejects duplicate/missing/unknown keys,
//     trailing garbage, >1 MiB inputs, >64 nesting depth, integer overflows, and
//     validates runtime struct invariants BEFORE constructing `T{...}`.

const deriveMaxJSONBytes = 1048576
const deriveMaxJSONDepth = 64

// Shared pure-Aion formatting helpers (injected once when any @derive(Debug) or @derive(Json) is used).
const deriveFmtHelpersSrc = `package _derive

func _aion_drv_push_str(mut out []u8, s str) {
    var i i64 = 0
    while i < len(s) {
        push(mut out, u8(str_byte(s, i)))
        i = i + 1
    }
}

func _aion_drv_push_quote(mut out []u8, s str) {
    push(mut out, u8(34))
    hex := "0123456789abcdef"
    var i i64 = 0
    while i < len(s) {
        b := str_byte(s, i)
        if b == 34 {
            push(mut out, u8(92))
            push(mut out, u8(34))
        } else if b == 92 {
            push(mut out, u8(92))
            push(mut out, u8(92))
        } else if b == 8 {
            push(mut out, u8(92))
            push(mut out, u8(98))
        } else if b == 12 {
            push(mut out, u8(92))
            push(mut out, u8(102))
        } else if b == 10 {
            push(mut out, u8(92))
            push(mut out, u8(110))
        } else if b == 13 {
            push(mut out, u8(92))
            push(mut out, u8(114))
        } else if b == 9 {
            push(mut out, u8(92))
            push(mut out, u8(116))
        } else if b < 32 {
            push(mut out, u8(92))
            push(mut out, u8(117))
            push(mut out, u8(48))
            push(mut out, u8(48))
            hi := b / 16
            lo := b % 16
            push(mut out, u8(str_byte(hex, hi)))
            push(mut out, u8(str_byte(hex, lo)))
        } else {
            push(mut out, u8(b))
        }
        i = i + 1
    }
    push(mut out, u8(34))
}

func _aion_drv_quote(s str) str {
    var out []u8 = make([]u8, 0)
    _aion_drv_push_quote(mut out, s)
    return bytes_to_str(out)
}

func _aion_drv_push_u64(mut out []u8, v u64) {
    if v == u64(0) {
        push(mut out, u8(48))
        return
    }
    start := len(out)
    var cur u64 = v
    while cur > u64(0) {
        d := cur % u64(10)
        push(mut out, u8(u64(48) + d))
        cur = cur / u64(10)
    }
    var lo i64 = start
    var hi i64 = len(out) - 1
    while lo < hi {
        tmp := out[lo]
        out[lo] = out[hi]
        out[hi] = tmp
        lo = lo + 1
        hi = hi - 1
    }
}

func _aion_drv_push_i64(mut out []u8, v i64) {
    if v < 0 {
        push(mut out, u8(45))
        if v == -9223372036854775807 - 1 {
            _aion_drv_push_u64(mut out, u64(9223372036854775808))
            return
        }
        _aion_drv_push_u64(mut out, u64(-v))
        return
    }
    _aion_drv_push_u64(mut out, u64(v))
}

func _aion_drv_u64_str(v u64) str {
    var out []u8 = make([]u8, 0)
    _aion_drv_push_u64(mut out, v)
    return bytes_to_str(out)
}

func _aion_drv_push_f64_json(mut out []u8, v f64) {
    if f64_is_nan(v) || f64_is_inf(v) {
        _aion_drv_push_str(mut out, "null")
        return
    }
    _aion_drv_push_str(mut out, f64_to_str(v))
}

func _aion_drv_f64_json(v f64) str {
    if f64_is_nan(v) || f64_is_inf(v) {
        return "null"
    }
    return f64_to_str(v)
}
`

// Self-contained pure-Aion RFC 8259 JSON parser primitives (injected once when any @derive(Json) is used).
const deriveJsonHelpersSrc = `package _derive

func _aion_json_skip_ws(s str, pos i64) i64 {
    var p i64 = pos
    while p < len(s) {
        b := str_byte(s, p)
        if b == 32 || b == 9 || b == 10 || b == 13 {
            p = p + 1
        } else {
            break
        }
    }
    return p
}

func _aion_json_hex_val(b i64) i64 {
    if b >= 48 && b <= 57 {
        return b - 48
    }
    if b >= 65 && b <= 70 {
        return b - 55
    }
    if b >= 97 && b <= 102 {
        return b - 87
    }
    return -1
}

func _aion_json_match_key(s str, lo i64, hi i64, target str) bool {
    if hi - lo != len(target) {
        return false
    }
    var i i64 = 0
    while i < len(target) {
        if str_byte(s, lo + i) != str_byte(target, i) {
            return false
        }
        i = i + 1
    }
    return true
}

func _aion_json_parse_str(s str, mut pos i64) Result[str, str] {
    pos = _aion_json_skip_ws(s, pos)
    if pos >= len(s) || str_byte(s, pos) != 34 {
        return Result[str, str].Err("expected json string")
    }
    pos = pos + 1
    start := pos
    // Fast path: unescaped string slices directly without building a []u8 buffer.
    while pos < len(s) {
        b := str_byte(s, pos)
        if b == 34 {
            end := pos
            pos = pos + 1
            return Result[str, str].Ok(str_slice(s, start, end))
        }
        if b < 32 {
            return Result[str, str].Err("unescaped control character in json string")
        }
        if b == 92 {
            break
        }
        pos = pos + 1
    }
    if pos >= len(s) {
        return Result[str, str].Err("unterminated json string")
    }
    var out []u8 = make([]u8, 0)
    var k i64 = start
    while k < pos {
        push(mut out, u8(str_byte(s, k)))
        k = k + 1
    }
    while pos < len(s) {
        b := str_byte(s, pos)
        if b == 34 {
            pos = pos + 1
            return Result[str, str].Ok(bytes_to_str(out))
        }
        if b < 32 {
            return Result[str, str].Err("unescaped control character in json string")
        }
        if b == 92 {
            pos = pos + 1
            if pos >= len(s) {
                return Result[str, str].Err("unterminated escape in json string")
            }
            e := str_byte(s, pos)
            pos = pos + 1
            if e == 34 {
                push(mut out, u8(34))
            } else if e == 92 {
                push(mut out, u8(92))
            } else if e == 47 {
                push(mut out, u8(47))
            } else if e == 98 {
                push(mut out, u8(8))
            } else if e == 102 {
                push(mut out, u8(12))
            } else if e == 110 {
                push(mut out, u8(10))
            } else if e == 114 {
                push(mut out, u8(13))
            } else if e == 116 {
                push(mut out, u8(9))
            } else if e == 117 {
                if pos + 4 > len(s) {
                    return Result[str, str].Err("truncated unicode escape in json string")
                }
                h0 := _aion_json_hex_val(str_byte(s, pos))
                h1 := _aion_json_hex_val(str_byte(s, pos + 1))
                h2 := _aion_json_hex_val(str_byte(s, pos + 2))
                h3 := _aion_json_hex_val(str_byte(s, pos + 3))
                if h0 < 0 || h1 < 0 || h2 < 0 || h3 < 0 {
                    return Result[str, str].Err("invalid hex digit in unicode escape")
                }
                pos = pos + 4
                cp := ((h0 * 16 + h1) * 16 + h2) * 16 + h3
                if cp >= 55296 && cp <= 56319 {
                    if pos + 6 > len(s) || str_byte(s, pos) != 92 || str_byte(s, pos + 1) != 117 {
                        return Result[str, str].Err("unpaired high UTF-16 surrogate in json string")
                    }
                    l0 := _aion_json_hex_val(str_byte(s, pos + 2))
                    l1 := _aion_json_hex_val(str_byte(s, pos + 3))
                    l2 := _aion_json_hex_val(str_byte(s, pos + 4))
                    l3 := _aion_json_hex_val(str_byte(s, pos + 5))
                    if l0 < 0 || l1 < 0 || l2 < 0 || l3 < 0 {
                        return Result[str, str].Err("invalid hex digit in low UTF-16 surrogate")
                    }
                    lo_cp := ((l0 * 16 + l1) * 16 + l2) * 16 + l3
                    if lo_cp < 56320 || lo_cp > 57343 {
                        return Result[str, str].Err("invalid low UTF-16 surrogate in json string")
                    }
                    pos = pos + 6
                    full := 65536 + (cp - 55296) * 1024 + (lo_cp - 56320)
                    push(mut out, u8(240 + full / 262144))
                    push(mut out, u8(128 + (full / 4096) % 64))
                    push(mut out, u8(128 + (full / 64) % 64))
                    push(mut out, u8(128 + full % 64))
                } else if cp >= 56320 && cp <= 57343 {
                    return Result[str, str].Err("unpaired low UTF-16 surrogate in json string")
                } else if cp < 128 {
                    push(mut out, u8(cp))
                } else if cp < 2048 {
                    push(mut out, u8(192 + cp / 64))
                    push(mut out, u8(128 + cp % 64))
                } else {
                    push(mut out, u8(224 + cp / 4096))
                    push(mut out, u8(128 + (cp / 64) % 64))
                    push(mut out, u8(128 + cp % 64))
                }
            } else {
                return Result[str, str].Err("invalid escape sequence in json string")
            }
        } else {
            push(mut out, u8(b))
            pos = pos + 1
        }
    }
    return Result[str, str].Err("unterminated json string")
}

func _aion_json_parse_i64(s str, mut pos i64, lo i64, hi i64) Result[i64, str] {
    pos = _aion_json_skip_ws(s, pos)
    if pos >= len(s) {
        return Result[i64, str].Err("expected json integer")
    }
    var neg bool = false
    if str_byte(s, pos) == 45 {
        neg = true
        pos = pos + 1
    }
    if pos >= len(s) {
        return Result[i64, str].Err("expected digit in json integer")
    }
    first := str_byte(s, pos)
    if first < 48 || first > 57 {
        return Result[i64, str].Err("expected digit in json integer")
    }
    if first == 48 && pos + 1 < len(s) {
        nxt := str_byte(s, pos + 1)
        if nxt >= 48 && nxt <= 57 {
            return Result[i64, str].Err("leading zero in json integer")
        }
    }
    var limit u64 = u64(9223372036854775807)
    if neg {
        limit = u64(9223372036854775808)
    }
    var mag u64 = u64(0)
    while pos < len(s) {
        b := str_byte(s, pos)
        if b < 48 || b > 57 {
            break
        }
        d := u64(b - 48)
        if mag > (limit - d) / u64(10) {
            return Result[i64, str].Err("json integer overflow")
        }
        mag = mag * u64(10) + d
        pos = pos + 1
    }
    if pos < len(s) {
        tb := str_byte(s, pos)
        if tb == 46 || tb == 101 || tb == 69 {
            return Result[i64, str].Err("expected integer, got floating-point json number")
        }
    }
    var val i64 = 0
    if neg {
        if mag == u64(9223372036854775808) {
            val = -9223372036854775807 - 1
        } else {
            val = -i64(mag)
        }
    } else {
        val = i64(mag)
    }
    if val < lo || val > hi {
        return Result[i64, str].Err("json integer out of range for target type")
    }
    return Result[i64, str].Ok(val)
}

func _aion_json_parse_u64(s str, mut pos i64, hi u64) Result[u64, str] {
    pos = _aion_json_skip_ws(s, pos)
    if pos >= len(s) {
        return Result[u64, str].Err("expected json unsigned integer")
    }
    first := str_byte(s, pos)
    if first < 48 || first > 57 {
        return Result[u64, str].Err("expected unsigned digit in json integer")
    }
    if first == 48 && pos + 1 < len(s) {
        nxt := str_byte(s, pos + 1)
        if nxt >= 48 && nxt <= 57 {
            return Result[u64, str].Err("leading zero in json unsigned integer")
        }
    }
    var mag u64 = u64(0)
    while pos < len(s) {
        b := str_byte(s, pos)
        if b < 48 || b > 57 {
            break
        }
        d := u64(b - 48)
        if d > hi || mag > (hi - d) / u64(10) {
            return Result[u64, str].Err("json unsigned integer overflow")
        }
        mag = mag * u64(10) + d
        pos = pos + 1
    }
    if pos < len(s) {
        tb := str_byte(s, pos)
        if tb == 46 || tb == 101 || tb == 69 {
            return Result[u64, str].Err("expected unsigned integer, got floating-point json number")
        }
    }
    return Result[u64, str].Ok(mag)
}

func _aion_json_parse_f64(s str, mut pos i64) Result[f64, str] {
    pos = _aion_json_skip_ws(s, pos)
    start := pos
    if pos >= len(s) {
        return Result[f64, str].Err("expected json number")
    }
    if str_byte(s, pos) == 45 {
        pos = pos + 1
    }
    if pos >= len(s) {
        return Result[f64, str].Err("expected digit in json number")
    }
    first := str_byte(s, pos)
    if first == 48 {
        pos = pos + 1
        if pos < len(s) {
            nxt := str_byte(s, pos)
            if nxt >= 48 && nxt <= 57 {
                return Result[f64, str].Err("leading zero in json number")
            }
        }
    } else if first >= 49 && first <= 57 {
        while pos < len(s) {
            b := str_byte(s, pos)
            if b >= 48 && b <= 57 {
                pos = pos + 1
            } else {
                break
            }
        }
    } else {
        return Result[f64, str].Err("expected digit in json number")
    }
    if pos < len(s) && str_byte(s, pos) == 46 {
        pos = pos + 1
        if pos >= len(s) || str_byte(s, pos) < 48 || str_byte(s, pos) > 57 {
            return Result[f64, str].Err("expected fraction digit in json number")
        }
        while pos < len(s) {
            b := str_byte(s, pos)
            if b >= 48 && b <= 57 {
                pos = pos + 1
            } else {
                break
            }
        }
    }
    if pos < len(s) && (str_byte(s, pos) == 101 || str_byte(s, pos) == 69) {
        pos = pos + 1
        if pos < len(s) && (str_byte(s, pos) == 43 || str_byte(s, pos) == 45) {
            pos = pos + 1
        }
        if pos >= len(s) || str_byte(s, pos) < 48 || str_byte(s, pos) > 57 {
            return Result[f64, str].Err("expected exponent digit in json number")
        }
        while pos < len(s) {
            b := str_byte(s, pos)
            if b >= 48 && b <= 57 {
                pos = pos + 1
            } else {
                break
            }
        }
    }
    tok := str_slice(s, start, pos)
    val := str_to_f64(tok)
    if f64_is_nan(val) || f64_is_inf(val) {
        return Result[f64, str].Err("json number out of f64 range")
    }
    return Result[f64, str].Ok(val)
}

func _aion_json_parse_bool(s str, mut pos i64) Result[bool, str] {
    pos = _aion_json_skip_ws(s, pos)
    if pos + 4 <= len(s) && str_byte(s, pos) == 116 && str_byte(s, pos + 1) == 114 && str_byte(s, pos + 2) == 117 && str_byte(s, pos + 3) == 101 {
        pos = pos + 4
        return Result[bool, str].Ok(true)
    }
    if pos + 5 <= len(s) && str_byte(s, pos) == 102 && str_byte(s, pos + 1) == 97 && str_byte(s, pos + 2) == 108 && str_byte(s, pos + 3) == 115 && str_byte(s, pos + 4) == 101 {
        pos = pos + 5
        return Result[bool, str].Ok(false)
    }
    return Result[bool, str].Err("expected json boolean")
}

func _aion_json_parse_null(s str, mut pos i64) Result[Unit, str] {
    pos = _aion_json_skip_ws(s, pos)
    if pos + 4 <= len(s) && str_byte(s, pos) == 110 && str_byte(s, pos + 1) == 117 && str_byte(s, pos + 2) == 108 && str_byte(s, pos + 3) == 108 {
        pos = pos + 4
        return Result[Unit, str].Ok(Unit{})
    }
    return Result[Unit, str].Err("expected json null")
}

func _aion_json_short_key(k str) str {
    if len(k) > 64 {
        return _aion_drv_quote(str_slice(k, 0, 64)) + "..."
    }
    return _aion_drv_quote(k)
}
`

type deriveExpander struct {
	f         *File
	structs   map[string]*StructDecl
	enums     map[string]*EnumDecl
	funcs     map[string]*FnDecl
	needFmt   bool
	needJson  bool
	snippets  []string // recorded pure-Aion source blocks for `aionc expand`
	addedFns  int
	tmpSeq    int
}

// label is a type's name in the text that derived code writes: `Box` for a.Box[i64].
func (de *deriveExpander) label(name string) string {
	base := sourceType(name)
	if sd := de.structs[base]; sd != nil && len(sd.TypeParams) > 0 {
		name = base
	} else if ed := de.enums[base]; ed != nil && len(ed.TypeParams) > 0 {
		name = base
	}
	return plainTypeName(name)
}

func (de *deriveExpander) fresh(prefix string) string {
	de.tmpSeq++
	return fmt.Sprintf("_%s_%d", prefix, de.tmpSeq)
}

func hasDerive(derives []string, target string) bool {
	for _, d := range derives {
		if d == target {
			return true
		}
	}
	return false
}

func (de *deriveExpander) typeHasDebug(ty TypeRef) bool {
	if sd, ok := de.structs[ty.Name]; ok {
		return hasDerive(sd.Derives, "Debug") || de.funcs[sd.Name+".debug"] != nil
	}
	if ed, ok := de.enums[ty.Name]; ok {
		return hasDerive(ed.Derives, "Debug") || de.funcs[ed.Name+".debug"] != nil
	}
	return false
}

func (de *deriveExpander) typeHasJson(ty TypeRef) bool {
	if sd, ok := de.structs[ty.Name]; ok {
		return hasDerive(sd.Derives, "Json") || (de.funcs[sd.Name+".to_json"] != nil && de.funcs["_aion_json_from_pos_"+sd.Name] != nil)
	}
	return false
}

func (de *deriveExpander) unwrapOptionType(ty TypeRef) (TypeRef, bool) {
	if ty.Name == "Option" && len(ty.TypeArgs) == 1 {
		return ty.TypeArgs[0], true
	}
	if ed, ok := de.enums[ty.Name]; ok && isBuiltinOption(ed) {
		return ed.OriginArgs[0], true
	}
	return TypeRef{}, false
}

func (de *deriveExpander) unwrapResultType(ty TypeRef) (TypeRef, TypeRef, bool) {
	if ty.Name == "Result" && len(ty.TypeArgs) == 2 {
		return ty.TypeArgs[0], ty.TypeArgs[1], true
	}
	if ed, ok := de.enums[ty.Name]; ok && isBuiltinResult(ed) {
		return ed.OriginArgs[0], ed.OriginArgs[1], true
	}
	return TypeRef{}, TypeRef{}, false
}

func (de *deriveExpander) sliceElemType(ty TypeRef) (TypeRef, bool) {
	if ty.Name != "Slice" {
		return TypeRef{}, false
	}
	if len(ty.Inner) == 1 && ty.Inner[0] != nil {
		return *ty.Inner[0], true
	}
	if ty.DType != "" {
		return parseContainerElemKey(ty.DType, ty.Span), true
	}
	return TypeRef{}, false
}

// typeSourceSpell renders a TypeRef back into valid Aion source syntax.
func typeSourceSpell(ty TypeRef) string {
	switch ty.Name {
	case "Slice":
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return "[]" + typeSourceSpell(*ty.Inner[0])
		}
		if ty.DType != "" {
			return "[]" + typeSourceSpell(parseContainerElemKey(ty.DType, ty.Span))
		}
		return "[]u8"
	case "Map":
		return formatTypeRefShort(ty)
	case "Ref":
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return "Ref[" + typeSourceSpell(*ty.Inner[0]) + "]"
		}
		return "Ref[" + ty.DType + "]"
	case "Option":
		if len(ty.TypeArgs) == 1 {
			return "Option[" + typeSourceSpell(ty.TypeArgs[0]) + "]"
		}
	case "Result":
		if len(ty.TypeArgs) == 2 {
			return "Result[" + typeSourceSpell(ty.TypeArgs[0]) + ", " + typeSourceSpell(ty.TypeArgs[1]) + "]"
		}
	}
	if len(ty.TypeArgs) > 0 {
		args := make([]string, len(ty.TypeArgs))
		for i, a := range ty.TypeArgs {
			args[i] = typeSourceSpell(a)
		}
		return ty.Name + "[" + strings.Join(args, ", ") + "]"
	}
	return ty.Name
}

// checkDeriveSecurity performs early clear diagnostics for direct or transitive
// `@secret` fields and capability types. Downstream `checkFileRaw` + `checkSecretFlow`
// ALSO enforce `E107`/`E109` on the expanded pure-Aion AST.
func (de *deriveExpander) checkDeriveSecurity(file string, sp Span, target, ownerName string, ty TypeRef, fieldName string, isSecret bool, seen map[string]bool) *Diagnostic {
	if isSecret {
		return &Diagnostic{
			ErrorCode:     "E109_SECRET_FLOW_LEAK",
			File:          file,
			Span:          sp,
			Message:       fmt.Sprintf("@derive(%s) on %s cannot expose `@secret` field %q", target, ownerName, fieldName),
			SuggestedEdit: fmt.Sprintf("remove %s from @derive or write a manual method that omits or hashes %q", target, fieldName),
		}
	}
	if isCapType(ty.Name) {
		return &Diagnostic{
			ErrorCode:     "E107_CAPABILITY_FORGE",
			File:          file,
			Span:          sp,
			Message:       fmt.Sprintf("@derive(%s) on %s cannot serialize or construct capability field %q of type %s", target, ownerName, fieldName, ty.Name),
			SuggestedEdit: "keep capability tickets out of derived data structs",
		}
	}
	if ty.Name == "Func" || ty.Name == "Chan" || ty.Name == "Mutex" || ty.Name == "Ref" || ty.Name == "Map" {
		return &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      file,
			Span:      sp,
			Message:   fmt.Sprintf("@derive(%s) on %s does not support field %q of type %s", target, ownerName, fieldName, typeSourceSpell(ty)),
		}
	}
	if elem, ok := de.sliceElemType(ty); ok {
		return de.checkDeriveSecurity(file, sp, target, ownerName, elem, fieldName, false, seen)
	}
	if elem, ok := de.unwrapOptionType(ty); ok {
		if _, twice := de.unwrapOptionType(elem); twice && target == "Json" {
			return diagAt(file, sp, "E200_TYPE_ERROR", fmt.Sprintf("@derive(Json) on %s: field %q is an Option of an Option, and Json has one null for both", ownerName, fieldName))
		}
		if target == "Json" && (elem.Name == "f32" || elem.Name == "f64") {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          file,
				Span:          sp,
				Message:       fmt.Sprintf("@derive(Json) on %s: field %q is an %s, and Json has one null for None and for Inf or NaN", ownerName, fieldName, typeSourceSpell(ty)),
				SuggestedEdit: fmt.Sprintf("use a plain %s field and a bool, or an Option of a struct that holds the %s", elem.Name, elem.Name),
			}
		}
		return de.checkDeriveSecurity(file, sp, target, ownerName, elem, fieldName, false, seen)
	}
	if tOk, tErr, ok := de.unwrapResultType(ty); ok {
		if d := de.checkDeriveSecurity(file, sp, target, ownerName, tOk, fieldName, false, seen); d != nil {
			return d
		}
		return de.checkDeriveSecurity(file, sp, target, ownerName, tErr, fieldName, false, seen)
	}
	if sd, ok := de.structs[ty.Name]; ok && len(sd.TypeParams) == 0 {
		if seen["S:"+sd.Name] {
			return nil
		}
		seen["S:"+sd.Name] = true
		for _, fld := range sd.Fields {
			if d := de.checkDeriveSecurity(file, sp, target, ownerName, fld.Type, fieldName+"."+fld.Name, fld.Secret, seen); d != nil {
				return d
			}
		}
	}
	if ed, ok := de.enums[ty.Name]; ok && len(ed.TypeParams) == 0 {
		if seen["E:"+ed.Name] {
			return nil
		}
		seen["E:"+ed.Name] = true
		for _, v := range ed.Variants {
			if v.HasType {
				if d := de.checkDeriveSecurity(file, sp, target, ownerName, v.Type, fieldName+"."+v.Name, false, seen); d != nil {
					return d
				}
			}
		}
	}
	return nil
}

// expandDerives expands `@derive(Json, Debug)` on concrete structs and enums.
// When postMono is false, it expands non-generic types before monomorphization;
// when postMono is true, it expands any newly monomorphized generic instances.
func expandDerives(f *File, postMono bool) (int, *Diagnostic) {
	return expandDerivesWithRecord(f, postMono, nil)
}

func expandDerivesWithRecord(f *File, postMono bool, outSnippets *[]string) (int, *Diagnostic) {
	if f == nil {
		return 0, nil
	}
	de := &deriveExpander{
		f:       f,
		structs: map[string]*StructDecl{},
		enums:   map[string]*EnumDecl{},
		funcs:   map[string]*FnDecl{},
	}
	for _, sd := range f.Structs {
		de.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		de.enums[ed.Name] = ed
	}
	for _, fn := range f.Funcs {
		de.funcs[fn.Name] = fn
	}

	// Eagerly validate generic templates so invalid `@derive` annotations are rejected
	// even if the generic type is never instantiated (L2).
	for _, sd := range f.Structs {
		if len(sd.Derives) == 0 || len(sd.TypeParams) == 0 {
			continue
		}
		file := sd.File
		if file == "" {
			file = f.Path
		}
		for _, target := range sd.Derives {
			if target == "Debug" {
				if d := de.checkDeriveMethodConflict(file, sd.DeriveSpan, "Debug", sd.Name, "debug"); d != nil {
					return de.addedFns, d
				}
			}
			if target == "Json" {
				if d := de.checkDeriveMethodConflict(file, sd.DeriveSpan, "Json", sd.Name, "to_json"); d != nil {
					return de.addedFns, d
				}
			}
			for _, fld := range sd.Fields {
				if fld.Secret {
					return de.addedFns, &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          file,
						Span:          fld.Span,
						Message:       fmt.Sprintf("@derive(%s) on %s cannot expose `@secret` field %q", target, sd.Name, fld.Name),
						SuggestedEdit: fmt.Sprintf("remove %s from @derive or write a manual method that omits or hashes %q", target, fld.Name),
					}
				}
				if isCapType(fld.Type.Name) {
					return de.addedFns, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          file,
						Span:          fld.Span,
						Message:       fmt.Sprintf("@derive(%s) on %s cannot serialize or construct capability field %q of type %s", target, sd.Name, fld.Name, fld.Type.Name),
						SuggestedEdit: "keep capability tickets out of derived data structs",
					}
				}
			}
		}
	}
	for _, ed := range f.Enums {
		if len(ed.Derives) == 0 || len(ed.TypeParams) == 0 {
			continue
		}
		file := ed.File
		if file == "" {
			file = f.Path
		}
		for _, target := range ed.Derives {
			if target == "Debug" {
				if d := de.checkDeriveMethodConflict(file, ed.DeriveSpan, "Debug", ed.Name, "debug"); d != nil {
					return de.addedFns, d
				}
			}
			if target == "Json" {
				return de.addedFns, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          file,
					Span:          ed.DeriveSpan,
					Message:       fmt.Sprintf("@derive(Json) is only supported on structs, not enum %q", ed.Name),
					SuggestedEdit: "use @derive(Debug) on enums or write custom JSON helpers",
				}
			}
		}
	}

	// Expand concrete structs.
	for _, sd := range f.Structs {
		if len(sd.Derives) == 0 || sd.DeriveExpanded || len(sd.TypeParams) > 0 {
			continue
		}
		if !postMono && de.structRefsGenericTemplate(sd) {
			// Defer until monomorphizeFile rewrites generic fields (e.g. Box[i64] -> Box__i64) (M1).
			continue
		}
		file := sd.File
		if file == "" {
			file = f.Path
		}
		for _, target := range sd.Derives {
			switch target {
			case "Debug":
				if err := de.expandStructDebug(sd, file); err != nil {
					return de.addedFns, err
				}
			case "Json":
				if err := de.expandStructJson(sd, file); err != nil {
					return de.addedFns, err
				}
			default:
				return de.addedFns, diagAt(file, sd.DeriveSpan, "E200_TYPE_ERROR", fmt.Sprintf("unknown @derive target %q", target))
			}
		}
		sd.DeriveExpanded = true
	}

	// Expand concrete enums.
	for _, ed := range f.Enums {
		if len(ed.Derives) == 0 || ed.DeriveExpanded || len(ed.TypeParams) > 0 {
			continue
		}
		if !postMono && de.enumRefsGenericTemplate(ed) {
			continue
		}
		file := ed.File
		if file == "" {
			file = f.Path
		}
		for _, target := range ed.Derives {
			switch target {
			case "Debug":
				if err := de.expandEnumDebug(ed, file); err != nil {
					return de.addedFns, err
				}
			case "Json":
				return de.addedFns, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          file,
					Span:          ed.DeriveSpan,
					Message:       fmt.Sprintf("@derive(Json) is only supported on structs, not enum %q", ed.Name),
					SuggestedEdit: "use @derive(Debug) on enums or write custom JSON helpers",
				}
			default:
				return de.addedFns, diagAt(file, ed.DeriveSpan, "E200_TYPE_ERROR", fmt.Sprintf("unknown @derive target %q", target))
			}
		}
		ed.DeriveExpanded = true
	}

	// Inject shared pure-Aion helper functions once per compilation unit when needed.
	// Never allow user code to hijack reserved `_aion_drv_*` / `_aion_json_*` helpers (M6).
	var helperSnippets []string
	if de.needFmt || de.needJson {
		already := de.funcs["_aion_drv_quote"] != nil && de.funcs["_aion_drv_quote"].File == "<derive:fmt>"
		if !already {
			if err := de.injectSource("<derive:fmt>", "", deriveFmtHelpersSrc, true); err != nil {
				return de.addedFns, err
			}
			helperSnippets = append(helperSnippets, stripPackageHeader(deriveFmtHelpersSrc))
		}
	}
	if de.needJson {
		already := de.funcs["_aion_json_skip_ws"] != nil && de.funcs["_aion_json_skip_ws"].File == "<derive:json>"
		if !already {
			if err := de.injectSource("<derive:json>", "", deriveJsonHelpersSrc, true); err != nil {
				return de.addedFns, err
			}
			helperSnippets = append(helperSnippets, stripPackageHeader(deriveJsonHelpersSrc))
		}
	}

	if outSnippets != nil {
		*outSnippets = append(*outSnippets, helperSnippets...)
		*outSnippets = append(*outSnippets, de.snippets...)
	}
	return de.addedFns, nil
}

func (de *deriveExpander) typeRefsGenericTemplate(ty TypeRef) bool {
	if len(ty.TypeArgs) > 0 {
		if ty.Name != "Option" && ty.Name != "Result" {
			return true
		}
		for _, ta := range ty.TypeArgs {
			if de.typeRefsGenericTemplate(ta) {
				return true
			}
		}
	}
	if elem, ok := de.sliceElemType(ty); ok {
		return de.typeRefsGenericTemplate(elem)
	}
	return false
}

func (de *deriveExpander) structRefsGenericTemplate(sd *StructDecl) bool {
	for _, fld := range sd.Fields {
		if de.typeRefsGenericTemplate(fld.Type) {
			return true
		}
	}
	return false
}

func (de *deriveExpander) enumRefsGenericTemplate(ed *EnumDecl) bool {
	for _, v := range ed.Variants {
		if v.HasType && de.typeRefsGenericTemplate(v.Type) {
			return true
		}
	}
	return false
}

func stripPackageHeader(src string) string {
	if idx := strings.IndexByte(src, '\n'); idx >= 0 && strings.HasPrefix(strings.TrimSpace(src[:idx]), "package ") {
		return strings.TrimSpace(src[idx+1:])
	}
	return strings.TrimSpace(src)
}

func (de *deriveExpander) ownPkg() string {
	for _, fn := range de.f.Funcs {
		if !fn.Imported && fn.Pkg != "" {
			return fn.Pkg
		}
	}
	return de.f.Package
}

func (de *deriveExpander) injectSource(file, pkg, src string, isHelper bool) *Diagnostic {
	pf, d := parseFile(file, src)
	if d != nil {
		return &Diagnostic{
			ErrorCode: "E900_INTERNAL_ERROR",
			File:      file,
			Span:      d.Span,
			Message:   fmt.Sprintf("internal error parsing @derive expansion: %s", d.Message),
		}
	}
	if pkg == "" {
		pkg = de.ownPkg()
	}
	for _, fn := range pf.Funcs {
		if existing := de.funcs[fn.Name]; existing != nil {
			if isHelper && existing.File != file {
				eFile := existing.File
				if eFile == "" {
					eFile = de.f.Path
				}
				return &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          eFile,
					Span:          existing.Span,
					Message:       fmt.Sprintf("reserved @derive helper name %q cannot be redefined by user code", fn.Name),
					SuggestedEdit: fmt.Sprintf("rename user function %q", fn.Name),
				}
			}
		}
		fn.File = file
		fn.Pkg, fn.Derived = pkg, true
		// Keep fn.Imported = false so the full downstream checker & secret-flow pass
		// strictly verifies every line of generated @derive helper and method code!
		de.f.Funcs = append(de.f.Funcs, fn)
		de.funcs[fn.Name] = fn
		de.addedFns++
	}
	return nil
}

func (de *deriveExpander) debugExprStmts(valExpr string, ty TypeRef, outVar string, file string, sp Span, ownerName, fieldName string, indent string) (string, *Diagnostic) {
	switch ty.Name {
	case "i8", "i16", "i32", "i64":
		return fmt.Sprintf("%s%s = %s + i64_to_str(i64(%s))\n", indent, outVar, outVar, valExpr), nil
	case "u8", "u16", "u32", "u64":
		de.needFmt = true
		return fmt.Sprintf("%s%s = %s + _aion_drv_u64_str(u64(%s))\n", indent, outVar, outVar, valExpr), nil
	case "f32", "f64":
		return fmt.Sprintf("%s%s = %s + f64_to_str(f64(%s))\n", indent, outVar, outVar, valExpr), nil
	case "bool":
		return fmt.Sprintf("%sif %s {\n%s    %s = %s + \"true\"\n%s} else {\n%s    %s = %s + \"false\"\n%s}\n",
			indent, valExpr, indent, outVar, outVar, indent, indent, outVar, outVar, indent), nil
	case "str":
		de.needFmt = true
		return fmt.Sprintf("%s%s = %s + _aion_drv_quote(%s)\n", indent, outVar, outVar, valExpr), nil
	case "Unit":
		return fmt.Sprintf("%s%s = %s + \"Unit{}\"\n", indent, outVar, outVar), nil
	}
	if elem, ok := de.sliceElemType(ty); ok {
		iv := de.fresh("di")
		ev := de.fresh("de")
		elemCode, err := de.debugExprStmts(ev, elem, outVar, file, sp, ownerName, fieldName+"[]", indent+"    ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s%s = %s + \"[\"\n", indent, outVar, outVar)
		fmt.Fprintf(&sb, "%svar %s i64 = 0\n", indent, iv)
		fmt.Fprintf(&sb, "%swhile %s < len(%s) {\n", indent, iv, valExpr)
		fmt.Fprintf(&sb, "%s    if %s > 0 {\n%s        %s = %s + \", \"\n%s    }\n", indent, iv, indent, outVar, outVar, indent)
		fmt.Fprintf(&sb, "%s    %s := %s[%s]\n", indent, ev, valExpr, iv)
		sb.WriteString(elemCode)
		fmt.Fprintf(&sb, "%s    %s = %s + 1\n", indent, iv, iv)
		fmt.Fprintf(&sb, "%s}\n", indent)
		fmt.Fprintf(&sb, "%s%s = %s + \"]\"\n", indent, outVar, outVar)
		return sb.String(), nil
	}
	if elem, ok := de.unwrapOptionType(ty); ok {
		bv := de.fresh("dv")
		innerCode, err := de.debugExprStmts(bv, elem, outVar, file, sp, ownerName, fieldName, indent+"        ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%smatch %s {\n", indent, valExpr)
		fmt.Fprintf(&sb, "%s    Some(%s) => {\n", indent, bv)
		fmt.Fprintf(&sb, "%s        %s = %s + \"Some(\"\n", indent, outVar, outVar)
		sb.WriteString(innerCode)
		fmt.Fprintf(&sb, "%s        %s = %s + \")\"\n", indent, outVar, outVar)
		fmt.Fprintf(&sb, "%s    }\n", indent)
		fmt.Fprintf(&sb, "%s    None => {\n%s        %s = %s + \"None\"\n%s    }\n", indent, indent, outVar, outVar, indent)
		fmt.Fprintf(&sb, "%s}\n", indent)
		return sb.String(), nil
	}
	if tOk, tErr, ok := de.unwrapResultType(ty); ok {
		okv := de.fresh("dok")
		errv := de.fresh("derr")
		okCode, err := de.debugExprStmts(okv, tOk, outVar, file, sp, ownerName, fieldName, indent+"        ")
		if err != nil {
			return "", err
		}
		errCode, err := de.debugExprStmts(errv, tErr, outVar, file, sp, ownerName, fieldName, indent+"        ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%smatch %s {\n", indent, valExpr)
		fmt.Fprintf(&sb, "%s    Ok(%s) => {\n", indent, okv)
		fmt.Fprintf(&sb, "%s        %s = %s + \"Ok(\"\n", indent, outVar, outVar)
		sb.WriteString(okCode)
		fmt.Fprintf(&sb, "%s        %s = %s + \")\"\n", indent, outVar, outVar)
		fmt.Fprintf(&sb, "%s    }\n", indent)
		fmt.Fprintf(&sb, "%s    Err(%s) => {\n", indent, errv)
		fmt.Fprintf(&sb, "%s        %s = %s + \"Err(\"\n", indent, outVar, outVar)
		sb.WriteString(errCode)
		fmt.Fprintf(&sb, "%s        %s = %s + \")\"\n", indent, outVar, outVar)
		fmt.Fprintf(&sb, "%s    }\n", indent)
		fmt.Fprintf(&sb, "%s}\n", indent)
		return sb.String(), nil
	}
	if de.typeHasDebug(ty) {
		return fmt.Sprintf("%s%s = %s + %s.debug()\n", indent, outVar, outVar, valExpr), nil
	}
	return "", &Diagnostic{
		ErrorCode:     "E200_TYPE_ERROR",
		File:          file,
		Span:          sp,
		Message:       fmt.Sprintf("@derive(Debug) on %s: field %q of type %s does not implement debug()", ownerName, fieldName, typeSourceSpell(ty)),
		SuggestedEdit: fmt.Sprintf("add `@derive(Debug)` to %s", typeSourceSpell(ty)),
	}
}

func (de *deriveExpander) checkDeriveMethodConflict(file string, sp Span, deriveName, typeName, meth string) *Diagnostic {
	for _, name := range []string{typeName + "." + meth, "Ref_" + typeName + "." + meth} {
		if de.funcs[name] != nil {
			return diagAt(file, sp, "E200_TYPE_ERROR", fmt.Sprintf("@derive(%s) conflicts with existing method %q", deriveName, name))
		}
	}
	return nil
}

func (de *deriveExpander) expandStructDebug(sd *StructDecl, file string) *Diagnostic {
	if d := de.checkDeriveMethodConflict(file, sd.DeriveSpan, "Debug", sd.Name, "debug"); d != nil {
		return d
	}
	for _, fld := range sd.Fields {
		if d := de.checkDeriveSecurity(file, fld.Span, "Debug", sd.Name, fld.Type, fld.Name, fld.Secret, map[string]bool{}); d != nil {
			return d
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "func (self %s) debug() str {\n", sd.Name)
	fmt.Fprintf(&sb, "    var _out str = %q\n", de.label(sd.Name)+"{")
	for i, fld := range sd.Fields {
		if i > 0 {
			sb.WriteString("    _out = _out + \", \"\n")
		}
		fmt.Fprintf(&sb, "    _out = _out + %q\n", fld.Name+": ")
		code, err := de.debugExprStmts("self."+fld.Name, fld.Type, "_out", file, fld.Span, sd.Name, fld.Name, "    ")
		if err != nil {
			return err
		}
		sb.WriteString(code)
	}
	sb.WriteString("    _out = _out + \"}\"\n")
	sb.WriteString("    return _out\n")
	sb.WriteString("}\n")

	fnSrc := sb.String()
	de.snippets = append(de.snippets, strings.TrimSpace(fnSrc))
	return de.injectSource(file, sd.Pkg, "package _derive\n\n"+fnSrc, false)
}

func (de *deriveExpander) expandEnumDebug(ed *EnumDecl, file string) *Diagnostic {
	if d := de.checkDeriveMethodConflict(file, ed.DeriveSpan, "Debug", ed.Name, "debug"); d != nil {
		return d
	}
	for _, v := range ed.Variants {
		if v.HasType {
			if d := de.checkDeriveSecurity(file, v.Span, "Debug", ed.Name, v.Type, v.Name, false, map[string]bool{}); d != nil {
				return d
			}
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "func (self %s) debug() str {\n", ed.Name)
	sb.WriteString("    var _out str = \"\"\n")
	sb.WriteString("    match self {\n")
	for _, v := range ed.Variants {
		if !v.HasType {
			fmt.Fprintf(&sb, "        %s => {\n            _out = %q\n        }\n", v.Name, de.label(ed.Name)+"."+v.Name)
			continue
		}
		bv := de.fresh("ev")
		code, err := de.debugExprStmts(bv, v.Type, "_out", file, v.Span, ed.Name, v.Name, "            ")
		if err != nil {
			return err
		}
		fmt.Fprintf(&sb, "        %s(%s) => {\n", v.Name, bv)
		fmt.Fprintf(&sb, "            _out = %q\n", de.label(ed.Name)+"."+v.Name+"(")
		sb.WriteString(code)
		sb.WriteString("            _out = _out + \")\"\n")
		sb.WriteString("        }\n")
	}
	sb.WriteString("    }\n")
	sb.WriteString("    return _out\n")
	sb.WriteString("}\n")

	fnSrc := sb.String()
	de.snippets = append(de.snippets, strings.TrimSpace(fnSrc))
	return de.injectSource(file, ed.Pkg, "package _derive\n\n"+fnSrc, false)
}

func (de *deriveExpander) jsonEncodeStmts(valExpr string, ty TypeRef, outVar string, file string, sp Span, ownerName, fieldName string, indent string) (string, *Diagnostic) {
	de.needFmt = true
	switch ty.Name {
	case "i8", "i16", "i32", "i64":
		return fmt.Sprintf("%s_aion_drv_push_i64(mut %s, i64(%s))\n", indent, outVar, valExpr), nil
	case "u8", "u16", "u32", "u64":
		return fmt.Sprintf("%s_aion_drv_push_u64(mut %s, u64(%s))\n", indent, outVar, valExpr), nil
	case "f32", "f64":
		return fmt.Sprintf("%s_aion_drv_push_f64_json(mut %s, f64(%s))\n", indent, outVar, valExpr), nil
	case "bool":
		return fmt.Sprintf("%sif %s {\n%s    _aion_drv_push_str(mut %s, \"true\")\n%s} else {\n%s    _aion_drv_push_str(mut %s, \"false\")\n%s}\n",
			indent, valExpr, indent, outVar, indent, indent, outVar, indent), nil
	case "str":
		return fmt.Sprintf("%s_aion_drv_push_quote(mut %s, %s)\n", indent, outVar, valExpr), nil
	case "Unit":
		return fmt.Sprintf("%spush(mut %s, u8(123))\n%spush(mut %s, u8(125))\n", indent, outVar, indent, outVar), nil
	}
	if elem, ok := de.sliceElemType(ty); ok {
		iv := de.fresh("ji")
		ev := de.fresh("je")
		elemCode, err := de.jsonEncodeStmts(ev, elem, outVar, file, sp, ownerName, fieldName+"[]", indent+"    ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%spush(mut %s, u8(91))\n", indent, outVar)
		fmt.Fprintf(&sb, "%svar %s i64 = 0\n", indent, iv)
		fmt.Fprintf(&sb, "%swhile %s < len(%s) {\n", indent, iv, valExpr)
		fmt.Fprintf(&sb, "%s    if %s > 0 {\n%s        push(mut %s, u8(44))\n%s    }\n", indent, iv, indent, outVar, indent)
		fmt.Fprintf(&sb, "%s    %s := %s[%s]\n", indent, ev, valExpr, iv)
		sb.WriteString(elemCode)
		fmt.Fprintf(&sb, "%s    %s = %s + 1\n", indent, iv, iv)
		fmt.Fprintf(&sb, "%s}\n", indent)
		fmt.Fprintf(&sb, "%spush(mut %s, u8(93))\n", indent, outVar)
		return sb.String(), nil
	}
	if elem, ok := de.unwrapOptionType(ty); ok {
		bv := de.fresh("jv")
		innerCode, err := de.jsonEncodeStmts(bv, elem, outVar, file, sp, ownerName, fieldName, indent+"        ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%smatch %s {\n", indent, valExpr)
		fmt.Fprintf(&sb, "%s    Some(%s) => {\n", indent, bv)
		sb.WriteString(innerCode)
		fmt.Fprintf(&sb, "%s    }\n", indent)
		fmt.Fprintf(&sb, "%s    None => {\n%s        _aion_drv_push_str(mut %s, \"null\")\n%s    }\n", indent, indent, outVar, indent)
		fmt.Fprintf(&sb, "%s}\n", indent)
		return sb.String(), nil
	}
	if sd, ok := de.structs[ty.Name]; ok && hasDerive(sd.Derives, "Json") {
		return fmt.Sprintf("%s_aion_json_write_%s(%s, mut %s)\n", indent, sd.Name, valExpr, outVar), nil
	}
	if de.typeHasJson(ty) {
		return fmt.Sprintf("%s_aion_drv_push_str(mut %s, %s.to_json())\n", indent, outVar, valExpr), nil
	}
	return "", &Diagnostic{
		ErrorCode:     "E200_TYPE_ERROR",
		File:          file,
		Span:          sp,
		Message:       fmt.Sprintf("@derive(Json) on %s: field %q of type %s does not implement Json", ownerName, fieldName, typeSourceSpell(ty)),
		SuggestedEdit: fmt.Sprintf("add `@derive(Json)` to %s", typeSourceSpell(ty)),
	}
}

func intRangeBounds(name string) (string, string, bool) {
	switch name {
	case "i8":
		return "-128", "127", true
	case "i16":
		return "-32768", "32767", true
	case "i32":
		return "-2147483648", "2147483647", true
	case "i64":
		return "-9223372036854775807 - 1", "9223372036854775807", true
	}
	return "", "", false
}

func uintRangeMax(name string) (string, bool) {
	switch name {
	case "u8":
		return "u64(255)", true
	case "u16":
		return "u64(65535)", true
	case "u32":
		return "u64(4294967295)", true
	case "u64":
		return "u64(18446744073709551615)", true
	}
	return "", false
}

// jsonDecodeValueStmts generates pure-Aion statements that parse one JSON value of type ty
// from (s, mut pos, depth) and bind the parsed value to a fresh variable named `destVar` (using `:=`).
func (de *deriveExpander) jsonDecodeValueStmts(destVar string, ty TypeRef, ownerName, fieldName, retTy string, file string, sp Span, indent string) (string, *Diagnostic) {
	if lo, hi, ok := intRangeBounds(ty.Name); ok {
		tmp := de.fresh("iv")
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s%s := _aion_json_parse_i64(s, mut pos, %s, %s)?\n", indent, tmp, lo, hi)
		if ty.Name == "i64" {
			fmt.Fprintf(&sb, "%s%s := %s\n", indent, destVar, tmp)
		} else {
			fmt.Fprintf(&sb, "%s%s := %s(%s)\n", indent, destVar, ty.Name, tmp)
		}
		return sb.String(), nil
	}
	if hi, ok := uintRangeMax(ty.Name); ok {
		tmp := de.fresh("uv")
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s%s := _aion_json_parse_u64(s, mut pos, %s)?\n", indent, tmp, hi)
		if ty.Name == "u64" {
			fmt.Fprintf(&sb, "%s%s := %s\n", indent, destVar, tmp)
		} else {
			fmt.Fprintf(&sb, "%s%s := %s(%s)\n", indent, destVar, ty.Name, tmp)
		}
		return sb.String(), nil
	}
	switch ty.Name {
	case "f64":
		return fmt.Sprintf("%s%s := _aion_json_parse_f64(s, mut pos)?\n", indent, destVar), nil
	case "f32":
		tmp := de.fresh("fv")
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s%s := _aion_json_parse_f64(s, mut pos)?\n", indent, tmp)
		// 2^128 - 2^103: from here on the nearest f32 is Inf. 3.4028235e38 is still the largest f32.
		fmt.Fprintf(&sb, "%sif %s >= 3.4028235677973366e38 || %s <= -3.4028235677973366e38 {\n%s    return %s.Err(\"json number out of f32 range\")\n%s}\n", indent, tmp, tmp, indent, retTy, indent)
		fmt.Fprintf(&sb, "%s%s := f32(%s)\n", indent, destVar, tmp)
		return sb.String(), nil
	case "bool":
		return fmt.Sprintf("%s%s := _aion_json_parse_bool(s, mut pos)?\n", indent, destVar), nil
	case "str":
		return fmt.Sprintf("%s%s := _aion_json_parse_str(s, mut pos)?\n", indent, destVar), nil
	case "Unit":
		var sb strings.Builder
		fmt.Fprintf(&sb, "%sif depth + 1 > %d {\n%s    return %s.Err(\"json nesting depth exceeds limit (%d)\")\n%s}\n", indent, deriveMaxJSONDepth, indent, retTy, deriveMaxJSONDepth, indent)
		fmt.Fprintf(&sb, "%spos = _aion_json_skip_ws(s, pos)\n", indent)
		fmt.Fprintf(&sb, "%sif pos >= len(s) || str_byte(s, pos) != 123 {\n%s    return %s.Err(\"expected '{' for Unit\")\n%s}\n", indent, indent, retTy, indent)
		fmt.Fprintf(&sb, "%spos = _aion_json_skip_ws(s, pos + 1)\n", indent)
		fmt.Fprintf(&sb, "%sif pos >= len(s) || str_byte(s, pos) != 125 {\n%s    return %s.Err(\"expected '}' for Unit\")\n%s}\n", indent, indent, retTy, indent)
		fmt.Fprintf(&sb, "%spos = pos + 1\n", indent)
		fmt.Fprintf(&sb, "%s%s := Unit{}\n", indent, destVar)
		return sb.String(), nil
	}
	if elem, ok := de.unwrapOptionType(ty); ok {
		optSpell := "Option[" + typeSourceSpell(elem) + "]"
		ev := de.fresh("ov")
		innerCode, err := de.jsonDecodeValueStmts(ev, elem, ownerName, fieldName, retTy, file, sp, indent+"    ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%svar %s %s = %s.None\n", indent, destVar, optSpell, optSpell)
		fmt.Fprintf(&sb, "%spos = _aion_json_skip_ws(s, pos)\n", indent)
		fmt.Fprintf(&sb, "%sif pos < len(s) && str_byte(s, pos) == 110 {\n", indent)
		fmt.Fprintf(&sb, "%s    _aion_json_parse_null(s, mut pos)?\n", indent)
		fmt.Fprintf(&sb, "%s} else {\n", indent)
		sb.WriteString(innerCode)
		fmt.Fprintf(&sb, "%s    %s = %s.Some(%s)\n", indent, destVar, optSpell, ev)
		fmt.Fprintf(&sb, "%s}\n", indent)
		return sb.String(), nil
	}
	if elem, ok := de.sliceElemType(ty); ok {
		elemSpell := typeSourceSpell(elem)
		ev := de.fresh("ae")
		firstVar := de.fresh("af")
		elemCode, err := de.jsonDecodeValueStmts(ev, elem, ownerName, fieldName+"[]", retTy, file, sp, indent+"    ")
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%sif depth + 1 > %d {\n%s    return %s.Err(\"json nesting depth exceeds limit (%d)\")\n%s}\n", indent, deriveMaxJSONDepth, indent, retTy, deriveMaxJSONDepth, indent)
		fmt.Fprintf(&sb, "%spos = _aion_json_skip_ws(s, pos)\n", indent)
		fmt.Fprintf(&sb, "%sif pos >= len(s) || str_byte(s, pos) != 91 {\n%s    return %s.Err(\"expected '[' for json array\")\n%s}\n", indent, indent, retTy, indent)
		fmt.Fprintf(&sb, "%spos = _aion_json_skip_ws(s, pos + 1)\n", indent)
		fmt.Fprintf(&sb, "%svar %s []%s = make([]%s, 0)\n", indent, destVar, elemSpell, elemSpell)
		fmt.Fprintf(&sb, "%svar %s bool = true\n", indent, firstVar)
		fmt.Fprintf(&sb, "%swhile pos < len(s) && str_byte(s, pos) != 93 {\n", indent)
		fmt.Fprintf(&sb, "%s    if !%s {\n", indent, firstVar)
		fmt.Fprintf(&sb, "%s        if str_byte(s, pos) != 44 {\n%s            return %s.Err(\"expected ',' or ']' in json array\")\n%s        }\n", indent, indent, retTy, indent)
		fmt.Fprintf(&sb, "%s        pos = _aion_json_skip_ws(s, pos + 1)\n", indent)
		fmt.Fprintf(&sb, "%s        if pos >= len(s) || str_byte(s, pos) == 93 {\n%s            return %s.Err(\"trailing comma in json array\")\n%s        }\n", indent, indent, retTy, indent)
		fmt.Fprintf(&sb, "%s    }\n", indent)
		fmt.Fprintf(&sb, "%s    %s = false\n", indent, firstVar)
		// Increase depth for nested arrays/objects inside element decode.
		fmt.Fprintf(&sb, "%s    depth = depth + 1\n", indent)
		sb.WriteString(elemCode)
		fmt.Fprintf(&sb, "%s    depth = depth - 1\n", indent)
		fmt.Fprintf(&sb, "%s    push(mut %s, %s)\n", indent, destVar, ev)
		fmt.Fprintf(&sb, "%s    pos = _aion_json_skip_ws(s, pos)\n", indent)
		fmt.Fprintf(&sb, "%s}\n", indent)
		fmt.Fprintf(&sb, "%sif pos >= len(s) || str_byte(s, pos) != 93 {\n%s    return %s.Err(\"unterminated json array\")\n%s}\n", indent, indent, retTy, indent)
		fmt.Fprintf(&sb, "%spos = pos + 1\n", indent)
		return sb.String(), nil
	}
	if de.typeHasJson(ty) {
		return fmt.Sprintf("%s%s := _aion_json_from_pos_%s(s, mut pos, depth + 1)?\n", indent, destVar, ty.Name), nil
	}
	return "", &Diagnostic{
		ErrorCode:     "E200_TYPE_ERROR",
		File:          file,
		Span:          sp,
		Message:       fmt.Sprintf("@derive(Json) on %s: field %q of type %s does not implement Json", ownerName, fieldName, typeSourceSpell(ty)),
		SuggestedEdit: fmt.Sprintf("add `@derive(Json)` to %s", typeSourceSpell(ty)),
	}
}

func fieldNeedsOptionLocal(de *deriveExpander, ty TypeRef) bool {
	if _, isOpt := de.unwrapOptionType(ty); isOpt {
		return false // already Option[E]
	}
	if _, isSlice := de.sliceElemType(ty); isSlice {
		return false // initialized to make([]E, 0)
	}
	switch ty.Name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool", "str", "Unit":
		return false
	}
	// Any nested struct is stored in Option[S] while parsing so we NEVER zero-init an invariant struct!
	return true
}

func fieldZeroLiteral(de *deriveExpander, ty TypeRef) string {
	if elem, isOpt := de.unwrapOptionType(ty); isOpt {
		return "Option[" + typeSourceSpell(elem) + "].None"
	}
	if elem, isSlice := de.sliceElemType(ty); isSlice {
		return "make([]" + typeSourceSpell(elem) + ", 0)"
	}
	switch ty.Name {
	case "i8", "i16", "i32", "i64":
		return ty.Name + "(0)"
	case "u8", "u16", "u32", "u64":
		return ty.Name + "(0)"
	case "f32":
		return "f32(0.0)"
	case "f64":
		return "0.0"
	case "bool":
		return "false"
	case "str":
		return `""`
	case "Unit":
		return "Unit{}"
	}
	return "Option[" + typeSourceSpell(ty) + "].None"
}

func isPureLiteralExpr(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr:
		return true
	case *UnaryExpr:
		return (x.Op == "-" || x.Op == "+") && isPureLiteralExpr(x.X)
	}
	return false
}

// formatInvariantExpr renders a struct invariant expression with `<binder>.<field>` replaced
// by the corresponding local variable name.
//
// Security (H1): ONLY provably trap-free expressions are accepted (comparisons, boolean ops,
// `len(...)`, literal type casts, field accesses, and literals). Arithmetic (`+`, `-`, `*`,
// `/`, `%`, shifts), slice indexing, and arbitrary calls are REFUSED at compile time so
// hostile JSON inputs can NEVER trigger an overflow, divide-by-zero, or OOB trap inside the
// derived invariant pre-check.
func formatInvariantExpr(e Expr, binder string, fieldLocals map[string]string) (string, bool) {
	if e == nil {
		return "", false
	}
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return fmt.Sprintf("u64(%d)", x.UVal), true
		}
		return strconv.FormatInt(x.Val, 10), true
	case *FloatLitExpr:
		if x.Text != "" {
			return x.Text, true
		}
		return strconv.FormatFloat(x.Val, 'g', -1, 64), true
	case *BoolLitExpr:
		if x.Val {
			return "true", true
		}
		return "false", true
	case *StrLitExpr:
		return strconv.Quote(x.Val), true
	case *IdentExpr:
		if x.Name == binder {
			return "", false
		}
		return x.Name, true
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok && id.Name == binder {
			if local, ok2 := fieldLocals[x.Field]; ok2 {
				return local, true
			}
			return "", false
		}
		lhs, ok := formatInvariantExpr(x.X, binder, fieldLocals)
		if !ok {
			return "", false
		}
		return "(" + lhs + ")." + x.Field, true
	case *UnaryExpr:
		if x.Op == "!" {
			sub, ok := formatInvariantExpr(x.X, binder, fieldLocals)
			if !ok {
				return "", false
			}
			return "(!" + sub + ")", true
		}
		// Only allow unary minus/plus on pure numeric literals (never on a variable, since `-i64_min` traps!).
		if (x.Op == "-" || x.Op == "+") && isPureLiteralExpr(x.X) {
			sub, ok := formatInvariantExpr(x.X, binder, fieldLocals)
			if !ok {
				return "", false
			}
			return "(" + x.Op + sub + ")", true
		}
		return "", false
	case *BinaryExpr:
		switch x.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			l, ok1 := formatInvariantExpr(x.Left, binder, fieldLocals)
			r, ok2 := formatInvariantExpr(x.Right, binder, fieldLocals)
			if !ok1 || !ok2 {
				return "", false
			}
			return "(" + l + " " + x.Op + " " + r + ")", true
		default:
			// Refuse +, -, *, /, %, <<, >>, etc. — hostile JSON could trigger overflow/div-by-zero traps (H1).
			return "", false
		}
	case *CallExpr:
		// Allow only trap-free `len(x)` and numeric literal width casts like `u16(0)` / `i8(-5)`.
		if x.Callee == "len" && len(x.Args) == 1 {
			as, ok := formatInvariantExpr(x.Args[0].Expr, binder, fieldLocals)
			if !ok {
				return "", false
			}
			return "len(" + as + ")", true
		}
		if len(x.Args) == 1 && isPureLiteralExpr(x.Args[0].Expr) {
			switch x.Callee {
			case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
				as, ok := formatInvariantExpr(x.Args[0].Expr, binder, fieldLocals)
				if !ok {
					return "", false
				}
				return x.Callee + "(" + as + ")", true
			}
		}
		return "", false
	}
	return "", false
}

// jsonReaderName is the function that @derive(Json) writes to read an sd: `P_from_json`.
func jsonReaderName(sd *StructDecl) string {
	if sd.Imported {
		return sourceNames(sd.Name) + "_from_json"
	}
	return sd.Name + "_from_json"
}

func (de *deriveExpander) expandStructJson(sd *StructDecl, file string) *Diagnostic {
	fromJsonName := jsonReaderName(sd)
	posFnName := "_aion_json_from_pos_" + sd.Name
	writeFnName := "_aion_json_write_" + sd.Name
	if d := de.checkDeriveMethodConflict(file, sd.DeriveSpan, "Json", sd.Name, "to_json"); d != nil {
		return d
	}
	if de.funcs[fromJsonName] != nil {
		return diagAt(file, sd.DeriveSpan, "E200_TYPE_ERROR", fmt.Sprintf("@derive(Json) conflicts with existing function %q", fromJsonName))
	}
	if de.funcs[posFnName] != nil {
		return diagAt(file, sd.DeriveSpan, "E200_TYPE_ERROR", fmt.Sprintf("reserved @derive helper name %q cannot be redefined by user code", posFnName))
	}
	if de.funcs[writeFnName] != nil {
		return diagAt(file, sd.DeriveSpan, "E200_TYPE_ERROR", fmt.Sprintf("reserved @derive helper name %q cannot be redefined by user code", writeFnName))
	}
	for _, fld := range sd.Fields {
		if d := de.checkDeriveSecurity(file, fld.Span, "Json", sd.Name, fld.Type, fld.Name, fld.Secret, map[string]bool{}); d != nil {
			return d
		}
	}
	// Claude H5: reject spec-only invariants at compile time; verify all invariants are field-checkable.
	fieldLocals := make(map[string]string, len(sd.Fields))
	for _, fld := range sd.Fields {
		if fieldNeedsOptionLocal(de, fld.Type) {
			fieldLocals[fld.Name] = "_u_" + fld.Name
		} else {
			fieldLocals[fld.Name] = "_f_" + fld.Name
		}
	}
	var invChecks []string
	for _, inv := range sd.Invariants {
		if isSpecOnlyExpr(inv.Expr) || exprHasGhostRef(inv.Expr, de.funcs, nil) || exprHasOld(inv.Expr) {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          file,
				Span:          inv.Span,
				Message:       fmt.Sprintf("@derive(Json) cannot validate spec-only invariant on %s at runtime", sd.Name),
				SuggestedEdit: "write a custom JSON parser or simplify the invariant to a runtime expression",
			}
		}
		rendered, ok := formatInvariantExpr(inv.Expr, inv.Binder, fieldLocals)
		if !ok {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          file,
				Span:          inv.Span,
				Message:       fmt.Sprintf("@derive(Json) on %s only supports trap-free field invariants (comparisons, boolean ops, and `len(...)`)", sd.Name),
				SuggestedEdit: "avoid arithmetic/indexing in derived invariants or write a custom JSON parser",
			}
		}
		invChecks = append(invChecks, rendered)
	}

	de.needFmt = true
	de.needJson = true

	// 1. Generate single-buffer `func _aion_json_write_T(self T, mut _out []u8)` and `func (self T) to_json() str`
	var enc strings.Builder
	fmt.Fprintf(&enc, "func %s(self %s, mut _out []u8) {\n", writeFnName, sd.Name)
	enc.WriteString("    push(mut _out, u8(123))\n")
	for i, fld := range sd.Fields {
		if i > 0 {
			enc.WriteString("    push(mut _out, u8(44))\n")
		}
		fmt.Fprintf(&enc, "    _aion_drv_push_str(mut _out, %q)\n", strconv.Quote(fld.Name)+":")
		code, err := de.jsonEncodeStmts("self."+fld.Name, fld.Type, "_out", file, fld.Span, sd.Name, fld.Name, "    ")
		if err != nil {
			return err
		}
		enc.WriteString(code)
	}
	enc.WriteString("    push(mut _out, u8(125))\n")
	enc.WriteString("}\n\n")
	fmt.Fprintf(&enc, "func (self %s) to_json() str {\n", sd.Name)
	enc.WriteString("    var _out []u8 = make([]u8, 0)\n")
	fmt.Fprintf(&enc, "    %s(self, mut _out)\n", writeFnName)
	enc.WriteString("    return bytes_to_str(_out)\n")
	enc.WriteString("}\n")

	// 2. Generate `func _aion_json_from_pos_T(s str, mut pos i64, mut depth i64) Result[T, str]`
	// Note: depth is passed by value (`depth i64`) and copied to `var depth i64` or incremented cleanly.
	retTy := fmt.Sprintf("Result[%s, str]", sd.Name)
	var dec strings.Builder
	fmt.Fprintf(&dec, "func %s(s str, mut pos i64, depth_in i64) %s {\n", posFnName, retTy)
	fmt.Fprintf(&dec, "    var depth i64 = depth_in\n")
	fmt.Fprintf(&dec, "    if depth > %d {\n", deriveMaxJSONDepth)
	fmt.Fprintf(&dec, "        return %s.Err(\"json nesting depth exceeds limit (%d)\")\n", retTy, deriveMaxJSONDepth)
	dec.WriteString("    }\n")
	dec.WriteString("    pos = _aion_json_skip_ws(s, pos)\n")
	dec.WriteString("    if pos >= len(s) || str_byte(s, pos) != 123 {\n")
	fmt.Fprintf(&dec, "        return %s.Err(\"expected '{' for json object %s\")\n", retTy, de.label(sd.Name))
	dec.WriteString("    }\n")
	dec.WriteString("    pos = _aion_json_skip_ws(s, pos + 1)\n")

	for _, fld := range sd.Fields {
		var tySpell string
		if fieldNeedsOptionLocal(de, fld.Type) {
			tySpell = "Option[" + typeSourceSpell(fld.Type) + "]"
		} else {
			tySpell = typeSourceSpell(fld.Type)
		}
		fmt.Fprintf(&dec, "    var _f_%s %s = %s\n", fld.Name, tySpell, fieldZeroLiteral(de, fld.Type))
		fmt.Fprintf(&dec, "    var _seen_%s bool = false\n", fld.Name)
	}

	dec.WriteString("    var _first bool = true\n")
	dec.WriteString("    while pos < len(s) && str_byte(s, pos) != 125 {\n")
	dec.WriteString("        if !_first {\n")
	dec.WriteString("            if str_byte(s, pos) != 44 {\n")
	fmt.Fprintf(&dec, "                return %s.Err(\"expected ',' or '}' in json object %s\")\n", retTy, de.label(sd.Name))
	dec.WriteString("            }\n")
	dec.WriteString("            pos = _aion_json_skip_ws(s, pos + 1)\n")
	dec.WriteString("            if pos >= len(s) || str_byte(s, pos) == 125 {\n")
	fmt.Fprintf(&dec, "                return %s.Err(\"trailing comma in json object %s\")\n", retTy, de.label(sd.Name))
	dec.WriteString("            }\n")
	dec.WriteString("        }\n")
	dec.WriteString("        _first = false\n")
	dec.WriteString("        var _key str = \"\"\n")
	dec.WriteString("        var _klo i64 = -1\n")
	dec.WriteString("        var _khi i64 = -1\n")
	dec.WriteString("        if pos < len(s) && str_byte(s, pos) == 34 {\n")
	dec.WriteString("            var _kp i64 = pos + 1\n")
	dec.WriteString("            var _kplain bool = true\n")
	dec.WriteString("            while _kp < len(s) {\n")
	dec.WriteString("                _kb := str_byte(s, _kp)\n")
	dec.WriteString("                if _kb == 34 {\n")
	dec.WriteString("                    break\n")
	dec.WriteString("                }\n")
	dec.WriteString("                if _kb == 92 || _kb < 32 {\n")
	dec.WriteString("                    _kplain = false\n")
	dec.WriteString("                    break\n")
	dec.WriteString("                }\n")
	dec.WriteString("                _kp = _kp + 1\n")
	dec.WriteString("            }\n")
	dec.WriteString("            if _kplain && _kp < len(s) {\n")
	dec.WriteString("                _klo = pos + 1\n")
	dec.WriteString("                _khi = _kp\n")
	dec.WriteString("                pos = _kp + 1\n")
	dec.WriteString("            } else {\n")
	dec.WriteString("                _key = _aion_json_parse_str(s, mut pos)?\n")
	dec.WriteString("            }\n")
	dec.WriteString("        } else {\n")
	dec.WriteString("            _key = _aion_json_parse_str(s, mut pos)?\n")
	dec.WriteString("        }\n")
	dec.WriteString("        pos = _aion_json_skip_ws(s, pos)\n")
	dec.WriteString("        if pos >= len(s) || str_byte(s, pos) != 58 {\n")
	fmt.Fprintf(&dec, "            return %s.Err(\"expected ':' after json key\")\n", retTy)
	dec.WriteString("        }\n")
	dec.WriteString("        pos = _aion_json_skip_ws(s, pos + 1)\n")

	if len(sd.Fields) == 0 {
		dec.WriteString("        if _klo >= 0 {\n            _key = str_slice(s, _klo, _khi)\n        }\n")
		fmt.Fprintf(&dec, "        return %s.Err(\"unknown json field: \" + _aion_json_short_key(_key))\n", retTy)
	} else {
		for i, fld := range sd.Fields {
			kw := "if"
			if i > 0 {
				kw = "} else if"
			}
			fmt.Fprintf(&dec, "        %s (_klo >= 0 && _aion_json_match_key(s, _klo, _khi, %q)) || (_klo < 0 && _key == %q) {\n", kw, fld.Name, fld.Name)
			fmt.Fprintf(&dec, "            if _seen_%s {\n", fld.Name)
			fmt.Fprintf(&dec, "                return %s.Err(%q)\n", retTy, "duplicate json field: "+fld.Name)
			dec.WriteString("            }\n")
			fmt.Fprintf(&dec, "            _seen_%s = true\n", fld.Name)
			pv := de.fresh("pv")
			valCode, err := de.jsonDecodeValueStmts(pv, fld.Type, sd.Name, fld.Name, retTy, file, fld.Span, "            ")
			if err != nil {
				return err
			}
			dec.WriteString(valCode)
			if fieldNeedsOptionLocal(de, fld.Type) {
				fmt.Fprintf(&dec, "            _f_%s = Option[%s].Some(%s)\n", fld.Name, typeSourceSpell(fld.Type), pv)
			} else {
				fmt.Fprintf(&dec, "            _f_%s = %s\n", fld.Name, pv)
			}
		}
		dec.WriteString("        } else {\n")
		dec.WriteString("            if _klo >= 0 {\n                _key = str_slice(s, _klo, _khi)\n            }\n")
		fmt.Fprintf(&dec, "            return %s.Err(\"unknown json field: \" + _aion_json_short_key(_key))\n", retTy)
		dec.WriteString("        }\n")
	}
	dec.WriteString("        pos = _aion_json_skip_ws(s, pos)\n")
	dec.WriteString("    }\n")
	dec.WriteString("    if pos >= len(s) || str_byte(s, pos) != 125 {\n")
	fmt.Fprintf(&dec, "        return %s.Err(\"unterminated json object %s\")\n", retTy, de.label(sd.Name))
	dec.WriteString("    }\n")
	dec.WriteString("    pos = pos + 1\n")

	// Required field checks (all non-Option fields).
	for _, fld := range sd.Fields {
		if _, isOpt := de.unwrapOptionType(fld.Type); isOpt {
			continue
		}
		fmt.Fprintf(&dec, "    if !_seen_%s {\n", fld.Name)
		fmt.Fprintf(&dec, "        return %s.Err(%q)\n", retTy, "missing required json field: "+fld.Name)
		dec.WriteString("    }\n")
	}

	// Unwrap any Option-wrapped nested struct fields via continuation-nested match before invariant checks & construction.
	var optNested []StructField
	for _, fld := range sd.Fields {
		if fieldNeedsOptionLocal(de, fld.Type) {
			optNested = append(optNested, fld)
		}
	}
	// Each one is a block inside the last, and the parser takes maxParseDepth blocks.
	if most := maxParseDepth / 2; len(optNested) > most {
		return diagAt(file, sd.DeriveSpan, "E200_TYPE_ERROR", fmt.Sprintf("@derive(Json) on %s takes at most %d fields that hold a struct or an enum, and it has %d: group some of them in a struct", de.label(sd.Name), most, len(optNested)))
	}

	var emitTail func(idx int, indent string)
	emitTail = func(idx int, indent string) {
		if idx < len(optNested) {
			fld := optNested[idx]
			fmt.Fprintf(&dec, "%smatch _f_%s {\n", indent, fld.Name)
			fmt.Fprintf(&dec, "%s    Some(_u_%s) => {\n", indent, fld.Name)
			emitTail(idx+1, indent+"        ")
			fmt.Fprintf(&dec, "%s    }\n", indent)
			fmt.Fprintf(&dec, "%s    None => {\n%s        return %s.Err(%q)\n%s    }\n", indent, indent, retTy, "missing required json field: "+fld.Name, indent)
			fmt.Fprintf(&dec, "%s}\n", indent)
			return
		}
		// Validate struct invariants BEFORE constructing T{...} so invalid JSON returns Err without trapping!
		for _, invExpr := range invChecks {
			fmt.Fprintf(&dec, "%sif !(%s) {\n", indent, invExpr)
			fmt.Fprintf(&dec, "%s    return %s.Err(%q)\n", indent, retTy, "json failed struct invariant for "+de.label(sd.Name))
			fmt.Fprintf(&dec, "%s}\n", indent)
		}
		var inits []string
		for _, fld := range sd.Fields {
			inits = append(inits, fmt.Sprintf("%s: %s", fld.Name, fieldLocals[fld.Name]))
		}
		fmt.Fprintf(&dec, "%sreturn %s.Ok(%s{%s})\n", indent, retTy, sd.Name, strings.Join(inits, ", "))
	}
	emitTail(0, "    ")
	dec.WriteString("}\n")

	// 3. Generate public `func T_from_json(raw str) Result[T, str]`
	// For imported packages, parse using plain local name then set fn.Name = pkg.T_from_json.
	localFromName := sd.Name + "_from_json"
	var pub strings.Builder
	fmt.Fprintf(&pub, "func %s(raw str) %s {\n", localFromName, retTy)
	fmt.Fprintf(&pub, "    if len(raw) > %d {\n", deriveMaxJSONBytes)
	fmt.Fprintf(&pub, "        return %s.Err(\"json input exceeds maximum size of %d bytes\")\n", retTy, deriveMaxJSONBytes)
	pub.WriteString("    }\n")
	pub.WriteString("    var pos i64 = 0\n")
	fmt.Fprintf(&pub, "    val := %s(raw, mut pos, 1)?\n", posFnName)
	pub.WriteString("    pos = _aion_json_skip_ws(raw, pos)\n")
	pub.WriteString("    if pos != len(raw) {\n")
	fmt.Fprintf(&pub, "        return %s.Err(\"trailing garbage after json value\")\n", retTy)
	pub.WriteString("    }\n")
	fmt.Fprintf(&pub, "    return %s.Ok(val)\n", retTy)
	pub.WriteString("}\n")

	combined := enc.String() + "\n" + dec.String() + "\n" + pub.String()
	de.snippets = append(de.snippets, strings.TrimSpace(combined))
	if err := de.injectSource(file, sd.Pkg, "package _derive\n\n"+combined, false); err != nil {
		return err
	}
	if fromJsonName != localFromName {
		if fn := de.funcs[localFromName]; fn != nil {
			delete(de.funcs, localFromName)
			fn.Name = fromJsonName
			de.funcs[fromJsonName] = fn
		}
	}
	return nil
}

// stripDeriveAnnotations uses the Aion lexer to remove exact `@derive(...)` token spans
// without ever modifying comments, string literals, or adjacent declarations (M3).
func stripDeriveAnnotations(raw string) string {
	toks := lex(raw)
	lineStarts := []int{0}
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}
	byteOffset := func(line, col int) int {
		if line < 1 || line > len(lineStarts) {
			return len(raw)
		}
		off := lineStarts[line-1] + (col - 1)
		if off < 0 {
			return 0
		}
		if off > len(raw) {
			return len(raw)
		}
		return off
	}
	type cut struct{ start, end int }
	var cuts []cut
	for i := 0; i < len(toks); i++ {
		if toks[i].Kind == TokAt && i+2 < len(toks) && toks[i+1].Kind == TokIdent && toks[i+1].Text == "derive" && toks[i+2].Kind == TokLParen {
			start := byteOffset(toks[i].Span.Line, toks[i].Span.Col)
			depth := 0
			j := i + 2
			for ; j < len(toks); j++ {
				if toks[j].Kind == TokLParen {
					depth++
				} else if toks[j].Kind == TokRParen {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j < len(toks) && toks[j].Kind == TokRParen {
				end := byteOffset(toks[j].Span.Line, toks[j].Span.EndCol)
				cuts = append(cuts, cut{start: start, end: end})
				i = j
			}
		}
	}
	if len(cuts) == 0 {
		return raw
	}
	var sb strings.Builder
	cur := 0
	for _, c := range cuts {
		if c.start > cur {
			sb.WriteString(raw[cur:c.start])
		}
		// Replace the exact `@derive(...)` token span with whitespace (never commenting out
		// same-line tokens like `@derive(Json) type Foo struct`).
		if c.end >= len(raw) || raw[c.end] == '\n' || raw[c.end] == '\r' {
			sb.WriteString("// expanded @derive")
		}
		cur = c.end
	}
	if cur < len(raw) {
		sb.WriteString(raw[cur:])
	}
	return sb.String()
}

// expandFileToSource implements `aionc expand <file.ao>`: returns valid, readable pure-Aion
// source with all `@derive(...)` annotations replaced by their exact expanded pure-Aion code.
func expandFileToSource(path string) (string, *Diagnostic) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return "", &Diagnostic{
			ErrorCode: "E000_IO_ERROR",
			File:      path,
			Message:   err.Error(),
		}
	}
	raw := string(rawBytes)
	f, d := parseFile(path, raw)
	if d != nil {
		return "", d
	}
	if f.DeriveDiag != nil {
		return "", f.DeriveDiag
	}
	generic := func(params, derives []string, name string, sp Span) *Diagnostic {
		if len(params) == 0 || len(derives) == 0 {
			return nil
		}
		return diagAt(path, sp, "E200_TYPE_ERROR", fmt.Sprintf("`aionc expand` cannot write out @derive for the generic type %q", name))
	}
	for _, sd := range f.Structs {
		if d := generic(sd.TypeParams, sd.Derives, sd.Name, sd.DeriveSpan); d != nil {
			return "", d
		}
	}
	for _, ed := range f.Enums {
		if d := generic(ed.TypeParams, ed.Derives, ed.Name, ed.DeriveSpan); d != nil {
			return "", d
		}
	}
	snippets, d := expandedSnippets(f)
	if d != nil {
		if len(f.Imports) > 0 {
			d.Message += " (`aionc expand` reads this file only, not the packages it imports)"
		}
		return "", d
	}
	stripped := stripDeriveAnnotations(raw)
	var sb strings.Builder
	sb.WriteString(strings.TrimRight(stripped, "\n"))
	sb.WriteString("\n")
	if len(snippets) > 0 {
		sb.WriteString("\n// === Expanded by aionc expand (@derive) ===\n\n")
		for i, sn := range snippets {
			if i > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(strings.TrimSpace(sn))
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

func expandedSnippets(f *File) (snippets []string, d *Diagnostic) {
	if d := injectPrelude(f); d != nil {
		return nil, d
	}
	if d := resolveConsts(f); d != nil {
		return nil, d
	}
	if _, d := expandDerivesWithRecord(f, false, &snippets); d != nil {
		return nil, d
	}
	if d := monomorphizeFile(f); d != nil {
		return nil, d
	}
	_, d = expandDerivesWithRecord(f, true, &snippets)
	return snippets, d
}

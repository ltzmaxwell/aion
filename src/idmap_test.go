package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const idmapNode = `type Node struct {
    x i64
}

type Holder struct {
    n Ref[Node]
}

`

// Equal-valued but distinct objects are distinct keys.
func TestIdMapDistinctEqualValues(t *testing.T) {
	src := idmapNode + `func main(os OS) i64 {
    var io IO = os.io()
    var m IdMap = idmap_new()
    a := new(Node{x: 5})
    b := new(Node{x: 5})
    idmap_put(mut m, a, 1)
    idmap_put(mut m, b, 2)
    va, oka := idmap_get(m, a)
    vb, okb := idmap_get(m, b)
    if oka && okb {
        io.println("got " + i64_to_str(va) + " " + i64_to_str(vb) + " len " + i64_to_str(idmap_len(m)))
    }
    return 0
}
`
	out, rc := buildAndRunA2(t, "idmap_distinct", src)
	if rc != 0 || !strings.Contains(out, "got 1 2 len 2") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// One object reached through two paths is one entry.
func TestIdMapSameRefTwoPaths(t *testing.T) {
	src := idmapNode + `func main(os OS) i64 {
    var io IO = os.io()
    var m IdMap = idmap_new()
    a := new(Node{x: 5})
    h := Holder{n: a}
    var c Ref[Node] = h.n
    idmap_put(mut m, a, 10)
    v1, ok1 := idmap_get(m, h.n)
    idmap_put(mut m, c, 11)
    var v2 i64 = 0
    var ok2 bool = false
    v2, ok2 = idmap_get(m, a)
    _, miss := idmap_get(m, new(Node{x: 5}))
    if ok1 && ok2 && !miss {
        io.println("got " + i64_to_str(v1) + " " + i64_to_str(v2) + " len " + i64_to_str(idmap_len(m)))
    }
    return 0
}
`
	out, rc := buildAndRunA2(t, "idmap_paths", src)
	if rc != 0 || !strings.Contains(out, "got 10 11 len 1") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// 100k inserts and lookups run in well under 2 s (no linear scans).
func TestIdMapLarge(t *testing.T) {
	src := idmapNode + `func main(os OS) i64 {
    var io IO = os.io()
    var m IdMap = idmap_new()
    var xs []Ref[Node] = make([]Ref[Node], 0)
    var i i64 = 0
    for i < 100000 {
        r := new(Node{x: 0})
        xs = append(xs, r)
        idmap_put(mut m, r, i)
        i++
    }
    var bad i64 = 0
    i = 0
    for i < 100000 {
        v, ok := idmap_get(m, xs[i])
        if !ok || v != i {
            bad++
        }
        i++
    }
    io.println("len " + i64_to_str(idmap_len(m)) + " bad " + i64_to_str(bad))
    return 0
}
`
	td := t.TempDir()
	aoPath := filepath.Join(td, "idmap_large.ao")
	binPath := filepath.Join(td, "idmap_large_bin")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkFileEx(u.File, false); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative: %v", err)
	}
	cmd := exec.Command(binPath)
	cmd.Env = append(os.Environ(), "AION_CHECK_LEAKS=1")
	start := time.Now()
	out, runErr := cmd.CombinedOutput()
	el := time.Since(start)
	if runErr != nil || !strings.Contains(string(out), "len 100000 bad 0") {
		t.Fatalf("err=%v out=%q", runErr, out)
	}
	if el > 2*time.Second {
		t.Fatalf("100k inserts+lookups took %v (> 2s)", el)
	}
	t.Logf("100k inserts+lookups: %v", el)
}

// The map holds each key: dropping all other references neither frees it nor lets
// its address be reused by a later object; dropping the map releases everything.
func TestIdMapKeepsKeysAlive(t *testing.T) {
	src := idmapNode + `func fill(mut m IdMap, n i64) i64 {
    var i i64 = 0
    for i < n {
        idmap_put(mut m, new(Node{x: i}), i)
        i++
    }
    return 0
}

func scoped_copy(m IdMap) i64 {
    var m2 IdMap = m
    idmap_put(mut m2, new(Node{x: 1}), 1)
    return idmap_len(m2)
}

func main(os OS) i64 {
    var io IO = os.io()
    var m IdMap = idmap_new()
    _ = fill(mut m, 1000)
    var a Ref[Node] = new(Node{x: 7})
    idmap_put(mut m, a, 77)
    a = new(Node{x: 8})
    var hits i64 = 0
    var i i64 = 0
    for i < 2000 {
        _, ok := idmap_get(m, new(Node{x: i}))
        if ok {
            hits++
        }
        i++
    }
    c := scoped_copy(m)
    io.println("len " + i64_to_str(idmap_len(m)) + " copy " + i64_to_str(c) + " hits " + i64_to_str(hits))
    return 0
}
`
	out, rc := buildAndRunA2(t, "idmap_alive", src)
	if rc != 0 || !strings.Contains(out, "len 1001 copy 1002 hits 0") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// Keys must be heap references; idmap_get must bind both results.
func TestIdMapRejectsNonRefKey(t *testing.T) {
	cases := map[string]string{
		"i64_key": `func main() i64 {
    var m IdMap = idmap_new()
    idmap_put(mut m, 42, 1)
    return 0
}
`,
		"str_key": `func main() i64 {
    var m IdMap = idmap_new()
    v, ok := idmap_get(m, "a")
    return v
}
`,
		"struct_value_key": idmapNode + `func main() i64 {
    var m IdMap = idmap_new()
    idmap_put(mut m, Node{x: 1}, 1)
    return 0
}
`,
		"single_value_get": idmapNode + `func main() i64 {
    var m IdMap = idmap_new()
    v := idmap_get(m, new(Node{x: 1}))
    return v
}
`,
		"assign_i64": `func main() i64 {
    var m IdMap = idmap_new()
    m = 3
    return 0
}
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			f, pd := parseFile(name+".ao", src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			cd := checkFileEx(f, false)
			if cd == nil || cd.ErrorCode != "E200_TYPE_ERROR" {
				t.Fatalf("expected E200_TYPE_ERROR, got %+v", cd)
			}
		})
	}
}

package docgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateMarkdownAndText(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "math.ao")
	src := `// Package math provides verified integer helpers.
package math

// Add returns a + b when non-negative.
@pure
func Add(a i64, b i64) i64
    requires a >= 0 && b >= 0
    ensures result == a + b
{
    return a + b
}
`
	if err := os.WriteFile(fp, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	md, err := Generate([]string{fp}, "std/math", "md", false)
	if err != nil {
		t.Fatalf("Generate(md): %v", err)
	}
	if !strings.Contains(md, "Package `math`") || !strings.Contains(md, "func Add(a i64, b i64) i64") || !strings.Contains(md, "requires a >= 0 && b >= 0") {
		t.Fatalf("unexpected markdown output:\n%s", md)
	}
	txt, err := Generate([]string{fp}, "std/math", "text", false)
	if err != nil {
		t.Fatalf("Generate(text): %v", err)
	}
	if !strings.Contains(txt, "package math") || !strings.Contains(txt, "Add returns a + b") {
		t.Fatalf("unexpected text output:\n%s", txt)
	}
}

package main

import (
	"os"
	"strings"
	"testing"

	"aionc/go2ao"
)

// jumps has every kind of `break L` and `continue L`, copy, min, max and f(g()).
// text has fmt.Sprint and strings with odd bytes. values has functions used as values, switch on
// structs and package math, pointers has *T. The .want files are what Go prints.
func TestTranslatedGoPrintsTheSame(t *testing.T) {
	for _, name := range []string{"jumps", "text", "values", "library", "late", "defer", "pointers"} {
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile("testdata/go2ao_" + name + ".go.txt")
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile("testdata/go2ao_" + name + ".want")
			if err != nil {
				t.Fatal(err)
			}
			text, err := go2ao.Translate(name+".go", src)
			if err != nil {
				t.Fatal(err)
			}
			runsWith(t, text, strings.Join(strings.Fields(string(want)), " "))
		})
	}
}

// In Go the caller sees these writes; a parameter of Aion keeps them to itself, so it must refuse.
func TestTranslatedWriteToAParameterIsRefused(t *testing.T) {
	for _, body := range []string{"delete(m, 1)", "clear(m)", "m[3] = 1", "s[0] = 9", "clear(s)"} {
		text, err := go2ao.Translate("w.go", []byte("package main\n\nfunc f(m map[int]int, s []int) {\n\t"+body+
			"\n}\n\nfunc main() {\n\tm, s := map[int]int{1: 1}, []int{1}\n\tf(m, s)\n\tprintln(len(m), s[0])\n}\n"))
		if err != nil {
			continue
		}
		if d := r3Diag(text); d == nil || d.ErrorCode != "E103_IMMUTABLE_MUT" {
			t.Errorf("%s: want E103, got %v", body, d)
		}
	}
}

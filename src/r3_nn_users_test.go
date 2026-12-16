package main

import (
	"os"
	"testing"
)

// Packages that build on packages/nn must stay fully proven: its run-time shape checks may not
// turn into promises that their callers cannot prove.
func TestNNUsersStayProven(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(".."); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	for _, p := range []string{"packages/nn", "packages/llm"} {
		certs, clean, d, err := autoProveDepsWithCache(p, nil, "")
		if err != nil || d != nil {
			t.Fatalf("%s: %v %v", p, err, d)
		}
		defer clean()
		u, d, err := loadUnit(p, certs)
		if err == nil && d == nil {
			d = checkFile(u.File)
		}
		if err != nil || d != nil {
			t.Fatalf("%s: %v %v", p, err, d)
		}
		obs, d := proveFile(u.File)
		if d != nil {
			t.Fatalf("%s: %v", p, d)
		}
		for _, o := range obs {
			if o.Status != "proven" {
				t.Errorf("%s: %s line %d: %s %s is %s", p, o.Fn, o.Line, o.Kind, o.Callee, o.Status)
			}
		}
	}
}

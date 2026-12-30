package names

import "testing"

func TestSourceNamesAndMessageText(t *testing.T) {
	InternalNames.Store("x__s99", "x")
	InternalNames.Store("Point_in_geo", "geo.Point")
	CopyTexts.Store("Box__i64", "Box[i64]")

	if got := SourceNames("bad x__s99 and user__s777"); got != "bad x and user__s777" {
		t.Fatalf("SourceNames = %q", got)
	}
	if got := SourceNames("Ref_Point_in_geo"); got != "Ref_geo.Point" {
		t.Fatalf("SourceNames(type) = %q", got)
	}
	if got := MessageText("Box__i64 and Ref_Box__i64"); got != "Box[i64] and Ref[Box[i64]]" {
		t.Fatalf("MessageText = %q", got)
	}

	// User-written map key must win over compiler-generated shadowed key.
	in := map[string]int{"x": 1, "x__s99": 2}
	out := WithSourceNames(in)
	if out["x"] != 1 {
		t.Fatalf("user-written key should win over internal name, got %v", out)
	}
}

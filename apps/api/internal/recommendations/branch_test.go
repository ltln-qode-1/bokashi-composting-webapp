package recommendations

import "testing"

func TestDecide(t *testing.T) {
	cases := []struct {
		name              string
		granted, objected bool
		want              string
	}{
		{"grant", true, false, BasisPersonalised},
		{"withdraw or reject", false, false, BasisNonPersonalised},
		{"no record", false, false, BasisNonPersonalised},
		{"grant with open objection", true, true, BasisNonPersonalised},
		{"no grant with open objection", false, true, BasisNonPersonalised},
	}
	for _, c := range cases {
		if got := Decide(c.granted, c.objected); got != c.want {
			t.Errorf("%s: Decide(%v, %v) = %q, want %q", c.name, c.granted, c.objected, got, c.want)
		}
	}
}

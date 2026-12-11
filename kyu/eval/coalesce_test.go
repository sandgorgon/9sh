package eval

import "testing"

func TestCoalesce(t *testing.T) {
	cases := []struct{ src, want string }{
		{`null ?? 1`, "1"},
		{`to_int("x") ?? 0`, "0"}, // an error value
		{`to_int("7") ?? 0`, "7"}, // a value passes through
		{`0 ?? 1`, "0"},           // 0, "" and false aren't missing
		{`false ?? true`, "false"},
		{`[] | first ?? "none"`, "none"}, // looser than |: the pipeline's result
		{`null ?? null ?? 3`, "3"},
		{`x := null; x ?? 2 + 3`, "5"}, // looser than +
		// The right side runs only when it's needed.
		{`n := 0; f := { n = n + 1; 9 }; [1 ?? f(), n]`, "[1, 0]"},
		{`n := 0; f := { n = n + 1; 9 }; [null ?? f(), n]`, "[9, 1]"},
	}
	for _, c := range cases {
		if got := run(t, c.src).String(); got != c.want {
			t.Errorf("%s = %s, want %s", c.src, got, c.want)
		}
	}
	// A hard error isn't a missing value: a typo still fails.
	for _, src := range []string{`nope ?? 1`, `r := {a: 1}; r.port ?? 2049`} {
		if err := runErr(t, src); err == nil {
			t.Errorf("%s: no error", src)
		}
	}
}

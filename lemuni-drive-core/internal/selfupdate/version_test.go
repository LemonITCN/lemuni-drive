package selfupdate

import "testing"

func TestCompareGitDescribeBuilds(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.1.1-dirty", "0.1.1", 0},
		{"0.1.1-3-gabc1234", "0.1.1", 0},
		{"0.1.1-3-gabc1234-dirty", "0.1.1", 0},
		{"0.1.1-dirty", "0.1.2", -1},
		{"0.2.0-dev", "0.2.0", -1},
		{"0.2.0-rc.1", "0.2.0", -1},
	} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

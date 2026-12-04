package api

import (
	"net/netip"
	"testing"
)

func mustPrefixes(t *testing.T, ss ...string) []netip.Prefix {
	t.Helper()
	var out []netip.Prefix
	for _, s := range ss {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p)
			continue
		}
		a := mustAddr(t, s)
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out
}

func mustAddr(t *testing.T, s string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestParseRange(t *testing.T) {
	cases := []struct {
		h          string
		size       int64
		off, n     int64
		partial, e bool
	}{
		{"", 10, 0, -1, false, false},
		{"bytes=0-", 10, 0, 10, true, false},
		{"bytes=2-5", 10, 2, 4, true, false},
		{"bytes=8-100", 10, 8, 2, true, false},
		{"bytes=-3", 10, 7, 3, true, false},
		{"bytes=-30", 10, 0, 10, true, false},
		{"bytes=10-", 10, 0, 0, false, true},
		{"bytes=5-2", 10, 0, 0, false, true},
		{"bytes=0-1,3-4", 10, 0, -1, false, false},
		{"items=0-1", 10, 0, -1, false, false},
	}
	for _, c := range cases {
		off, n, p, err := parseRange(c.h, c.size)
		if (err != nil) != c.e || (!c.e && (off != c.off || n != c.n || p != c.partial)) {
			t.Errorf("%q：得到 %d %d %v %v", c.h, off, n, p, err)
		}
	}
}

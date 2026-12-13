package kms

import "testing"

func TestPeriods(t *testing.T) {
	for _, c := range []struct {
		in, short string
		ok        bool
	}{
		{"", "", true}, {"0", "0", true}, {"24h", "24h", true}, {"720h0m0s", "720h", true},
		{"36h30m0s", "2190m", true}, {"87600h", "87600h", true},
		{"23h59m", "", false}, {"87601h", "", false}, {"30d", "", false}, {"-24h", "", false},
	} {
		_, err := ParsePeriod(c.in)
		if (err == nil) != c.ok {
			t.Errorf("ParsePeriod(%q) err=%v, want ok=%v", c.in, err, c.ok)
			continue
		}
		if c.ok && shortPeriod(c.in) != c.short {
			t.Errorf("shortPeriod(%q)=%q, want %q", c.in, shortPeriod(c.in), c.short)
		}
	}
	if !samePeriod("720h", "720h0m0s") || !samePeriod("", "0") || samePeriod("720h", "") {
		t.Fatal("samePeriod")
	}
	for name, ok := range map[string]bool{"orders": true, "a.b_c-1": true, "-x": false, "a..b": false, "": false, "a/b": false} {
		if ValidName(name) != ok {
			t.Errorf("ValidName(%q) != %v", name, ok)
		}
	}
}

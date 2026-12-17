package maven

import "testing"

func TestCompareVersions(t *testing.T) {
	// Each is lower than the next (from Maven's ComparableVersionTest).
	order := []string{"1-alpha2snapshot", "1-alpha2", "1-alpha-123", "1-beta-2", "1-beta123", "1-m2", "1-m11", "1-rc", "1-cr2", "1-rc123",
		"1-SNAPSHOT", "1", "1-sp", "1-sp2", "1-sp123", "1-abc", "1-def", "1-pom-1", "1-1-snapshot", "1-1", "1-2", "1-123",
		"1.2-SNAPSHOT", "1.2", "1.2.1", "1.10", "2.0.0-RC1", "2.0.0"}
	for i := 0; i+1 < len(order); i++ {
		if c := CompareVersions(order[i], order[i+1]); c >= 0 {
			t.Errorf("%s should be < %s, got %d", order[i], order[i+1], c)
		}
	}
	for _, eq := range [][2]string{{"1", "1.0"}, {"1", "1.0.0"}, {"1", "1-ga"}, {"1", "1-final"}, {"1-a1", "1-alpha-1"}, {"1.0-RC1", "1.0-cr-1"}, {"1x", "1-x"}} {
		if c := CompareVersions(eq[0], eq[1]); c != 0 {
			t.Errorf("%s should equal %s, got %d", eq[0], eq[1], c)
		}
	}
}

func TestRanges(t *testing.T) {
	vs := []string{"1.0", "1.1", "1.5", "2.0", "2.1-SNAPSHOT", "3.0"}
	for rng, want := range map[string]string{
		"[1.0,2.0)": "1.5", "[1.0,2.0]": "2.0", "(,1.1]": "1.1", "[1.5]": "1.5", "[2.0,)": "3.0", "[1.0,1.1],[1.4,1.6)": "1.5",
	} {
		got, err := HighestInRange(rng, vs)
		if err != nil || got != want {
			t.Errorf("%s: %q %v, want %s", rng, got, err, want)
		}
	}
	if _, err := HighestInRange("[4,5)", vs); err == nil {
		t.Error("[4,5) found something")
	}
}

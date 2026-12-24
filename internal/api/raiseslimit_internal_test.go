package api

import "testing"

func TestRaisesLimit(t *testing.T) {
	for _, tc := range []struct {
		cur, next string
		want      bool
	}{
		{"4Gi", "5Gi", true}, {"5Gi", "4Gi", false}, {"4Gi", "4096Mi", false},
		// Amounts of a large server, beyond what fits an int64 in nano-units.
		{"14Gi", "15Gi", true}, {"14Gi", "64Gi", true}, {"8Gi", "20Gi", true}, {"14Gi", "14Gi", false},
		{"64Gi", "14Gi", false}, {"14Gi", "4Gi", false}, {"20Gi", "9Gi", false}, {"1Ti", "1Pi", true},
		{"500m", "501m", true}, {"4", "3500m", false}, {"4", "4000m", false},
		// None, or zero, is no limit.
		{"14Gi", "", true}, {"14Gi", "0", true}, {"", "14Gi", false}, {"0", "14Gi", false}, {"", "", false},
		// Stored before amounts were bounded: the most there is.
		{"8Ei", "1Pi", false}, {"8Ei", "", true}, {"1Gi", "8Ei", true},
	} {
		if got := raisesLimit(tc.cur, tc.next); got != tc.want {
			t.Errorf("raisesLimit(%q, %q) = %v, want %v", tc.cur, tc.next, got, tc.want)
		}
	}
}

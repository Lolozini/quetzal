package quantity

import (
	"errors"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestParseAcceptsWhatKubernetesDoes(t *testing.T) {
	for _, s := range []string{
		"0", "4Gi", "512Mi", "1T", "1.5Gi", "500m", "2", "0.5", "100n", "1e3", "1E3", "1e+3", "5e-1", "128e6",
		"1Pi", "1125899906842624", "0E", "0Ei", "-1",
	} {
		q, err := Parse(s)
		if err != nil {
			t.Errorf("Parse(%q) = %v", s, err)
			continue
		}
		if want := resource.MustParse(s); q.Cmp(want) != 0 {
			t.Errorf("Parse(%q) = %s, want %s", s, q.String(), want.String())
		}
	}
	for _, s := range []string{"", " ", "10 GB", "1TB", "1e", "1ee3", "1e3x", "abc"} {
		_, err := Parse(s)
		_, theirs := resource.ParseQuantity(s)
		if (err == nil) != (theirs == nil) || errors.Is(err, ErrRange) {
			t.Errorf("Parse(%q) = %v, ParseQuantity = %v", s, err, theirs)
		}
	}
}

func TestParseBoundsTheAmount(t *testing.T) {
	out := []string{
		"1e2000000000", "1E2000000000", "1e+2000000000", "-1e2000000000", "1.5e2000000000", "0e2000000000",
		// Rounded up to a nano-unit while it is parsed.
		"1e-2000000000", "12345678901234567890e-2000000000",
		// The library keeps the low 32 bits of the exponent.
		"1e4294967296", "1e99999999999999999999",
		strings.Repeat("9", 1<<20), "0." + strings.Repeat("0", 1<<20) + "1",
		"1e30", "12345678901234567890e0", "9E", "7Ei", "2Pi", "1125899906842625", "-2Pi",
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, s := range out {
			if _, err := Parse(s); !errors.Is(err, ErrRange) {
				t.Errorf("Parse(%.40q) = %v, want ErrRange", s, err)
			}
			if q := MustParseStored(s); q.Cmp(Max()) != 0 {
				t.Errorf("MustParseStored(%.40q) = %s, want the maximum", s, q.String())
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("an out-of-range amount was worked out in full")
	}
}

func TestMaxFitsWhatIsComputedFromIt(t *testing.T) {
	q := Max()
	if q.MilliValue() != maxValue*1000 || q.Value() != maxValue {
		t.Errorf("Max = %d, %dm", q.Value(), q.MilliValue())
	}
}

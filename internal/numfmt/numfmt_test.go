package numfmt

import (
	"math"
	"testing"
)

func TestThousands(t *testing.T) {
	for _, c := range []struct {
		x      float64
		digits int
		want   string
	}{
		{150093, 0, "150,093"}, {50000, 0, "50,000"}, {999, 0, "999"}, {1400000000, 2, "1,400,000,000.00"},
		{1500.93, -1, "1,500.93"}, {212.12, -1, "212.12"}, {4.076, -1, "4.076"}, {-12345.6, 1, "-12,345.6"}, {-0.2, 0, "0"},
		{math.NaN(), 2, "—"},
	} {
		if got := Thousands(c.x, c.digits); got != c.want {
			t.Errorf("Thousands(%v,%d) = %q, want %q", c.x, c.digits, got, c.want)
		}
	}
}

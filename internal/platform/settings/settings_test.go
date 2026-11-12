package settings

import "testing"

func TestRefundPolicyPercentFor(t *testing.T) {
	p := RefundPolicy{Tiers: []RefundTier{{MinHoursBefore: 48, Percent: 50}, {MinHoursBefore: 0, Percent: 0}, {MinHoursBefore: 168, Percent: 100}}}
	cases := []struct {
		hours float64
		want  string
	}{
		{24 * 20, "100"}, {168, "100"}, {167.9, "50"}, {48, "50"}, {47.5, "0"}, {1, "0"}, {-3, "0"},
	}
	for _, c := range cases {
		got, tier := p.PercentFor(c.hours)
		if got.String() != c.want {
			t.Errorf("PercentFor(%v) = %s (%s), want %s", c.hours, got, tier, c.want)
		}
	}
}

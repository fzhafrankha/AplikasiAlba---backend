package notification

import "testing"

func TestAudienceValidate(t *testing.T) {
	cases := []struct {
		name string
		a    Audience
		ok   bool
	}{
		{"roles", Audience{Roles: []string{"traveller"}}, true},
		{"empty", Audience{}, false},
		{"roles and segment", Audience{Roles: []string{"traveller"}, Segment: SegmentTripCountry, CountryID: "c"}, false},
		{"trip country", Audience{Segment: SegmentTripCountry, CountryID: "c"}, true},
		{"trip country without id", Audience{Segment: SegmentTripCountry}, false},
		{"schedule participants", Audience{Segment: SegmentScheduleParticipants, TourScheduleID: "s"}, true},
		{"destination guides without id", Audience{Segment: SegmentDestinationGuides}, false},
	}
	for _, c := range cases {
		if err := c.a.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

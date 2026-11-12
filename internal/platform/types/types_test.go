package types

import (
	"encoding/json"
	"testing"
)

func TestDateAndTimeOfDayJSON(t *testing.T) {
	var v struct {
		D Date      `json:"d"`
		T TimeOfDay `json:"t"`
	}
	if err := json.Unmarshal([]byte(`{"d":"2026-12-15","t":"09:30"}`), &v); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if string(b) != `{"d":"2026-12-15","t":"09:30"}` {
		t.Fatal(string(b))
	}
	var tod TimeOfDay
	if err := tod.Scan([]byte("17:05:00")); err != nil || tod.String() != "17:05" {
		t.Fatal(tod, err)
	}
	if got := MustDate("2026-12-31").AddDays(1).String(); got != "2027-01-01" {
		t.Fatal(got)
	}
}

func TestSetRoundTrip(t *testing.T) {
	v, _ := Set{"a", "b"}.Value()
	if v != "a,b" {
		t.Fatalf("value = %v", v)
	}
	if v, _ := (Set{}).Value(); v != nil {
		t.Fatal("empty set must be NULL")
	}
	var s Set
	if err := s.Scan([]byte("x,y")); err != nil || len(s) != 2 || s[1] != "y" {
		t.Fatalf("scan = %v %v", s, err)
	}
	if err := s.Scan(nil); err != nil || s != nil {
		t.Fatal("scan nil")
	}
}

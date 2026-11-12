package payment

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestRoundAmount(t *testing.T) {
	if got := RoundAmount("IDR", decimal.RequireFromString("1312500.5")); got.String() != "1312501" {
		t.Fatal(got)
	}
	if got := RoundAmount("USD", decimal.RequireFromString("10.005")); got.String() != "10.01" {
		t.Fatal(got)
	}
}

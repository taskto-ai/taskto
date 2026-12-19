package currency

import (
	"math/big"
	"testing"
)

func TestParsePrice(t *testing.T) {
	good := map[string]int64{
		"0": 0, "3": 3_000_000, "0.075": 75_000, "15.5": 15_500_000, "0.000001": 1,
		"999999.999999": 999_999_999_999, "1000000": MaxPriceMicro, "007": 7_000_000,
	}
	for in, want := range good {
		if got, err := ParsePrice(in); err != nil || got != want {
			t.Errorf("ParsePrice(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".5", "5.", "-1", "+1", "1e3", "0.0000001", "1000000.000001", "10000000", " 1", "1,5", "NaN", "99999999999999999999"} {
		if got, err := ParsePrice(in); err == nil {
			t.Errorf("ParsePrice(%q) = %d, want an error", in, got)
		}
	}
}

func TestFormatPriceAndScaled(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 1: "0.000001", 75_000: "0.075", 3_000_000: "3", 15_500_000: "15.5", MaxPriceMicro: "1000000"} {
		if got := FormatPrice(in); got != want {
			t.Errorf("FormatPrice(%d) = %q, want %q", in, got, want)
		}
	}
	huge, _ := new(big.Int).SetString("8999999999991000000123456", 10)
	if got := FormatScaled(huge, 12); got != "8999999999991.000000123456" {
		t.Errorf("FormatScaled = %q", got)
	}
	if got := FormatScaled(big.NewInt(-5), 3); got != "-0.005" {
		t.Errorf("FormatScaled(-5, 3) = %q", got)
	}
}

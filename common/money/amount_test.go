package money

import (
	"encoding/json"
	"math"
	"math/big"
	"testing"
)

func TestAmountDecimalJSON(t *testing.T) {
	for _, tt := range []struct {
		text      string
		want      Amount
		canonical string
	}{
		{"+0010.", 10 * Amount(Scale), "10"},
		{".02", 2_000_000, "0.02"},
		{"-0.00000001", -1, "-0.00000001"},
		{"0.00000000", 0, "0"},
		{"92233720368.54775807", math.MaxInt64, "92233720368.54775807"},
		{"-92233720368.54775808", math.MinInt64, "-92233720368.54775808"},
	} {
		var value Amount
		if err := json.Unmarshal([]byte(`"`+tt.text+`"`), &value); err != nil || value != tt.want {
			t.Fatalf("decode %q = %d, %v; want %d", tt.text, value, err, tt.want)
		}
		data, err := json.Marshal(value)
		if err != nil || string(data) != `"`+tt.canonical+`"` {
			t.Fatalf("encode %q = %s, %v; want %q", tt.text, data, err, tt.canonical)
		}
	}
	for _, input := range []string{`10`, `null`, `{}`, `""`, `"-."`, `"1.2.3"`, `"1e-7"`, `"0.000000001"`, `"92233720368.54775808"`, `"-92233720368.54775809"`} {
		var value Amount
		if err := json.Unmarshal([]byte(input), &value); err == nil {
			t.Errorf("accepted invalid amount %s", input)
		}
	}
}

func TestAmountArithmetic(t *testing.T) {
	balance, _ := Parse("10.00")
	cost, _ := Parse("0.02")
	if got, err := Sub(balance, cost); err != nil || got.String() != "9.98" {
		t.Fatalf("balance after charge: %s, %v", got, err)
	}
	for _, tt := range []struct{ a, b Amount }{{math.MaxInt64, 1}, {math.MinInt64, -1}} {
		if _, err := Add(tt.a, tt.b); err == nil {
			t.Errorf("missed addition overflow: %d + %d", tt.a, tt.b)
		}
	}
	for _, tt := range []struct{ a, b Amount }{{0, math.MinInt64}, {math.MinInt64, 1}, {math.MaxInt64, -1}} {
		if _, err := Sub(tt.a, tt.b); err == nil {
			t.Errorf("missed subtraction overflow: %d - %d", tt.a, tt.b)
		}
	}
}

func TestCeilRoundsTheTotalOnce(t *testing.T) {
	for _, tt := range []struct {
		total *big.Rat
		want  Amount
	}{
		{big.NewRat(0, 1), 0},
		{big.NewRat(1, 1000*Scale), 1},
		{big.NewRat(3, 2*Scale), 2},
		{big.NewRat(1, 50), 2_000_000},
		{big.NewRat(math.MaxInt64, Scale), math.MaxInt64},
	} {
		if amount, err := Ceil(tt.total); err != nil || amount != tt.want {
			t.Errorf("Ceil(%s) = %s, %v; want %s", tt.total, amount, err, tt.want)
		}
	}
	if _, err := Ceil(big.NewRat(math.MaxInt64, Scale-1)); err == nil {
		t.Fatal("accepted overflowing charge")
	}
	if _, err := Ceil(big.NewRat(-1, Scale)); err == nil {
		t.Fatal("accepted negative charge")
	}
}

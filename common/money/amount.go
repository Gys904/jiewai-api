package money

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const Scale int64 = 100_000_000

// Amount is signed fixed-point money in units of 0.00000001. SQL stores it
// as an integer and the public JSON contract uses decimal strings.
type Amount int64

var (
	errInvalid = errors.New("amount must be a decimal string with at most eight decimal places")
	errRange   = errors.New("amount exceeds the supported range")
)

func Parse(text string) (Amount, error) {
	text = strings.TrimSpace(text)
	var sign string
	if text != "" && (text[0] == '-' || text[0] == '+') {
		sign, text = text[:1], text[1:]
	}
	whole, fraction, _ := strings.Cut(text, ".")
	if len(fraction) > 8 || whole == "" && fraction == "" {
		return 0, errInvalid
	}
	for _, digits := range []string{whole, fraction} {
		for _, digit := range digits {
			if digit < '0' || digit > '9' {
				return 0, errInvalid
			}
		}
	}
	whole = strings.TrimLeft(whole, "0")
	if len(whole) > 11 {
		return 0, errRange
	}
	atoms, err := strconv.ParseInt(sign+whole+fraction+"00000000"[len(fraction):], 10, 64)
	if err != nil {
		return 0, errRange
	}
	return Amount(atoms), nil
}

func (a Amount) String() string {
	sign := ""
	whole, fraction := int64(a)/Scale, int64(a)%Scale
	if a < 0 {
		// Negating the parts (not a itself) also works for MinInt64.
		sign, whole, fraction = "-", -whole, -fraction
	}
	text := sign + strconv.FormatInt(whole, 10)
	if fraction == 0 {
		return text
	}
	digits := strconv.FormatInt(Scale+fraction, 10)[1:]
	return text + "." + strings.TrimRight(digits, "0")
}

func (a Amount) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, a.String()), nil
}

func (a *Amount) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return errInvalid
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	parsed, err := Parse(value)
	if err == nil {
		*a = parsed
	}
	return err
}

func Add(a, b Amount) (Amount, error) {
	if b > 0 && a > math.MaxInt64-b || b < 0 && a < math.MinInt64-b {
		return 0, errRange
	}
	return a + b, nil
}

func Sub(a, b Amount) (Amount, error) {
	if b > 0 && a < math.MinInt64+b || b < 0 && a > math.MaxInt64+b {
		return 0, errRange
	}
	return a - b, nil
}

// Ceil rounds one complete nonnegative charge to the smallest ledger unit.
func Ceil(value *big.Rat) (Amount, error) {
	if value.Sign() < 0 {
		return 0, errors.New("charge must be nonnegative")
	}
	var atoms, remainder big.Int
	atoms.Mul(value.Num(), big.NewInt(Scale))
	atoms.QuoRem(&atoms, value.Denom(), &remainder)
	if remainder.Sign() > 0 {
		atoms.Add(&atoms, big.NewInt(1))
	}
	if !atoms.IsInt64() {
		return 0, errRange
	}
	return Amount(atoms.Int64()), nil
}

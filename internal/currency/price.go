package currency

import (
	"errors"
	"math/big"
	"strconv"
	"strings"
)

const (
	PriceDecimals = 6
	MaxPriceMicro = 1_000_000_000_000
)

var ErrBadPrice = errors.New("currency: the price isn't a number from 0 to 1000000 with at most 6 decimals")

func ParsePrice(text string) (int64, error) {
	whole, frac, _ := strings.Cut(text, ".")
	if !digits(whole) || (strings.Contains(text, ".") && !digits(frac)) || len(frac) > PriceDecimals {
		return 0, ErrBadPrice
	}
	if len(whole) > 7 {
		return 0, ErrBadPrice
	}
	frac += strings.Repeat("0", PriceDecimals-len(frac))
	micro, err := strconv.ParseInt(whole+frac, 10, 64)
	if err != nil || micro > MaxPriceMicro {
		return 0, ErrBadPrice
	}
	return micro, nil
}

func FormatPrice(micro int64) string {
	return FormatScaled(big.NewInt(micro), PriceDecimals)
}

func FormatScaled(n *big.Int, scale int) string {
	s := new(big.Int).Abs(n).String()
	if len(s) <= scale {
		s = strings.Repeat("0", scale-len(s)+1) + s
	}
	whole, frac := s[:len(s)-scale], strings.TrimRight(s[len(s)-scale:], "0")
	if n.Sign() < 0 {
		whole = "-" + whole
	}
	if frac == "" {
		return whole
	}
	return whole + "." + frac
}

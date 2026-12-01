package common

import (
	"fmt"
	"math"
	"strconv"
)

func IsAllDigital(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return len(s) > 0
}

func String2Float64(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0.0
	}
	return f
}

const Scale int64 = 1_000_000
const MaxExactMicro float64 = 1 << 53

func Float64ToInt64(input float64) (int64, error) {
	if math.IsNaN(input) {
		return 0, fmt.Errorf("NaN")
	}

	if math.IsInf(input, 0) {
		return 0, fmt.Errorf("Infinity")
	}

	m := math.Round(input * float64(Scale))
	if math.IsInf(m, 0) {
		return 0, fmt.Errorf("Infinity")
	}

	if m > MaxExactMicro || m < -MaxExactMicro {
		return 0, fmt.Errorf("overflow")
	}

	return int64(m), nil
}

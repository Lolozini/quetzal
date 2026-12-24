// Package quantity reads the memory, CPU and storage amounts that come from
// outside the panel's own code: a request, a stored row, a cluster's answer.
//
// resource.ParseQuantity keeps a decimal exponent as it is written, and
// comparing or rounding the result then works out that power of ten in full.
// Parse holds the text and the amount to what a server can use, so that every
// later computation on the result is a cheap one that fits an int64.
package quantity

import (
	"errors"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// maxLen is far more than any amount needs: "1125899906842624" is Max in
	// bytes.
	maxLen = 64
	// maxExponent covers every amount from a nano-unit to Max.
	maxExponent = 18
)

// maxValue is 1Pi: beyond any server's memory or volume, and small enough that
// its thousandths (CPU) and the headroom added to memory fit an int64.
const maxValue = 1 << 50

// ErrRange is an amount too large, or written with too many digits or too
// large an exponent.
var ErrRange = errors.New("out of range (at most 1Pi)")

// Max is the largest amount Parse accepts.
func Max() resource.Quantity { return *resource.NewQuantity(maxValue, resource.BinarySI) }

// Parse is resource.ParseQuantity for text the panel did not write. It answers
// ErrRange for an amount beyond Max, on either side of zero.
func Parse(s string) (resource.Quantity, error) {
	if len(s) > maxLen {
		return resource.Quantity{}, ErrRange
	}
	// "1E" and "1Ei" are suffixes; anything else after an e is an exponent.
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		if exp := s[i+1:]; exp != "" && exp != "i" {
			n, err := strconv.Atoi(exp)
			if errors.Is(err, strconv.ErrRange) || n > maxExponent || n < -maxExponent {
				return resource.Quantity{}, ErrRange
			}
			if err != nil {
				return resource.Quantity{}, resource.ErrSuffix
			}
		}
	}
	q, err := resource.ParseQuantity(s)
	if err != nil {
		return resource.Quantity{}, err
	}
	if q.CmpInt64(maxValue) > 0 || q.CmpInt64(-maxValue) < 0 {
		return resource.Quantity{}, ErrRange
	}
	return q, nil
}

// MustParseStored reads an amount from a server's row, which the API checked
// when it was written. One written before Parse bounded it counts as Max: the
// server's objects are then ones Kubernetes accepts, and it can be stopped and
// edited. Like resource.MustParse, it panics on what is no amount at all.
func MustParseStored(s string) resource.Quantity {
	q, err := Parse(s)
	if errors.Is(err, ErrRange) {
		return Max()
	}
	if err != nil {
		panic("cannot parse quantity " + strconv.Quote(s) + ": " + err.Error())
	}
	return q
}

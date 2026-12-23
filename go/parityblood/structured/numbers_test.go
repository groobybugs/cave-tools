//go:build parityblood

package structuredparity

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

func numberPayload(nums []string) string {
	var b strings.Builder
	b.WriteString("{\n  \"vals\": [\n")
	for i, n := range nums {
		if i > 0 {
			b.WriteString(",\n")
		}
		b.WriteString("    " + n)
	}
	b.WriteString("\n  ]\n}\n")
	// push the input past the 50-line gate; trailing whitespace does not change the value
	b.WriteString(strings.Repeat("\n", 50))
	return b.String()
}

func TestNumberFormattingParity(t *testing.T) {
	r := rand.New(rand.NewSource(0x9a11be5))
	on := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "on"}
	var vals []string
	specials := []string{
		"0", "-0", "0.0", "-0.0", "1", "-1", "42", "3.14", "0.1", "0.2", "0.3",
		"1e21", "1e20", "999999999999999999999", "1e-6", "1e-7", "1e-5", "1.5e-7",
		"1e400", "-1e400", "1e-400", "-1e-400", "5e-324", "-5e-324",
		"2.2250738585072014e-308", "1.7976931348623157e308", "9007199254740993",
		"9007199254740992", "123456789012345678901234567890",
		"0.000001", "0.0000001", "0.00001", "1e+06", "1E+06", "1e0",
		"12.7", "12.34", "1000", "1000000000000000000000",
	}
	vals = append(vals, specials...)
	for i := 0; i < 1800; i++ {
		switch i % 3 {
		case 0:
			bits := r.Uint64()
			f := math.Float64frombits(bits)
			if math.IsNaN(f) || math.IsInf(f, 0) {
				i--
				continue
			}
			vals = append(vals, strconv.FormatFloat(f, 'g', -1, 64))
		case 1:
			// Random decimal grammar string with many significant digits.
			var b strings.Builder
			if r.Intn(2) == 0 {
				b.WriteByte('-')
			}
			digits := 1 + r.Intn(25)
			if r.Intn(3) == 0 {
				b.WriteByte('0')
			} else {
				for j := 0; j < digits; j++ {
					if j == 0 {
						b.WriteByte(byte('1' + r.Intn(9)))
					} else {
						b.WriteByte(byte('0' + r.Intn(10)))
					}
				}
			}
			if r.Intn(3) != 0 {
				b.WriteByte('.')
				for j := 0; j < 1+r.Intn(20); j++ {
					b.WriteByte(byte('0' + r.Intn(10)))
				}
			}
			if r.Intn(2) == 0 {
				b.WriteByte('e')
				if r.Intn(2) == 0 {
					b.WriteByte('-')
				} else if r.Intn(2) == 0 {
					b.WriteByte('+')
				}
				b.WriteString(strconv.Itoa(r.Intn(800) - 400))
			}
			vals = append(vals, b.String())
		default:
			// Small denormal-ish exponent values.
			f := math.Ldexp(r.Float64(), -1000-r.Intn(75))
			if f == 0 {
				vals = append(vals, "0")
			} else {
				vals = append(vals, strconv.FormatFloat(f, 'g', -1, 64))
			}
		}
	}
	const batch = 150
	cases := make([]compressCase, 0, (len(vals)+2)/3)
	for i := 0; i < len(vals); i += 3 {
		nums := make([]string, 0, 3)
		for j := 0; j < 3 && i+j < len(vals); j++ {
			nums = append(nums, vals[i+j])
		}
		cases = append(cases, compressCase{
			label: fmt.Sprintf("numbers-%d", i/3),
			text:  numberPayload(nums),
			hint:  "",
			env:   on,
		})
	}
	for start := 0; start < len(cases); start += batch {
		end := start + batch
		if end > len(cases) {
			end = len(cases)
		}
		assertCompressBatch(t, cases[start:end])
	}
}

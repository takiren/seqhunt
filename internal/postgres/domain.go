package postgres

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/takiren/seqhunt/internal/seed"
)

// dataType is a row of pg_type.
type dataType struct {
	name     string
	kind     string // typtype: b(ase), d(omain), e(num), r(ange) and others
	base     int64  // of a domain
	modifier int    // of a domain
	notNull  bool   // of a domain
	category string // A for arrays
	element  int64  // of an array
	subtype  int64  // of a range
	labels   []string
}

// hint is what the CHECK constraints say about the values of a column.
type hint struct {
	values []string
	low    *bound
	high   *bound
}

type bound struct {
	value  float64
	strict bool
}

const (
	secondsPerYear = 365 * 24 * 60 * 60
	// farApart is the size of domains that have no natural end.
	farApart = 1 << 31
	// minValues is how many numbers a narrow range should have at least.
	minValues = 1000
)

// domain returns values for a type, or nil if it does not know the type.
// They are in the text format of COPY, before escaping.
func (c *catalog) domain(id int64, modifier int, h hint) *seed.Domain {
	t, ok := c.types[id]
	if !ok {
		return nil
	}
	if t.kind == "d" {
		if t.modifier >= 0 {
			modifier = t.modifier
		}
		return c.domain(t.base, modifier, h)
	}
	if t.category == "A" && t.element != 0 {
		return arrayOf(c.domain(t.element, modifier, hint{}))
	}
	if len(h.values) > 0 {
		return listOf(h.values)
	}
	switch t.kind {
	case "e":
		return listOf(t.labels)
	case "r":
		return rangeOf(c.domain(t.subtype, -1, hint{}))
	case "b":
	default: // a composite type can have the name of a built-in one
		return nil
	}

	switch t.name {
	case "int2":
		return numbers(h, 0, math.MaxInt16)
	case "int4", "oid":
		return numbers(h, 0, math.MaxInt32)
	case "int8":
		return numbers(h, 0, 1<<53) // what a float64 can count to
	case "float4":
		return anyScale(h, 1e4, 1<<24)
	case "money":
		return numbers(h, 2, 1e13)
	case "float8":
		return anyScale(h, 1e13, 1<<53)
	case "numeric":
		if modifier < 4 {
			return anyScale(h, 1e13, 1<<53)
		}
		precision := (modifier - 4) >> 16 & 0xffff
		scale := (modifier-4)&0x7ff ^ 1024 - 1024 // a signed number of 11 bits
		if scale < 0 {
			return nil
		}
		scale = min(scale, 15)
		digits := min(precision, 15)
		return numbers(h, scale, (math.Pow10(digits)-1)/math.Pow10(scale))
	case "bool":
		return listOf([]string{"f", "t"})
	case "text", "citext":
		return words(math.MaxInt)
	case "varchar", "bpchar":
		if modifier < 4 {
			return words(math.MaxInt)
		}
		return words(modifier - 4)
	case "name":
		return words(63)
	case "char":
		return words(1)
	case "uuid":
		return &seed.Domain{Size: farApart, Format: func(n uint64) string {
			s := hash(n) + hash(^n)
			return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
		}}
	case "bytea":
		return &seed.Domain{Size: farApart, Format: func(n uint64) string { return `\x` + hash(n) }}
	case "json", "jsonb":
		return &seed.Domain{Size: farApart, Format: func(n uint64) string { return fmt.Sprintf(`{"value": %d}`, n) }}
	case "timestamptz", "timestamp":
		// The last year, so that queries for recent rows find some.
		start := c.today.AddDate(-1, 0, 0)
		return &seed.Domain{Size: secondsPerYear, Spread: true, Format: func(n uint64) string {
			return start.Add(time.Duration(n) * time.Second).Format("2006-01-02 15:04:05+00")
		}}
	case "date":
		const days = 10 * 365
		return &seed.Domain{Size: days, Spread: true, Format: func(n uint64) string {
			return c.today.AddDate(0, 0, int(n)-days+1).Format(time.DateOnly)
		}}
	case "time", "timetz":
		return &seed.Domain{Size: 24 * 60 * 60, Spread: true, Format: func(n uint64) string {
			return fmt.Sprintf("%02d:%02d:%02d", n/3600, n/60%60, n%60)
		}}
	case "interval":
		return &seed.Domain{Size: farApart, Format: func(n uint64) string { return fmt.Sprintf("%d seconds", n+1) }}
	case "inet", "cidr":
		return &seed.Domain{Size: 1 << 24, Spread: true, Format: func(n uint64) string {
			return fmt.Sprintf("10.%d.%d.%d", n>>16, n>>8&0xff, n&0xff)
		}}
	case "macaddr":
		return &seed.Domain{Size: 1 << 24, Spread: true, Format: func(n uint64) string {
			return fmt.Sprintf("02:00:00:%02x:%02x:%02x", n>>16, n>>8&0xff, n&0xff)
		}}
	case "tsvector", "ltree":
		return &seed.Domain{Size: farApart, Format: func(n uint64) string { return "w" + hash(n) }}
	case "point":
		return &seed.Domain{Size: farApart, Format: func(n uint64) string { return fmt.Sprintf("(%d,%d)", n, hash32(n)) }}
	case "bit", "varbit":
		length := max(modifier, 1) // the modifier of bit types is the length itself
		if t.name == "varbit" && modifier < 1 {
			length = 32
		}
		return &seed.Domain{Size: 1 << min(length, 32), Spread: true, Format: func(n uint64) string {
			return fmt.Sprintf("%0*b", length, n)
		}}
	case "vector", "halfvec": // pgvector
		if modifier < 1 {
			return nil
		}
		return &seed.Domain{Size: farApart, Format: func(n uint64) string {
			var b strings.Builder
			for i := range modifier {
				separator := ","
				if i == 0 {
					separator = "["
				}
				fmt.Fprintf(&b, "%s%.4f", separator, float64(hash32(n<<16+uint64(i)))/math.MaxUint32)
			}
			return b.String() + "]"
		}}
	}
	return nil
}

func hash(n uint64) string {
	return hex.EncodeToString(binary.BigEndian.AppendUint64(nil, seed.Mix(n)))
}

func hash32(n uint64) uint32 { return uint32(seed.Mix(n) >> 32) }

func listOf(values []string) *seed.Domain {
	return &seed.Domain{Size: uint64(len(values)), Format: func(n uint64) string { return values[n] }}
}

// words returns lower case words of at most length characters.
func words(length int) *seed.Domain {
	if length >= 16 {
		return &seed.Domain{Size: farApart, Format: hash}
	}
	size := uint64(1)
	for range min(length, 6) {
		size *= 36
	}
	return &seed.Domain{Size: size, Spread: true, Format: func(n uint64) string {
		s := strconv.FormatUint(n, 36)
		return strings.Repeat("0", max(min(length, 6)-len(s), 0)) + s
	}}
}

// anyScale is for types with no fixed number of decimal places. It uses two
// unless the numbers h allows are too close together or too large. All numbers
// up to whole are exact without decimal places.
func anyScale(h hint, limit, whole float64) *seed.Domain {
	if h.low != nil && h.low.value >= limit/2 {
		return numbers(h, 0, whole)
	}
	scale := 2
	for h.low != nil && h.high != nil && scale < 10 && (h.high.value-h.low.value)*math.Pow10(scale) < minValues {
		scale++
	}
	return numbers(h, scale, limit)
}

// numbers returns multiples of 10^-scale up to limit that satisfy h.
func numbers(h hint, scale int, limit float64) *seed.Domain {
	unit := math.Pow10(scale)
	low, high := 1.0, math.Floor(limit*unit)
	if h.low != nil {
		low = math.Ceil(h.low.value * unit)
		if h.low.strict && low == h.low.value*unit {
			low++
		}
	}
	if h.high != nil {
		end := math.Floor(h.high.value * unit)
		if h.high.strict && end == h.high.value*unit {
			end--
		}
		high = min(high, end)
		if h.low == nil && high < low {
			low = max(high-1e6, -math.Floor(limit*unit))
		}
	}
	if high < low {
		return nil
	}
	return &seed.Domain{
		Size:   uint64(high-low) + 1,
		Spread: h.low != nil && h.high != nil,
		Format: func(n uint64) string { return decimal(int64(low)+int64(n), scale) },
	}
}

// decimal writes n * 10^-scale without the rounding of floats.
func decimal(n int64, scale int) string {
	if scale == 0 {
		return strconv.FormatInt(n, 10)
	}
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	s := fmt.Sprintf("%0*d", scale+1, n)
	return sign + s[:len(s)-scale] + "." + s[len(s)-scale:]
}

func arrayOf(element *seed.Domain) *seed.Domain {
	if element == nil {
		return nil
	}
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return &seed.Domain{Size: element.Size, Spread: element.Spread, Format: func(n uint64) string {
		return `{"` + quoted.Replace(element.Format(n)) + `"}`
	}}
}

// rangeOf returns ranges that do not overlap, as EXCLUDE constraints want.
func rangeOf(bounds *seed.Domain) *seed.Domain {
	if bounds == nil || bounds.Size < 2 {
		return nil
	}
	return &seed.Domain{Size: bounds.Size - 1, Spread: bounds.Spread, Format: func(n uint64) string {
		return `["` + bounds.Format(n) + `","` + bounds.Format(n+1) + `")`
	}}
}

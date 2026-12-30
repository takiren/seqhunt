package postgres

import (
	"math"
	"regexp"
	"testing"
	"time"
)

func TestNumbers(t *testing.T) {
	for _, tt := range []struct {
		h           hint
		scale       int
		limit       float64
		first, last string
	}{
		{hint{}, 0, math.MaxInt16, "1", "32767"},
		{hint{low: &bound{0, true}, high: &bound{5, false}}, 0, 100, "1", "5"},
		{hint{low: &bound{0, false}, high: &bound{1, true}}, 2, 100, "0.00", "0.99"},
		{hint{high: &bound{0, true}}, 0, 100, "-100", "-1"},
		{hint{low: &bound{-1, false}, high: &bound{0, false}}, 1, 9.9, "-1.0", "0.0"},
	} {
		d := numbers(tt.h, tt.scale, tt.limit)
		if first, last := d.Format(0), d.Format(d.Size-1); first != tt.first || last != tt.last {
			t.Errorf("%+v: got %s to %s, want %s to %s", tt, first, last, tt.first, tt.last)
		}
	}
}

func TestAnyScale(t *testing.T) {
	for _, tt := range []struct {
		h     hint
		first string
	}{
		{hint{}, "0.01"},
		{hint{low: &bound{0, true}, high: &bound{0.01, true}}, "0.00001"},
		{hint{low: &bound{100000, false}}, "100000"},
	} {
		if got := anyScale(tt.h, 1e4, 1<<24).Format(0); got != tt.first {
			t.Errorf("%+v: starts at %s, want %s", tt.h, got, tt.first)
		}
	}
}

func TestWordsFitAndDiffer(t *testing.T) {
	for _, length := range []int{1, 2, 5, 10, 16, 1000} {
		d := words(length)
		seen := map[string]bool{}
		for n := range min(d.Size, 2000) {
			s := d.Format(n)
			if len(s) > length || seen[s] {
				t.Fatalf("length %d: %q is too long or repeats", length, s)
			}
			seen[s] = true
		}
	}
}

// COPY has to accept these, which the end-to-end tests check for more types.
func TestDomainFormats(t *testing.T) {
	c := &catalog{today: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), types: map[int64]dataType{
		1:  {name: "int4", kind: "b"},
		2:  {name: "timestamptz", kind: "b"},
		3:  {name: "mood", kind: "e", labels: []string{"happy"}},
		4:  {name: "_mood", kind: "b", category: "A", element: 3},
		5:  {name: "int4range", kind: "r", subtype: 1},
		6:  {name: "price", kind: "d", base: 7, modifier: 5<<16 + 2 + 4},
		7:  {name: "numeric", kind: "b"},
		8:  {name: "uuid", kind: "b"},
		9:  {name: "polygon", kind: "b"},
		10: {name: "money", kind: "c"},
	}}
	for id, want := range map[int64]string{
		1: `^1$`, 2: `^2025-03-01 00:00:00\+00$`, 3: `^happy$`, 4: `^{"happy"}$`, 5: `^\["1","2"\)$`, 6: `^0\.01$`,
		8: `^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`,
	} {
		if got := c.domain(id, -1, hint{}).Format(0); !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("%s: got %s, want %s", c.types[id].name, got, want)
		}
	}
	if d := c.domain(6, -1, hint{}); d.Format(d.Size-1) != "999.99" {
		t.Errorf("the largest price is %s", d.Format(d.Size-1))
	}
	if c.domain(9, -1, hint{}) != nil || c.domain(10, -1, hint{}) != nil {
		t.Error("got values for an unknown type")
	}
}

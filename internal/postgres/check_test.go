package postgres

import (
	"reflect"
	"testing"
)

func TestReadCheck(t *testing.T) {
	at := func(v float64) *bound { return &bound{value: v} }
	beyond := func(v float64) *bound { return &bound{value: v, strict: true} }
	for condition, want := range map[string]map[string]hint{
		`((status = ANY (ARRAY['a'::text, 'it''s, b'::text])))`:                                      {"status": {values: []string{"a", "it's, b"}}},
		`(((status)::text = ANY ((ARRAY['a'::character varying, 'b'::character varying])::text[])))`: {"status": {values: []string{"a", "b"}}},
		`((level = ANY (ARRAY[1, 2, '-3'::integer])))`:                                               {"level": {values: []string{"1", "2", "-3"}}},
		`((kind = 'x'::text))`:            {"kind": {values: []string{"x"}}},
		`(((age >= 0) AND (age <= 150)))`: {"age": {low: at(0), high: at(150)}},
		`((price > (0)::numeric))`:        {"price": {low: beyond(0)}},
		`((t > '-5'::integer))`:           {"t": {low: beyond(-5)}},
		`(((rate >= (0)::numeric) AND (rate <= 0.5) AND ("Kind" = ANY (ARRAY['a AND b'::text]))))`: {"rate": {low: at(0), high: at(0.5)}, "Kind": {values: []string{"a AND b"}}},
		`((VALUE > 0))`:                       {"VALUE": {low: beyond(0)}},
		`(((a > 0) OR (b > 0)))`:              {},
		`((ends_at > starts_at))`:             {},
		`((length(name) > 3))`:                {},
		`(((a + b) > 3))`:                     {},
		`((NOT (a > 3)))`:                     {},
		`((created_at > '2020-01-01'::date))`: {},
		`(((a >= 100) AND (a >= 0) AND (a < 500) AND (a <= 500)))`: {"a": {low: at(100), high: beyond(500)}},
		`((id = 1))`:                              {"id": {values: []string{"1"}}},
		`((price = (3)::numeric))`:                {"price": {values: []string{"3"}}},
		`(((q = ANY (ARRAY[1, 2])) IS NOT TRUE))`: {},
	} {
		got := map[string]hint{}
		readCheck(condition, got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", condition, got, want)
		}
	}
}

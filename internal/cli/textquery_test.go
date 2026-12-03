package cli

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestInterpretQuery(t *testing.T) {
	cases := []struct {
		name       string
		words      []string
		valueParam string
		havePkg    bool
		want       textQuery
	}{
		{
			name:  "resistor shorthand",
			words: []string{"10k", "0402", "1%"},
			want: textQuery{CategorySlug: "resistors", ImpliedBy: "10k", Package: "0402",
				Params: []queryParam{{Slug: "resistance", Raw: "10k"}, {Slug: "tolerance", Raw: "1%"}}},
		},
		{
			name:  "RKM and explicit ohm",
			words: []string{"4k7"},
			want: textQuery{CategorySlug: "resistors", ImpliedBy: "4k7",
				Params: []queryParam{{Slug: "resistance", Raw: "4k7"}}},
		},
		{
			name:  "ohm sign",
			words: []string{"47Ω"},
			want: textQuery{CategorySlug: "resistors", ImpliedBy: "47Ω",
				Params: []queryParam{{Slug: "resistance", Raw: "47Ω"}}},
		},
		{
			name:  "R as decimal point",
			words: []string{"0R22", "1/4W"},
			want: textQuery{CategorySlug: "resistors", ImpliedBy: "0R22",
				Params: []queryParam{{Slug: "resistance", Raw: "0R22"}, {Slug: "power_rating", Raw: "1/4W"}}},
		},
		{
			name:  "capacitor with voltage and dielectric",
			words: []string{"100nF 50V X7R 0603"},
			want: textQuery{CategorySlug: "capacitors", ImpliedBy: "100nF", Package: "0603",
				Params: []queryParam{{Slug: "capacitance", Raw: "100nF"}, {Slug: "voltage_rating", Raw: "50V"},
					{Slug: "dielectric", Raw: "X7R", Enum: true}}},
		},
		{
			name:  "bare small-SI prefix is a capacitance",
			words: []string{"100n"},
			want: textQuery{CategorySlug: "capacitors", ImpliedBy: "100n",
				Params: []queryParam{{Slug: "capacitance", Raw: "100n"}}},
		},
		{
			name:  "inductor",
			words: []string{"10uH", "2A"},
			want: textQuery{CategorySlug: "inductors-coils-chokes", ImpliedBy: "10uH",
				Params: []queryParam{{Slug: "inductance", Raw: "10uH"}, {Slug: "current_rating", Raw: "2A"}}},
		},
		{
			name:  "frequency implies nothing",
			words: []string{"16MHz"},
			want:  textQuery{Params: []queryParam{{Slug: "frequency", Raw: "16MHz"}}},
		},
		{
			name:  "MPNs and words stay text",
			words: []string{"STM32F103", "LM358", "op-amp"},
			want:  textQuery{Text: []string{"STM32F103", "LM358", "op-amp"}},
		},
		{
			name:  "package family",
			words: []string{"LM358", "SOIC-8"},
			want:  textQuery{Package: "SOIC-8", Text: []string{"LM358"}},
		},
		{
			name:  "a bare number without -c is text",
			words: []string{"100"},
			want:  textQuery{Text: []string{"100"}},
		},
		{
			name:       "with -c a bare magnitude is the category's value",
			words:      []string{"600", "0603"},
			valueParam: "impedance",
			want:       textQuery{Package: "0603", Params: []queryParam{{Slug: "impedance", Raw: "600"}}},
		},
		{
			name:       "with -c a unitless shorthand is the category's value",
			words:      []string{"1k"},
			valueParam: "impedance",
			want:       textQuery{Params: []queryParam{{Slug: "impedance", Raw: "1k"}}},
		},
		{
			name:       "with -c an explicit unit keeps its parameter but implies nothing",
			words:      []string{"10uF"},
			valueParam: "capacitance",
			want:       textQuery{Params: []queryParam{{Slug: "capacitance", Raw: "10uF"}}},
		},
		{
			name:    "an explicit --package leaves size codes as text",
			words:   []string{"0402"},
			havePkg: true,
			want:    textQuery{Text: []string{"0402"}},
		},
		{
			name:  "second size code is text",
			words: []string{"0402", "0603"},
			want:  textQuery{Package: "0402", Text: []string{"0603"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := interpretQuery(c.words, c.valueParam, c.havePkg)
			if err != nil {
				t.Fatalf("interpretQuery: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestInterpretQueryConflicts(t *testing.T) {
	for _, words := range [][]string{
		{"10k", "100nF"}, // resistor vs capacitor
		{"10k", "4k7"},   // two resistances
	} {
		_, err := interpretQuery(words, "", false)
		ee, ok := err.(*ExitError)
		if !ok || ee.Code != ExitUsage {
			t.Errorf("%v: want a usage error, got %v", words, err)
		}
	}
}

// The interpretation must reach the API as filters, with only the leftover
// words sent as text.
func TestSearchSendsInterpretedQuery(t *testing.T) {
	srv := newStubServer(t)
	setupApp(t, srv)
	searchFlags.inStock = true

	if err := runSearch(context.Background(), "10k 0402 thin film"); err != nil {
		t.Fatalf("runSearch: %v", err)
	}
	q := srv.lastQuery
	for key, want := range map[string]string{
		"category_id":  "2",
		"package":      "0402",
		"param_7_min":  "9900",
		"param_7_max":  "10100",
		"q":            "thin film",
		"stock_status": "in_stock",
	} {
		if got := q.Get(key); got != want {
			t.Errorf("query %s = %q, want %q", key, got, want)
		}
	}

	// --literal sends the words untouched.
	searchFlags = searchOptions{tolerance: defaultParamTolerancePct, limit: 50, literal: true}
	if err := runSearch(context.Background(), "10k 0402"); err != nil {
		t.Fatalf("runSearch --literal: %v", err)
	}
	q = srv.lastQuery
	if q.Get("q") != "10k 0402" || q.Get("package") != "" || q.Get("category_id") != "" {
		t.Errorf("--literal query = %v, want only q=10k 0402", q)
	}
}

func TestTextQueryDescribe(t *testing.T) {
	tq, err := interpretQuery([]string{"10k", "0402", "thin", "film"}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	d := tq.describe()
	for _, want := range []string{"category resistors (from 10k)", "resistance=10k", "package 0402", `text "thin film"`} {
		if !strings.Contains(d, want) {
			t.Errorf("describe() = %q, missing %q", d, want)
		}
	}
}

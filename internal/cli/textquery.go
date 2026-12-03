package cli

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Yamakaja/partrack/internal/genspec"
)

// Value-aware free text. `pt parts 10k 0402 1%` means "10 kΩ resistors in
// 0402 at 1%", not "parts whose text contains 10k, 0402 and 1%" — a substring
// match on those words finds almost nothing, because values are stored as
// parameters, not as text. So each word is read before it is searched for:
//
//	10k 4k7 0R22 100R 47Ω   → resistance (and the Resistors category)
//	100n 10uF 22pF          → capacitance (Capacitors)
//	10uH 4.7mH              → inductance (Inductors)
//	X7R C0G                 → dielectric (Capacitors)
//	1% 25V 2A 1/4W 16MHz    → tolerance, voltage, current, power, frequency
//	0402 0805 SOT-23        → package
//
// A unit implies the category; with -c the category is given, and a bare
// magnitude ("100") reads as that category's own value parameter. Every other
// word stays text and is matched word by word. The interpretation is always
// echoed, so a misread is visible rather than an empty result.

// queryParam is one word read as a parameter constraint.
type queryParam struct {
	Slug string `json:"slug"` // parameter slug
	Raw  string `json:"raw"`  // the word as typed, which parseParamSpec reads with the SI grammar
	Enum bool   `json:"enum"` // matched by value (dielectric) rather than by a numeric band
}

// textQuery is what a free-text query turned into.
type textQuery struct {
	CategorySlug string // implied by a unit; "" when none was
	ImpliedBy    string // the word that implied it
	Params       []queryParam
	Package      string
	Text         []string // words left as text
}

const numRe = `\d+(?:\.\d+)?`

// Ohm and micro each have two code points in the wild (U+03A9/U+2126,
// U+00B5/U+03BC); both are accepted.
const (
	ohm   = `(?:\x{03A9}|\x{2126}|(?i:ohms?))`
	micro = `\x{00B5}\x{03BC}`
)

var (
	// Unitless magnitudes: RKM (4k7, 0R22, 1M5), a bare k/M multiplier (10k,
	// 2.2M) or R as the decimal point (100R) read as resistance; a bare small-SI
	// prefix (100n, 10u, 22p) as capacitance. With -c they read as that
	// category's value parameter instead.
	unitlessResistanceRe  = regexp.MustCompile(`^(?:\d+[RrKkM]\d+|` + numRe + `[kKM]|` + numRe + `[Rr])$`)
	unitlessCapacitanceRe = regexp.MustCompile(`^` + numRe + `[pnu` + micro + `]$`)
	// Explicit units always mean their own parameter.
	resistanceRe  = regexp.MustCompile(`^` + numRe + `\s*[kKmM]?` + ohm + `$`)
	capacitanceRe = regexp.MustCompile(`^` + numRe + `\s*[pnu` + micro + `m]?[Ff]$`)
	inductanceRe  = regexp.MustCompile(`^` + numRe + `\s*[pnu` + micro + `m]?H$`)
	toleranceRe   = regexp.MustCompile(`^\x{00B1}?` + numRe + `%$`)
	voltageRe     = regexp.MustCompile(`^` + numRe + `\s*[km` + micro + `u]?V$`)
	currentRe     = regexp.MustCompile(`^` + numRe + `\s*[m` + micro + `u]?A$`)
	powerRe       = regexp.MustCompile(`^(?:\d+/\d+|` + numRe + `)\s*[m` + micro + `u]?W$`)
	frequencyRe   = regexp.MustCompile(`^` + numRe + `\s*[kMG]?Hz$`)
	bareNumberRe  = regexp.MustCompile(`^` + numRe + `$`)
	// Package families worth recognising on their own; anything else that
	// happens to be a package name is still found as text.
	packageFamilyRe = regexp.MustCompile(`(?i)^(?:SOT|SOD|SOIC|SO|SSOP|TSSOP|MSOP|QFN|DFN|VQFN|TQFP|LQFP|QFP|BGA|TO)-?\d+[A-Z0-9-]*$|^(?:DPAK|D2PAK|SMA|SMB|SMC|MELF|MINIMELF)$`)
)

var imperialChipSizes = map[string]bool{
	"01005": true, "0201": true, "0402": true, "0603": true, "0805": true,
	"1008": true, "1206": true, "1210": true, "1806": true, "1812": true,
	"2010": true, "2512": true, "2920": true,
}

var queryDielectrics = map[string]bool{
	"C0G": true, "NP0": true, "X7R": true, "X5R": true, "X8R": true,
	"X6S": true, "X7S": true, "X7T": true, "Y5V": true, "Z5U": true,
}

// Category slugs a unit implies. They match genspec's class profiles, which
// are what the BOM importer files the same values under.
var (
	slugResistors  = profileSlug("R", "resistors")
	slugCapacitors = profileSlug("C", "capacitors")
	slugInductors  = profileSlug("L", "inductors-coils-chokes")
)

func profileSlug(class, fallback string) string {
	if p, ok := genspec.ProfileForClass(class); ok && p.CategorySlug != "" {
		return p.CategorySlug
	}
	return fallback
}

// interpretQuery reads the words of a free-text query. givenValueParam is the
// value parameter of a category given with -c ("" when none was, or when it has
// none); a bare number is read as it. havePackage suppresses package detection
// when --package was given explicitly.
func interpretQuery(words []string, givenValueParam string, havePackage bool) (textQuery, error) {
	var tq textQuery
	imply := func(slug, word string) error {
		switch {
		case tq.CategorySlug == "":
			tq.CategorySlug, tq.ImpliedBy = slug, word
		case tq.CategorySlug != slug:
			return exitErrf(ExitUsage,
				"%q implies %s but %q implies %s — search one at a time, or pass -c and --literal",
				tq.ImpliedBy, tq.CategorySlug, word, slug)
		}
		return nil
	}
	seen := map[string]bool{}
	add := func(p queryParam) error {
		if seen[p.Slug] {
			return exitErrf(ExitUsage, "two values for %s in one query (%q) — use --param %s=LOW..HIGH for a range",
				p.Slug, p.Raw, p.Slug)
		}
		seen[p.Slug] = true
		tq.Params = append(tq.Params, p)
		return nil
	}

	// magnitude records a unit-bearing value. Without -c its unit picks the
	// category; with one, the user already chose and the unit only names the
	// parameter.
	magnitude := func(categorySlug, slug, tok string) error {
		if givenValueParam == "" {
			if err := imply(categorySlug, tok); err != nil {
				return err
			}
		}
		return add(queryParam{Slug: slug, Raw: tok})
	}

	for _, w := range words {
		for _, tok := range strings.Fields(w) {
			up := strings.ToUpper(tok)
			var err error
			switch {
			case !havePackage && tq.Package == "" && imperialChipSizes[tok]:
				tq.Package = tok
			case !havePackage && tq.Package == "" && packageFamilyRe.MatchString(tok):
				if pkg := genspec.NormalizePackage(up); pkg != "" {
					tq.Package = pkg
				} else {
					tq.Package = up
				}
			case givenValueParam != "" && (bareNumberRe.MatchString(tok) ||
				unitlessResistanceRe.MatchString(tok) || unitlessCapacitanceRe.MatchString(tok)):
				err = add(queryParam{Slug: givenValueParam, Raw: tok})
			case resistanceRe.MatchString(tok) || unitlessResistanceRe.MatchString(tok):
				err = magnitude(slugResistors, "resistance", tok)
			case capacitanceRe.MatchString(tok) || unitlessCapacitanceRe.MatchString(tok):
				err = magnitude(slugCapacitors, "capacitance", tok)
			case inductanceRe.MatchString(tok):
				err = magnitude(slugInductors, "inductance", tok)
			case queryDielectrics[up]:
				if givenValueParam == "" {
					err = imply(slugCapacitors, tok)
				}
				if err == nil {
					err = add(queryParam{Slug: "dielectric", Raw: up, Enum: true})
				}
			case toleranceRe.MatchString(tok):
				err = add(queryParam{Slug: "tolerance", Raw: strings.TrimPrefix(tok, "\u00b1")})
			case voltageRe.MatchString(tok):
				err = add(queryParam{Slug: "voltage_rating", Raw: tok})
			case currentRe.MatchString(tok):
				err = add(queryParam{Slug: "current_rating", Raw: tok})
			case powerRe.MatchString(tok):
				err = add(queryParam{Slug: "power_rating", Raw: tok})
			case frequencyRe.MatchString(tok):
				err = add(queryParam{Slug: "frequency", Raw: tok})
			default:
				tq.Text = append(tq.Text, tok)
			}
			if err != nil {
				return textQuery{}, err
			}
		}
	}
	return tq, nil
}

// describe renders the interpretation for stderr, one clause per decision.
func (tq textQuery) describe() string {
	var parts []string
	if tq.CategorySlug != "" {
		parts = append(parts, fmt.Sprintf("category %s (from %s)", tq.CategorySlug, tq.ImpliedBy))
	}
	for _, p := range tq.Params {
		parts = append(parts, fmt.Sprintf("%s=%s", p.Slug, p.Raw))
	}
	if tq.Package != "" {
		parts = append(parts, "package "+tq.Package)
	}
	if len(tq.Text) > 0 {
		parts = append(parts, fmt.Sprintf("text %q", strings.Join(tq.Text, " ")))
	}
	return strings.Join(parts, ", ")
}

// interpreted reports whether any word was read as more than text.
func (tq textQuery) interpreted() bool {
	return tq.CategorySlug != "" || len(tq.Params) > 0 || tq.Package != ""
}

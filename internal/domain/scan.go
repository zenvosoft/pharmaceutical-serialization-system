package domain

import (
	"regexp"
	"strings"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
)

// Scan is the content of a code read by a scanner or typed by hand.
type Scan struct {
	GTIN   string
	Serial string
	Lot    string
	Expiry string // YYMMDD
	SSCC   string
}

var (
	bracketed = regexp.MustCompile(`\((\d{2,4})\)([^(]*)`)
	fixedSize = map[string]int{"00": 18, "01": 14, "11": 6, "17": 6}
)

// ParseScan reads a GS1 element string, with or without the symbology prefix of
// the scanner, in brackets for people, or a bare 18-digit case number. When the
// scanner drops the separator behind the lot, serial and lot stay together in
// Lot and the service takes them apart.
func ParseScan(raw string) (Scan, error) {
	var out Scan
	text := strings.TrimSpace(raw)
	if len(text) > 200 {
		return out, fault.Invalid("", "The code is too long.")
	}
	for _, p := range []string{"]d2", "]C1", "]Q3", "]e0"} {
		text = strings.TrimPrefix(text, p)
	}
	text = strings.TrimLeft(text, string(gs))
	if len(text) == 18 && allDigits.MatchString(text) {
		text = "00" + text
	}
	set := func(ai, value string) error {
		if n, ok := fixedSize[ai]; ok && (len(value) != n || !allDigits.MatchString(value)) {
			return fault.Invalid("", "The field (%s) needs %d digits.", ai, n)
		}
		switch ai {
		case "00":
			out.SSCC = value
		case "01":
			out.GTIN = value
		case "10":
			out.Lot = value
		case "17":
			out.Expiry = value
		case "21":
			out.Serial = value
		case "11", "710", "711", "712", "713", "714", "715", "716":
		default:
			return fault.Invalid("", "The field (%s) is not expected in this code.", ai)
		}
		return nil
	}
	if strings.HasPrefix(text, "(") {
		for _, m := range bracketed.FindAllStringSubmatch(text, -1) {
			if err := set(m[1], strings.Trim(m[2], " "+string(gs))); err != nil {
				return out, err
			}
		}
	} else {
		for text != "" {
			if len(text) < 3 {
				return out, fault.Invalid("", "This is not a complete GS1 code.")
			}
			ai := text[:2]
			if ai == "71" {
				ai = text[:3]
			}
			text = text[len(ai):]
			end := strings.IndexByte(text, gs)
			if n, ok := fixedSize[ai]; ok {
				end = min(n, len(text))
			} else if end < 0 {
				end = len(text)
			}
			if err := set(ai, text[:end]); err != nil {
				return out, err
			}
			text = strings.TrimPrefix(text[end:], string(gs))
		}
	}
	switch {
	case out.SSCC != "":
		if !validNumber(out.SSCC, 18) {
			return out, fault.Invalid("", "The check digit of case number %s is wrong.", out.SSCC)
		}
	case out.GTIN == "":
		return out, fault.Invalid("", "This code has no product number (01) and no case number (00).")
	case !validNumber(out.GTIN, 14):
		return out, fault.Invalid("", "The check digit of product number %s is wrong.", out.GTIN)
	}
	return out, nil
}

// ElementString is the content of the code on a pack: product, expiry, lot,
// serial number and the national number where there is one.
func ElementString(p Product, b Batch, serial string) string {
	s := "01" + p.GTIN + "17" + gs1Date(b.Expiry) + "10" + b.Lot + string(gs) + "21" + serial
	if p.NationalAI != "" {
		s += string(gs) + p.NationalAI + p.National
	}
	return s
}

// ReadableString is the same content with brackets.
func ReadableString(p Product, b Batch, serial string) string {
	s := "(01)" + p.GTIN + "(17)" + gs1Date(b.Expiry) + "(10)" + b.Lot + "(21)" + serial
	if p.NationalAI != "" {
		s += "(" + p.NationalAI + ")" + p.National
	}
	return s
}

func gs1Date(t time.Time) string { return t.Local().Format("060102") }

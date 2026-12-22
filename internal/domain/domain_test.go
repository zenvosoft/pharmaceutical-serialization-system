package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/audit"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/store"
)

var (
	clerk = Actor{Name: "clerk"}
	boss  = Actor{Name: "boss", Boss: true}
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil {
		t.Errorf("accepted, want a refusal with %q", part)
	} else if !strings.Contains(err.Error(), part) {
		t.Errorf("refused with %q, want %q", err, part)
	}
}

// The example of the Data Matrix standard: "123456" in a 10 x 10 symbol.
func TestMatrixWords(t *testing.T) {
	data := ascii("123456")
	if want := []byte{142, 164, 186}; !bytes.Equal(data, want) {
		t.Fatalf("data words %v, want %v", data, want)
	}
	if got, want := correction(data, 5), []byte{114, 25, 5, 88, 102}; !bytes.Equal(got, want) {
		t.Errorf("correction words %v, want %v", got, want)
	}
}

// The placement of the 8 x 8 mapping matrix as printed in the standard.
func TestMatrixPlacement(t *testing.T) {
	want := strings.Fields(`
		21 22 36 37 38 43 44 45
		23 24 25 51 52 46 47 48
		26 27 28 53 54 55 11 12
		15 61 62 56 57 58 13 14
		18 63 64 65 81 82 16 17
		72 66 67 68 83 84 85 71
		74 75 31 32 86 87 88 73
		77 78 33 34 35 41 42 76`)
	for r, line := range layout(8) {
		for c, v := range line {
			if fmt.Sprint(v) != want[r*8+c] {
				t.Errorf("row %d column %d: %d, want %s", r+1, c+1, v, want[r*8+c])
			}
		}
	}
}

// read takes a symbol apart again and checks the error correction, so that a
// mistake in size, region borders or placement shows up.
func read(t *testing.T, m Matrix) []byte {
	t.Helper()
	for _, s := range symbols {
		if s.size != len(m) {
			continue
		}
		block := s.size / s.regions
		words := make([]byte, s.data+s.ecc)
		for r, line := range layout((block - 2) * s.regions) {
			for c, v := range line {
				if v > 1 && m[r/(block-2)*block+r%(block-2)+1][c/(block-2)*block+c%(block-2)+1] {
					words[v/10-1] |= 1 << (8 - v%10)
				}
			}
		}
		if got := correction(words[:s.data], s.ecc); !bytes.Equal(got, words[s.data:]) {
			t.Errorf("size %d: correction words differ", s.size)
		}
		return words[:s.data]
	}
	t.Fatalf("no symbol of size %d", len(m))
	return nil
}

func TestMatrixReadsBack(t *testing.T) {
	for n := 1; n < 170; n += 7 {
		words := bytes.Repeat([]byte{66}, n)
		m, err := encode(words)
		must(t, err)
		if got := read(t, m); !bytes.Equal(got[:n], bytes.Repeat([]byte{66}, n)) {
			t.Errorf("%d words in size %d do not read back", n, len(m))
		}
	}
	// Second and third fill word of a symbol with room for five: 129, then
	// 129 + (149 x 4 mod 253) + 1 = 220 at position 4.
	m, err := encode([]byte{66, 66})
	must(t, err)
	if got := read(t, m); got[2] != 129 {
		t.Errorf("first fill word %d, want 129", got[2])
	}
	m, err = encode([]byte{66, 66, 66, 66, 66, 66})
	must(t, err)
	if got := read(t, m); got[6] != 129 || got[7] != byte((129+149*8%253+1)%254) {
		t.Errorf("fill words %v", got[6:8])
	}
}

func TestCheckDigits(t *testing.T) {
	if got, err := NormalGTIN("4006381333931"); err != nil || got != "04006381333931" {
		t.Errorf("%s %v", got, err)
	}
	if _, err := NormalGTIN("4006381333932"); err == nil {
		t.Error("wrong check digit accepted")
	}
	// Seven digits of prefix leave nine for the running number.
	s, err := SSCC(0, "0614141", 1234567890)
	refused(t, err, "used up")
	if s != "" {
		t.Error("number returned with an error")
	}
	if s, err = SSCC(3, "4012345", 1); err != nil || len(s) != 18 || !validNumber(s, 18) {
		t.Errorf("%s %v", s, err)
	}
}

func TestParseScan(t *testing.T) {
	want := Scan{GTIN: "04006381333931", Expiry: "281231", Lot: "L-21A", Serial: "ABC10X"}
	for _, raw := range []string{
		"]d20104006381333931172812311" + "0L-21A\x1d21ABC10X",
		"0104006381333931" + "21ABC10X\x1d" + "17281231" + "10L-21A",
		"(01)04006381333931(17)281231(10)L-21A(21)ABC10X",
		"0104006381333931" + "17281231" + "10L-21A\x1d21ABC10X\x1d7121234567",
	} {
		got, err := ParseScan(raw)
		if err != nil || got != want {
			t.Errorf("%q: %+v %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "hello", "01", "0104006381333932" + "21A", "(99)abc", "010400638133"} {
		if got, err := ParseScan(raw); err == nil {
			t.Errorf("%q accepted as %+v", raw, got)
		}
	}
}

// site returns a service with a product (3 packs per case, 2 cases per pallet)
// and a batch with n codes that went to the printer.
func site(t *testing.T, n int64) (*Service, []PackRow) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	must(t, err)
	s := New(db, audit.New(db))
	must(t, db.Load())
	t.Cleanup(func() { _ = db.Close() })
	set := DefaultSettings()
	set.GLN, set.Prefix = "4012345000009", "4012345"
	must(t, s.SaveSettings("a", set))
	_, err = s.SaveProduct("a", 0, Product{GTIN: "4006381333931", Name: "Test", PerCase: 3, PerPallet: 2, Active: true})
	must(t, err)
	_, err = s.SaveBatch("a", 0, Batch{ProductID: 1, Lot: "L21", Made: Today(), Expiry: Today().AddDate(2, 0, 0), Planned: n})
	must(t, err)
	_, err = s.IssueCodes("a", 1, n)
	must(t, err)
	must(t, s.SendOrder("a", 1, "P1"))
	packs, err := s.Packs(PackFilter{})
	must(t, err)
	return s, packs
}

func codes(packs []PackRow) []string {
	var out []string
	for _, p := range packs {
		out = append(out, p.Element())
	}
	return out
}

func TestFullLife(t *testing.T) {
	s, packs := site(t, 8)
	all := codes(packs)
	_, n, err := s.Scanned(clerk, EventActivate, all[:7], 1, "")
	must(t, err)
	if n != 7 {
		t.Errorf("%d packs", n)
	}
	refused(t, s.CloseBatch("clerk", 1), "not accounted for: 1")
	_, _, err = s.Scanned(clerk, EventReject, all[7:], 1, "")
	must(t, err)
	// Without the separator the code still finds its pack.
	c, err := s.Verify("x", strings.ReplaceAll(all[0], "\x1d", ""))
	must(t, err)
	if !c.OK || c.Pack.ID != packs[0].ID {
		t.Errorf("code without separator: %+v", c.Message)
	}
	first, err := s.PackCase("clerk", all[:3])
	must(t, err)
	second, err := s.PackCase("clerk", all[3:5])
	must(t, err)
	_, err = s.PackCase("clerk", all[4:6])
	refused(t, err, "Line 1: The pack")
	a, err := s.ContainerByID(first)
	must(t, err)
	b, err := s.ContainerByID(second)
	must(t, err)
	if a.Partial() || !b.Partial() {
		t.Error("partial case not recognised")
	}
	_, err = s.PackPallet("clerk", []string{a.SSCC, a.SSCC})
	refused(t, err, "On a pallet")
	pallet, err := s.PackPallet("clerk", []string{a.SSCC, b.Element()})
	must(t, err)
	p, err := s.ContainerByID(pallet)
	must(t, err)
	if p.Packs != 5 || p.Cases != 2 {
		t.Errorf("pallet holds %d packs in %d cases", p.Packs, p.Cases)
	}

	_, err = s.SavePartner("a", 0, Partner{Name: "W", GLN: "4000001000005", Active: true})
	must(t, err)
	_, err = s.AddShipment("a", Shipment{PartnerID: 1, Reference: "D 1"})
	must(t, err)
	_, err = s.Pick("clerk", 1, p.SSCC)
	refused(t, err, "not released")
	must(t, s.CloseBatch("clerk", 1))
	refused(t, s.ReleaseBatch("clerk", 1), "Another person")
	must(t, s.ReleaseBatch("boss", 1))
	_, err = s.Pick("clerk", 1, a.SSCC)
	refused(t, err, "On a pallet")
	_, err = s.Pick("clerk", 1, p.SSCC)
	must(t, err)
	_, err = s.Pick("clerk", 1, all[5])
	must(t, err)
	must(t, s.BlockBatch("boss", 1, "check"))
	refused(t, s.Ship("clerk", 1), "blocked")
	must(t, s.UnblockBatch("boss", 1, "fine"))
	must(t, s.Ship("clerk", 1))

	batch, err := s.BatchByID(1)
	must(t, err)
	if batch.Counts[PackShipped] != 6 || batch.Counts[PackActive] != 1 || len(batch.Destinations) != 1 || batch.Destinations[0].Packs != 6 {
		t.Errorf("counts %v, destinations %+v", batch.Counts, batch.Destinations)
	}
	v, err := s.PackByID(packs[0].ID)
	must(t, err)
	var kinds []string
	for _, e := range v.Events {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, " "); got != "activate pack pack ship" {
		t.Errorf("history of a packed pack: %s", got)
	}
	_, _, err = s.Scanned(clerk, EventDestroy, all[:1], 0, "damaged")
	refused(t, err, "manager")
	_, _, err = s.Scanned(clerk, EventReturn, all[:1], 0, "wrong delivery")
	must(t, err)
	_, _, err = s.Scanned(boss, EventRestock, all[:1], 0, "cold chain proven")
	must(t, err)
	// A delivery keeps its figures when packs come back.
	sent, err := s.ShipmentByID(1)
	must(t, err)
	if sent.Packs != 6 || sent.Back != 1 || !strings.Contains(sent.History[0].Detail, packs[0].Serial) {
		t.Errorf("shipment after a return: %d packs, %d back, %+v", sent.Packs, sent.Back, sent.History[0])
	}

	doc, err := s.EventFile(1, 0)
	must(t, err)
	raw, err := json.Marshal(doc)
	must(t, err)
	// activate, two cases, pallet, shipment, return, restock. The rejected code
	// never became a pack.
	if len(doc.Body.Events) != 7 || strings.Contains(string(raw), packs[7].Serial) {
		t.Errorf("%d events in %s", len(doc.Body.Events), raw)
	}
}

func TestAlerts(t *testing.T) {
	s, packs := site(t, 2)
	code := packs[0].Element()
	_, _, err := s.Scanned(clerk, EventActivate, []string{code}, 0, "")
	must(t, err)
	_, _, err = s.Scanned(clerk, EventActivate, []string{code}, 0, "")
	refused(t, err, "already scanned")
	c, err := s.Verify("x", strings.Replace(code, packs[0].Serial, "NEVERISSUED2", 1))
	must(t, err)
	if c.OK {
		t.Error("unknown serial number is reported as genuine")
	}
	c, err = s.Verify("x", strings.Replace(code, "10L21", "10L22", 1))
	must(t, err)
	if c.OK {
		t.Error("wrong lot is reported as genuine")
	}
	list, err := s.Alerts(true)
	must(t, err)
	if len(list) != 3 || list[0].Kind != AlertMismatch || list[1].Kind != AlertUnknown || list[2].Kind != AlertTwice {
		t.Errorf("alerts %+v", list)
	}
	if _, err := s.IssueCodes("a", 1, MaxOrder+1); err == nil {
		t.Error("too many codes accepted")
	}
}

func TestSerialsAreUniqueAndReadable(t *testing.T) {
	start := time.Now()
	s, packs := site(t, MaxOrder)
	seen := make(map[string]bool)
	for _, p := range packs {
		if seen[p.Serial] || len(p.Serial) != 12 || strings.Trim(p.Serial, alphabet) != "" {
			t.Fatalf("bad serial number %q", p.Serial)
		}
		seen[p.Serial] = true
	}
	_, _, err := s.Scanned(clerk, EventActivate, codes(packs), 1, "")
	must(t, err)
	t.Logf("%d codes issued and scanned in %s", MaxOrder, time.Since(start).Round(time.Millisecond))
	if got := GuessChance(1<<20, 5); got != 1.0/32 {
		t.Errorf("chance %g, want 1/32", got)
	}
}

// Package domain holds the rules of pack serialization: unique codes for
// medicine packs, their life from the printer to the customer, cases and
// pallets, and the reports that account for every code. It knows nothing about
// HTTP.
package domain

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/store"
)

// Pack states.
const (
	PackIssued    = "issued"    // code exists, pack not seen yet
	PackActive    = "active"    // printed, checked and in stock
	PackRejected  = "rejected"  // thrown out on the line
	PackVoid      = "void"      // code never used
	PackSampled   = "sampled"   // taken for the laboratory or as a retained sample
	PackShipped   = "shipped"   // left the site
	PackReturned  = "returned"  // came back, waiting for a decision
	PackDestroyed = "destroyed" // destroyed after it was active
	PackMissing   = "missing"   // lost or stolen
)

// PackStates lists the states in the order of a pack's life.
var PackStates = []string{PackIssued, PackActive, PackRejected, PackVoid, PackSampled, PackShipped, PackReturned, PackDestroyed, PackMissing}

// StateText is a pack state in words.
func StateText(state string) string {
	switch state {
	case PackIssued:
		return "Not yet used"
	case PackActive:
		return "In stock"
	case PackRejected:
		return "Rejected"
	case PackVoid:
		return "Code void"
	case PackSampled:
		return "Sample"
	case PackShipped:
		return "Shipped"
	case PackReturned:
		return "Returned"
	case PackDestroyed:
		return "Destroyed"
	case PackMissing:
		return "Missing"
	}
	return state
}

func stateKind(state string) string {
	switch state {
	case PackActive, PackShipped:
		return "good"
	case PackIssued:
		return "info"
	case PackReturned:
		return "warn"
	case PackVoid, PackSampled:
		return "muted"
	}
	return "bad"
}

// Batch states.
const (
	BatchOpen     = "open"     // codes are issued and packs are made
	BatchClosed   = "closed"   // every code is accounted for
	BatchReleased = "released" // may be shipped
)

// Container levels.
const (
	LevelCase   = "case"
	LevelPallet = "pallet"
)

// Shipment states.
const (
	ShipmentOpen      = "open"
	ShipmentShipped   = "shipped"
	ShipmentCancelled = "cancelled"
)

// Settings describe the site.
type Settings struct {
	store.Meta
	Site         string `json:"site"`
	GLN          string `json:"gln"`           // location number of the site, used in event files
	Prefix       string `json:"prefix"`        // GS1 company prefix, used for cases and pallets
	Extension    int64  `json:"extension"`     // first digit of the case and pallet numbers
	SerialLength int64  `json:"serial_length"` // characters of new serial numbers
	SecondPerson bool   `json:"second_person"` // release by another person than the one who closed
	ReleaseDays  int64  `json:"release_days"`  // shortest remaining life when a batch is shipped
}

// DefaultSettings is what a new installation starts with.
func DefaultSettings() Settings {
	return Settings{Site: "My Packaging Site", SerialLength: 12, SecondPerson: true}
}

// Product is one pack size of a medicine.
type Product struct {
	store.Meta
	GTIN       string `json:"gtin"` // 14 digits
	Name       string `json:"name"`
	Strength   string `json:"strength"`
	Form       string `json:"form"`
	PackSize   string `json:"pack_size"`
	Market     string `json:"market"`
	NationalAI string `json:"national_ai"` // 710 to 716, "" = no national number in the code
	National   string `json:"national"`
	PerCase    int64  `json:"per_case"`
	PerPallet  int64  `json:"per_pallet"` // cases
	Active     bool   `json:"active"`
}

// Label is name, strength and pack size.
func (p Product) Label() string {
	return strings.Join(strings.Fields(p.Name+" "+p.Strength+" "+p.Form+" "+p.PackSize), " ")
}

// Batch is one packaging batch.
type Batch struct {
	store.Meta
	ProductID  int64     `json:"product_id"`
	Lot        string    `json:"lot"`
	Made       time.Time `json:"made"`
	Expiry     time.Time `json:"expiry"`
	Planned    int64     `json:"planned"` // packs
	Status     string    `json:"status"`
	ClosedBy   string    `json:"closed_by"`
	ReleasedBy string    `json:"released_by"`
	Blocked    string    `json:"blocked"` // reason; empty = not blocked
	Note       string    `json:"note"`
}

// StatusText is the state in words.
func (b Batch) StatusText() string {
	switch {
	case b.Blocked != "":
		return "Blocked"
	case b.Status == BatchOpen:
		return "Packaging"
	case b.Status == BatchClosed:
		return "Closed, to release"
	}
	return "Released"
}

// StatusKind is the badge colour.
func (b Batch) StatusKind() string {
	switch {
	case b.Blocked != "":
		return "bad"
	case b.Status == BatchOpen:
		return "info"
	case b.Status == BatchClosed:
		return "warn"
	}
	return "good"
}

// Expired reports whether the last day of use has passed.
func (b Batch) Expired() bool { return b.Expiry.Before(Today()) }

// Order is a group of codes made at once for the printer.
type Order struct {
	store.Meta
	BatchID int64     `json:"batch_id"`
	Count   int64     `json:"count"`
	By      string    `json:"by"`
	Source  string    `json:"source"`  // who supplied the numbers; empty = random numbers of this site
	SentAt  time.Time `json:"sent_at"` // zero = not given to the printer
	SentTo  string    `json:"sent_to"`
	SentBy  string    `json:"sent_by"`
}

// Sent reports whether the codes may be on packs.
func (o Order) Sent() bool { return !o.SentAt.IsZero() }

// Pack is one unique code and the pack that carries it.
type Pack struct {
	store.Meta
	BatchID    int64  `json:"b"`
	OrderID    int64  `json:"o"`
	Serial     string `json:"s"`
	Status     string `json:"t"`
	ParentID   int64  `json:"p,omitempty"` // case
	ShipmentID int64  `json:"h,omitempty"` // of a loose pack; packs in a case follow the case
}

// StatusText is the state in words.
func (p Pack) StatusText() string { return StateText(p.Status) }

// StatusKind is the badge colour.
func (p Pack) StatusKind() string { return stateKind(p.Status) }

// Container is a case or a pallet with its own number.
type Container struct {
	store.Meta
	SSCC       string    `json:"sscc"`
	Level      string    `json:"level"`
	BatchID    int64     `json:"batch_id"`  // of a case
	ParentID   int64     `json:"parent_id"` // pallet
	ShipmentID int64     `json:"shipment_id"`
	By         string    `json:"by"`
	Unpacked   string    `json:"unpacked"` // reason; empty = in use
	ShippedAt  time.Time `json:"shipped_at"`
}

// StatusText is the state in words.
func (c Container) StatusText() string {
	switch {
	case c.Unpacked != "":
		return "Unpacked"
	case !c.ShippedAt.IsZero():
		return "Shipped"
	case c.ShipmentID != 0:
		return "On a shipment"
	case c.ParentID != 0:
		return "On a pallet"
	}
	return "In stock"
}

// StatusKind is the badge colour.
func (c Container) StatusKind() string {
	switch c.StatusText() {
	case "Unpacked":
		return "muted"
	case "In stock", "Shipped":
		return "good"
	}
	return "info"
}

// Partner receives shipments.
type Partner struct {
	store.Meta
	Name    string `json:"name"`
	GLN     string `json:"gln"`
	Address string `json:"address"`
	Active  bool   `json:"active"`
}

// Shipment is a delivery to a partner.
type Shipment struct {
	store.Meta
	PartnerID int64     `json:"partner_id"`
	Reference string    `json:"reference"`
	Status    string    `json:"status"`
	ShippedAt time.Time `json:"shipped_at"`
	ShippedBy string    `json:"shipped_by"`
	SentUnits int       `json:"sent_units"` // what left, whatever comes back later
	SentPacks int       `json:"sent_packs"`
	Reason    string    `json:"reason"` // of a cancellation
}

// StatusText is the state in words.
func (s Shipment) StatusText() string {
	switch s.Status {
	case ShipmentOpen:
		return "Being picked"
	case ShipmentShipped:
		return "Shipped"
	}
	return "Cancelled"
}

// StatusKind is the badge colour.
func (s Shipment) StatusKind() string {
	switch s.Status {
	case ShipmentOpen:
		return "info"
	case ShipmentShipped:
		return "good"
	}
	return "muted"
}

// Event kinds.
const (
	EventActivate = "activate"
	EventReject   = "reject"
	EventVoid     = "void"
	EventSample   = "sample"
	EventDestroy  = "destroy"
	EventMissing  = "missing"
	EventReturn   = "return"
	EventRestock  = "restock"
	EventPack     = "pack"   // into a case or onto a pallet
	EventUnpack   = "unpack" // out of a case or pallet
	EventShip     = "ship"
)

// EventText is an event kind in words.
func EventText(kind string) string {
	switch kind {
	case EventActivate:
		return "Checked and put in stock"
	case EventReject:
		return "Rejected"
	case EventVoid:
		return "Code made void"
	case EventSample:
		return "Taken as a sample"
	case EventDestroy:
		return "Destroyed"
	case EventMissing:
		return "Reported missing"
	case EventReturn:
		return "Returned"
	case EventRestock:
		return "Put back in stock"
	case EventPack:
		return "Packed"
	case EventUnpack:
		return "Unpacked"
	case EventShip:
		return "Shipped"
	}
	return kind
}

// Event is something that happened to packs, cases or pallets. Events are never
// changed.
type Event struct {
	store.Meta
	Kind        string    `json:"kind"`
	At          time.Time `json:"at"`
	By          string    `json:"by"`
	BatchID     int64     `json:"batch_id"`
	Packs       []int64   `json:"packs"`
	Containers  []int64   `json:"containers"`   // cases that went onto or off a pallet, or shipped units
	ContainerID int64     `json:"container_id"` // the case or pallet they went into or came out of
	ShipmentID  int64     `json:"shipment_id"`
	WasActive   bool      `json:"was_active"` // false for codes that never became a pack
	Note        string    `json:"note"`
}

// Text is the kind in words.
func (e Event) Text() string { return EventText(e.Kind) }

// Alert is a scan that should not happen.
type Alert struct {
	store.Meta
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Data     string    `json:"data"`
	Detail   string    `json:"detail"`
	By       string    `json:"by"`
	ClosedBy string    `json:"closed_by"`
	Finding  string    `json:"finding"`
}

// CheckDigit is the GS1 check digit of a number without it: digits weighted 3,
// 1, 3 from the right, filled up to a multiple of ten.
func CheckDigit(digits string) string {
	sum := 0
	for n := range len(digits) {
		d := int(digits[len(digits)-1-n] - '0')
		if n%2 == 0 {
			d *= 3
		}
		sum += d
	}
	return string(rune('0' + (10-sum%10)%10))
}

var allDigits = regexp.MustCompile(`^\d+$`)

// validNumber reports whether a GS1 number has the length and check digit.
func validNumber(s string, length int) bool {
	return len(s) == length && allDigits.MatchString(s) && CheckDigit(s[:length-1]) == s[length-1:]
}

// NormalGTIN accepts 8, 12, 13 or 14 digits and returns 14.
func NormalGTIN(s string) (string, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if n := len(s); (n != 8 && n != 12 && n != 13 && n != 14) || !allDigits.MatchString(s) {
		return "", fault.Invalid("gtin", "A GTIN has 8, 12, 13 or 14 digits.")
	}
	if want := CheckDigit(s[:len(s)-1]); want != s[len(s)-1:] {
		return "", fault.Invalid("gtin", "The check digit of this GTIN must be %s, not %s. Look for a typing mistake.", want, s[len(s)-1:])
	}
	return strings.Repeat("0", 14-len(s)) + s, nil
}

// SSCC builds the number of a case or pallet from extension digit, company
// prefix, a running number and the check digit.
func SSCC(extension int64, prefix string, running int64) (string, error) {
	width := 16 - len(prefix)
	number := fmt.Sprintf("%0*d", width, running)
	if width < 1 || len(number) > width {
		return "", fault.Invalid("", "The case and pallet numbers of this company prefix are used up.")
	}
	s := fmt.Sprint(extension) + prefix + number
	return s + CheckDigit(s), nil
}

// alphabet has 32 characters that cannot be mistaken for one another, so I, O, 0
// and 1 are missing. With 32 of them a random byte picks each equally often.
const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// GuessChance is the probability that a random serial number of this length hits
// one of the existing codes: codes / 32^length.
func GuessChance(codes int, length int64) float64 {
	return float64(codes) / math.Pow(float64(len(alphabet)), float64(length))
}

// lotPattern allows the characters that are safe in a code and in a file name.
var lotPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9./_-]{0,19}$`)

func upper(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func has(search string, texts ...string) bool {
	return strings.Contains(strings.ToLower(strings.Join(texts, " ")), strings.ToLower(strings.TrimSpace(search)))
}

// Today is the start of the current local day.
func Today() time.Time { return DayOf(time.Now()) }

// DayOf is the start of the local day of t.
func DayOf(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

func day(t time.Time) string { return t.Local().Format("2006-01-02") }

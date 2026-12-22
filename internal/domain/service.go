package domain

import (
	"crypto/rand"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/audit"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/store"
)

// Limits that keep one step and one batch at a size that a small computer
// handles well.
const (
	MaxOrder = 20_000
	MaxBatch = 100_000
	MaxScans = 20_000
)

// Service gives access to all records. Public methods open their own
// transaction.
type Service struct {
	db         *store.DB
	audit      *audit.Log
	settings   *store.Table[Settings, *Settings]
	products   *store.Table[Product, *Product]
	batches    *store.Table[Batch, *Batch]
	orders     *store.Table[Order, *Order]
	packs      *store.Table[Pack, *Pack]
	containers *store.Table[Container, *Container]
	partners   *store.Table[Partner, *Partner]
	shipments  *store.Table[Shipment, *Shipment]
	events     *store.Table[Event, *Event]
	alerts     *store.Table[Alert, *Alert]

	mu    sync.Mutex
	index map[string]int64 // pack by product and serial number, built at first use
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, audit: log,
		settings:   store.NewTable[Settings](db, "settings"),
		products:   store.NewTable[Product](db, "products"),
		batches:    store.NewTable[Batch](db, "batches"),
		orders:     store.NewTable[Order](db, "orders"),
		packs:      store.NewTable[Pack](db, "packs"),
		containers: store.NewTable[Container](db, "containers"),
		partners:   store.NewTable[Partner](db, "partners"),
		shipments:  store.NewTable[Shipment](db, "shipments"),
		events:     store.NewTable[Event](db, "events"),
		alerts:     store.NewTable[Alert](db, "alerts"),
	}
}

func key(productID int64, serial string) string { return fmt.Sprintf("%d/%s", productID, serial) }

// serials returns the index and builds it at first use. s.mu must be held.
func (s *Service) serials(tx *store.Tx) map[string]int64 {
	if s.index == nil {
		product := make(map[int64]int64)
		for _, b := range s.batches.List(tx, nil) {
			product[b.ID] = b.ProductID
		}
		s.index = make(map[string]int64)
		s.packs.Count(tx, func(p Pack) bool {
			s.index[key(product[p.BatchID], p.Serial)] = p.ID
			return false
		})
	}
	return s.index
}

func (s *Service) find(tx *store.Tx, productID int64, serial string) (Pack, bool) {
	s.mu.Lock()
	id, ok := s.serials(tx)[key(productID, serial)]
	s.mu.Unlock()
	if !ok {
		return Pack{}, false
	}
	p, err := s.packs.Get(tx, id)
	return p, err == nil
}

func (s *Service) config(tx *store.Tx) Settings {
	if x, ok := s.settings.First(tx, nil); ok {
		return x
	}
	return DefaultSettings()
}

// Settings returns the current settings.
func (s *Service) Settings() (Settings, error) {
	var x Settings
	err := s.db.View(func(tx *store.Tx) error {
		x = s.config(tx)
		return nil
	})
	return x, err
}

// SaveSettings replaces the settings.
func (s *Service) SaveSettings(actor string, in Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		if in.GLN != "" && !validNumber(in.GLN, 13) {
			return fault.Invalid("gln", "A location number has 13 digits with a valid check digit.")
		}
		if in.Prefix != "" && (len(in.Prefix) < 4 || len(in.Prefix) > 12 || !allDigits.MatchString(in.Prefix)) {
			return fault.Invalid("prefix", "A company prefix has 4 to 12 digits.")
		}
		in.Meta = s.config(tx).Meta
		var err error
		if in.ID == 0 {
			err = s.settings.Insert(tx, &in)
		} else {
			err = s.settings.Update(tx, &in)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "settings", in.ID, fmt.Sprintf("location %s, prefix %s, extension %d, serial length %d, second person %t, remaining life %d days",
			in.GLN, in.Prefix, in.Extension, in.SerialLength, in.SecondPerson, in.ReleaseDays))
	})
}

// Products lists products by name.
func (s *Service) Products(search string, activeOnly bool) ([]Product, error) {
	var out []Product
	err := s.db.View(func(tx *store.Tx) error {
		out = s.products.List(tx, func(p Product) bool {
			return (p.Active || !activeOnly) && has(search, p.GTIN, p.Label(), p.Market, p.National)
		})
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Label() < out[b].Label() })
	return out, err
}

// ProductByID returns one product.
func (s *Service) ProductByID(id int64) (Product, error) { return get(s.db, s.products, id) }

// SaveProduct adds a product (id 0) or changes one. What is printed in the code
// cannot change once the product has a batch.
func (s *Service) SaveProduct(actor string, id int64, in Product) (int64, error) {
	return save(s, actor, "product", s.products, id, func(tx *store.Tx, x *Product) (string, error) {
		var err error
		if in.GTIN, err = NormalGTIN(in.GTIN); err != nil {
			return "", err
		}
		in.National = upper(in.National)
		if (in.NationalAI == "") != (in.National == "") {
			return "", fault.Invalid("national", "Enter both the kind of national number and the number, or neither.")
		}
		if in.National != "" && !lotPattern.MatchString(in.National) {
			return "", fault.Invalid("national", "Use letters, digits and . / _ - only, at most 20.")
		}
		if o, dup := s.products.First(tx, func(o Product) bool { return o.GTIN == in.GTIN && o.ID != id }); dup {
			return "", fault.Invalid("gtin", "This GTIN already belongs to %s.", o.Label())
		}
		if id != 0 && (in.GTIN != x.GTIN || in.National != x.National || in.NationalAI != x.NationalAI) {
			if s.batches.Count(tx, func(b Batch) bool { return b.ProductID == id }) > 0 {
				return "", fault.Invalid("gtin", "This product already has batches, so its numbers cannot change. Add a new product instead.")
			}
		}
		in.Meta = x.Meta
		*x = in
		return fmt.Sprintf("%s %s, %s, %d per case, %d cases per pallet, in use %t", x.GTIN, x.Label(), x.Market, x.PerCase, x.PerPallet, x.Active), nil
	})
}

// Partners lists partners by name.
func (s *Service) Partners(activeOnly bool) ([]Partner, error) {
	var out []Partner
	err := s.db.View(func(tx *store.Tx) error {
		out = s.partners.List(tx, func(p Partner) bool { return p.Active || !activeOnly })
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, err
}

// PartnerByID returns one partner.
func (s *Service) PartnerByID(id int64) (Partner, error) { return get(s.db, s.partners, id) }

// SavePartner adds a partner (id 0) or changes one.
func (s *Service) SavePartner(actor string, id int64, in Partner) (int64, error) {
	return save(s, actor, "partner", s.partners, id, func(tx *store.Tx, x *Partner) (string, error) {
		if in.GLN != "" && !validNumber(in.GLN, 13) {
			return "", fault.Invalid("gln", "A location number has 13 digits with a valid check digit.")
		}
		if _, dup := s.partners.First(tx, func(o Partner) bool { return strings.EqualFold(o.Name, in.Name) && o.ID != id }); dup {
			return "", fault.Invalid("name", "There is already a partner with this name.")
		}
		in.Meta = x.Meta
		*x = in
		return fmt.Sprintf("%s, location %s, in use %t", x.Name, x.GLN, x.Active), nil
	})
}

// SaveBatch adds a batch (id 0) or changes one. Lot, product and expiry are in
// the codes, so they are fixed once codes exist.
func (s *Service) SaveBatch(actor string, id int64, in Batch) (int64, error) {
	in.Lot = upper(in.Lot)
	return save(s, actor, "batch", s.batches, id, func(tx *store.Tx, x *Batch) (string, error) {
		p, err := s.products.Get(tx, in.ProductID)
		if err != nil {
			return "", err
		}
		if !p.Active && x.ProductID != p.ID {
			return "", fault.Invalid("product", "%s is not in use.", p.Label())
		}
		if !lotPattern.MatchString(in.Lot) {
			return "", fault.Invalid("lot", "Use letters, digits and . / _ - only, at most 20.")
		}
		if !in.Expiry.After(in.Made) {
			return "", fault.Invalid("expiry", "The expiry date must be after the production date.")
		}
		if id == 0 && in.Expiry.Before(Today()) {
			return "", fault.Invalid("expiry", "This expiry date has passed.")
		}
		if _, dup := s.batches.First(tx, func(b Batch) bool { return b.ProductID == in.ProductID && b.Lot == in.Lot && b.ID != id }); dup {
			return "", fault.Invalid("lot", "%s already has a batch %s.", p.Label(), in.Lot)
		}
		if id != 0 {
			if x.Status != BatchOpen {
				return "", fault.Invalid("", "The batch is closed.")
			}
			fixed := in.ProductID != x.ProductID || in.Lot != x.Lot || !in.Expiry.Equal(x.Expiry)
			if fixed && s.orders.Count(tx, func(o Order) bool { return o.BatchID == id }) > 0 {
				return "", fault.Invalid("", "Codes with this product, lot and expiry date already exist, so these fields cannot change.")
			}
		}
		x.ProductID, x.Lot, x.Made, x.Expiry, x.Planned, x.Note = in.ProductID, in.Lot, in.Made, in.Expiry, in.Planned, in.Note
		if x.Status == "" {
			x.Status = BatchOpen
		}
		return fmt.Sprintf("%s of %s, expiry %s, %d packs planned", x.Lot, p.Label(), day(x.Expiry), x.Planned), nil
	})
}

// Counts says how many packs are in each state.
type Counts map[string]int

// Issued is the number of all codes.
func (c Counts) Issued() int {
	n := 0
	for _, v := range c {
		n += v
	}
	return n
}

// Good is the number of codes that became a pack.
func (c Counts) Good() int { return c.Issued() - c[PackIssued] - c[PackRejected] - c[PackVoid] }

// Open is the number of codes that nobody has accounted for.
func (c Counts) Open() int { return c[PackIssued] }

// Yield is good / (good + rejected) x 100.
func (c Counts) Yield() float64 {
	if n := c.Good() + c[PackRejected]; n > 0 {
		return float64(c.Good()) / float64(n) * 100
	}
	return 0
}

// BatchRow is a batch with its product and counts.
type BatchRow struct {
	Batch
	Product Product
	Counts  Counts
}

func (s *Service) batchRows(tx *store.Tx, keep func(Batch) bool) []BatchRow {
	var out []BatchRow
	at := make(map[int64]int)
	for _, b := range s.batches.List(tx, keep) {
		r := BatchRow{Batch: b, Counts: Counts{}}
		r.Product, _ = s.products.Get(tx, b.ProductID)
		at[b.ID] = len(out)
		out = append(out, r)
	}
	s.packs.Count(tx, func(p Pack) bool {
		if n, ok := at[p.BatchID]; ok {
			out[n].Counts[p.Status]++
		}
		return false
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out
}

// Batches lists batches, newest first. status is a text of StatusText or "".
func (s *Service) Batches(search, status string) ([]BatchRow, error) {
	var out []BatchRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.batchRows(tx, func(b Batch) bool {
			p, _ := s.products.Get(tx, b.ProductID)
			return (status == "" || b.StatusText() == status) && has(search, b.Lot, p.GTIN, p.Label())
		})
		return nil
	})
	return out, err
}

// OrderRow is a code order with the number of codes still unused.
type OrderRow struct {
	Order
	Unused int
}

// Destination is where packs of a batch went.
type Destination struct {
	Shipment Shipment
	Partner  Partner
	Packs    int
}

// BatchView is everything on the page of a batch.
type BatchView struct {
	BatchRow
	Settings     Settings
	Orders       []OrderRow
	Cases        []ContainerRow
	Loose        int // active packs outside a case
	Destinations []Destination
	History      []audit.Entry
}

// BatchByID returns one batch.
func (s *Service) BatchByID(id int64) (BatchView, error) {
	var v BatchView
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.batches.Get(tx, id); err != nil {
			return err
		}
		v.BatchRow = s.batchRows(tx, func(b Batch) bool { return b.ID == id })[0]
		v.Settings = s.config(tx)
		unused, went := make(map[int64]int), make(map[int64]int)
		inCase := make(map[int64]int)
		s.packs.Count(tx, func(p Pack) bool {
			if p.BatchID != id {
				return false
			}
			if p.Status == PackIssued {
				unused[p.OrderID]++
			}
			if p.Status == PackActive && p.ParentID == 0 {
				v.Loose++
			}
			if p.ParentID != 0 {
				inCase[p.ParentID]++
			} else if p.ShipmentID != 0 {
				went[p.ShipmentID]++
			}
			return false
		})
		for _, o := range s.orders.List(tx, func(o Order) bool { return o.BatchID == id }) {
			v.Orders = append(v.Orders, OrderRow{Order: o, Unused: unused[o.ID]})
		}
		v.Cases = s.containerRows(tx, func(c Container) bool { return c.Level == LevelCase && c.BatchID == id })
		for _, c := range v.Cases {
			if shipment := s.shipmentOf(tx, c.Container); shipment != 0 {
				went[shipment] += inCase[c.ID]
			}
		}
		for shipmentID, n := range went {
			d := Destination{Packs: n}
			d.Shipment, _ = s.shipments.Get(tx, shipmentID)
			d.Partner, _ = s.partners.Get(tx, d.Shipment.PartnerID)
			if d.Shipment.Status == ShipmentShipped {
				v.Destinations = append(v.Destinations, d)
			}
		}
		sort.Slice(v.Destinations, func(a, b int) bool { return v.Destinations[a].Shipment.ID < v.Destinations[b].Shipment.ID })
		v.History = s.audit.For(tx, "batch", id)
		return nil
	})
	return v, err
}

// serial draws a random serial number. Each character is one of 32, so the low
// five bits of a random byte pick it without bias.
func serial(length int) string {
	raw := make([]byte, length)
	_, _ = rand.Read(raw) // never fails since Go 1.24
	for n, b := range raw {
		raw[n] = alphabet[b&31]
	}
	return string(raw)
}

// IssueCodes makes unique random codes for a batch. A serial number is never
// used twice for one product, whatever became of the first.
func (s *Service) IssueCodes(actor string, batchID, count int64) (id int64, err error) {
	return s.issue(actor, batchID, count, nil, "")
}

// serialPattern is what a supplied serial number may contain.
var serialPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9./_-]{0,19}$`)

// ReceiveCodes takes serial numbers that somebody else made, such as the owner
// of the licence or an authority that issues its own numbers.
func (s *Service) ReceiveCodes(actor string, batchID int64, list []string, source string) (id int64, err error) {
	seen := make(map[string]bool)
	for n, x := range list {
		if !serialPattern.MatchString(x) {
			return 0, fault.Invalid("codes", "Line %d: %q is not a serial number. Use capital letters, digits and . / _ - only, at most 20.", n+1, x)
		}
		if seen[x] {
			return 0, fault.Invalid("codes", "Line %d: %s is in the list twice.", n+1, x)
		}
		seen[x] = true
	}
	return s.issue(actor, batchID, int64(len(list)), list, source)
}

// issue stores new codes: the supplied ones, or random ones when list is nil.
func (s *Service) issue(actor string, batchID, count int64, list []string, source string) (id int64, err error) {
	var made []string
	err = s.db.Update(func(tx *store.Tx) error {
		b, err := s.openBatch(tx, batchID)
		if err != nil {
			return err
		}
		if b.Expired() {
			return fault.Invalid("", "The expiry date of the batch has passed.")
		}
		if count < 1 || count > MaxOrder {
			return fault.Invalid("", "One order can have 1 to %d codes.", MaxOrder)
		}
		if n := s.packs.Count(tx, func(p Pack) bool { return p.BatchID == batchID }); int64(n)+count > MaxBatch {
			return fault.Invalid("", "The batch has %d codes. More than %d are not supported.", n, MaxBatch)
		}
		length := int(s.config(tx).SerialLength)
		o := Order{BatchID: batchID, Count: count, By: actor, Source: source}
		if err := s.orders.Insert(tx, &o); err != nil {
			return err
		}
		id = o.ID
		s.mu.Lock()
		defer s.mu.Unlock()
		index := s.serials(tx)
		for n := range count {
			p := Pack{BatchID: batchID, OrderID: id, Status: PackIssued}
			if list != nil {
				p.Serial = list[n]
				if index[key(b.ProductID, p.Serial)] != 0 {
					return fault.Invalid("codes", "Line %d: the serial number %s was already used for this product.", n+1, p.Serial)
				}
			} else {
				p.Serial = serial(length)
				for index[key(b.ProductID, p.Serial)] != 0 {
					p.Serial = serial(length)
				}
			}
			if err := s.packs.Insert(tx, &p); err != nil {
				return err
			}
			k := key(b.ProductID, p.Serial)
			index[k] = p.ID
			made = append(made, k)
		}
		if list != nil {
			return s.audit.Add(tx, actor, "codes received", "batch", batchID, fmt.Sprintf("order %d, %d codes from %s", id, count, source))
		}
		return s.audit.Add(tx, actor, "codes issued", "batch", batchID, fmt.Sprintf("order %d, %d codes with %d characters", id, count, length))
	})
	if err != nil { // nothing was stored, so the serial numbers are free again
		s.mu.Lock()
		for _, k := range made {
			delete(s.index, k)
		}
		s.mu.Unlock()
	}
	return id, err
}

func (s *Service) openBatch(tx *store.Tx, id int64) (Batch, error) {
	b, err := s.batches.Get(tx, id)
	if err != nil {
		return b, err
	}
	if b.Status != BatchOpen {
		return b, fault.Invalid("", "Batch %s is closed.", b.Lot)
	}
	if b.Blocked != "" {
		return b, fault.Invalid("", "Batch %s is blocked: %s", b.Lot, b.Blocked)
	}
	return b, nil
}

// OrderView is a code order with its batch.
type OrderView struct {
	Order
	Batch   Batch
	Product Product
	Counts  Counts
	Packs   []Pack
	Chance  float64 // of guessing a code of the product
	Length  int64
}

// OrderByID returns one code order.
func (s *Service) OrderByID(id int64) (OrderView, error) {
	var v OrderView
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Order, err = s.orders.Get(tx, id); err != nil {
			return err
		}
		v.Batch, _ = s.batches.Get(tx, v.BatchID)
		v.Product, _ = s.products.Get(tx, v.Batch.ProductID)
		v.Packs = s.packs.List(tx, func(p Pack) bool { return p.OrderID == id })
		v.Counts = Counts{}
		for _, p := range v.Packs {
			v.Counts[p.Status]++
			v.Length = int64(len(p.Serial))
		}
		same := make(map[int64]bool)
		for _, b := range s.batches.List(tx, func(b Batch) bool { return b.ProductID == v.Product.ID }) {
			same[b.ID] = true
		}
		v.Chance = GuessChance(s.packs.Count(tx, func(p Pack) bool { return same[p.BatchID] }), v.Length)
		return nil
	})
	return v, err
}

// SendOrder gives the codes to a printer. Only then can they be downloaded and
// scanned, so codes that turn up without it are noticed.
func (s *Service) SendOrder(actor string, id int64, printer string) error {
	return s.db.Update(func(tx *store.Tx) error {
		o, err := s.orders.Get(tx, id)
		if err != nil {
			return err
		}
		if _, err := s.openBatch(tx, o.BatchID); err != nil {
			return err
		}
		if o.Sent() {
			return fault.Invalid("", "These codes were already given to %s.", o.SentTo)
		}
		if s.packs.Count(tx, func(p Pack) bool { return p.OrderID == id && p.Status == PackIssued }) == 0 {
			return fault.Invalid("", "This order has no unused codes.")
		}
		o.SentAt, o.SentTo, o.SentBy = time.Now().UTC(), printer, actor
		if err := s.orders.Update(tx, &o); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "codes given to printer", "batch", o.BatchID, fmt.Sprintf("order %d to %s", id, printer))
	})
}

// VoidUnused makes the unused codes of a batch, or of one order, void.
func (s *Service) VoidUnused(actor string, batchID, orderID int64, reason string) (n int, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		if _, err := s.openBatch(tx, batchID); err != nil {
			return err
		}
		packs := s.packs.List(tx, func(p Pack) bool {
			return p.BatchID == batchID && p.Status == PackIssued && (orderID == 0 || p.OrderID == orderID)
		})
		if len(packs) == 0 {
			return fault.Invalid("", "There are no unused codes.")
		}
		n = len(packs)
		return s.move(tx, actor, packs, PackVoid, EventVoid, reason)
	})
	return n, err
}

// move changes the state of packs of one batch and records the event.
func (s *Service) move(tx *store.Tx, actor string, packs []Pack, state, kind, note string) error {
	e := Event{Kind: kind, At: time.Now().UTC(), By: actor, BatchID: packs[0].BatchID, Note: note, WasActive: packs[0].Status != PackIssued}
	for _, p := range packs {
		p.Status = state
		if state == PackReturned {
			from := p.ShipmentID
			if p.ParentID != 0 {
				c, _ := s.containers.Get(tx, p.ParentID)
				from = s.shipmentOf(tx, c)
			}
			if from != 0 {
				if err := s.audit.Add(tx, actor, "returned", "shipment", from, "serial number "+p.Serial+", "+note); err != nil {
					return err
				}
			}
			p.ParentID, p.ShipmentID = 0, 0
		}
		if err := s.packs.Update(tx, &p); err != nil {
			return err
		}
		e.Packs = append(e.Packs, p.ID)
	}
	if err := s.events.Insert(tx, &e); err != nil {
		return err
	}
	detail := fmt.Sprintf("packs: %d", len(packs))
	if len(packs) == 1 {
		detail = "serial number " + packs[0].Serial
	}
	if note != "" {
		detail += ", " + note
	}
	return s.audit.Add(tx, actor, strings.ToLower(EventText(kind)), "batch", e.BatchID, detail)
}

func (s *Service) changeBatch(actor string, id int64, action string, change func(tx *store.Tx, b *Batch) (string, error)) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		detail, err := change(tx, &b)
		if err != nil {
			return err
		}
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "batch", id, detail)
	})
}

// CloseBatch ends packaging. Every code must be accounted for.
func (s *Service) CloseBatch(actor string, id int64) error {
	return s.changeBatch(actor, id, "closed", func(tx *store.Tx, b *Batch) (string, error) {
		if b.Status != BatchOpen {
			return "", fault.Invalid("", "The batch is already closed.")
		}
		c := s.batchRows(tx, func(x Batch) bool { return x.ID == id })[0].Counts
		if c.Issued() == 0 {
			return "", fault.Invalid("", "The batch has no codes.")
		}
		if c.Open() > 0 {
			return "", fault.Invalid("", "Codes not accounted for: %d. Scan them as good or rejected, or make them void.", c.Open())
		}
		b.Status, b.ClosedBy = BatchClosed, actor
		return fmt.Sprintf("%d codes = %d good + %d rejected + %d void", c.Issued(), c.Good(), c[PackRejected], c[PackVoid]), nil
	})
}

// ReopenBatch goes back to packaging before the release.
func (s *Service) ReopenBatch(actor string, id int64, reason string) error {
	return s.changeBatch(actor, id, "opened again", func(_ *store.Tx, b *Batch) (string, error) {
		if b.Status != BatchClosed {
			return "", fault.Invalid("", "Only a closed batch that is not released can be opened again.")
		}
		b.Status, b.ClosedBy = BatchOpen, ""
		return reason, nil
	})
}

// ReleaseBatch allows shipping. With the second-person setting it must be
// another person than the one who closed the batch.
func (s *Service) ReleaseBatch(actor string, id int64) error {
	return s.changeBatch(actor, id, "released", func(tx *store.Tx, b *Batch) (string, error) {
		switch {
		case b.Status != BatchClosed:
			return "", fault.Invalid("", "Only a closed batch can be released.")
		case b.Blocked != "":
			return "", fault.Invalid("", "The batch is blocked: %s", b.Blocked)
		case b.Expired():
			return "", fault.Invalid("", "The batch has expired.")
		case s.config(tx).SecondPerson && b.ClosedBy == actor:
			return "", fault.Invalid("", "You closed this batch. Another person must release it.")
		}
		b.Status, b.ReleasedBy = BatchReleased, actor
		return b.Lot, nil
	})
}

// BlockBatch stops everything with a batch, for example for a recall. An empty
// reason is not allowed; UnblockBatch lifts it.
func (s *Service) BlockBatch(actor string, id int64, reason string) error {
	return s.changeBatch(actor, id, "blocked", func(_ *store.Tx, b *Batch) (string, error) {
		if b.Blocked != "" {
			return "", fault.Invalid("", "The batch is already blocked.")
		}
		b.Blocked = reason
		return reason, nil
	})
}

// UnblockBatch lifts a block.
func (s *Service) UnblockBatch(actor string, id int64, reason string) error {
	return s.changeBatch(actor, id, "block lifted", func(_ *store.Tx, b *Batch) (string, error) {
		if b.Blocked == "" {
			return "", fault.Invalid("", "The batch is not blocked.")
		}
		b.Blocked = ""
		return reason, nil
	})
}

// get reads one record in its own transaction.
func get[T any, P store.Row[T]](db *store.DB, t *store.Table[T, P], id int64) (T, error) {
	var x T
	err := db.View(func(tx *store.Tx) error {
		var err error
		x, err = t.Get(tx, id)
		return err
	})
	return x, err
}

// save inserts (id 0) or updates a record. change checks the rules, fills in
// the record and returns the text for the audit trail.
func save[T any, P store.Row[T]](s *Service, actor, entity string, t *store.Table[T, P], id int64, change func(tx *store.Tx, x *T) (string, error)) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		var x T
		if id != 0 {
			var err error
			if x, err = t.Get(tx, id); err != nil {
				return err
			}
		}
		detail, err := change(tx, &x)
		if err != nil {
			return err
		}
		if id != 0 {
			if err := t.Update(tx, &x); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "changed", entity, id, detail)
		}
		if err := t.Insert(tx, &x); err != nil {
			return err
		}
		id = P(&x).GetMeta().ID
		return s.audit.Add(tx, actor, "added", entity, id, detail)
	})
	return id, err
}

package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/store"
)

// PackRow is a pack with its batch and product.
type PackRow struct {
	Pack
	Batch   Batch
	Product Product
}

// Element is the content of the code on the pack.
func (p PackRow) Element() string { return ElementString(p.Product, p.Batch, p.Serial) }

// Readable is the content with brackets.
func (p PackRow) Readable() string { return ReadableString(p.Product, p.Batch, p.Serial) }

func (s *Service) packRow(tx *store.Tx, p Pack) PackRow {
	r := PackRow{Pack: p}
	r.Batch, _ = s.batches.Get(tx, p.BatchID)
	r.Product, _ = s.products.Get(tx, r.Batch.ProductID)
	return r
}

// warning collects what is suspicious about a scan, to be stored as an alert
// after the refused step was undone.
type warning struct{ kind, data, detail string }

// Alert kinds.
const (
	AlertUnknown  = "Unknown code"
	AlertMismatch = "Lot or expiry does not match"
	AlertTwice    = "Scanned twice"
	AlertInactive = "Code is not active"
	AlertUnsent   = "Code was never printed"
)

func (s *Service) raise(actor string, w *warning) error {
	if w.kind == "" {
		return nil
	}
	return s.db.Update(func(tx *store.Tx) error {
		x := Alert{At: time.Now().UTC(), Kind: w.kind, Data: strings.ReplaceAll(w.data, string(gs), "|"), Detail: w.detail, By: actor}
		if err := s.alerts.Insert(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "alert", "alert", x.ID, x.Kind+": "+x.Data)
	})
}

// resolve finds the pack of a scan and compares lot and expiry with the records.
func (s *Service) resolve(tx *store.Tx, raw string, w *warning) (PackRow, error) {
	var none PackRow
	x, err := ParseScan(raw)
	if err != nil {
		return none, err
	}
	if x.SSCC != "" {
		return none, fault.Invalid("", "%s is a case or pallet number. Scan the code of a pack.", x.SSCC)
	}
	p, ok := s.products.First(tx, func(p Product) bool { return p.GTIN == x.GTIN })
	if !ok {
		*w = warning{AlertUnknown, raw, "Product number " + x.GTIN + " is not on file."}
		return none, fault.Invalid("", "There is no product with the number %s.", x.GTIN)
	}
	if x.Serial == "" { // the scanner dropped the separator behind the lot
		for _, b := range s.batches.List(tx, func(b Batch) bool { return b.ProductID == p.ID }) {
			rest, found := strings.CutPrefix(x.Lot, b.Lot+"21")
			if !found {
				continue
			}
			if p.NationalAI != "" {
				rest = strings.TrimSuffix(rest, p.NationalAI+p.National)
			}
			if _, known := s.find(tx, p.ID, rest); known {
				x.Lot, x.Serial = b.Lot, rest
				break
			}
		}
		if x.Serial == "" {
			return none, fault.Invalid("", "This code has no serial number (21) that can be read. Check that the scanner sends the group separator.")
		}
	}
	pack, ok := s.find(tx, p.ID, x.Serial)
	if !ok {
		*w = warning{AlertUnknown, raw, "Serial number " + x.Serial + " was never issued for " + p.Label() + "."}
		return none, fault.Invalid("", "Serial number %s was never issued for %s.", x.Serial, p.Label())
	}
	r := s.packRow(tx, pack)
	if (x.Lot != "" && x.Lot != r.Batch.Lot) || (x.Expiry != "" && x.Expiry != gs1Date(r.Batch.Expiry)) {
		*w = warning{AlertMismatch, raw, fmt.Sprintf("The records say lot %s, expiry %s.", r.Batch.Lot, day(r.Batch.Expiry))}
		return r, fault.Invalid("", "Lot or expiry of %s does not match the records.", x.Serial)
	}
	return r, nil
}

// step describes what a scan does to a pack.
type step struct {
	from   []string
	to     string
	reason bool // a reason is required
	boss   bool // only a manager
}

var steps = map[string]step{
	EventActivate: {from: []string{PackIssued}, to: PackActive},
	EventReject:   {from: []string{PackIssued, PackActive}, to: PackRejected},
	EventSample:   {from: []string{PackActive}, to: PackSampled, reason: true},
	EventReturn:   {from: []string{PackShipped}, to: PackReturned, reason: true},
	EventDestroy:  {from: []string{PackActive, PackReturned}, to: PackDestroyed, reason: true, boss: true},
	EventMissing:  {from: []string{PackActive, PackShipped, PackReturned}, to: PackMissing, reason: true, boss: true},
	EventRestock:  {from: []string{PackReturned}, to: PackActive, reason: true, boss: true},
}

// Actor is the person who does something.
type Actor struct {
	Name string
	Boss bool // serialization manager or administrator
}

// Scanned applies one step to packs. All codes are taken or none. batchID limits
// the codes to one batch; 0 allows any.
func (s *Service) Scanned(a Actor, kind string, codes []string, batchID int64, reason string) (last PackRow, n int, err error) {
	st, ok := steps[kind]
	if !ok {
		return last, 0, fault.Invalid("", "Choose what to do with the pack.")
	}
	if st.boss && !a.Boss {
		return last, 0, fault.Invalid("", "Only a serialization manager can do this.")
	}
	if st.reason && reason == "" {
		return last, 0, fault.Invalid("", "Give a reason.")
	}
	if len(codes) == 0 || len(codes) > MaxScans {
		return last, 0, fault.Invalid("", "Send 1 to %d codes.", MaxScans)
	}
	var w warning
	err = s.db.Update(func(tx *store.Tx) error {
		groups := make(map[string][]Pack) // by batch and earlier state
		var order []string
		seen := make(map[int64]bool)
		for line, raw := range codes {
			r, err := s.resolve(tx, raw, &w)
			if err == nil {
				err = s.allowed(tx, r, kind, st, batchID, raw, &w)
			}
			if err == nil && seen[r.ID] {
				w = warning{AlertTwice, raw, "The code is twice in one list."}
				err = fault.Invalid("", "The code %s is in the list twice.", r.Serial)
			}
			if err != nil {
				return atLine(err, line, len(codes))
			}
			seen[r.ID] = true
			k := fmt.Sprint(r.BatchID, r.Status)
			if groups[k] == nil {
				order = append(order, k)
			}
			groups[k] = append(groups[k], r.Pack)
			last = r
		}
		for _, k := range order {
			if err := s.move(tx, a.Name, groups[k], st.to, kind, reason); err != nil {
				return err
			}
		}
		last.Status = st.to
		n = len(codes)
		return nil
	})
	if err != nil {
		if e := s.raise(a.Name, &w); e != nil {
			return last, 0, e
		}
		return last, 0, err
	}
	return last, n, nil
}

func atLine(err error, line, count int) error {
	if f, ok := fault.As(err); ok && count > 1 {
		return fault.Invalid("", "Line %d: %s", line+1, f.Message)
	}
	return err
}

func (s *Service) allowed(tx *store.Tx, r PackRow, kind string, st step, batchID int64, raw string, w *warning) error {
	if batchID != 0 && r.BatchID != batchID {
		return fault.Invalid("", "The pack %s belongs to batch %s, not to this one.", r.Serial, r.Batch.Lot)
	}
	ok := false
	for _, from := range st.from {
		ok = ok || r.Status == from
	}
	if !ok {
		switch {
		case kind == EventActivate && r.Status == PackActive:
			*w = warning{AlertTwice, raw, "The pack was already checked before."}
			return fault.Invalid("", "The code %s was already scanned as good. If two packs carry it, take both away.", r.Serial)
		case kind == EventActivate:
			*w = warning{AlertInactive, raw, "State of the code: " + r.StatusText()}
		}
		return fault.Invalid("", "The pack %s is at: %s. This step is not possible.", r.Serial, r.StatusText())
	}
	if r.Status == PackIssued {
		if _, err := s.openBatch(tx, r.BatchID); err != nil {
			return err
		}
		if o, err := s.orders.Get(tx, r.OrderID); err != nil {
			return err
		} else if !o.Sent() {
			*w = warning{AlertUnsent, raw, fmt.Sprintf("Code order %d was not given to a printer.", o.ID)}
			return fault.Invalid("", "The code %s was never given to a printer, so it cannot be on a pack.", r.Serial)
		}
	}
	if kind == EventRestock && (r.Batch.Blocked != "" || r.Batch.Expired()) {
		return fault.Invalid("", "Batch %s is blocked or expired. The pack cannot go back into stock.", r.Batch.Lot)
	}
	if r.Status == PackActive {
		if r.ParentID != 0 {
			c, _ := s.containers.Get(tx, r.ParentID)
			return fault.Invalid("", "The pack %s is in case %s. Take it out of the case first.", r.Serial, c.SSCC)
		}
		if r.ShipmentID != 0 {
			return fault.Invalid("", "The pack %s is on a shipment that is being picked. Take it off first.", r.Serial)
		}
	}
	return nil
}

// Check is the answer to the question whether a pack is genuine.
type Check struct {
	OK      bool
	Message string
	Pack    PackRow // zero ID when the code is not known
}

// Verify looks a code up without changing the pack. Suspicious codes raise an
// alert.
func (s *Service) Verify(actor, raw string) (Check, error) {
	var out Check
	var w warning
	err := s.db.View(func(tx *store.Tx) error {
		r, err := s.resolve(tx, raw, &w)
		out.Pack = r
		if f, ok := fault.As(err); ok {
			out.Message = f.Message
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case r.Batch.Blocked != "":
			out.Message = "Batch " + r.Batch.Lot + " is blocked: " + r.Batch.Blocked
		case r.Status != PackActive && r.Status != PackShipped:
			out.Message = "The code is known but not active: " + r.StatusText() + "."
			w = warning{AlertInactive, raw, "State of the code: " + r.StatusText()}
		case r.Batch.Expired():
			out.Message = "The pack expired on " + day(r.Batch.Expiry) + "."
		default:
			out.OK = true
			out.Message = "The code is active: " + r.StatusText() + "."
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	return out, s.raise(actor, &w)
}

// PackFilter narrows the list of packs.
type PackFilter struct {
	Search  string // serial number, or a whole code
	State   string
	BatchID int64
}

// Packs lists packs, newest first.
func (s *Service) Packs(f PackFilter) ([]PackRow, error) {
	var out []PackRow
	err := s.db.View(func(tx *store.Tx) error {
		search := upper(f.Search)
		if x, err := ParseScan(f.Search); err == nil && x.Serial != "" {
			search = x.Serial
		}
		batches := make(map[int64]PackRow)
		for _, p := range s.packs.List(tx, func(p Pack) bool {
			return (f.State == "" || p.Status == f.State) && (f.BatchID == 0 || p.BatchID == f.BatchID) && strings.Contains(p.Serial, search)
		}) {
			r, ok := batches[p.BatchID]
			if !ok {
				r = s.packRow(tx, p)
				batches[p.BatchID] = r
			}
			r.Pack = p
			out = append(out, r)
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out, err
}

// EventRow is an event with the numbers behind its links.
type EventRow struct {
	Event
	Container Container
	Shipment  Shipment
	Partner   Partner
}

func (s *Service) eventRow(tx *store.Tx, e Event) EventRow {
	r := EventRow{Event: e}
	r.Container, _ = s.containers.Get(tx, e.ContainerID)
	r.Shipment, _ = s.shipments.Get(tx, e.ShipmentID)
	r.Partner, _ = s.partners.Get(tx, r.Shipment.PartnerID)
	return r
}

// PackView is everything on the page of a pack.
type PackView struct {
	PackRow
	Order  Order
	Case   Container
	Pallet Container
	Events []EventRow // oldest first
}

// PackByID returns one pack with its history, including that of its case and
// pallet while the pack was in them.
func (s *Service) PackByID(id int64) (PackView, error) {
	var v PackView
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.packs.Get(tx, id)
		if err != nil {
			return err
		}
		v.PackRow = s.packRow(tx, p)
		v.Order, _ = s.orders.Get(tx, p.OrderID)
		v.Case, _ = s.containers.Get(tx, p.ParentID)
		v.Pallet, _ = s.containers.Get(tx, v.Case.ParentID)
		inside := make(map[int64]bool) // units that hold the pack at that moment
		for _, e := range s.events.List(tx, nil) {
			held := contains(e.Packs, id)
			for _, c := range e.Containers {
				held = held || inside[c]
			}
			if !held {
				continue
			}
			switch e.Kind {
			case EventPack:
				inside[e.ContainerID] = true
			case EventUnpack:
				delete(inside, e.ContainerID)
			case EventReturn:
				clear(inside)
			}
			v.Events = append(v.Events, s.eventRow(tx, e))
		}
		return nil
	})
	return v, err
}

func contains(list []int64, id int64) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}

// Alerts lists alerts, open ones first, then newest first.
func (s *Service) Alerts(openOnly bool) ([]Alert, error) {
	var out []Alert
	err := s.db.View(func(tx *store.Tx) error {
		out = s.alerts.List(tx, func(x Alert) bool { return x.ClosedBy == "" || !openOnly })
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool {
		if (out[a].ClosedBy == "") != (out[b].ClosedBy == "") {
			return out[a].ClosedBy == ""
		}
		return out[a].ID > out[b].ID
	})
	return out, err
}

// CloseAlert records what was found out.
func (s *Service) CloseAlert(actor string, id int64, finding string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.alerts.Get(tx, id)
		if err != nil {
			return err
		}
		if x.ClosedBy != "" {
			return fault.Invalid("", "The alert is already closed.")
		}
		x.ClosedBy, x.Finding = actor, finding
		if err := s.alerts.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "alert closed", "alert", id, finding)
	})
}

// Dashboard is the summary for the first page.
type Dashboard struct {
	Settings Settings
	Batches  []BatchRow // not released, or blocked
	Alerts   []Alert
	Counts   Counts
	Today    int // packs activated today
	Picking  []ShipmentRow
	Expired  []BatchRow // with packs in stock
}

// DashboardData collects the summary.
func (s *Service) DashboardData() (Dashboard, error) {
	d := Dashboard{Counts: Counts{}}
	err := s.db.View(func(tx *store.Tx) error {
		d.Settings = s.config(tx)
		for _, b := range s.batchRows(tx, nil) {
			for k, n := range b.Counts {
				d.Counts[k] += n
			}
			if b.Status != BatchReleased || b.Blocked != "" {
				d.Batches = append(d.Batches, b)
			}
			if b.Expired() && b.Counts[PackActive] > 0 {
				d.Expired = append(d.Expired, b)
			}
		}
		today := Today()
		s.events.Count(tx, func(e Event) bool {
			if e.Kind == EventActivate && !e.At.Before(today) {
				d.Today += len(e.Packs)
			}
			return false
		})
		d.Alerts = s.alerts.List(tx, func(x Alert) bool { return x.ClosedBy == "" })
		d.Picking = s.shipmentRows(tx, func(x Shipment) bool { return x.Status == ShipmentOpen })
		return nil
	})
	return d, err
}

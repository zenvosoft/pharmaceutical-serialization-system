package domain

import (
	"fmt"
	"sort"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/audit"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/store"
)

// ContainerRow is a case or pallet with what is in it.
type ContainerRow struct {
	Container
	Batch   Batch   // of a case
	Product Product // of a case
	Packs   int     // including the packs in cases
	Cases   int     // on a pallet
}

// Element is the content of the code on the label.
func (c ContainerRow) Element() string { return "00" + c.SSCC }

// Partial reports whether a case holds fewer packs than usual.
func (c ContainerRow) Partial() bool {
	return c.Level == LevelCase && c.Unpacked == "" && int64(c.Packs) < c.Product.PerCase
}

func (s *Service) containerRows(tx *store.Tx, keep func(Container) bool) []ContainerRow {
	list := s.containers.List(tx, keep)
	if len(list) == 0 {
		return nil
	}
	pallet := make(map[int64]int64) // case to pallet
	cases := make(map[int64]int)
	s.containers.Count(tx, func(c Container) bool {
		if c.ParentID != 0 {
			pallet[c.ID] = c.ParentID
			cases[c.ParentID]++
		}
		return false
	})
	packs := make(map[int64]int)
	s.packs.Count(tx, func(p Pack) bool {
		if p.ParentID != 0 {
			packs[p.ParentID]++
			if up := pallet[p.ParentID]; up != 0 {
				packs[up]++
			}
		}
		return false
	})
	out := make([]ContainerRow, 0, len(list))
	for _, c := range list {
		r := ContainerRow{Container: c, Packs: packs[c.ID], Cases: cases[c.ID]}
		r.Batch, _ = s.batches.Get(tx, c.BatchID)
		r.Product, _ = s.products.Get(tx, r.Batch.ProductID)
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out
}

// Containers lists cases and pallets, newest first.
func (s *Service) Containers(search, level, status string) ([]ContainerRow, error) {
	var out []ContainerRow
	err := s.db.View(func(tx *store.Tx) error {
		if x, err := ParseScan(search); err == nil && x.SSCC != "" {
			search = x.SSCC
		}
		for _, r := range s.containerRows(tx, func(c Container) bool {
			return (level == "" || c.Level == level) && (status == "" || c.StatusText() == status)
		}) {
			if has(search, r.SSCC, r.Batch.Lot, r.Product.Label()) {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

// ContainerView is everything on the page of a case or pallet.
type ContainerView struct {
	ContainerRow
	Pallet   Container
	Inside   []ContainerRow // cases on a pallet
	Content  []Pack         // packs in a case
	Shipment Shipment
	Partner  Partner
	History  []audit.Entry
}

// ContainerByID returns one case or pallet.
func (s *Service) ContainerByID(id int64) (ContainerView, error) {
	var v ContainerView
	err := s.db.View(func(tx *store.Tx) error {
		c, err := s.containers.Get(tx, id)
		if err != nil {
			return err
		}
		v.ContainerRow = s.containerRows(tx, func(c Container) bool { return c.ID == id })[0]
		v.Pallet, _ = s.containers.Get(tx, c.ParentID)
		v.Inside = s.containerRows(tx, func(c Container) bool { return c.ParentID == id })
		v.Content = s.packs.List(tx, func(p Pack) bool { return p.ParentID == id })
		v.Shipment, _ = s.shipments.Get(tx, s.shipmentOf(tx, c))
		v.Partner, _ = s.partners.Get(tx, v.Shipment.PartnerID)
		v.History = s.audit.For(tx, "container", id)
		return nil
	})
	return v, err
}

// shipmentOf is the shipment of the unit or of the pallet it is on.
func (s *Service) shipmentOf(tx *store.Tx, c Container) int64 {
	if c.ParentID != 0 {
		c, _ = s.containers.Get(tx, c.ParentID)
	}
	return c.ShipmentID
}

func (s *Service) newContainer(tx *store.Tx, actor, level string, batchID int64) (Container, error) {
	c := Container{Level: level, BatchID: batchID, By: actor}
	set := s.config(tx)
	if set.Prefix == "" {
		return c, fault.Invalid("", "Enter the GS1 company prefix under Settings first. The case and pallet numbers are made from it.")
	}
	if err := s.containers.Insert(tx, &c); err != nil {
		return c, err
	}
	var err error
	if c.SSCC, err = SSCC(set.Extension, set.Prefix, c.ID); err != nil {
		return c, err
	}
	return c, s.containers.Update(tx, &c)
}

func (s *Service) packed(tx *store.Tx, actor string, c Container, e Event, detail string) error {
	e.Kind, e.At, e.By, e.BatchID, e.ContainerID = EventPack, time.Now().UTC(), actor, c.BatchID, c.ID
	if err := s.events.Insert(tx, &e); err != nil {
		return err
	}
	return s.audit.Add(tx, actor, "packed", "container", c.ID, detail)
}

// PackCase puts scanned packs of one batch into a new case.
func (s *Service) PackCase(actor string, codes []string) (id int64, err error) {
	var w warning
	err = s.db.Update(func(tx *store.Tx) error {
		if len(codes) == 0 {
			return fault.Invalid("codes", "Scan at least one pack.")
		}
		var packs []Pack
		var first PackRow
		seen := make(map[int64]bool)
		for line, raw := range codes {
			r, err := s.resolve(tx, raw, &w)
			switch {
			case err != nil:
			case seen[r.ID]:
				err = fault.Invalid("", "The pack %s is in the list twice.", r.Serial)
			case r.Status != PackActive:
				err = fault.Invalid("", "The pack %s is at: %s. Only packs in stock can be packed.", r.Serial, r.StatusText())
			case r.ParentID != 0:
				err = fault.Invalid("", "The pack %s is already in a case.", r.Serial)
			case r.ShipmentID != 0:
				err = fault.Invalid("", "The pack %s is on a shipment.", r.Serial)
			case line > 0 && r.BatchID != first.BatchID:
				err = fault.Invalid("", "The pack %s is of batch %s. A case holds one batch, here %s.", r.Serial, r.Batch.Lot, first.Batch.Lot)
			case r.Batch.Blocked != "":
				err = fault.Invalid("", "Batch %s is blocked.", r.Batch.Lot)
			}
			if f, ok := fault.As(atLine(err, line, len(codes))); ok {
				return fault.Invalid("codes", "%s", f.Message)
			}
			if err != nil {
				return err
			}
			if line == 0 {
				first = r
			}
			seen[r.ID] = true
			packs = append(packs, r.Pack)
		}
		if int64(len(packs)) > first.Product.PerCase {
			return fault.Invalid("codes", "A case of %s holds %d packs, not %d.", first.Product.Label(), first.Product.PerCase, len(packs))
		}
		c, err := s.newContainer(tx, actor, LevelCase, first.BatchID)
		if err != nil {
			return err
		}
		id = c.ID
		var e Event
		for _, p := range packs {
			p.ParentID = id
			if err := s.packs.Update(tx, &p); err != nil {
				return err
			}
			e.Packs = append(e.Packs, p.ID)
		}
		return s.packed(tx, actor, c, e, fmt.Sprintf("case %s, batch %s, packs: %d", c.SSCC, first.Batch.Lot, len(packs)))
	})
	if err != nil {
		if e := s.raise(actor, &w); e != nil {
			return 0, e
		}
	}
	return id, err
}

func (s *Service) unit(tx *store.Tx, raw string) (Container, error) {
	x, err := ParseScan(raw)
	if err != nil {
		return Container{}, err
	}
	if x.SSCC == "" {
		return Container{}, fault.Invalid("", "This is the code of a pack. Scan the number of a case.")
	}
	c, ok := s.containers.First(tx, func(c Container) bool { return c.SSCC == x.SSCC })
	if !ok {
		return c, fault.Invalid("", "There is no case or pallet %s.", x.SSCC)
	}
	return c, nil
}

// PackPallet puts scanned cases onto a new pallet. A pallet can hold cases of
// several batches.
func (s *Service) PackPallet(actor string, codes []string) (id int64, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		if len(codes) == 0 {
			return fault.Invalid("codes", "Scan at least one case.")
		}
		p, err := s.newContainer(tx, actor, LevelPallet, 0)
		if err != nil {
			return err
		}
		id = p.ID
		var e Event
		for line, raw := range codes {
			c, err := s.unit(tx, raw)
			switch {
			case err != nil:
			case c.Level != LevelCase:
				err = fault.Invalid("", "%s is a pallet. Scan cases.", c.SSCC)
			case c.StatusText() != "In stock":
				err = fault.Invalid("", "Case %s is not free: %s.", c.SSCC, c.StatusText())
			default:
				if b, _ := s.batches.Get(tx, c.BatchID); b.Blocked != "" {
					err = fault.Invalid("", "Batch %s of case %s is blocked.", b.Lot, c.SSCC)
				} else if pr, _ := s.products.Get(tx, b.ProductID); int64(len(codes)) > pr.PerPallet {
					err = fault.Invalid("", "A pallet of %s holds %d cases, not %d.", pr.Label(), pr.PerPallet, len(codes))
				}
			}
			if f, ok := fault.As(atLine(err, line, len(codes))); ok {
				return fault.Invalid("codes", "%s", f.Message)
			}
			if err != nil {
				return err
			}
			c.ParentID = id // a second scan of the case is now "On a pallet"
			if err := s.containers.Update(tx, &c); err != nil {
				return err
			}
			e.Containers = append(e.Containers, c.ID)
		}
		return s.packed(tx, actor, p, e, fmt.Sprintf("pallet %s, cases: %d", p.SSCC, len(codes)))
	})
	return id, err
}

// free loads a unit that may be changed: not shipped, not unpacked, not on a
// shipment, and not on a pallet.
func (s *Service) free(tx *store.Tx, id int64) (Container, error) {
	c, err := s.containers.Get(tx, id)
	if err != nil {
		return c, err
	}
	if c.StatusText() != "In stock" {
		return c, fault.Invalid("", "%s cannot be changed: %s.", c.SSCC, c.StatusText())
	}
	return c, nil
}

// Unpack takes everything out of a case or pallet. Its number is not used again.
func (s *Service) Unpack(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.free(tx, id)
		if err != nil {
			return err
		}
		e := Event{Kind: EventUnpack, At: time.Now().UTC(), By: actor, BatchID: c.BatchID, ContainerID: id, Note: reason}
		for _, p := range s.packs.List(tx, func(p Pack) bool { return p.ParentID == id }) {
			p.ParentID = 0
			if err := s.packs.Update(tx, &p); err != nil {
				return err
			}
			e.Packs = append(e.Packs, p.ID)
		}
		for _, x := range s.containers.List(tx, func(x Container) bool { return x.ParentID == id }) {
			x.ParentID = 0
			if err := s.containers.Update(tx, &x); err != nil {
				return err
			}
			e.Containers = append(e.Containers, x.ID)
		}
		c.Unpacked = reason
		if err := s.containers.Update(tx, &c); err != nil {
			return err
		}
		if err := s.events.Insert(tx, &e); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "unpacked", "container", id, reason)
	})
}

// TakeOut takes one pack out of a case. The last one cannot be taken out: unpack
// the case instead.
func (s *Service) TakeOut(actor string, id int64, code, reason string) error {
	var w warning
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.free(tx, id)
		if err != nil {
			return err
		}
		r, err := s.resolve(tx, code, &w)
		if err != nil {
			return err
		}
		if r.ParentID != id {
			return fault.Invalid("", "The pack %s is not in this case.", r.Serial)
		}
		if s.packs.Count(tx, func(p Pack) bool { return p.ParentID == id }) == 1 {
			return fault.Invalid("", "This is the last pack. Unpack the case instead.")
		}
		p := r.Pack
		p.ParentID = 0
		if err := s.packs.Update(tx, &p); err != nil {
			return err
		}
		e := Event{Kind: EventUnpack, At: time.Now().UTC(), By: actor, BatchID: c.BatchID, ContainerID: id, Packs: []int64{p.ID}, Note: reason}
		if err := s.events.Insert(tx, &e); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "pack taken out", "container", id, "serial number "+p.Serial+", "+reason)
	})
	if err != nil {
		if e := s.raise(actor, &w); e != nil {
			return e
		}
	}
	return err
}

// ShipmentRow is a shipment with its partner and content.
type ShipmentRow struct {
	Shipment
	Partner Partner
	Units   int // pallets, cases and loose packs
	Packs   int
	Back    int // packs that were returned after shipping
}

func (s *Service) shipmentRows(tx *store.Tx, keep func(Shipment) bool) []ShipmentRow {
	list := s.shipments.List(tx, keep)
	if len(list) == 0 {
		return nil
	}
	units, packs := make(map[int64]int), make(map[int64]int)
	for _, c := range s.containerRows(tx, func(c Container) bool { return c.ShipmentID != 0 }) {
		units[c.ShipmentID]++
		packs[c.ShipmentID] += c.Packs
	}
	s.packs.Count(tx, func(p Pack) bool {
		if p.ShipmentID != 0 {
			units[p.ShipmentID]++
			packs[p.ShipmentID]++
		}
		return false
	})
	out := make([]ShipmentRow, 0, len(list))
	for _, x := range list {
		r := ShipmentRow{Shipment: x, Units: units[x.ID], Packs: packs[x.ID]}
		if x.Status == ShipmentShipped {
			r.Units, r.Packs, r.Back = x.SentUnits, x.SentPacks, x.SentPacks-r.Packs
		}
		r.Partner, _ = s.partners.Get(tx, x.PartnerID)
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out
}

// Shipments lists shipments, newest first.
func (s *Service) Shipments(search, status string) ([]ShipmentRow, error) {
	var out []ShipmentRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.shipmentRows(tx, func(x Shipment) bool { return status == "" || x.Status == status }) {
			if has(search, r.Reference, r.Partner.Name) {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

// ShipmentView is everything on the page of a shipment.
type ShipmentView struct {
	ShipmentRow
	Containers []ContainerRow
	Loose      []PackRow
	History    []audit.Entry
}

// ShipmentByID returns one shipment.
func (s *Service) ShipmentByID(id int64) (ShipmentView, error) {
	var v ShipmentView
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.shipments.Get(tx, id); err != nil {
			return err
		}
		v.ShipmentRow = s.shipmentRows(tx, func(x Shipment) bool { return x.ID == id })[0]
		v.Containers = s.containerRows(tx, func(c Container) bool { return c.ShipmentID == id })
		for _, p := range s.packs.List(tx, func(p Pack) bool { return p.ShipmentID == id }) {
			v.Loose = append(v.Loose, s.packRow(tx, p))
		}
		v.History = s.audit.For(tx, "shipment", id)
		return nil
	})
	return v, err
}

// AddShipment starts a shipment.
func (s *Service) AddShipment(actor string, in Shipment) (id int64, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		p, err := s.partners.Get(tx, in.PartnerID)
		if err != nil {
			return err
		}
		if !p.Active {
			return fault.Invalid("partner", "%s is not in use.", p.Name)
		}
		if _, dup := s.shipments.First(tx, func(x Shipment) bool {
			return upper(x.Reference) == upper(in.Reference) && x.Status != ShipmentCancelled
		}); dup {
			return fault.Invalid("reference", "There is already a shipment with this reference.")
		}
		in.Status = ShipmentOpen
		if err := s.shipments.Insert(tx, &in); err != nil {
			return err
		}
		id = in.ID
		return s.audit.Add(tx, actor, "added", "shipment", id, in.Reference+" to "+p.Name)
	})
	return id, err
}

func (s *Service) openShipment(tx *store.Tx, id int64) (Shipment, error) {
	x, err := s.shipments.Get(tx, id)
	if err == nil && x.Status != ShipmentOpen {
		return x, fault.Invalid("", "The shipment is not open any more.")
	}
	return x, err
}

// mayShip checks a batch before its packs leave the site.
func (s *Service) mayShip(tx *store.Tx, batchID int64) error {
	b, err := s.batches.Get(tx, batchID)
	if err != nil {
		return err
	}
	days := s.config(tx).ReleaseDays
	switch {
	case b.Blocked != "":
		return fault.Invalid("", "Batch %s is blocked: %s", b.Lot, b.Blocked)
	case b.Status != BatchReleased:
		return fault.Invalid("", "Batch %s is not released.", b.Lot)
	case b.Expiry.Before(Today().AddDate(0, 0, int(days))):
		return fault.Invalid("", "Batch %s expires on %s. At least %d days of life are required.", b.Lot, day(b.Expiry), days)
	}
	return nil
}

// batchesIn lists the batches in a unit.
func (s *Service) batchesIn(tx *store.Tx, c Container) []int64 {
	if c.Level == LevelCase {
		return []int64{c.BatchID}
	}
	var out []int64
	for _, x := range s.containers.List(tx, func(x Container) bool { return x.ParentID == c.ID }) {
		if !contains(out, x.BatchID) {
			out = append(out, x.BatchID)
		}
	}
	return out
}

// Pick adds a scanned pallet, case or loose pack to a shipment.
func (s *Service) Pick(actor string, id int64, raw string) (what string, err error) {
	var w warning
	err = s.db.Update(func(tx *store.Tx) error {
		if _, err := s.openShipment(tx, id); err != nil {
			return err
		}
		x, err := ParseScan(raw)
		if err != nil {
			return err
		}
		if x.SSCC != "" {
			c, err := s.unit(tx, raw)
			if err != nil {
				return err
			}
			if c, err = s.free(tx, c.ID); err != nil {
				return err
			}
			for _, b := range s.batchesIn(tx, c) {
				if err := s.mayShip(tx, b); err != nil {
					return err
				}
			}
			c.ShipmentID, what = id, c.Level+" "+c.SSCC
			if err := s.containers.Update(tx, &c); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "picked", "shipment", id, what)
		}
		r, err := s.resolve(tx, raw, &w)
		if err != nil {
			return err
		}
		switch {
		case r.Status != PackActive:
			return fault.Invalid("", "The pack %s is at: %s.", r.Serial, r.StatusText())
		case r.ParentID != 0:
			return fault.Invalid("", "The pack %s is in a case. Scan the case, or take the pack out.", r.Serial)
		case r.ShipmentID != 0:
			return fault.Invalid("", "The pack %s is already on a shipment.", r.Serial)
		}
		if err := s.mayShip(tx, r.BatchID); err != nil {
			return err
		}
		p := r.Pack
		p.ShipmentID, what = id, "pack "+p.Serial
		if err := s.packs.Update(tx, &p); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "picked", "shipment", id, what)
	})
	if err != nil {
		if e := s.raise(actor, &w); e != nil {
			return "", e
		}
	}
	return what, err
}

// PutBack takes a unit (container true) or a loose pack off an open shipment.
func (s *Service) PutBack(actor string, id, itemID int64, container bool) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.openShipment(tx, id); err != nil {
			return err
		}
		if container {
			c, err := s.containers.Get(tx, itemID)
			if err != nil || c.ShipmentID != id {
				return fault.Invalid("", "This unit is not on the shipment.")
			}
			c.ShipmentID = 0
			if err := s.containers.Update(tx, &c); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "put back", "shipment", id, c.Level+" "+c.SSCC)
		}
		p, err := s.packs.Get(tx, itemID)
		if err != nil || p.ShipmentID != id {
			return fault.Invalid("", "This pack is not on the shipment.")
		}
		p.ShipmentID = 0
		if err := s.packs.Update(tx, &p); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "put back", "shipment", id, "pack "+p.Serial)
	})
}

// Ship sends a shipment. All batches are checked once more, because one may have
// been blocked since picking.
func (s *Service) Ship(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.openShipment(tx, id)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		units := s.containers.List(tx, func(c Container) bool { return c.ShipmentID == id })
		inside := make(map[int64]bool) // cases that leave
		e := Event{Kind: EventShip, At: now, By: actor, ShipmentID: id, Note: x.Reference}
		for _, c := range units {
			for _, b := range s.batchesIn(tx, c) {
				if err := s.mayShip(tx, b); err != nil {
					return err
				}
			}
			e.Containers = append(e.Containers, c.ID)
			all := []Container{c}
			if c.Level == LevelPallet {
				all = append(all, s.containers.List(tx, func(k Container) bool { return k.ParentID == c.ID })...)
			}
			for _, k := range all {
				inside[k.ID] = true
				k.ShippedAt = now
				if err := s.containers.Update(tx, &k); err != nil {
					return err
				}
			}
		}
		n := 0
		for _, p := range s.packs.List(tx, func(p Pack) bool { return p.ShipmentID == id || (p.ParentID != 0 && inside[p.ParentID]) }) {
			if p.ShipmentID == id {
				if err := s.mayShip(tx, p.BatchID); err != nil {
					return err
				}
				e.Packs = append(e.Packs, p.ID)
			}
			p.Status = PackShipped
			if err := s.packs.Update(tx, &p); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return fault.Invalid("", "The shipment is empty.")
		}
		if err := s.events.Insert(tx, &e); err != nil {
			return err
		}
		x.Status, x.ShippedAt, x.ShippedBy = ShipmentShipped, now, actor
		x.SentUnits, x.SentPacks = len(units)+len(e.Packs), n
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "shipped", "shipment", id, fmt.Sprintf("packs: %d", n))
	})
}

// CancelShipment puts everything back into stock.
func (s *Service) CancelShipment(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.openShipment(tx, id)
		if err != nil {
			return err
		}
		for _, c := range s.containers.List(tx, func(c Container) bool { return c.ShipmentID == id }) {
			c.ShipmentID = 0
			if err := s.containers.Update(tx, &c); err != nil {
				return err
			}
		}
		for _, p := range s.packs.List(tx, func(p Pack) bool { return p.ShipmentID == id }) {
			p.ShipmentID = 0
			if err := s.packs.Update(tx, &p); err != nil {
				return err
			}
		}
		x.Status, x.Reason = ShipmentCancelled, reason
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "cancelled", "shipment", id, reason)
	})
}

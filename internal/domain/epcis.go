package domain

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/store"
)

// The event file follows the structure of GS1 EPCIS 2.0 in JSON. Numbers are
// written as GS1 Digital Link addresses, which need no knowledge of the length
// of the company prefix.

// EPCISDocument is one event file.
type EPCISDocument struct {
	Context       []any     `json:"@context"`
	Type          string    `json:"type"`
	SchemaVersion string    `json:"schemaVersion"`
	CreationDate  string    `json:"creationDate"`
	Body          EPCISBody `json:"epcisBody"`
}

// EPCISBody holds the events.
type EPCISBody struct {
	Events []EPCISEvent `json:"eventList"`
}

// EPCISEvent is an ObjectEvent or an AggregationEvent.
type EPCISEvent struct {
	Type        string            `json:"type"`
	Time        string            `json:"eventTime"`
	Zone        string            `json:"eventTimeZoneOffset"`
	EPCs        []string          `json:"epcList,omitempty"`
	Parent      string            `json:"parentID,omitempty"`
	Children    []string          `json:"childEPCs,omitempty"`
	Action      string            `json:"action"`
	Step        string            `json:"bizStep"`
	Disposition string            `json:"disposition"`
	ReadPoint   map[string]string `json:"readPoint"`
	Location    map[string]string `json:"bizLocation,omitempty"`
	Documents   []EPCISDocRef     `json:"bizTransactionList,omitempty"`
	Destination []EPCISParty      `json:"destinationList,omitempty"`
	Master      map[string]string `json:"ilmd,omitempty"`
}

// EPCISDocRef names a business document.
type EPCISDocRef struct {
	Type string `json:"type"`
	ID   string `json:"bizTransaction"`
}

// EPCISParty names a destination.
type EPCISParty struct {
	Type string `json:"type"`
	ID   string `json:"destination"`
}

type meaning struct{ action, step, disposition string }

var meanings = map[string]meaning{
	EventActivate: {"ADD", "commissioning", "active"},
	EventReject:   {"DELETE", "decommissioning", "inactive"},
	EventSample:   {"DELETE", "decommissioning", "inactive"},
	EventDestroy:  {"DELETE", "destroying", "destroyed"},
	EventMissing:  {"DELETE", "decommissioning", "inactive"},
	EventReturn:   {"OBSERVE", "receiving", "returned"},
	EventRestock:  {"OBSERVE", "storing", "active"},
	EventPack:     {"ADD", "packing", "in_progress"},
	EventUnpack:   {"DELETE", "unpacking", "in_progress"},
	EventShip:     {"OBSERVE", "shipping", "in_transit"},
}

func link(ai, value string) string { return "https://id.gs1.org/" + ai + "/" + url.PathEscape(value) }

// EventFile writes the events of a batch, or of a shipment when batchID is 0.
// Codes that never became a pack are left out: nobody outside has seen them.
func (s *Service) EventFile(batchID, shipmentID int64) (EPCISDocument, error) {
	doc := EPCISDocument{
		Context: []any{"https://ref.gs1.org/standards/epcis/2.0.0/epcis-context.jsonld", map[string]string{"cbvmda": "urn:epcglobal:cbv:mda"}}, Type: "EPCISDocument", SchemaVersion: "2.0",
		CreationDate: time.Now().UTC().Format(time.RFC3339), Body: EPCISBody{Events: []EPCISEvent{}},
	}
	err := s.db.View(func(tx *store.Tx) error {
		set := s.config(tx)
		if set.GLN == "" {
			return fault.Invalid("", "Enter the location number (GLN) of the site under Settings first. The event file needs it.")
		}
		var keep func(Event) bool
		if batchID != 0 {
			if _, err := s.batches.Get(tx, batchID); err != nil {
				return err
			}
			units := make(map[int64]bool) // cases of the batch and their pallets, also earlier ones
			for _, c := range s.containers.List(tx, func(c Container) bool { return c.BatchID == batchID }) {
				units[c.ID] = true
			}
			for _, e := range s.events.List(tx, func(e Event) bool { return e.Kind == EventPack }) {
				for _, c := range e.Containers {
					if units[c] {
						units[e.ContainerID] = true
					}
				}
			}
			keep = func(e Event) bool {
				if e.BatchID == batchID {
					return true
				}
				for _, c := range e.Containers {
					if units[c] {
						return true
					}
				}
				for _, id := range e.Packs {
					if p, _ := s.packs.Get(tx, id); e.BatchID == 0 && p.BatchID == batchID {
						return true
					}
				}
				return false
			}
		} else {
			x, err := s.shipments.Get(tx, shipmentID)
			if err != nil {
				return err
			}
			if x.Status != ShipmentShipped {
				return fault.Invalid("", "The event file is available once the shipment has left.")
			}
			keep = func(e Event) bool { return e.ShipmentID == shipmentID }
		}
		for _, e := range s.events.List(tx, keep) {
			if e.Kind == EventVoid || (e.Kind == EventReject && !e.WasActive) {
				continue
			}
			doc.Body.Events = append(doc.Body.Events, s.epcis(tx, set, e))
		}
		return nil
	})
	return doc, err
}

func (s *Service) epcis(tx *store.Tx, set Settings, e Event) EPCISEvent {
	m := meanings[e.Kind]
	here := map[string]string{"id": link("414", set.GLN)}
	out := EPCISEvent{
		Type: "ObjectEvent", Time: e.At.UTC().Format("2006-01-02T15:04:05.000Z"), Zone: "+00:00",
		Action: m.action, Step: m.step, Disposition: m.disposition, ReadPoint: here,
	}
	var items []string
	for _, id := range e.Containers {
		c, _ := s.containers.Get(tx, id)
		items = append(items, link("00", c.SSCC))
	}
	batches := make(map[int64]PackRow)
	for _, id := range e.Packs {
		p, _ := s.packs.Get(tx, id)
		r, ok := batches[p.BatchID]
		if !ok {
			r = s.packRow(tx, p)
			batches[p.BatchID] = r
		}
		items = append(items, fmt.Sprintf("https://id.gs1.org/01/%s/21/%s", r.Product.GTIN, url.PathEscape(p.Serial)))
	}
	switch e.Kind {
	case EventPack, EventUnpack:
		c, _ := s.containers.Get(tx, e.ContainerID)
		out.Type, out.Parent, out.Children, out.Location = "AggregationEvent", link("00", c.SSCC), items, here
	case EventShip:
		x, _ := s.shipments.Get(tx, e.ShipmentID)
		p, _ := s.partners.Get(tx, x.PartnerID)
		out.EPCs = items
		// The reference of the delivery note becomes a name inside the site's number.
		out.Documents = []EPCISDocRef{{Type: "desadv", ID: "urn:epcglobal:cbv:bt:" + set.GLN + ":" + url.PathEscape(strings.TrimSpace(x.Reference))}}
		if p.GLN != "" {
			out.Destination = []EPCISParty{{Type: "owning_party", ID: link("417", p.GLN)}}
		}
	default:
		out.EPCs, out.Location = items, here
		if e.Kind == EventActivate {
			b, _ := s.batches.Get(tx, e.BatchID)
			out.Master = map[string]string{"cbvmda:lotNumber": b.Lot, "cbvmda:itemExpirationDate": day(b.Expiry)}
		}
	}
	return out
}

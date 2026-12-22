package handlers

import (
	"fmt"
	"strings"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/domain"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/web"
)

// lines splits a list of codes. The group separator inside a code stays.
func lines(text string) []string {
	var out []string
	for _, l := range strings.FieldsFunc(strings.TrimPrefix(text, "\ufeff"), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

type verifyPage struct {
	F      *web.Form
	Result *domain.Check
}

func (s *server) verifyForm(c *web.Ctx) error {
	return c.Render("verify", "Check a pack", verifyPage{F: web.NewForm(nil)})
}

func (s *server) verify(c *web.Ctx) error {
	f := c.Form()
	code := f.Text("code", "Code", 200, true)
	if !f.OK() {
		return c.RenderInvalid("verify", "Check a pack", verifyPage{F: f})
	}
	r, err := s.svc.Verify(c.Actor(), code)
	if err != nil {
		return err
	}
	return c.Render("verify", "Check a pack", verifyPage{F: web.NewForm(nil), Result: &r})
}

var scanKinds = []web.Option{
	{Value: domain.EventActivate, Label: "Good pack: put in stock"}, {Value: domain.EventReject, Label: "Reject"}, {Value: domain.EventSample, Label: "Take as a sample"},
	{Value: domain.EventReturn, Label: "Returned by a customer"}, {Value: domain.EventRestock, Label: "Put a returned pack back in stock"},
	{Value: domain.EventDestroy, Label: "Destroyed"}, {Value: domain.EventMissing, Label: "Missing or stolen"},
}

type scanPage struct {
	F     *web.Form
	Kinds []web.Option
	Last  *domain.PackRow
	Text  string
}

func (s *server) scanForm(c *web.Ctx) error {
	return c.Render("scan", "Scan packs", scanPage{F: web.NewForm(map[string]string{"kind": domain.EventActivate}), Kinds: scanKinds})
}

// scan keeps the chosen step and reason on the page, so that one pack after the
// other can be scanned.
func (s *server) scan(c *web.Ctx) error {
	f := c.Form()
	kind, code, why := f.Choice("kind", "Step", scanKinds, true), f.Text("code", "Code", 200, true), f.Text("reason", "Reason", 300, false)
	d := scanPage{F: f, Kinds: scanKinds}
	if !f.OK() {
		return c.RenderInvalid("scan", "Scan packs", d)
	}
	last, _, err := s.svc.Scanned(actor(c), kind, []string{code}, 0, why)
	if err != nil {
		if !f.Absorb(err) {
			return err
		}
		f.Values.Set("code", "")
		return c.RenderInvalid("scan", "Scan packs", d)
	}
	d.F, d.Last, d.Text = web.NewForm(map[string]string{"kind": kind, "reason": why}), &last, domain.EventText(kind)
	return c.Render("scan", "Scan packs", d)
}

func stateOptions() []web.Option {
	var out []web.Option
	for _, x := range domain.PackStates {
		out = append(out, web.Option{Value: x, Label: domain.StateText(x)})
	}
	return out
}

type packListPage struct {
	F      *web.Form
	States []web.Option
	Rows   []domain.PackRow
	Pager  web.Pager
}

func (s *server) packList(c *web.Ctx) error {
	rows, err := s.svc.Packs(domain.PackFilter{Search: c.Query("q"), State: c.Query("state"), BatchID: queryID(c, "batch")})
	if err != nil {
		return err
	}
	d := packListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "state": c.Query("state"), "batch": c.Query("batch")}), States: stateOptions()}
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("packs", "Packs", d)
}

func (s *server) pack(c *web.Ctx) (domain.PackView, error) {
	id, err := c.PathID()
	if err != nil {
		return domain.PackView{}, err
	}
	return s.svc.PackByID(id)
}

func (s *server) packView(c *web.Ctx) error {
	v, err := s.pack(c)
	if err != nil {
		return err
	}
	return c.Render("pack", "Pack "+v.Serial, v)
}

func (s *server) packSVG(c *web.Ctx) error {
	v, err := s.pack(c)
	if err != nil {
		return err
	}
	return svg(c, v.Element())
}

func svg(c *web.Ctx, element string) error {
	m, err := domain.GS1Matrix(element)
	if err != nil {
		return err
	}
	return file(c, "image/svg+xml", "", []byte(m.SVG()))
}

func (s *server) packPNG(c *web.Ctx) error {
	v, err := s.pack(c)
	if err != nil {
		return err
	}
	m, err := domain.GS1Matrix(v.Element())
	if err != nil {
		return err
	}
	raw, err := m.PNG(8)
	if err != nil {
		return err
	}
	return file(c, "image/png", v.Product.GTIN+"-"+v.Serial+".png", raw)
}

// file sends bytes, as a download when it has a name.
func file(c *web.Ctx, kind, name string, raw []byte) error {
	c.W.Header().Set("Content-Type", kind)
	c.W.Header().Set("Cache-Control", "no-store")
	if name != "" {
		c.W.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	}
	_, _ = c.W.Write(raw)
	return nil
}

var levels = []web.Option{{Value: domain.LevelCase, Label: "Cases"}, {Value: domain.LevelPallet, Label: "Pallets"}}

var unitStates = []web.Option{
	{Value: "In stock", Label: "In stock"}, {Value: "On a pallet", Label: "On a pallet"}, {Value: "On a shipment", Label: "On a shipment"},
	{Value: "Shipped", Label: "Shipped"}, {Value: "Unpacked", Label: "Unpacked"},
}

type containerListPage struct {
	F      *web.Form
	Levels []web.Option
	States []web.Option
	Rows   []domain.ContainerRow
	Pager  web.Pager
}

func (s *server) containerList(c *web.Ctx) error {
	rows, err := s.svc.Containers(c.Query("q"), c.Query("level"), c.Query("status"))
	if err != nil {
		return err
	}
	d := containerListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "level": c.Query("level"), "status": c.Query("status")}), Levels: levels, States: unitStates}
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("containers", "Cases and pallets", d)
}

type packingPage struct {
	F     *web.Form
	Kinds []web.Option
}

var packing = []web.Option{{Value: domain.LevelCase, Label: "Case: scan the packs"}, {Value: domain.LevelPallet, Label: "Pallet: scan the cases"}}

func (s *server) containerNew(c *web.Ctx) error {
	level := c.Query("level")
	if level != domain.LevelPallet {
		level = domain.LevelCase
	}
	return c.Render("packing", "Pack a case or pallet", packingPage{F: web.NewForm(map[string]string{"level": level}), Kinds: packing})
}

func (s *server) containerCreate(c *web.Ctx) error {
	f := c.Form()
	level := f.Choice("level", "Unit", packing, true)
	codes := lines(f.Get("codes"))
	if f.OK() {
		pack := s.svc.PackCase
		if level == domain.LevelPallet {
			pack = s.svc.PackPallet
		}
		id, err := pack(c.Actor(), codes)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/containers/%d", id), "ok", "Packed. Print the label and put it on.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("packing", "Pack a case or pallet", packingPage{F: f, Kinds: packing})
}

func (s *server) unit(c *web.Ctx) (domain.ContainerView, error) {
	id, err := c.PathID()
	if err != nil {
		return domain.ContainerView{}, err
	}
	return s.svc.ContainerByID(id)
}

func (s *server) containerView(c *web.Ctx) error {
	v, err := s.unit(c)
	if err != nil {
		return err
	}
	return c.Render("container", v.SSCC, v)
}

func (s *server) containerSVG(c *web.Ctx) error {
	v, err := s.unit(c)
	if err != nil {
		return err
	}
	return svg(c, v.Element())
}

func (s *server) containerUnpack(c *web.Ctx) error {
	return on(c, "/containers/%d", "Unpacked. The number is not used again.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error { return s.svc.Unpack(c.Actor(), id, why) }
	})
}

func (s *server) containerTakeOut(c *web.Ctx) error {
	return on(c, "/containers/%d", "Pack taken out of the case.", func(id int64, f *web.Form) func() error {
		code, why := f.Text("code", "Code", 200, true), reason(f)
		return func() error { return s.svc.TakeOut(c.Actor(), id, code, why) }
	})
}

var shipmentStates = []web.Option{
	{Value: domain.ShipmentOpen, Label: "Being picked"}, {Value: domain.ShipmentShipped, Label: "Shipped"}, {Value: domain.ShipmentCancelled, Label: "Cancelled"},
}

type shipmentListPage struct {
	F      *web.Form
	States []web.Option
	Rows   []domain.ShipmentRow
	Pager  web.Pager
}

func (s *server) shipmentList(c *web.Ctx) error {
	rows, err := s.svc.Shipments(c.Query("q"), c.Query("status"))
	if err != nil {
		return err
	}
	d := shipmentListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "status": c.Query("status")}), States: shipmentStates}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("shipments", "Shipments", d)
}

func (s *server) shipmentForm() (formPage, error) {
	rows, err := s.svc.Partners(true)
	options := make([]web.Option, 0, len(rows))
	for _, p := range rows {
		options = append(options, web.Option{Value: web.IDString(p.ID), Label: p.Name})
	}
	return formPage{Title: "Start a shipment", Action: "/shipments/new", Back: "/shipments", Submit: "Start picking", Fields: []field{
		choice("partner", "To", "required", options), text("reference", "Delivery note number", "required"),
	}}, err
}

func (s *server) shipmentNew(c *web.Ctx) error {
	p, err := s.shipmentForm()
	if err != nil {
		return err
	}
	return show(c, p, nil)
}

func (s *server) shipmentCreate(c *web.Ctx) error {
	p, err := s.shipmentForm()
	if err != nil {
		return err
	}
	return submit(c, p, func(f *web.Form) (string, string, error) {
		x := domain.Shipment{PartnerID: f.ID("partner", "Partner", true), Reference: f.Text("reference", "Delivery note", 40, true)}
		if !f.OK() {
			return "", "", nil
		}
		id, err := s.svc.AddShipment(c.Actor(), x)
		return fmt.Sprintf("/shipments/%d", id), "Shipment started.", err
	})
}

func (s *server) shipmentView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.ShipmentByID(id)
	if err != nil {
		return err
	}
	return c.Render("shipment", "Shipment "+v.Reference, v)
}

func (s *server) shipmentPick(c *web.Ctx) error {
	return on(c, "/shipments/%d", "Picked.", func(id int64, f *web.Form) func() error {
		code := f.Text("code", "Code", 200, true)
		return func() error {
			_, err := s.svc.Pick(c.Actor(), id, code)
			return err
		}
	})
}

func (s *server) shipmentRemove(c *web.Ctx) error {
	return on(c, "/shipments/%d", "Put back in stock.", func(id int64, f *web.Form) func() error {
		unit, pack := f.ID("unit", "Unit", false), f.ID("pack", "Pack", false)
		if (unit == 0) == (pack == 0) {
			return func() error { return fault.Invalid("", "Choose what to put back.") }
		}
		return func() error { return s.svc.PutBack(c.Actor(), id, unit+pack, unit != 0) }
	})
}

func (s *server) shipmentShip(c *web.Ctx) error {
	return on(c, "/shipments/%d", "Shipped.", func(id int64, _ *web.Form) func() error {
		return func() error { return s.svc.Ship(c.Actor(), id) }
	})
}

func (s *server) shipmentCancel(c *web.Ctx) error {
	return on(c, "/shipments/%d", "Shipment cancelled. Everything is back in stock.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error { return s.svc.CancelShipment(c.Actor(), id, why) }
	})
}

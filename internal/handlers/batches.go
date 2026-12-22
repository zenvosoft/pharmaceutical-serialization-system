package handlers

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/domain"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/web"
)

var batchStates = []web.Option{
	{Value: "Packaging", Label: "Packaging"}, {Value: "Closed, to release", Label: "Closed, to release"}, {Value: "Released", Label: "Released"}, {Value: "Blocked", Label: "Blocked"},
}

type batchListPage struct {
	F      *web.Form
	States []web.Option
	Rows   []domain.BatchRow
	Pager  web.Pager
	Export string
}

func (s *server) batchPage(c *web.Ctx) (batchListPage, []domain.BatchRow, error) {
	rows, err := s.svc.Batches(c.Query("q"), c.Query("status"))
	d := batchListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "status": c.Query("status")}), States: batchStates}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return d, rows, err
}

func (s *server) batchList(c *web.Ctx) error {
	d, _, err := s.batchPage(c)
	if err != nil {
		return err
	}
	return c.Render("batches", "Batches", d)
}

func (s *server) reconciliation(c *web.Ctx) error {
	d, _, err := s.batchPage(c)
	if err != nil {
		return err
	}
	d.Export = export(c, "/reports/reconciliation/export.csv")
	return c.Render("reconciliation", "Reconciliation", d)
}

func (s *server) reconciliationExport(c *web.Ctx) error {
	_, rows, err := s.batchPage(c)
	if err != nil {
		return err
	}
	head := []string{"gtin", "product", "lot", "expiry", "status", "planned", "codes_issued", "good", "not_accounted_for", "yield_pct"}
	for _, x := range domain.PackStates {
		head = append(head, "state_"+x)
	}
	out := make([][]string, 0, len(rows))
	for _, b := range rows {
		line := []string{b.Product.GTIN, b.Product.Label(), b.Lot, dateText(b.Expiry), b.StatusText(), whole(b.Planned), whole(b.Counts.Issued()), whole(b.Counts.Good()), whole(b.Counts.Open()), fixed(b.Counts.Yield())}
		for _, x := range domain.PackStates {
			line = append(line, whole(b.Counts[x]))
		}
		out = append(out, line)
	}
	return c.CSV("reconciliation.csv", head, out)
}

func (s *server) batchForm(id int64) (formPage, error) {
	rows, err := s.svc.Products("", id == 0)
	options := make([]web.Option, 0, len(rows))
	for _, p := range rows {
		options = append(options, web.Option{Value: web.IDString(p.ID), Label: p.Label() + ", " + p.GTIN})
	}
	p := formPage{
		Title: "Add batch", Action: "/batches/new", Back: "/batches", Hint: "Product, lot and expiry date go into every code. They cannot change once codes are issued.",
		Fields: []field{
			choice("product", "Product", "required", options), text("lot", "Lot", "required"), date("made", "Production date"), date("expiry", "Expiry date"),
			number("planned", "Planned packs", "required"), text("note", "Note", ""),
		},
	}
	if id != 0 {
		p.Title, p.Action, p.Back = "Edit batch", fmt.Sprintf("/batches/%d/edit", id), fmt.Sprintf("/batches/%d", id)
	}
	return p, err
}

func (s *server) batchNew(c *web.Ctx) error {
	p, err := s.batchForm(0)
	if err != nil {
		return err
	}
	return show(c, p, map[string]string{"made": dateText(domain.Today())})
}

func (s *server) batchEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	b, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	p, err := s.batchForm(id)
	if err != nil {
		return err
	}
	return show(c, p, map[string]string{
		"product": web.IDString(b.ProductID), "lot": b.Lot, "made": dateText(b.Made), "expiry": dateText(b.Expiry), "planned": whole(b.Planned), "note": b.Note,
	})
}

func (s *server) batchSave(c *web.Ctx) error {
	id, err := pathOrNew(c)
	if err != nil {
		return err
	}
	p, err := s.batchForm(id)
	if err != nil {
		return err
	}
	return submit(c, p, func(f *web.Form) (string, string, error) {
		x := domain.Batch{
			ProductID: f.ID("product", "Product", true), Lot: f.Text("lot", "Lot", 20, true), Made: f.Date("made", "Production date", true), Expiry: f.Date("expiry", "Expiry date", true),
			Planned: f.Int("planned", "Planned packs", 1, domain.MaxBatch, true), Note: f.Text("note", "Note", 300, false),
		}
		if !f.OK() {
			return "", "", nil
		}
		saved, err := s.svc.SaveBatch(c.Actor(), id, x)
		return fmt.Sprintf("/batches/%d", saved), "Batch saved.", err
	})
}

type batchViewPage struct {
	domain.BatchView
	States []stateCount
	Need   int64 // planned packs without a code
	Mine   bool  // the signed-in person closed it and may not release it
}

type stateCount struct {
	State string
	Text  string
	Count int
}

func (s *server) batchView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	d := batchViewPage{BatchView: v, Mine: v.Settings.SecondPerson && v.ClosedBy == c.Actor()}
	for _, x := range domain.PackStates {
		d.States = append(d.States, stateCount{x, domain.StateText(x), v.Counts[x]})
	}
	d.Need = min(domain.MaxOrder, max(1, v.Planned-int64(v.Counts.Issued()-v.Counts[domain.PackVoid]-v.Counts[domain.PackRejected])))
	return c.Render("batch", "Batch "+v.Lot, d)
}

func (s *server) batchIssue(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	n := f.Int("count", "Number of codes", 1, domain.MaxOrder, true)
	if !f.OK() {
		return firstFault(f)
	}
	order, err := s.svc.IssueCodes(c.Actor(), id, n)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/orders/%d", order), "ok", "Codes issued. Give them to a printer.")
}

func (s *server) receiveRender(c *web.Ctx, id int64, f *web.Form, bad bool) error {
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	d := linePage{F: f, Batch: v}
	if bad {
		return c.RenderInvalid("receive", "Receive serial numbers", d)
	}
	return c.Render("receive", "Receive serial numbers", d)
}

func (s *server) receiveForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.receiveRender(c, id, web.NewForm(nil), false)
}

func (s *server) receiveSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	source := f.Text("source", "Supplier of the numbers", 80, true)
	raw := []byte(f.Get("codes"))
	if len(raw) == 0 {
		raw, err = c.Upload("file")
	}
	var order int64
	if err == nil && f.OK() {
		order, err = s.svc.ReceiveCodes(c.Actor(), id, lines(string(raw)), source)
	}
	if err == nil && f.OK() {
		return c.Redirect(fmt.Sprintf("/orders/%d", order), "ok", "Serial numbers received. Give them to a printer.")
	}
	if err != nil && !f.Absorb(err) {
		return err
	}
	return s.receiveRender(c, id, f, true)
}

type linePage struct {
	F     *web.Form
	Batch domain.BatchView
	Kinds []web.Option
}

var lineKinds = []web.Option{{Value: domain.EventActivate, Label: "Good packs: put in stock"}, {Value: domain.EventReject, Label: "Rejected packs"}}

func (s *server) lineRender(c *web.Ctx, id int64, f *web.Form, bad bool) error {
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	d := linePage{F: f, Batch: v, Kinds: lineKinds}
	if bad {
		return c.RenderInvalid("line", "Results of the line", d)
	}
	return c.Render("line", "Results of the line", d)
}

func (s *server) lineForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.lineRender(c, id, web.NewForm(map[string]string{"kind": domain.EventActivate}), false)
}

func (s *server) lineSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	kind := f.Choice("kind", "Result", lineKinds, true)
	raw := []byte(f.Get("codes"))
	if len(raw) == 0 {
		raw, err = c.Upload("file")
	}
	n := 0
	if err == nil && f.OK() {
		_, n, err = s.svc.Scanned(actor(c), kind, lines(string(raw)), id, "")
	}
	if err == nil && f.OK() {
		return c.Redirect(fmt.Sprintf("/batches/%d", id), "ok", fmt.Sprintf("Packs recorded: %d.", n))
	}
	if err != nil && !f.Absorb(err) {
		return err
	}
	return s.lineRender(c, id, f, true)
}

func (s *server) batchExport(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	rows, err := s.svc.Packs(domain.PackFilter{BatchID: id})
	if err != nil {
		return err
	}
	cases := make(map[int64]string)
	for _, k := range v.Cases {
		cases[k.ID] = k.SSCC
	}
	out := make([][]string, 0, len(rows))
	for _, p := range rows {
		out = append(out, []string{p.Product.GTIN, p.Serial, p.Batch.Lot, dateText(p.Batch.Expiry), p.Status, whole(p.OrderID), cases[p.ParentID], stamp(p.UpdatedAt)})
	}
	return c.CSV("batch-"+strings.ReplaceAll(v.Lot, "/", "-")+".csv", []string{"gtin", "serial", "lot", "expiry", "state", "code_order", "case", "last_change"}, out)
}

func (s *server) events(c *web.Ctx, batch, shipment int64, name string) error {
	doc, err := s.svc.EventFile(batch, shipment)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return file(c, "application/json", name, raw)
}

func (s *server) batchEvents(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.events(c, id, 0, fmt.Sprintf("batch-%d-events.json", id))
}

func (s *server) shipmentEvents(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.events(c, 0, id, fmt.Sprintf("shipment-%d-events.json", id))
}

func (s *server) batchVoid(c *web.Ctx) error {
	return on(c, "/batches/%d", "Unused codes are void.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error {
			_, err := s.svc.VoidUnused(c.Actor(), id, 0, why)
			return err
		}
	})
}

func (s *server) batchClose(c *web.Ctx) error {
	return on(c, "/batches/%d", "Batch closed. Every code is accounted for.", func(id int64, _ *web.Form) func() error {
		return func() error { return s.svc.CloseBatch(c.Actor(), id) }
	})
}

func (s *server) batchReopen(c *web.Ctx) error {
	return on(c, "/batches/%d", "Batch is open again.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error { return s.svc.ReopenBatch(c.Actor(), id, why) }
	})
}

func (s *server) batchRelease(c *web.Ctx) error {
	return on(c, "/batches/%d", "Batch released.", func(id int64, _ *web.Form) func() error {
		return func() error { return s.svc.ReleaseBatch(c.Actor(), id) }
	})
}

func (s *server) batchBlock(c *web.Ctx) error {
	return on(c, "/batches/%d", "Batch blocked.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error { return s.svc.BlockBatch(c.Actor(), id, why) }
	})
}

func (s *server) batchUnblock(c *web.Ctx) error {
	return on(c, "/batches/%d", "Block lifted.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error { return s.svc.UnblockBatch(c.Actor(), id, why) }
	})
}

// oneIn writes a large number in words that are easy to read, rounded down.
func oneIn(n float64) string {
	if n < 1e6 {
		return fmt.Sprintf("%.0f", math.Floor(n))
	}
	power := math.Floor(math.Log10(n))
	raised := strings.NewReplacer("0", "⁰", "1", "¹", "2", "²", "3", "³", "4", "⁴", "5", "⁵", "6", "⁶", "7", "⁷", "8", "⁸", "9", "⁹")
	return fmt.Sprintf("%.0f × 10%s", max(1, math.Floor(n/math.Pow(10, power))), raised.Replace(fmt.Sprintf("%.0f", power)))
}

type orderPage struct {
	domain.OrderView
	Sample   domain.PackRow
	ChanceIn string // 1 in N
}

func (s *server) order(c *web.Ctx) (domain.OrderView, error) {
	id, err := c.PathID()
	if err != nil {
		return domain.OrderView{}, err
	}
	return s.svc.OrderByID(id)
}

func (s *server) orderView(c *web.Ctx) error {
	v, err := s.order(c)
	if err != nil {
		return err
	}
	d := orderPage{OrderView: v}
	if len(v.Packs) > 0 {
		d.Sample = domain.PackRow{Pack: v.Packs[0], Batch: v.Batch, Product: v.Product}
	}
	if v.Chance > 0 && v.Source == "" {
		d.ChanceIn = oneIn(1 / v.Chance)
	}
	return c.Render("order", fmt.Sprintf("Code order %d", v.ID), d)
}

func (s *server) orderSend(c *web.Ctx) error {
	return on(c, "/orders/%d", "The codes can be downloaded and scanned now.", func(id int64, f *web.Form) func() error {
		printer := f.Text("printer", "Printer or line", 60, true)
		return func() error { return s.svc.SendOrder(c.Actor(), id, printer) }
	})
}

func (s *server) orderVoid(c *web.Ctx) error {
	v, err := s.order(c)
	if err != nil {
		return err
	}
	return on(c, "/orders/%d", "Unused codes are void.", func(id int64, f *web.Form) func() error {
		why := reason(f)
		return func() error {
			_, err := s.svc.VoidUnused(c.Actor(), v.BatchID, id, why)
			return err
		}
	})
}

// unused lists the codes that a printer may print.
func unused(v domain.OrderView) ([]domain.PackRow, error) {
	if !v.Sent() {
		return nil, fault.Invalid("", "Give this order to a printer first.")
	}
	var out []domain.PackRow
	for _, p := range v.Packs {
		if p.Status == domain.PackIssued {
			out = append(out, domain.PackRow{Pack: p, Batch: v.Batch, Product: v.Product})
		}
	}
	return out, nil
}

func (s *server) orderCodes(c *web.Ctx) error {
	v, err := s.order(c)
	if err != nil {
		return err
	}
	rows, err := unused(v)
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, p := range rows {
		out = append(out, []string{p.Product.GTIN, p.Serial, p.Batch.Expiry.Local().Format("060102"), p.Batch.Lot, p.Product.NationalAI, p.Product.National, p.Readable()})
	}
	return c.CSV(fmt.Sprintf("codes-order-%d.csv", v.ID), []string{"gtin", "serial", "expiry_yymmdd", "lot", "national_ai", "national_number", "readable"}, out)
}

type apiBatch struct {
	ID      int64          `json:"id"`
	GTIN    string         `json:"gtin"`
	Lot     string         `json:"lot"`
	Expiry  string         `json:"expiry"`
	Status  string         `json:"status"`
	Blocked bool           `json:"blocked"`
	Planned int64          `json:"planned"`
	Issued  int            `json:"codes_issued"`
	Good    int            `json:"good"`
	States  map[string]int `json:"states"`
}

// apiBatches lists batches. Filters: q and status.
func (s *server) apiBatches(c *web.Ctx) error {
	rows, err := s.svc.Batches(c.Query("q"), c.Query("status"))
	if err != nil {
		return err
	}
	out := make([]apiBatch, 0, len(rows))
	for _, b := range rows {
		out = append(out, apiBatch{b.ID, b.Product.GTIN, b.Lot, dateText(b.Expiry), b.Status, b.Blocked != "", b.Planned, b.Counts.Issued(), b.Counts.Good(), b.Counts})
	}
	return c.JSON(200, map[string]any{"batches": out})
}

// apiCodes gives the unused codes of an order to a printer. The element string
// contains the group separator.
func (s *server) apiCodes(c *web.Ctx) error {
	v, err := s.order(c)
	if err != nil {
		return err
	}
	rows, err := unused(v)
	if err != nil {
		return err
	}
	type code struct {
		Serial  string `json:"serial"`
		Element string `json:"element_string"`
	}
	out := make([]code, 0, len(rows))
	for _, p := range rows {
		out = append(out, code{p.Serial, p.Element()})
	}
	return c.JSON(200, map[string]any{"order": v.ID, "gtin": v.Product.GTIN, "lot": v.Batch.Lot, "expiry": dateText(v.Batch.Expiry), "codes": out})
}

// apiScans takes the camera results of a line. All codes are taken or none.
func (s *server) apiScans(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	var in struct {
		Result string   `json:"result"`
		Codes  []string `json:"codes"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	kind := map[string]string{"good": domain.EventActivate, "rejected": domain.EventReject}[in.Result]
	if kind == "" {
		return fault.Invalid("result", "Result is good or rejected.")
	}
	_, n, err := s.svc.Scanned(actor(c), kind, in.Codes, id, "")
	if err != nil {
		return err
	}
	return c.JSON(200, map[string]any{"recorded": n})
}

func (s *server) apiCase(c *web.Ctx) error {
	var in struct {
		Codes []string `json:"codes"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	id, err := s.svc.PackCase(c.Actor(), in.Codes)
	if err != nil {
		return err
	}
	v, err := s.svc.ContainerByID(id)
	if err != nil {
		return err
	}
	return c.JSON(201, map[string]any{"id": id, "sscc": v.SSCC, "packs": v.Packs, "partial": v.Partial()})
}

func (s *server) apiVerify(c *web.Ctx) error {
	var in struct {
		Code string `json:"code"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	r, err := s.svc.Verify(c.Actor(), in.Code)
	if err != nil {
		return err
	}
	out := map[string]any{"ok": r.OK, "message": r.Message, "known": r.Pack.ID != 0}
	if r.Pack.ID != 0 {
		out["state"], out["product"], out["lot"], out["expiry"] = r.Pack.Status, r.Pack.Product.Label(), r.Pack.Batch.Lot, dateText(r.Pack.Batch.Expiry)
	}
	return c.JSON(200, out)
}

func (s *server) apiEvents(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	doc, err := s.svc.EventFile(0, id)
	if err != nil {
		return err
	}
	return c.JSON(200, doc)
}

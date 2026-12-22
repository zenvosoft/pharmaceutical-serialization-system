// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"fmt"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/domain"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/auth"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/web"
)

type server struct {
	svc *domain.Service
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	s := &server{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)
	app.Page("GET /settings", auth.Supervisor, s.settings)
	app.Page("POST /settings", auth.Supervisor, s.settingsSave)

	app.Page("GET /verify", auth.Viewer, s.verifyForm)
	app.Page("POST /verify", auth.Viewer, s.verify)
	app.Page("GET /scan", auth.Operator, s.scanForm)
	app.Page("POST /scan", auth.Operator, s.scan)
	app.Page("GET /packs", auth.Viewer, s.packList)
	app.Page("GET /packs/{id}", auth.Viewer, s.packView)
	app.Page("GET /packs/{id}/code.svg", auth.Viewer, s.packSVG)
	app.Page("GET /packs/{id}/code.png", auth.Viewer, s.packPNG)

	app.Page("GET /batches", auth.Viewer, s.batchList)
	app.Page("GET /batches/new", auth.Supervisor, s.batchNew)
	app.Page("POST /batches/new", auth.Supervisor, s.batchSave)
	app.Page("GET /batches/{id}", auth.Viewer, s.batchView)
	app.Page("GET /batches/{id}/edit", auth.Supervisor, s.batchEdit)
	app.Page("POST /batches/{id}/edit", auth.Supervisor, s.batchSave)
	app.Page("POST /batches/{id}/codes", auth.Supervisor, s.batchIssue)
	app.Page("GET /batches/{id}/receive", auth.Supervisor, s.receiveForm)
	app.Page("POST /batches/{id}/receive", auth.Supervisor, s.receiveSave)
	app.Page("GET /batches/{id}/scans", auth.Operator, s.lineForm)
	app.Page("POST /batches/{id}/scans", auth.Operator, s.lineSave)
	app.Page("GET /batches/{id}/export.csv", auth.Supervisor, s.batchExport)
	app.Page("GET /batches/{id}/events.json", auth.Supervisor, s.batchEvents)
	app.Page("POST /batches/{id}/void", auth.Supervisor, s.batchVoid)
	app.Page("POST /batches/{id}/close", auth.Supervisor, s.batchClose)
	app.Page("POST /batches/{id}/reopen", auth.Supervisor, s.batchReopen)
	app.Page("POST /batches/{id}/release", auth.Supervisor, s.batchRelease)
	app.Page("POST /batches/{id}/block", auth.Supervisor, s.batchBlock)
	app.Page("POST /batches/{id}/unblock", auth.Supervisor, s.batchUnblock)

	app.Page("GET /orders/{id}", auth.Viewer, s.orderView)
	app.Page("POST /orders/{id}/send", auth.Supervisor, s.orderSend)
	app.Page("POST /orders/{id}/void", auth.Supervisor, s.orderVoid)
	app.Page("GET /orders/{id}/codes.csv", auth.Operator, s.orderCodes)

	app.Page("GET /containers", auth.Viewer, s.containerList)
	app.Page("GET /containers/new", auth.Operator, s.containerNew)
	app.Page("POST /containers/new", auth.Operator, s.containerCreate)
	app.Page("GET /containers/{id}", auth.Viewer, s.containerView)
	app.Page("GET /containers/{id}/code.svg", auth.Viewer, s.containerSVG)
	app.Page("POST /containers/{id}/unpack", auth.Operator, s.containerUnpack)
	app.Page("POST /containers/{id}/remove", auth.Operator, s.containerTakeOut)

	app.Page("GET /shipments", auth.Viewer, s.shipmentList)
	app.Page("GET /shipments/new", auth.Operator, s.shipmentNew)
	app.Page("POST /shipments/new", auth.Operator, s.shipmentCreate)
	app.Page("GET /shipments/{id}", auth.Viewer, s.shipmentView)
	app.Page("GET /shipments/{id}/events.json", auth.Viewer, s.shipmentEvents)
	app.Page("POST /shipments/{id}/pick", auth.Operator, s.shipmentPick)
	app.Page("POST /shipments/{id}/remove", auth.Operator, s.shipmentRemove)
	app.Page("POST /shipments/{id}/ship", auth.Supervisor, s.shipmentShip)
	app.Page("POST /shipments/{id}/cancel", auth.Supervisor, s.shipmentCancel)

	app.Page("GET /alerts", auth.Viewer, s.alertList)
	app.Page("POST /alerts/{id}/close", auth.Supervisor, s.alertClose)
	app.Page("GET /reports/reconciliation", auth.Viewer, s.reconciliation)
	app.Page("GET /reports/reconciliation/export.csv", auth.Viewer, s.reconciliationExport)

	app.Page("GET /products", auth.Viewer, s.productList)
	app.Page("GET /products/new", auth.Supervisor, s.productNew)
	app.Page("POST /products/new", auth.Supervisor, s.productSave)
	app.Page("GET /products/{id}/edit", auth.Supervisor, s.productEdit)
	app.Page("POST /products/{id}/edit", auth.Supervisor, s.productSave)

	app.Page("GET /partners", auth.Viewer, s.partnerList)
	app.Page("GET /partners/new", auth.Supervisor, s.partnerNew)
	app.Page("POST /partners/new", auth.Supervisor, s.partnerSave)
	app.Page("GET /partners/{id}/edit", auth.Supervisor, s.partnerEdit)
	app.Page("POST /partners/{id}/edit", auth.Supervisor, s.partnerSave)

	app.API("GET /api/v1/batches", auth.Viewer, s.apiBatches)
	app.API("GET /api/v1/orders/{id}/codes", auth.Operator, s.apiCodes)
	app.API("POST /api/v1/batches/{id}/scans", auth.Operator, s.apiScans)
	app.API("POST /api/v1/cases", auth.Operator, s.apiCase)
	app.API("POST /api/v1/verify", auth.Viewer, s.apiVerify)
	app.API("GET /api/v1/shipments/{id}/events", auth.Viewer, s.apiEvents)
}

func actor(c *web.Ctx) domain.Actor {
	return domain.Actor{Name: c.Actor(), Boss: c.User.Can(auth.Supervisor)}
}

func (s *server) dashboard(c *web.Ctx) error {
	d, err := s.svc.DashboardData()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", d)
}

func settingsPage() formPage {
	return formPage{
		Title: "Settings", Action: "/settings", Back: "/dashboard", Submit: "Save settings",
		Hint: "Company prefix and location number come from your GS1 organisation. The rules for length and randomness of serial numbers come from the medicines authority of the market: verify them before you print. Never use the same company prefix and first digit for cases in a second system.",
		Fields: []field{
			text("site", "Name of the site", "required"), text("gln", "Location number of the site (GLN, 13 digits)", ""),
			text("prefix", "GS1 company prefix (4 to 12 digits)", ""), number("extension", "First digit of case and pallet numbers (0 to 9)", "required"),
			number("serial_length", "Characters of new serial numbers (8 to 20)", "required"), number("release_days", "Shortest remaining life when shipped (days)", "required"),
			{Name: "second_person", Label: "Another person than the one who closed a batch must release it", Kind: "checkbox"},
		},
	}
}

func (s *server) settings(c *web.Ctx) error {
	x, err := s.svc.Settings()
	if err != nil {
		return err
	}
	return show(c, settingsPage(), map[string]string{
		"site": x.Site, "gln": x.GLN, "prefix": x.Prefix, "extension": whole(x.Extension), "serial_length": whole(x.SerialLength),
		"release_days": whole(x.ReleaseDays), "second_person": web.Checked(x.SecondPerson),
	})
}

func (s *server) settingsSave(c *web.Ctx) error {
	return submit(c, settingsPage(), func(f *web.Form) (string, string, error) {
		x := domain.Settings{
			Site: f.Text("site", "Name", 80, true), GLN: f.Text("gln", "Location number", 13, false), Prefix: f.Text("prefix", "Company prefix", 12, false),
			Extension: f.Int("extension", "First digit", 0, 9, true), SerialLength: f.Int("serial_length", "Length", 8, 20, true),
			ReleaseDays: f.Int("release_days", "Remaining life", 0, 3650, true), SecondPerson: f.Bool("second_person"),
		}
		if !f.OK() {
			return "", "", nil
		}
		return "/settings", "Settings saved.", s.svc.SaveSettings(c.Actor(), x)
	})
}

type productListPage struct {
	F     *web.Form
	Rows  []domain.Product
	Pager web.Pager
}

func (s *server) productList(c *web.Ctx) error {
	rows, err := s.svc.Products(c.Query("q"), c.Query("all") == "")
	if err != nil {
		return err
	}
	d := productListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "all": c.Query("all")})}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("products", "Products", d)
}

var nationalKinds = []web.Option{
	{Value: "710", Label: "710 Germany (PZN)"}, {Value: "711", Label: "711 France (CIP)"}, {Value: "712", Label: "712 Spain (CN)"}, {Value: "713", Label: "713 Brazil (DRN)"},
	{Value: "714", Label: "714 Portugal (AIM)"}, {Value: "715", Label: "715 United States (NDC)"}, {Value: "716", Label: "716 Italy (AIC)"},
}

func productForm(id int64) formPage {
	p := formPage{
		Title: "Add product", Action: "/products/new", Back: "/products",
		Hint: "Each pack size has its own GTIN. A national number is added to the code only where the market asks for it next to the GTIN.",
		Fields: []field{
			text("gtin", "GTIN of the pack", "required"), text("name", "Name", "required"), text("strength", "Strength", ""), text("form", "Form, such as tablets", ""),
			text("pack_size", "Pack size, such as 30", ""), text("market", "Market", ""), choice("national_ai", "Kind of national number", "", nationalKinds), text("national", "National number", ""),
			number("per_case", "Packs in a full case", "required"), number("per_pallet", "Cases on a full pallet", "required"), active(),
		},
	}
	if id != 0 {
		p.Title, p.Action = "Edit product", fmt.Sprintf("/products/%d/edit", id)
	}
	return p
}

func (s *server) productNew(c *web.Ctx) error {
	return show(c, productForm(0), map[string]string{"active": "on"})
}

func (s *server) productEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := s.svc.ProductByID(id)
	if err != nil {
		return err
	}
	return show(c, productForm(id), map[string]string{
		"gtin": x.GTIN, "name": x.Name, "strength": x.Strength, "form": x.Form, "pack_size": x.PackSize, "market": x.Market, "national_ai": x.NationalAI,
		"national": x.National, "per_case": whole(x.PerCase), "per_pallet": whole(x.PerPallet), "active": web.Checked(x.Active),
	})
}

func (s *server) productSave(c *web.Ctx) error {
	id, err := pathOrNew(c)
	if err != nil {
		return err
	}
	return submit(c, productForm(id), func(f *web.Form) (string, string, error) {
		x := domain.Product{
			GTIN: f.Text("gtin", "GTIN", 20, true), Name: f.Text("name", "Name", 80, true), Strength: f.Text("strength", "Strength", 40, false),
			Form: f.Text("form", "Form", 40, false), PackSize: f.Text("pack_size", "Pack size", 40, false), Market: f.Text("market", "Market", 60, false),
			NationalAI: f.Choice("national_ai", "Kind of national number", nationalKinds, false), National: f.Text("national", "National number", 20, false),
			PerCase: f.Int("per_case", "Packs in a case", 1, 5000, true), PerPallet: f.Int("per_pallet", "Cases on a pallet", 1, 1000, true), Active: f.Bool("active"),
		}
		if !f.OK() {
			return "", "", nil
		}
		_, err := s.svc.SaveProduct(c.Actor(), id, x)
		return "/products", "Product saved.", err
	})
}

func (s *server) partnerList(c *web.Ctx) error {
	rows, err := s.svc.Partners(false)
	if err != nil {
		return err
	}
	return c.Render("partners", "Partners", rows)
}

func partnerForm(id int64) formPage {
	p := formPage{Title: "Add partner", Action: "/partners/new", Back: "/partners", Fields: []field{
		text("name", "Name", "required"), text("gln", "Location number (GLN, 13 digits)", ""), text("address", "Address", ""), active(),
	}}
	if id != 0 {
		p.Title, p.Action = "Edit partner", fmt.Sprintf("/partners/%d/edit", id)
	}
	return p
}

func (s *server) partnerNew(c *web.Ctx) error {
	return show(c, partnerForm(0), map[string]string{"active": "on"})
}

func (s *server) partnerEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := s.svc.PartnerByID(id)
	if err != nil {
		return err
	}
	return show(c, partnerForm(id), map[string]string{"name": x.Name, "gln": x.GLN, "address": x.Address, "active": web.Checked(x.Active)})
}

func (s *server) partnerSave(c *web.Ctx) error {
	id, err := pathOrNew(c)
	if err != nil {
		return err
	}
	return submit(c, partnerForm(id), func(f *web.Form) (string, string, error) {
		x := domain.Partner{Name: f.Text("name", "Name", 100, true), GLN: f.Text("gln", "Location number", 13, false), Address: f.Text("address", "Address", 200, false), Active: f.Bool("active")}
		if !f.OK() {
			return "", "", nil
		}
		_, err := s.svc.SavePartner(c.Actor(), id, x)
		return "/partners", "Partner saved.", err
	})
}

type alertPage struct {
	F     *web.Form
	Rows  []domain.Alert
	Pager web.Pager
}

func (s *server) alertList(c *web.Ctx) error {
	rows, err := s.svc.Alerts(c.Query("all") == "")
	if err != nil {
		return err
	}
	d := alertPage{F: web.NewForm(map[string]string{"all": c.Query("all")})}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("alerts", "Alerts", d)
}

func (s *server) alertClose(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return act(c, "/alerts", "Alert closed.", func(f *web.Form) error {
		finding := f.Text("finding", "Finding", 300, true)
		if !f.OK() {
			return nil
		}
		return s.svc.CloseAlert(c.Actor(), id, finding)
	})
}

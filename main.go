// Command pharmaceutical-serialization-system issues unique codes for medicine
// packs and follows them through packaging, cases, pallets and shipments.
package main

import (
	"log"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/domain"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/handlers"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/auth"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/web"
	"zenvosoft.com/pharmaceutical-serialization-system/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Pack Serialization",
		Tagline:   "Give every medicine pack its own code, follow it from the printer to the customer, and account for each code of a batch.",
		Accent:    "#0e7490",
		Port:      8087,
		RoleNames: map[string]string{auth.Operator: "Line operator", auth.Supervisor: "Serialization manager"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Check a pack", Path: "/verify", Role: auth.Viewer},
			{Label: "Scan packs", Path: "/scan", Role: auth.Operator},
			{Label: "Batches", Path: "/batches", Role: auth.Viewer},
			{Label: "Packs", Path: "/packs", Role: auth.Viewer},
			{Label: "Cases and pallets", Path: "/containers", Role: auth.Viewer},
			{Label: "Shipments", Path: "/shipments", Role: auth.Viewer},
			{Label: "Alerts", Path: "/alerts", Role: auth.Viewer},
			{Label: "Reconciliation", Path: "/reports/reconciliation", Role: auth.Viewer},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Partners", Path: "/partners", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	handlers.Register(app, domain.New(app.DB, app.Audit))
	return app.Run()
}

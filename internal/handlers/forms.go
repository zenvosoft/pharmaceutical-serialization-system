package handlers

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/domain"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/web"
)

// field is one input of a record form.
type field struct {
	Name, Label, Kind string // an input type, or "choose", "textarea" or "checkbox"
	A, B, C           string // HTML attributes, such as "required" or "min=0"
	Options           []web.Option
}

// formPage is the data of an add or edit page (form.html).
type formPage struct {
	F      *web.Form
	Title  string
	Action string
	Back   string
	Submit string
	Hint   string
	Fields []field
}

func text(name, label, attr string) field {
	return field{Name: name, Label: label, Kind: "text", A: attr}
}

func number(name, label, attr string) field {
	return field{Name: name, Label: label, Kind: "number", A: attr, B: "min=0", C: "step=any"}
}

func date(name, label string) field {
	return field{Name: name, Label: label, Kind: "date", A: "required"}
}

func choice(name, label, attr string, options []web.Option) field {
	return field{Name: name, Label: label, Kind: "choose", A: attr, Options: options}
}

func active() field { return field{Name: "active", Label: "In use", Kind: "checkbox"} }

func show(c *web.Ctx, p formPage, values map[string]string) error {
	p.F = web.NewForm(values)
	return c.Render("form", p.Title, p)
}

// submit runs save on the submitted form. save returns where to go next and
// what to say. Broken rules are shown on the form again.
func submit(c *web.Ctx, p formPage, save func(f *web.Form) (to, message string, err error)) error {
	p.F = c.Form()
	to, message, err := save(p.F)
	if err == nil && p.F.OK() {
		return c.Redirect(to, "ok", message)
	}
	if err != nil && !p.F.Absorb(err) {
		return err
	}
	return c.RenderInvalid("form", p.Title, p)
}

// act runs a small form on a detail page and goes back to that page.
func act(c *web.Ctx, to, message string, run func(f *web.Form) error) error {
	f := c.Form()
	err := run(f)
	if !f.OK() { // name the input problem rather than what followed from it
		return firstFault(f)
	}
	if err != nil {
		return err
	}
	return c.Redirect(to, "ok", message)
}

func firstFault(f *web.Form) error {
	messages := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		messages = append(messages, m)
	}
	sort.Strings(messages)
	return fault.Invalid("", "%s", messages[0])
}

// reason reads the text that explains a correction.
func reason(f *web.Form) string { return f.Text("reason", "Reason", 300, true) }

func queryID(c *web.Ctx, name string) int64 {
	id, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

func queryDate(c *web.Ctx, name string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", c.Query(name), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// period reads from and to. Both days are included. Without dates it is the last
// 30 days.
func period(c *web.Ctx) (from, to time.Time, f *web.Form) {
	last := queryDate(c, "to")
	if last.IsZero() {
		last = domain.Today()
	}
	if from = queryDate(c, "from"); from.IsZero() {
		from = last.AddDate(0, 0, -29)
	}
	return from, last, web.NewForm(map[string]string{"from": web.FormatDate(from), "to": web.FormatDate(last)})
}

// export is the address of the CSV with the filters of the page.
func export(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func fixed(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

func whole[T int | int64](v T) string { return strconv.FormatInt(int64(v), 10) }

func dateText(t time.Time) string { return web.FormatDate(t) }

// stamp formats a time for exports and the API; zero gives "".
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// on runs a small form of a detail page. read collects the input and returns
// the action, which runs only when the input is valid.
func on(c *web.Ctx, page, message string, read func(id int64, f *web.Form) func() error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return act(c, fmt.Sprintf(page, id), message, func(f *web.Form) error {
		if do := read(id, f); f.OK() {
			return do()
		}
		return nil
	})
}

// pathOrNew reads {id}, or 0 on an address without it.
func pathOrNew(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

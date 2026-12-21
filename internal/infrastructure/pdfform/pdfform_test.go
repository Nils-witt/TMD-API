package pdfform_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/pdfform"
)

// report.pdf is a page Gotenberg 9 converted with the marker links of the
// fields lead (page 1) and doctor (page 2) and a plain link on page 1.
func fixture(t *testing.T) []byte {
	t.Helper()

	pdf, err := os.ReadFile("testdata/report.pdf")
	if err != nil {
		t.Fatal(err)
	}

	return pdf
}

var fields = []domain.SignatureField{
	{Name: "lead", Label: "Mission lead", Required: true},
	{Name: "doctor", Label: "Notärztin"},
}

func TestForms_AddSignatureFields(t *testing.T) {
	t.Parallel()

	f := pdfform.New()

	out, err := f.AddSignatureFields(fixture(t), fields)
	if err != nil {
		t.Fatalf("AddSignatureFields: %v", err)
	}

	states, err := f.SignatureFields(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("SignatureFields: %v", err)
	}

	if len(states) != 2 || states["lead"].Signed || states["doctor"].Signed {
		t.Errorf("SignatureFields = %+v, want lead and doctor unsigned", states)
	}

	// The markers are gone: placing the fields again finds none.
	if _, err := f.AddSignatureFields(out, fields[:1]); err == nil || !strings.Contains(err.Error(), "does not place it") {
		t.Errorf("AddSignatureFields on its own output: error = %v, want the field not placed", err)
	}

	ctx := readContext(t, out)
	if n := countLinks(t, ctx); n != 1 {
		t.Errorf("link annotations left = %d, want the plain link only", n)
	}
}

func TestForms_AddSignatureFields_Unplaced(t *testing.T) {
	t.Parallel()

	_, err := pdfform.New().AddSignatureFields(fixture(t), []domain.SignatureField{{Name: "witness", Label: "Witness"}})
	if err == nil || !strings.Contains(err.Error(), `"witness"`) {
		t.Errorf("AddSignatureFields of an unplaced field: error = %v, want it named", err)
	}
}

func TestForms_SignatureFields_Signed(t *testing.T) {
	t.Parallel()

	f := pdfform.New()

	out, err := f.AddSignatureFields(fixture(t), fields)
	if err != nil {
		t.Fatal(err)
	}

	signed := sign(t, out, "lead", "Erika Mustermann", "D:20261221143000+01'00'")

	states, err := f.SignatureFields(bytes.NewReader(signed))
	if err != nil {
		t.Fatalf("SignatureFields: %v", err)
	}

	lead := states["lead"]
	want := time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC)

	if !lead.Signed || lead.SignerName != "Erika Mustermann" || lead.SignedAt == nil || !lead.SignedAt.Equal(want) {
		t.Errorf("lead = %+v, want signed by Erika Mustermann at %v", lead, want)
	}

	if states["doctor"].Signed {
		t.Errorf("doctor = %+v, want unsigned", states["doctor"])
	}
}

func TestForms_SignatureFields_NoForm(t *testing.T) {
	t.Parallel()

	states, err := pdfform.New().SignatureFields(bytes.NewReader(fixture(t)))
	if err != nil || len(states) != 0 {
		t.Errorf("SignatureFields of a PDF without a form = %v, %v; want none", states, err)
	}
}

func TestForms_SignatureFields_NotPDF(t *testing.T) {
	t.Parallel()

	_, err := pdfform.New().SignatureFields(strings.NewReader("%PDF-1.7\nnot really"))
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("SignatureFields of garbage: error = %v, want domain.ErrInvalid", err)
	}
}

func readContext(t *testing.T, pdf []byte) *model.Context {
	t.Helper()

	ctx, err := api.ReadContext(context.Background(), bytes.NewReader(pdf), model.NewStatelessConfiguration())
	if err != nil {
		t.Fatal(err)
	}

	if err := ctx.EnsurePageCount(); err != nil {
		t.Fatal(err)
	}

	return ctx
}

func countLinks(t *testing.T, ctx *model.Context) int {
	t.Helper()

	n := 0

	for page := 1; page <= ctx.PageCount; page++ {
		d, _, _, err := ctx.PageDict(context.Background(), page, false)
		if err != nil {
			t.Fatal(err)
		}

		annots, err := ctx.DereferenceArray(d["Annots"])
		if err != nil {
			t.Fatal(err)
		}

		for _, o := range annots {
			a, err := ctx.DereferenceDict(o)
			if err != nil {
				t.Fatal(err)
			}

			if st := a.NameEntry("Subtype"); st != nil && *st == "Link" {
				n++
			}
		}
	}

	return n
}

// sign stands in for a PDF reader signing the field name: it sets the
// field's value to a signature dictionary without a real signature.
func sign(t *testing.T, pdf []byte, name, signer, at string) []byte {
	t.Helper()

	ctx := readContext(t, pdf)

	catalog, err := ctx.Catalog()
	if err != nil {
		t.Fatal(err)
	}

	form, err := ctx.DereferenceDict(catalog["AcroForm"])
	if err != nil {
		t.Fatal(err)
	}

	list, err := ctx.DereferenceArray(form["Fields"])
	if err != nil {
		t.Fatal(err)
	}

	for _, o := range list {
		field, err := ctx.DereferenceDict(o)
		if err != nil {
			t.Fatal(err)
		}

		if s := field.StringEntry("T"); s == nil || *s != name {
			continue
		}

		sig, err := ctx.IndRefForNewObject(types.Dict{
			"Type": types.Name("Sig"), "Filter": types.Name("Adobe.PPKLite"),
			"Name": types.StringLiteral(signer), "M": types.StringLiteral(at),
		})
		if err != nil {
			t.Fatal(err)
		}

		field.Insert("V", *sig)
	}

	var b bytes.Buffer
	if err := api.WriteContext(context.Background(), ctx, &b); err != nil {
		t.Fatal(err)
	}

	return b.Bytes()
}

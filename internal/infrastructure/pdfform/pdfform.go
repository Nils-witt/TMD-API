// Package pdfform edits and reads the digital signature fields of report PDF
// documents with pdfcpu. It places a report's empty signature fields where
// the rendered page links to their marker URL (domain.SignatureFieldURL) and
// reads which fields a signed document carries a signature in. It does not
// verify signatures cryptographically.
package pdfform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

var _ usecase.PDFForms = (*Forms)(nil)

// maxFieldDepth bounds how deep SignatureFields follows a field's kids, as a
// crafted document may nest them without end.
const maxFieldDepth = 16

// annotationPrint is the annotation flag that prints a widget.
const annotationPrint = 4

// Forms implements usecase.PDFForms.
type Forms struct{}

// New returns a Forms.
func New() *Forms { return &Forms{} }

// marker is a link annotation pointing at a signature field's URL.
type marker struct {
	page  int
	ref   *types.IndirectRef // the annotation, nil if it is a direct object
	index int                // the annotation's position in the page's /Annots
	rect  *types.Rectangle
}

// AddSignatureFields implements usecase.PDFForms. A field covers the union of
// its marker links on the first page that has any, as a box split by
// Chromium may yield several links.
func (f *Forms) AddSignatureFields(pdf []byte, fields []domain.SignatureField) (out []byte, err error) {
	defer recoverError(&err)

	ctx, err := read(bytes.NewReader(pdf))
	if err != nil {
		return nil, err
	}

	names := make(map[string]bool, len(fields))
	for _, fd := range fields {
		names[fd.Name] = true
	}

	markers, err := findMarkers(ctx, names)
	if err != nil {
		return nil, err
	}

	widgets := map[int][]types.Object{}
	refs := make(types.Array, 0, len(fields))

	for _, fd := range fields {
		ref, page, err := addWidget(ctx, fd, markers[fd.Name])
		if err != nil {
			return nil, err
		}

		widgets[page] = append(widgets[page], *ref)
		refs = append(refs, *ref)
	}

	if err := replaceMarkers(ctx, markers, widgets); err != nil {
		return nil, err
	}

	if err := addToAcroForm(ctx, refs); err != nil {
		return nil, err
	}

	var b bytes.Buffer
	if err := api.WriteContext(context.Background(), ctx, &b); err != nil {
		return nil, fmt.Errorf("write PDF: %w", err)
	}

	return b.Bytes(), nil
}

// SignatureFields implements usecase.PDFForms.
func (f *Forms) SignatureFields(r io.ReadSeeker) (states map[string]domain.SignatureFieldState, err error) {
	defer recoverError(&err)

	ctx, err := read(r)
	if err != nil {
		return nil, fmt.Errorf("%w: not a readable PDF document: %w", domain.ErrInvalid, err)
	}

	catalog, err := ctx.Catalog()
	if err != nil {
		return nil, fmt.Errorf("%w: PDF catalog: %w", domain.ErrInvalid, err)
	}

	states = map[string]domain.SignatureFieldState{}

	form, err := dict(ctx, catalog, "AcroForm")
	if err != nil || form == nil {
		return states, err
	}

	fields, err := array(ctx, form, "Fields")
	if err != nil {
		return nil, err
	}

	for _, o := range fields {
		if err := readField(ctx, o, "", 0, states); err != nil {
			return nil, err
		}
	}

	return states, nil
}

// read parses a PDF document without validating it: Chromium's output is
// valid, and a signed upload is only read.
func read(r io.ReadSeeker) (*model.Context, error) {
	ctx, err := api.ReadContext(context.Background(), r, model.NewStatelessConfiguration())
	if err != nil {
		return nil, fmt.Errorf("read PDF: %w", err)
	}

	if err := ctx.EnsurePageCount(); err != nil {
		return nil, fmt.Errorf("read PDF pages: %w", err)
	}

	return ctx, nil
}

// findMarkers returns the marker links of the fields named, by field.
func findMarkers(ctx *model.Context, names map[string]bool) (map[string][]marker, error) {
	out := map[string][]marker{}

	for page := 1; page <= ctx.PageCount; page++ {
		pageDict, _, _, err := ctx.PageDict(context.Background(), page, false)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", page, err)
		}

		annots, err := array(ctx, pageDict, "Annots")
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", page, err)
		}

		for i, o := range annots {
			name, rect, err := markerLink(ctx, o)
			if err != nil {
				return nil, fmt.Errorf("page %d: %w", page, err)
			}

			if !names[name] {
				continue
			}

			m := marker{page: page, index: i, rect: rect}
			if ref, ok := o.(types.IndirectRef); ok {
				m.ref = &ref
			}

			out[name] = append(out[name], m)
		}
	}

	return out, nil
}

// markerLink returns the field name and rectangle of the link annotation o,
// an empty name if o is no marker.
func markerLink(ctx *model.Context, o types.Object) (string, *types.Rectangle, error) {
	annot, err := ctx.DereferenceDict(o)
	if err != nil || annot == nil {
		return "", nil, err
	}

	if subtype := annot.NameEntry("Subtype"); subtype == nil || *subtype != "Link" {
		return "", nil, nil
	}

	action, err := dict(ctx, annot, "A")
	if err != nil || action == nil {
		return "", nil, err
	}

	uriObj, ok := action.Find("URI")
	if !ok {
		return "", nil, nil
	}

	uri, err := text(ctx, uriObj)
	if err != nil {
		return "", nil, err
	}

	name, ok := strings.CutPrefix(uri, domain.SignatureFieldURL(""))
	if !ok {
		return "", nil, nil
	}

	rectArr, err := array(ctx, annot, "Rect")
	if err != nil || len(rectArr) != 4 {
		return "", nil, errors.Join(err, fmt.Errorf("signature field %q: link without a rectangle", name))
	}

	rect, err := ctx.RectForArray(rectArr)
	if err != nil {
		return "", nil, fmt.Errorf("signature field %q: %w", name, err)
	}

	return name, rect, nil
}

// addWidget adds the signature field fd, merged with its widget, covering its
// markers on the first page holding any, and returns it and its page.
func addWidget(ctx *model.Context, fd domain.SignatureField, markers []marker) (*types.IndirectRef, int, error) {
	if len(markers) == 0 {
		return nil, 0, fmt.Errorf("signature field %q: the page does not place it", fd.Name)
	}

	page := markers[0].page
	rect := *markers[0].rect

	for _, m := range markers[1:] {
		if m.page != page {
			continue
		}

		rect.LL.X, rect.LL.Y = math.Min(rect.LL.X, m.rect.LL.X), math.Min(rect.LL.Y, m.rect.LL.Y)
		rect.UR.X, rect.UR.Y = math.Max(rect.UR.X, m.rect.UR.X), math.Max(rect.UR.Y, m.rect.UR.Y)
	}

	pageRef, err := ctx.PageDictIndRef(context.Background(), page)
	if err != nil {
		return nil, 0, fmt.Errorf("signature field %q: page %d: %w", fd.Name, page, err)
	}

	label, err := types.EscapedUTF16String(fd.Label)
	if err != nil {
		return nil, 0, fmt.Errorf("signature field %q: label: %w", fd.Name, err)
	}

	widget := types.Dict{
		"Type":    types.Name("Annot"),
		"Subtype": types.Name("Widget"),
		"FT":      types.Name("Sig"),
		"T":       types.StringLiteral(fd.Name), // ASCII, see domain.ValidSignatureFieldName
		"TU":      types.StringLiteral(*label),
		"Rect":    rect.Array(),
		"F":       types.Integer(annotationPrint),
		"P":       *pageRef,
	}

	ref, err := ctx.IndRefForNewObject(widget)
	if err != nil {
		return nil, 0, fmt.Errorf("signature field %q: %w", fd.Name, err)
	}

	return ref, page, nil
}

// replaceMarkers removes every marker link from its page's /Annots and adds
// the widgets of each page.
func replaceMarkers(ctx *model.Context, markers map[string][]marker, widgets map[int][]types.Object) error {
	drop := map[int]map[int]bool{}

	for _, ms := range markers {
		for _, m := range ms {
			if drop[m.page] == nil {
				drop[m.page] = map[int]bool{}
			}

			drop[m.page][m.index] = true

			if m.ref != nil {
				if err := ctx.DeleteObject(context.Background(), *m.ref); err != nil {
					return fmt.Errorf("remove signature marker: %w", err)
				}
			}
		}
	}

	for page := 1; page <= ctx.PageCount; page++ {
		if drop[page] == nil && widgets[page] == nil {
			continue
		}

		pageDict, _, _, err := ctx.PageDict(context.Background(), page, false)
		if err != nil {
			return fmt.Errorf("page %d: %w", page, err)
		}

		annots, err := array(ctx, pageDict, "Annots")
		if err != nil {
			return fmt.Errorf("page %d: %w", page, err)
		}

		kept := make(types.Array, 0, len(annots)+len(widgets[page]))
		for i, o := range annots {
			if !drop[page][i] {
				kept = append(kept, o)
			}
		}

		kept = append(kept, widgets[page]...)

		// The page gets its own array: an indirect /Annots may be shared.
		pageDict.Update("Annots", kept)
	}

	return nil
}

// addToAcroForm adds the fields refs to the document's interactive form,
// creating it if there is none.
func addToAcroForm(ctx *model.Context, refs types.Array) error {
	catalog, err := ctx.Catalog()
	if err != nil {
		return fmt.Errorf("PDF catalog: %w", err)
	}

	form, err := dict(ctx, catalog, "AcroForm")
	if err != nil {
		return err
	}

	if form == nil {
		catalog.Insert("AcroForm", types.Dict{"Fields": refs})
		return nil
	}

	fields, err := array(ctx, form, "Fields")
	if err != nil {
		return err
	}

	form.Update("Fields", append(fields, refs...))

	return nil
}

// readField records the signature fields of the field o, whose parents'
// names are parent, in states.
func readField(ctx *model.Context, o types.Object, parent string, depth int, states map[string]domain.SignatureFieldState) error {
	if depth > maxFieldDepth {
		return fmt.Errorf("%w: PDF form fields nest deeper than %d", domain.ErrInvalid, maxFieldDepth)
	}

	field, err := ctx.DereferenceDict(o)
	if err != nil || field == nil {
		return err
	}

	name, err := fullName(ctx, field, parent)
	if err != nil {
		return err
	}

	kids, err := array(ctx, field, "Kids")
	if err != nil {
		return err
	}

	for _, kid := range kids {
		if err := readField(ctx, kid, name, depth+1, states); err != nil {
			return err
		}
	}

	if ft := field.NameEntry("FT"); ft == nil || *ft != "Sig" || name == "" {
		return nil
	}

	sig, err := dict(ctx, field, "V")
	if err != nil {
		return err
	}

	states[name] = signatureState(ctx, sig)

	return nil
}

// fullName returns the fully qualified name of field, whose parents' names
// are parent: a field without a partial name (/T) takes its parent's.
func fullName(ctx *model.Context, field types.Dict, parent string) (string, error) {
	t, ok := field.Find("T")
	if !ok {
		return parent, nil
	}

	partial, err := text(ctx, t)
	if err != nil {
		return "", err
	}

	if parent == "" {
		return partial, nil
	}

	return parent + "." + partial, nil
}

// signatureState reads the signature dictionary sig of a field, nil when
// the field is not signed.
func signatureState(ctx *model.Context, sig types.Dict) domain.SignatureFieldState {
	if sig == nil {
		return domain.SignatureFieldState{}
	}

	state := domain.SignatureFieldState{Signed: true, SignerName: optionalText(ctx, sig, "Name")}

	if at, ok := types.DateTime(optionalText(ctx, sig, "M"), true); ok {
		at = at.UTC()
		state.SignedAt = &at
	}

	return state
}

// dict returns the dictionary entry key of d, nil if there is none.
func dict(ctx *model.Context, d types.Dict, key string) (types.Dict, error) {
	o, ok := d.Find(key)
	if !ok {
		return nil, nil
	}

	out, err := ctx.DereferenceDict(o)
	if err != nil {
		return nil, fmt.Errorf("%w: PDF entry %s: %w", domain.ErrInvalid, key, err)
	}

	return out, nil
}

// array returns the array entry key of d, nil if there is none.
func array(ctx *model.Context, d types.Dict, key string) (types.Array, error) {
	o, ok := d.Find(key)
	if !ok {
		return nil, nil
	}

	out, err := ctx.DereferenceArray(o)
	if err != nil {
		return nil, fmt.Errorf("%w: PDF entry %s: %w", domain.ErrInvalid, key, err)
	}

	return out, nil
}

// text returns the text string o.
func text(ctx *model.Context, o types.Object) (string, error) {
	o, err := ctx.Dereference(o)
	if err != nil {
		return "", fmt.Errorf("%w: PDF string: %w", domain.ErrInvalid, err)
	}

	switch s := o.(type) {
	case types.StringLiteral:
		return types.StringLiteralToString(s)
	case types.HexLiteral:
		return types.HexLiteralToString(s)
	default:
		return "", fmt.Errorf("%w: PDF string: got %T", domain.ErrInvalid, o)
	}
}

// optionalText returns the text string entry key of d, empty if there is none
// or it is not a string: a signature's optional entries do not fail reading.
func optionalText(ctx *model.Context, d types.Dict, key string) string {
	o, ok := d.Find(key)
	if !ok {
		return ""
	}

	s, err := text(ctx, o)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(s)
}

// recoverError turns a panic of pdfcpu, which a malformed document may
// cause, into an error.
func recoverError(err *error) {
	if p := recover(); p != nil {
		*err = fmt.Errorf("%w: PDF document could not be processed: %v", domain.ErrInvalid, p)
	}
}

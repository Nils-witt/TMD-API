package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"

	"nilswitt.dev/tmd-api/internal/domain"
)

// maxEmbedBytes bounds the size of everything a report attaches, so a
// conversion fits Gotenberg's request limits and the API's memory.
const maxEmbedBytes = 64 << 20

// reportAttachments returns what the export template's embeds attach to the
// PDF of report, and their record. More than maxEmbedBytes fails with an
// error wrapping domain.ErrInvalid.
func (s *MissionExportService) reportAttachments(report domain.MissionReport, embeds domain.ReportEmbeds) ([]Attachment, []domain.EmbeddedFile, error) {
	attachments := []Attachment{}
	embedded := []domain.EmbeddedFile{}

	var total int64

	add := func(a Attachment, f domain.EmbeddedFile) error {
		total += f.Size
		if total > maxEmbedBytes {
			return fmt.Errorf("%w: the report's embeds exceed %d MiB; narrow the template's file filter", domain.ErrInvalid, maxEmbedBytes>>20)
		}

		attachments = append(attachments, a)
		embedded = append(embedded, f)

		return nil
	}

	data := report.DataContext()

	docs := []struct {
		on   bool
		name string
		doc  map[string]any
	}{
		{embeds.Logbook, domain.EmbedLogbookName, map[string]any{
			"mission": data["mission"], "entries": data["entries"], "exported_at": data["exported_at"], "exported_by": data["exported_by"],
		}},
		{embeds.Tasks, domain.EmbedTasksName, map[string]any{
			"mission": data["mission"], "tasks": data["tasks"], "exported_at": data["exported_at"], "exported_by": data["exported_by"],
		}},
	}
	for _, d := range docs {
		if !d.on {
			continue
		}

		a, f, err := jsonAttachment(d.name, d.doc)
		if err != nil {
			return nil, nil, err
		}

		if err := add(a, f); err != nil {
			return nil, nil, err
		}
	}

	if !embeds.Files {
		return attachments, embedded, nil
	}

	taken := map[string]bool{domain.EmbedLogbookName: true, domain.EmbedTasksName: true}

	for i, e := range report.Entries {
		for _, lf := range report.Files[e.ID] {
			if !embeds.Selects(lf) {
				continue
			}

			f := domain.EmbeddedFile{
				Name: domain.EmbedFileName(i+1, lf.Name, taken), MediaType: lf.MediaType, Size: lf.Size, Digest: lf.Digest,
			}
			a := Attachment{Name: f.Name, MediaType: lf.MediaType, Open: s.openBlob(lf.Digest)}

			if err := add(a, f); err != nil {
				return nil, nil, err
			}
		}
	}

	return attachments, embedded, nil
}

func (s *MissionExportService) openBlob(digest string) func(context.Context) (io.ReadCloser, error) {
	return func(ctx context.Context) (io.ReadCloser, error) {
		r, err := s.src.Blobs.Open(ctx, digest)
		if err != nil {
			return nil, fmt.Errorf("opening blob %s: %w", digest, err)
		}

		return r, nil
	}
}

func jsonAttachment(name string, doc map[string]any) (Attachment, domain.EmbeddedFile, error) {
	content, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return Attachment{}, domain.EmbeddedFile{}, fmt.Errorf("encoding %s: %w", name, err)
	}

	sum := sha256.Sum256(content)
	f := domain.EmbeddedFile{Name: name, MediaType: "application/json", Size: int64(len(content)), Digest: hex.EncodeToString(sum[:])}
	a := Attachment{Name: name, MediaType: f.MediaType, Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(content)), nil
	}}

	return a, f, nil
}

// embedsVar is the template variable embeds: the files the PDF attaches.
func embedsVar(embedded []domain.EmbeddedFile) []map[string]any {
	out := make([]map[string]any, 0, len(embedded))
	for _, f := range embedded {
		out = append(out, map[string]any{"name": f.Name, "media_type": f.MediaType, "size": f.Size})
	}

	return out
}

// signaturePlacer renders the boxes of a report's signature fields: as links
// the PDF's signature fields replace in a final report, as plain boxes in an
// intermediate one, which is not signed.
type signaturePlacer struct {
	fields       []domain.SignatureField
	intermediate bool
	placed       map[string]bool
}

// place is the template function signature(name): the box of the field name,
// which may be placed once.
func (p *signaturePlacer) place(name string) (template.HTML, error) {
	i := -1

	for j, f := range p.fields {
		if f.Name == name {
			i = j
			break
		}
	}

	switch {
	case i < 0:
		return "", fmt.Errorf("signature field %q is not defined by the template", name)
	case p.placed[name]:
		return "", fmt.Errorf("signature field %q is placed twice", name)
	}

	p.placed[name] = true

	return p.box(p.fields[i])
}

// unplaced returns the boxes of the fields the template did not place.
func (p *signaturePlacer) unplaced() ([]template.HTML, error) {
	var out []template.HTML

	for _, f := range p.fields {
		if p.placed[f.Name] {
			continue
		}

		box, err := p.box(f)
		if err != nil {
			return nil, err
		}

		out = append(out, box)
	}

	return out, nil
}

func (p *signaturePlacer) box(f domain.SignatureField) (template.HTML, error) {
	var b bytes.Buffer
	if err := signatureBox.Execute(&b, map[string]any{
		"Name": f.Name, "Label": f.Label, "Link": !p.intermediate, "URL": template.URL(domain.SignatureFieldURL(f.Name)), //nolint:gosec // a constant prefix and a validated field name
	}); err != nil {
		return "", fmt.Errorf("rendering signature field %q: %w", f.Name, err)
	}

	return template.HTML(b.String()), nil //nolint:gosec // rendered by html/template above
}

// signatureBox is a signature field's box. Chromium keeps a link as a link
// annotation covering the box, which PDFForms replaces by the field.
var signatureBox = template.Must(template.New("signature").Parse(
	`{{if .Link}}<a class="tmd-signature" href="{{.URL}}" data-field="{{.Name}}">{{else}}<div class="tmd-signature" data-field="{{.Name}}">{{end}}` +
		`<span>{{.Label}}</span>{{if .Link}}</a>{{else}}</div>{{end}}`))

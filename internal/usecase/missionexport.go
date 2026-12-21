package usecase

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"slices"
	"strings"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

var (
	// ErrPDFUnavailable is returned by an export when no PDF converter is
	// configured (GOTENBERG_URL).
	ErrPDFUnavailable = errors.New("PDF export is not configured")
	// ErrPDFConversion is returned when the PDF converter fails.
	ErrPDFConversion = errors.New("PDF conversion failed")
	// ErrTemplateRender is returned when a template compiles but fails to
	// render a mission.
	ErrTemplateRender = errors.New("template failed to render")
)

// ExportSources are what MissionExportService reads a mission's report from.
type ExportSources struct {
	Missions     MissionRepository
	Logbook      LogbookRepository
	Tasks        TaskRepository
	Blobs        BlobStore
	Catalogs     CatalogRepository
	MissionTypes MissionTypeRepository
	Users        UserRepository
}

// MissionExportService renders missions with export templates as HTML pages
// and converts them to PDF documents.
type MissionExportService struct {
	src       ExportSources
	templates ExportTemplateRepository
	renderer  TemplateRenderer
	pdf       PDFConverter
	forms     PDFForms
	audit     AuditRecorder
	loc       *time.Location
	now       func() time.Time
}

// MissionExportDeps are the dependencies of a MissionExportService.
type MissionExportDeps struct {
	// Sources are what a mission's report is read from.
	Sources   ExportSources
	Templates ExportTemplateRepository
	Renderer  TemplateRenderer
	// PDF converts the rendered pages; nil if none is configured.
	PDF PDFConverter
	// Forms adds the signature fields to final reports.
	Forms PDFForms
	// Audit records the intermediate reports.
	Audit AuditRecorder
	// Location is the time zone the reports show times in.
	Location *time.Location
}

// NewMissionExportService creates a MissionExportService.
func NewMissionExportService(d MissionExportDeps) *MissionExportService {
	return &MissionExportService{
		src: d.Sources, templates: d.Templates, renderer: d.Renderer, pdf: d.PDF, forms: d.Forms, audit: d.Audit, loc: d.Location,
		now: time.Now,
	}
}

// ExportPDF is an exported mission report.
type ExportPDF struct {
	Content []byte
	// Title is the document title, the mission's event.
	Title string
	// Embedded are the files the PDF attaches.
	Embedded []domain.EmbeddedFile
	// SignatureFields are the empty signature fields of a final report's
	// PDF.
	SignatureFields []domain.SignatureField
}

// IntermediateReport renders the active mission with the UUID missionID, in
// any status, with the active export template templateID for the caller as an
// intermediate report and converts it to PDF: is_intermediate is true and
// every page carries a watermark naming when and by whom it was made, and its
// signature fields are boxes without fields, as it is not signed. The PDF
// is not stored; that it was made is recorded in the mission's audit log, and
// a PDF that could not be recorded is not returned. Without a PDF converter it
// fails with ErrPDFUnavailable, a failing one with ErrPDFConversion, a failing
// template with ErrTemplateRender.
func (s *MissionExportService) IntermediateReport(ctx context.Context, missionID, templateID string) (ExportPDF, error) {
	pdf, report, err := s.export(ctx, missionID, templateID, true)
	if err != nil {
		return ExportPDF{}, err
	}

	if err := s.audit.Record(ctx, domain.AuditEntry{
		EntityType: domain.EntityMissions, EntityID: report.Mission.ID, Action: domain.AuditIntermediateReport,
		Changes: map[string]domain.FieldChange{
			"template": {New: templateID},
			"status":   {New: string(report.Mission.Status)},
		},
	}); err != nil {
		return ExportPDF{}, fmt.Errorf("recording intermediate report: %w", err)
	}

	return pdf, nil
}

// ExportReport renders the mission as a final report (is_intermediate false,
// no watermark) with the template's empty signature fields, as
// IntermediateReport does but recording nothing, and also returns the report
// the PDF was rendered from.
func (s *MissionExportService) ExportReport(ctx context.Context, missionID, templateID string) (ExportPDF, domain.MissionReport, error) {
	return s.export(ctx, missionID, templateID, false)
}

func (s *MissionExportService) export(ctx context.Context, missionID, templateID string, intermediate bool) (ExportPDF, domain.MissionReport, error) {
	if s.pdf == nil {
		return ExportPDF{}, domain.MissionReport{}, ErrPDFUnavailable
	}

	if err := requireID(templateID); err != nil {
		return ExportPDF{}, domain.MissionReport{}, fmt.Errorf("%w: template %q does not exist", domain.ErrInvalidReference, templateID)
	}

	t, err := s.templates.Get(ctx, templateID)
	if errors.Is(err, domain.ErrNotFound) {
		return ExportPDF{}, domain.MissionReport{}, fmt.Errorf("%w: template %q does not exist", domain.ErrInvalidReference, templateID)
	}

	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, fmt.Errorf("loading export template %q: %w", templateID, err)
	}

	report, err := s.Report(ctx, missionID)
	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, err
	}

	report.Intermediate = intermediate

	attachments, embedded, err := s.reportAttachments(report, t.Embeds)
	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, err
	}

	page, err := s.renderReport(report, t.Source, t.SignatureFields, embedded)
	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, err
	}

	content, err := s.pdf.Convert(ctx, page, attachments)
	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, fmt.Errorf("%w: %w", ErrPDFConversion, err)
	}

	out := ExportPDF{Content: content, Title: report.Mission.OccurredEvent, Embedded: embedded}

	if !intermediate && len(t.SignatureFields) > 0 {
		if s.forms == nil {
			return ExportPDF{}, domain.MissionReport{}, errors.New("signature fields: no PDF form editor configured")
		}

		out.Content, err = s.forms.AddSignatureFields(content, t.SignatureFields)
		if err != nil {
			return ExportPDF{}, domain.MissionReport{}, fmt.Errorf("%w: adding signature fields: %w", ErrPDFConversion, err)
		}

		out.SignatureFields = t.SignatureFields
	}

	return out, report, nil
}

// TemplatePreview is an unsaved export template a mission is previewed with.
type TemplatePreview struct {
	MissionID string
	Source    string
	// Intermediate previews an intermediate report, with its watermark.
	Intermediate    bool
	Embeds          domain.ReportEmbeds
	SignatureFields []domain.SignatureField
}

// Preview renders the mission with p.MissionID with the unsaved template p as
// the HTML page an export converts: as an intermediate report, with its
// watermark, if p.Intermediate is set, else as a final one. The embeds
// variable lists the files the PDF would attach; none is read.
func (s *MissionExportService) Preview(ctx context.Context, p TemplatePreview) (string, error) {
	if err := checkTemplate(s.renderer, p.Source); err != nil {
		return "", err
	}

	p.Embeds, p.SignatureFields = normalizeEmbeds(p.Embeds), normalizeSignatureFields(p.SignatureFields)
	if err := validateReportContents(p.Embeds, p.SignatureFields); err != nil {
		return "", err
	}

	report, err := s.Report(ctx, p.MissionID)
	if err != nil {
		return "", err
	}

	report.Intermediate = p.Intermediate

	_, embedded, err := s.reportAttachments(report, p.Embeds)
	if err != nil {
		return "", err
	}

	return s.renderReport(report, p.Source, p.SignatureFields, embedded)
}

// watermarkTime is how an intermediate report's watermark shows its time.
const watermarkTime = "2006-01-02 15:04 MST"

// renderReport returns the export page of report rendered with the template
// source src, watermarked if it is an intermediate report. The template
// places the signature fields with signature("name"); the page lists the
// others after the body. embedded are the files the PDF attaches.
func (s *MissionExportService) renderReport(report domain.MissionReport, src string, fields []domain.SignatureField,
	embedded []domain.EmbeddedFile,
) (string, error) {
	vars := report.Context()
	signatures := &signaturePlacer{fields: fields, intermediate: report.Intermediate, placed: map[string]bool{}}
	vars["signature"] = signatures.place
	vars["embeds"] = embedsVar(embedded)

	body, err := s.renderer.Render(src, vars)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTemplateRender, err)
	}

	unplaced, err := signatures.unplaced()
	if err != nil {
		return "", err
	}

	page := map[string]any{
		"Title":      report.Mission.OccurredEvent,
		"Body":       template.HTML(body), //nolint:gosec // the template output is HTML; the page's CSP blocks scripts and loads
		"Signatures": unplaced,
	}
	if report.Intermediate {
		loc := cmp.Or(s.loc, time.UTC)
		page["Watermark"] = map[string]any{
			"At": report.ExportedAt.In(loc).Format(watermarkTime),
			"By": vars["exported_by"],
		}
	}

	var b bytes.Buffer
	if err := exportShell.Execute(&b, page); err != nil {
		return "", fmt.Errorf("rendering export page: %w", err)
	}

	return b.String(), nil
}

// Report gathers the report of the active mission with the UUID missionID,
// made by the actor of ctx.
func (s *MissionExportService) Report(ctx context.Context, missionID string) (domain.MissionReport, error) {
	if err := requireID(missionID); err != nil {
		return domain.MissionReport{}, fmt.Errorf("%w: mission %q does not exist", domain.ErrInvalidReference, missionID)
	}

	m, err := s.src.Missions.Get(ctx, missionID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.MissionReport{}, fmt.Errorf("%w: mission %q does not exist", domain.ErrInvalidReference, missionID)
	}

	if err != nil {
		return domain.MissionReport{}, fmt.Errorf("loading mission %q: %w", missionID, err)
	}

	if err := requireMissionAccess(ctx, m); err != nil {
		return domain.MissionReport{}, err
	}

	actor, _ := domain.ActorFrom(ctx)

	r := domain.MissionReport{
		Mission: m, ExportedAt: s.now(), ExportedBy: actor, Location: s.loc,
		Files: map[string][]domain.LogFile{}, Images: map[string]string{},
		TypeNames: map[string]string{}, UserNames: map[string]string{},
	}
	for _, load := range []func(context.Context, *domain.MissionReport) error{
		s.loadLogbook, s.loadTasks, s.loadTypeNames, s.loadUserNames,
	} {
		if err := load(ctx, &r); err != nil {
			return domain.MissionReport{}, err
		}
	}

	return r, nil
}

// exportPage is the page size of the lists an export reads in full.
const exportPage = MaxPageLimit

// listAll reads every page of list, newest first.
func listAll[T any](ctx context.Context, list func(context.Context, domain.Page) ([]T, error), id func(T) string) ([]T, error) {
	var out []T

	p := domain.Page{Limit: exportPage}
	for {
		items, err := list(ctx, p)
		if err != nil {
			return nil, err
		}

		out = append(out, items...)
		if len(items) < p.Limit {
			return out, nil
		}

		p.Before = id(items[len(items)-1])
	}
}

func (s *MissionExportService) loadLogbook(ctx context.Context, r *domain.MissionReport) error {
	missionID := r.Mission.ID

	entries, err := listAll(ctx, func(ctx context.Context, p domain.Page) ([]domain.LogEntry, error) {
		return s.src.Logbook.ListEntries(ctx, domain.LogFilter{MissionID: missionID, IncludeRevoked: true, Page: p})
	}, func(e domain.LogEntry) string { return e.ID })
	if err != nil {
		return fmt.Errorf("listing log entries: %w", err)
	}

	slices.Reverse(entries)
	r.Entries = entries

	files, err := listAll(ctx, func(ctx context.Context, p domain.Page) ([]domain.LogFile, error) {
		return s.src.Logbook.ListFiles(ctx, domain.LogFilter{MissionID: missionID, IncludeRevoked: true, Page: p})
	}, func(f domain.LogFile) string { return f.ID })
	if err != nil {
		return fmt.Errorf("listing log files: %w", err)
	}

	slices.Reverse(files)

	for _, f := range files {
		r.Files[f.EntryID] = append(r.Files[f.EntryID], f)
		if f.Revoked != nil || !strings.HasPrefix(f.MediaType, "image/") {
			continue
		}

		uri, err := s.dataURI(ctx, f)
		if err != nil {
			return err
		}

		r.Images[f.ID] = uri
	}

	return nil
}

// dataURI returns the content of the image file f as a data URI.
func (s *MissionExportService) dataURI(ctx context.Context, f domain.LogFile) (string, error) {
	content, err := s.src.Blobs.Open(ctx, f.Digest)
	if err != nil {
		return "", fmt.Errorf("opening log file %q: %w", f.ID, err)
	}
	defer func() { _ = content.Close() }()

	var b strings.Builder
	b.WriteString("data:" + f.MediaType + ";base64,")

	enc := base64.NewEncoder(base64.StdEncoding, &b)
	if _, err := io.Copy(enc, content); err != nil {
		return "", fmt.Errorf("reading log file %q: %w", f.ID, err)
	}

	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("encoding log file %q: %w", f.ID, err)
	}

	return b.String(), nil
}

// loadTasks loads the tasks that are not archived: scheduled ones first by
// time, then the others oldest first.
func (s *MissionExportService) loadTasks(ctx context.Context, r *domain.MissionReport) error {
	missionID := r.Mission.ID

	tasks, err := listAll(ctx, func(ctx context.Context, p domain.Page) ([]domain.Task, error) {
		return s.src.Tasks.List(ctx, domain.TaskFilter{MissionID: missionID, Page: p})
	}, func(t domain.Task) string { return t.ID })
	if err != nil {
		return fmt.Errorf("listing tasks: %w", err)
	}

	tasks = slices.DeleteFunc(tasks, func(t domain.Task) bool { return t.ArchivedAt != nil })
	slices.SortStableFunc(tasks, func(a, b domain.Task) int {
		switch {
		case a.ScheduledAt != nil && b.ScheduledAt != nil:
			return cmp.Or(a.ScheduledAt.Compare(*b.ScheduledAt), cmp.Compare(a.ID, b.ID))
		case a.ScheduledAt != nil:
			return -1
		case b.ScheduledAt != nil:
			return 1
		default:
			return cmp.Compare(a.ID, b.ID)
		}
	})
	r.Tasks = tasks

	return nil
}

// loadTypeNames loads the names of the active catalog entries; a deleted one
// is shown by its ID.
func (s *MissionExportService) loadTypeNames(ctx context.Context, r *domain.MissionReport) error {
	for _, kind := range []domain.CatalogKind{domain.CatalogMissionTypeGroups, domain.CatalogLogbookTypes, domain.CatalogFileTypes, domain.CatalogScopes} {
		entries, err := listAll(ctx, func(ctx context.Context, p domain.Page) ([]domain.CatalogEntry, error) {
			return s.src.Catalogs.List(ctx, kind, p)
		}, func(e domain.CatalogEntry) string { return e.ID })
		if err != nil {
			return fmt.Errorf("listing %s: %w", kind, err)
		}

		for _, e := range entries {
			r.TypeNames[e.ID] = e.Name
		}
	}

	types, err := listAll(ctx, s.src.MissionTypes.List, func(t domain.MissionType) string { return t.ID })
	if err != nil {
		return fmt.Errorf("listing mission types: %w", err)
	}

	for _, t := range types {
		r.TypeNames[t.ID] = t.Name
	}

	return nil
}

func (s *MissionExportService) loadUserNames(ctx context.Context, r *domain.MissionReport) error {
	users, err := s.src.Users.List(ctx)
	if err != nil {
		return fmt.Errorf("listing users: %w", err)
	}

	for _, u := range users {
		if u.Username != "" && u.Name != "" {
			r.UserNames[u.Username] = u.Name
		}
	}

	return nil
}

// exportShell is the page an export's body is rendered into: base print styles
// and a policy letting it load nothing but inline styles and data: images and
// run no script, so the PDF converter fetches nothing a template names. The
// body, the template's output, sets its own styles.
var exportShell = template.Must(template.New("export").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>{{.Title}}</title>
<style>
  @page { size: A4; margin: 15mm 15mm 18mm; }
  html { color: #111; background: #fff; }
  body { margin: 0 auto; max-width: 180mm; padding: 12mm 0; font: 10pt/1.4 system-ui, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif; }
  @media print { body { padding: 0; max-width: none; } }
  img { max-width: 100%; }
  /* Fixed, so Chromium repeats it on every printed page, above the body. */
  .intermediate-watermark {
    position: fixed; inset: 0; z-index: 2147483647; pointer-events: none;
    display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 4mm;
    color: rgba(190, 20, 20, 0.2); text-align: center; transform: rotate(-35deg);
    -webkit-print-color-adjust: exact; print-color-adjust: exact;
  }
  .intermediate-watermark strong { font-size: 54pt; font-weight: 700; letter-spacing: 0.04em; white-space: nowrap; }
  .intermediate-watermark span { font-size: 15pt; white-space: nowrap; }
  /* A signature field's box; a final report's PDF puts the field over it. */
  .tmd-signature {
    display: block; box-sizing: border-box; width: 80mm; height: 28mm; margin: 4mm 0; padding: 2mm 3mm;
    border: 0.3mm solid #555; border-radius: 1mm; color: #555; font-size: 8pt; text-decoration: none;
    break-inside: avoid; page-break-inside: avoid;
  }
  .tmd-signatures { margin-top: 10mm; break-inside: avoid; page-break-inside: avoid; }
  .tmd-signatures h2 { font-size: 12pt; margin: 0 0 2mm; }
  .tmd-signatures-list { display: flex; flex-wrap: wrap; gap: 0 8mm; }
</style>
</head>
<body>
{{.Body}}
{{- with .Signatures}}
<section class="tmd-signatures"><h2>Signatures</h2><div class="tmd-signatures-list">{{range .}}{{.}}{{end}}</div></section>
{{- end}}
{{- with .Watermark}}
<div class="intermediate-watermark" aria-hidden="true"><strong>INTERMEDIATE REPORT</strong><span>created {{.At}} by {{.By}}</span></div>
{{- end}}
</body>
</html>
`))

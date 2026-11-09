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

	"github.com/nils-witt/universal-go-api/internal/domain"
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
	loc       *time.Location
	now       func() time.Time
}

// NewMissionExportService creates a MissionExportService rendering with
// renderer, converting to PDF with pdf (nil if none is configured) and showing
// times in loc.
func NewMissionExportService(src ExportSources, templates ExportTemplateRepository, renderer TemplateRenderer,
	pdf PDFConverter, loc *time.Location,
) *MissionExportService {
	return &MissionExportService{src: src, templates: templates, renderer: renderer, pdf: pdf, loc: loc, now: time.Now}
}

// ExportPDF is an exported mission report.
type ExportPDF struct {
	Content []byte
	// Title is the document title, the mission's event.
	Title string
}

// Export renders the active mission with the UUID missionID, in any status,
// with the active export template templateID for the caller and converts it
// to PDF. Without a PDF converter it fails with ErrPDFUnavailable, a failing
// one with ErrPDFConversion, a failing template with ErrTemplateRender.
func (s *MissionExportService) Export(ctx context.Context, missionID, templateID string) (ExportPDF, error) {
	pdf, _, err := s.ExportReport(ctx, missionID, templateID)
	return pdf, err
}

// ExportReport is Export also returning the report the PDF was rendered from.
func (s *MissionExportService) ExportReport(ctx context.Context, missionID, templateID string) (ExportPDF, domain.MissionReport, error) {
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
	page, err := s.renderReport(report, t.Source)
	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, err
	}
	content, err := s.pdf.Convert(ctx, page)
	if err != nil {
		return ExportPDF{}, domain.MissionReport{}, fmt.Errorf("%w: %w", ErrPDFConversion, err)
	}
	return ExportPDF{Content: content, Title: report.Mission.OccurredEvent}, report, nil
}

// Preview renders the mission with missionID with the unsaved template source
// src as the HTML page Export converts.
func (s *MissionExportService) Preview(ctx context.Context, missionID, src string) (string, error) {
	if err := checkTemplate(s.renderer, src); err != nil {
		return "", err
	}
	report, err := s.Report(ctx, missionID)
	if err != nil {
		return "", err
	}
	return s.renderReport(report, src)
}

// renderReport returns the export page of report rendered with the template
// source src.
func (s *MissionExportService) renderReport(report domain.MissionReport, src string) (string, error) {
	body, err := s.renderer.Render(src, report.Context())
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTemplateRender, err)
	}
	var b bytes.Buffer
	if err := exportShell.Execute(&b, map[string]any{
		"Title": report.Mission.OccurredEvent,
		"Body":  template.HTML(body), //nolint:gosec // the template output is HTML; the page's CSP blocks scripts and loads
	}); err != nil {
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
	for _, kind := range []domain.CatalogKind{domain.CatalogMissionTypeGroups, domain.CatalogLogbookTypes, domain.CatalogFileTypes} {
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
</style>
</head>
<body>
{{.Body}}
</body>
</html>
`))

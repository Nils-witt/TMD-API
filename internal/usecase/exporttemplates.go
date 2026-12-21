package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// Export template limits.
const (
	maxExportTemplateName   = 200
	maxExportTemplateSource = 1 << 19
)

// ExportTemplateService manages the templates missions are exported with (see
// MissionExportService).
type ExportTemplateService struct {
	repo     ExportTemplateRepository
	renderer TemplateRenderer
}

// NewExportTemplateService creates an ExportTemplateService checking sources
// with renderer.
func NewExportTemplateService(repo ExportTemplateRepository, renderer TemplateRenderer) *ExportTemplateService {
	return &ExportTemplateService{repo: repo, renderer: renderer}
}

// ExportTemplatePatch is a change of an export template.
type ExportTemplatePatch struct {
	Name            Field[string]
	Source          Field[string]
	Embeds          Field[domain.ReportEmbeds]
	SignatureFields Field[[]domain.SignatureField]
}

// List returns a page of export templates, newest first, and the cursor of the
// next page (empty on the last one).
func (s *ExportTemplateService) List(ctx context.Context, p domain.Page) ([]domain.ExportTemplate, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	list, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing export templates: %w", err)
	}

	list, next := pageOf(list, want, func(t domain.ExportTemplate) string { return t.ID })

	return list, next, nil
}

// Get returns the export template with the UUID id.
func (s *ExportTemplateService) Get(ctx context.Context, id string) (domain.ExportTemplate, error) {
	if err := requireID(id); err != nil {
		return domain.ExportTemplate{}, err
	}

	t, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.ExportTemplate{}, fmt.Errorf("loading export template %q: %w", id, err)
	}

	return t, nil
}

// Create adds an export template. Its source must compile; the file types
// and users its embeds and signature fields name must exist and be active
// (domain.ErrInvalidReference).
func (s *ExportTemplateService) Create(ctx context.Context, t domain.ExportTemplate) (domain.ExportTemplate, error) {
	t = domain.ExportTemplate{
		Name: t.Name, Source: t.Source,
		Embeds: normalizeEmbeds(t.Embeds), SignatureFields: normalizeSignatureFields(t.SignatureFields),
	}
	if err := s.validate(t); err != nil {
		return domain.ExportTemplate{}, err
	}

	t, err := s.repo.Create(ctx, t)
	if err != nil {
		return domain.ExportTemplate{}, fmt.Errorf("creating export template: %w", err)
	}

	return t, nil
}

// Update changes the export template with the UUID id. A new source must
// compile.
func (s *ExportTemplateService) Update(ctx context.Context, id string, p ExportTemplatePatch) (domain.ExportTemplate, error) {
	if err := requireID(id); err != nil {
		return domain.ExportTemplate{}, err
	}

	t, err := s.repo.Update(ctx, id, func(t *domain.ExportTemplate) error {
		p.Name.apply(&t.Name)
		p.Source.apply(&t.Source)

		if p.Embeds.Set {
			t.Embeds = normalizeEmbeds(p.Embeds.Value)
		}

		if p.SignatureFields.Set {
			t.SignatureFields = normalizeSignatureFields(p.SignatureFields.Value)
		}

		return s.validate(*t)
	})
	if err != nil {
		return domain.ExportTemplate{}, fmt.Errorf("updating export template %q: %w", id, err)
	}

	return t, nil
}

// Delete soft-deletes the export template with the UUID id: missions are no
// longer exported with it. Reports made with it keep their PDFs.
func (s *ExportTemplateService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting export template %q: %w", id, err)
	}

	return nil
}

func (s *ExportTemplateService) validate(t domain.ExportTemplate) error {
	if err := checkNotBlank("name", t.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", t.Name, maxExportTemplateName); err != nil {
		return err
	}

	if len(t.Source) > maxExportTemplateSource {
		return fmt.Errorf("%w: source is longer than %d bytes", domain.ErrInvalid, maxExportTemplateSource)
	}

	if err := validateReportContents(t.Embeds, t.SignatureFields); err != nil {
		return err
	}

	return checkTemplate(s.renderer, t.Source)
}

// validateReportContents fails with domain.ErrInvalid unless embeds and
// fields are well formed; whether what they name exists is the repository's
// to check.
func validateReportContents(embeds domain.ReportEmbeds, fields []domain.SignatureField) error {
	if err := embeds.Validate(); err != nil {
		return err
	}

	for _, id := range embeds.FileTypes {
		if !validID(id) {
			return fmt.Errorf("%w: embeds.file_types: %q is not a UUID", domain.ErrInvalidReference, id)
		}
	}

	if err := domain.ValidateSignatureFields(fields); err != nil {
		return err
	}

	for _, f := range fields {
		if f.UserID != "" && !validID(f.UserID) {
			return fmt.Errorf("%w: signature_fields: user %q does not exist", domain.ErrInvalidReference, f.UserID)
		}
	}

	return nil
}

// normalizeEmbeds returns e with its lists lowercased, sorted and without
// duplicates, and without filters when no files are attached.
func normalizeEmbeds(e domain.ReportEmbeds) domain.ReportEmbeds {
	if !e.Files {
		return domain.ReportEmbeds{Logbook: e.Logbook, Tasks: e.Tasks, FileTypes: []string{}, MediaTypes: []string{}}
	}

	e.FileTypes = normalizeList(e.FileTypes)
	e.MediaTypes = normalizeList(e.MediaTypes)

	return e
}

func normalizeList(list []string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, strings.ToLower(strings.TrimSpace(v)))
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// normalizeSignatureFields returns a copy of fields with labels trimmed and
// user IDs lowercased.
func normalizeSignatureFields(fields []domain.SignatureField) []domain.SignatureField {
	out := make([]domain.SignatureField, len(fields))
	for i, f := range fields {
		f.Label = strings.TrimSpace(f.Label)
		f.UserID = strings.ToLower(strings.TrimSpace(f.UserID))
		out[i] = f
	}

	return out
}

// checkTemplate returns domain.ErrInvalid, with where src fails, unless it
// compiles.
func checkTemplate(r TemplateRenderer, src string) error {
	if err := r.Check(src); err != nil {
		return fmt.Errorf("%w: template: %w", domain.ErrInvalid, err)
	}

	return nil
}

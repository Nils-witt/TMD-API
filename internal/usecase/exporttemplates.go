package usecase

import (
	"context"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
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
	Name   Field[string]
	Source Field[string]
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

// Create adds an export template. Its source must compile.
func (s *ExportTemplateService) Create(ctx context.Context, t domain.ExportTemplate) (domain.ExportTemplate, error) {
	t = domain.ExportTemplate{Name: t.Name, Source: t.Source}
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

	return checkTemplate(s.renderer, t.Source)
}

// checkTemplate returns domain.ErrInvalid, with where src fails, unless it
// compiles.
func checkTemplate(r TemplateRenderer, src string) error {
	if err := r.Check(src); err != nil {
		return fmt.Errorf("%w: template: %w", domain.ErrInvalid, err)
	}

	return nil
}

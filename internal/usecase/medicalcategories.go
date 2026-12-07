package usecase

import (
	"context"
	"fmt"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// MedicalCategoryService manages the medical categories.
type MedicalCategoryService struct {
	repo MedicalCategoryRepository
}

// NewMedicalCategoryService creates a MedicalCategoryService.
func NewMedicalCategoryService(repo MedicalCategoryRepository) *MedicalCategoryService {
	return &MedicalCategoryService{repo: repo}
}

// MedicalCategoryPatch is a change of a medical category; an empty ParentID
// moves it to the top level.
type MedicalCategoryPatch struct {
	Name     Field[string]
	ParentID Field[string]
}

// List returns a page of medical categories, newest first, and the cursor of
// the next page (empty on the last one).
func (s *MedicalCategoryService) List(ctx context.Context, p domain.Page) ([]domain.MedicalCategory, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	cs, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing medical categories: %w", err)
	}

	cs, next := pageOf(cs, want, func(c domain.MedicalCategory) string { return c.ID })

	return cs, next, nil
}

// Get returns the medical category with the UUID id.
func (s *MedicalCategoryService) Get(ctx context.Context, id string) (domain.MedicalCategory, error) {
	if err := requireID(id); err != nil {
		return domain.MedicalCategory{}, err
	}

	c, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.MedicalCategory{}, fmt.Errorf("loading medical category %q: %w", id, err)
	}

	return c, nil
}

// Create adds a medical category below the (active) parent c.ParentID, or at
// the top level without one.
func (s *MedicalCategoryService) Create(ctx context.Context, c domain.MedicalCategory) (domain.MedicalCategory, error) {
	c = domain.MedicalCategory{Name: strings.TrimSpace(c.Name), ParentID: c.ParentID}
	if err := validateMedicalCategory(c); err != nil {
		return domain.MedicalCategory{}, err
	}

	c, err := s.repo.Create(ctx, c)
	if err != nil {
		return domain.MedicalCategory{}, fmt.Errorf("creating medical category: %w", err)
	}

	return c, nil
}

// Update changes the medical category with the UUID id. Its new parent must
// be active and not the category itself or below it.
func (s *MedicalCategoryService) Update(ctx context.Context, id string, p MedicalCategoryPatch) (domain.MedicalCategory, error) {
	if err := requireID(id); err != nil {
		return domain.MedicalCategory{}, err
	}

	c, err := s.repo.Update(ctx, id, func(c *domain.MedicalCategory) error {
		p.Name.apply(&c.Name)
		p.ParentID.apply(&c.ParentID)

		c.Name = strings.TrimSpace(c.Name)
		if c.ParentID == c.ID {
			return fmt.Errorf("%w: a medical category cannot be its own parent", domain.ErrInvalid)
		}

		return validateMedicalCategory(*c)
	})
	if err != nil {
		return domain.MedicalCategory{}, fmt.Errorf("updating medical category %q: %w", id, err)
	}

	return c, nil
}

// Delete soft-deletes the medical category with the UUID id, which must have
// no active children. Patients keep their reference to it.
func (s *MedicalCategoryService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting medical category %q: %w", id, err)
	}

	return nil
}

func validateMedicalCategory(c domain.MedicalCategory) error {
	if err := checkNotBlank("name", c.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", c.Name, domain.MaxMedicalCategoryNameLength); err != nil {
		return err
	}

	return checkRef("parent_id", c.ParentID)
}

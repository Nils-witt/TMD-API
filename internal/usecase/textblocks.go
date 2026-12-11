package usecase

import (
	"context"
	"fmt"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// TextBlockService manages the text blocks of the logbook.
type TextBlockService struct {
	repo TextBlockRepository
}

// NewTextBlockService creates a TextBlockService.
func NewTextBlockService(repo TextBlockRepository) *TextBlockService {
	return &TextBlockService{repo: repo}
}

// TextBlockPatch is a change of a text block; an empty LogbookTypeID removes
// its logbook type.
type TextBlockPatch struct {
	Name          Field[string]
	Text          Field[string]
	LogbookTypeID Field[string]
}

// List returns a page of text blocks, newest first, and the cursor of the
// next page (empty on the last one).
func (s *TextBlockService) List(ctx context.Context, p domain.Page) ([]domain.TextBlock, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	bs, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing text blocks: %w", err)
	}

	bs, next := pageOf(bs, want, func(b domain.TextBlock) string { return b.ID })

	return bs, next, nil
}

// Get returns the text block with the UUID id.
func (s *TextBlockService) Get(ctx context.Context, id string) (domain.TextBlock, error) {
	if err := requireID(id); err != nil {
		return domain.TextBlock{}, err
	}

	b, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.TextBlock{}, fmt.Errorf("loading text block %q: %w", id, err)
	}

	return b, nil
}

// Create adds a text block; its logbook type, if any, must be active.
func (s *TextBlockService) Create(ctx context.Context, b domain.TextBlock) (domain.TextBlock, error) {
	b = domain.TextBlock{Name: strings.TrimSpace(b.Name), Text: b.Text, LogbookTypeID: b.LogbookTypeID}
	if err := validateTextBlock(b); err != nil {
		return domain.TextBlock{}, err
	}

	b, err := s.repo.Create(ctx, b)
	if err != nil {
		return domain.TextBlock{}, fmt.Errorf("creating text block: %w", err)
	}

	return b, nil
}

// Update changes the text block with the UUID id; a new logbook type must be
// active.
func (s *TextBlockService) Update(ctx context.Context, id string, p TextBlockPatch) (domain.TextBlock, error) {
	if err := requireID(id); err != nil {
		return domain.TextBlock{}, err
	}

	b, err := s.repo.Update(ctx, id, func(b *domain.TextBlock) error {
		p.applyTo(b)

		return validateTextBlock(*b)
	})
	if err != nil {
		return domain.TextBlock{}, fmt.Errorf("updating text block %q: %w", id, err)
	}

	return b, nil
}

// Delete soft-deletes the text block with the UUID id. Entries written with
// it keep their text.
func (s *TextBlockService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting text block %q: %w", id, err)
	}

	return nil
}

func (p TextBlockPatch) applyTo(b *domain.TextBlock) {
	p.Name.apply(&b.Name)
	p.Text.apply(&b.Text)
	p.LogbookTypeID.apply(&b.LogbookTypeID)
	b.Name = strings.TrimSpace(b.Name)
}

func validateTextBlock(b domain.TextBlock) error {
	if err := checkNotBlank("name", b.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", b.Name, domain.MaxTextBlockNameLength); err != nil {
		return err
	}

	if err := checkNotBlank("text", b.Text); err != nil {
		return err
	}

	if err := checkMaxLen("text", b.Text, domain.MaxTextBlockTextLength); err != nil {
		return err
	}

	return checkRef("logbook_type_id", b.LogbookTypeID)
}

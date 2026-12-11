package domain

// Limits of a text block.
const (
	MaxTextBlockNameLength = 200
	MaxTextBlockTextLength = 10000
)

// TextBlock is an admin defined text the logbook's /block command inserts
// into an entry. LogbookTypeID, empty for none, is the logbook type the entry
// form selects with it. Names are unique case-insensitively among the active
// blocks.
type TextBlock struct {
	ID            string
	Name          string
	Text          string
	LogbookTypeID string
	Meta
}

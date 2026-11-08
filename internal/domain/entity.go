package domain

import "time"

// Meta is the bookkeeping every entity carries. It is maintained by the
// persistence layer from the acting user (see WithActor).
type Meta struct {
	CreatedAt time.Time
	CreatedBy string
	UpdatedAt time.Time
	UpdatedBy string
}

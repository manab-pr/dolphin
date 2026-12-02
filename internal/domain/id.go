package domain

import (
	"uuid"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// ID identifies an entity. IDs are UUIDv7, so they sort by creation time.
type ID = uuid.UUID

// NewID returns a new time-ordered ID.
func NewID() ID { return uuid.NewV7() }

// ParseID parses the canonical text form of an ID.
func ParseID(s string) (ID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return ID{}, Invalidf(errmsg.InvalidID, s)
	}
	return id, nil
}

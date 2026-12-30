package postgres

import "time"

// catalog is what seeding has to know about the schema.
type catalog struct {
	types map[int64]dataType
	today time.Time
}

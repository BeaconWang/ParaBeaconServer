package model

import (
	"time"

	"github.com/google/uuid"
)

type FlightLog struct {
	ID         uuid.UUID  `gorm:"type:uuid;primaryKey"`
	UserID     uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_flight_log_identity,priority:1;index"`
	StartedAt  time.Time  `gorm:"not null;uniqueIndex:idx_flight_log_identity,priority:2;index"`
	PointCount int        `gorm:"not null;uniqueIndex:idx_flight_log_identity,priority:3"`
	Data       string     `gorm:"type:jsonb;not null"`
	ArchiveID  *uuid.UUID `gorm:"type:uuid;uniqueIndex" json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
}

// FlightLogIdentity identifies one stored flight record without transferring
// its (potentially large) tracklog payload. A flight is uniquely identified per
// account by its start time and point count, which is exactly the tuple the
// clients use for duplicate detection, so identity lists let a client compute
// the incremental delta of records it still has to upload.
type FlightLogIdentity struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	StartedAt  time.Time `gorm:"not null" json:"-"`
	PointCount int       `gorm:"not null" json:"point_count"`
}

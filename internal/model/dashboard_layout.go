package model

import (
	"time"

	"github.com/google/uuid"
)

// DashboardLayout is a dashboard configuration ("layout") a pilot uploaded to
// the server so it can be restored on another device.
//
// Bundle holds the portable dashboard bundle produced by the client, i.e. the
// same JSON document that a `.pblayout` file contains
// (`format`/`version`/`gridSize`/`currentPage`/`pages`). It is stored verbatim
// (as text) after validation so a download can be applied by the client without
// any server-side transformation. Page metadata (count/titles) is derived from
// the bundle on read instead of being duplicated in a column.
type DashboardLayout struct {
	UserID     uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	ClientID   string    `gorm:"size:64;primaryKey" json:"id"`
	Name       string    `gorm:"size:60;not null" json:"name"`
	Bundle     string    `gorm:"type:text;not null" json:"-"`
	ApplyCount int64     `gorm:"not null;default:0" json:"-"`
	CreatedAt  time.Time `gorm:"not null;autoCreateTime:false" json:"created_at"`
	UpdatedAt  time.Time `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

// DashboardLayoutWithOwner is a stored layout joined with the account details
// of the pilot who uploaded it, used for the cross-account layout listing.
type DashboardLayoutWithOwner struct {
	DashboardLayout
	OwnerUsername    string
	OwnerDisplayName string
	LikeCount        int64
	LikedByMe        bool
}

// DashboardLayoutLike records that one account liked a published layout.
//
// A layout is identified by (owner_user_id, client_id) because client ids are
// only unique per account. The composite primary key makes liking idempotent.
type DashboardLayoutLike struct {
	UserID      uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	OwnerUserID uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	ClientID    string    `gorm:"size:64;primaryKey" json:"-"`
	CreatedAt   time.Time `gorm:"not null;autoCreateTime" json:"-"`
}

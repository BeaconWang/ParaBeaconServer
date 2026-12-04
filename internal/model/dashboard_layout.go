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
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	ClientID  string    `gorm:"size:64;primaryKey" json:"id"`
	Name      string    `gorm:"size:60;not null" json:"name"`
	Bundle    string    `gorm:"type:text;not null" json:"-"`
	CreatedAt time.Time `gorm:"not null;autoCreateTime:false" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

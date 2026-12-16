package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// maxDashboardLayoutRows mirrors service.MaxDashboardLayouts. It is
	// duplicated here (as +1 for over-quota detection) to keep the repository
	// free of service imports.
	maxDashboardLayoutRows = 51
	// maxDashboardLayoutListRows caps the cross-account listing so one request
	// cannot return the whole instance.
	maxDashboardLayoutListRows = 200
)

type DashboardLayoutRepository interface {
	// List returns the caller's layouts, or every account's layouts when
	// published is true, newest first. [query] filters on owner and layout
	// text (an empty query lists everything).
	List(ctx context.Context, userID uuid.UUID, published bool, query string) ([]model.DashboardLayoutWithOwner, error)
	Get(ctx context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error)
	// GetByOwner reads a layout owned by the account with [owner] username, so
	// the published listing can open any pilot's layout.
	GetByOwner(ctx context.Context, owner, clientID string) (*model.DashboardLayout, error)
	Count(ctx context.Context, userID uuid.UUID) (int64, error)
	Save(ctx context.Context, layout model.DashboardLayout) error
	Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (bool, error)
	Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error)
	// Like adds the caller's like for a layout; liking twice is a no-op.
	Like(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) error
	// Unlike removes the caller's like for a layout, if present.
	Unlike(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) error
	// DeleteLikes removes every like recorded for a deleted layout.
	DeleteLikes(ctx context.Context, ownerUserID uuid.UUID, clientID string) error
	// LikeStats returns the total like count and whether userID liked it.
	LikeStats(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) (int64, bool, error)
	// IncrementApply atomically adds one to the layout's apply count.
	IncrementApply(ctx context.Context, ownerUserID uuid.UUID, clientID string) error
}

type GormDashboardLayoutRepository struct {
	db *gorm.DB
}

func NewDashboardLayoutRepository(db *gorm.DB) *GormDashboardLayoutRepository {
	return &GormDashboardLayoutRepository{db: db}
}

func (r *GormDashboardLayoutRepository) List(ctx context.Context, userID uuid.UUID, published bool, query string) ([]model.DashboardLayoutWithOwner, error) {
	records := make([]model.DashboardLayoutWithOwner, 0)
	likeCountExpr := `(
		SELECT COUNT(*) FROM dashboard_layout_likes likes
		WHERE likes.owner_user_id = dashboard_layouts.user_id
		  AND likes.client_id = dashboard_layouts.client_id
	)`
	likeCountSQL := likeCountExpr + ` AS like_count`
	likedByMeSQL := `EXISTS (
		SELECT 1 FROM dashboard_layout_likes mine
		WHERE mine.owner_user_id = dashboard_layouts.user_id
		  AND mine.client_id = dashboard_layouts.client_id
		  AND mine.user_id = ?
	) AS liked_by_me`
	statement := r.db.WithContext(ctx).
		Table("dashboard_layouts").
		Select(
			"dashboard_layouts.*, users.username AS owner_username, "+
				"users.display_name AS owner_display_name, "+
				likeCountSQL+", "+likedByMeSQL,
			userID,
		).
		Joins("JOIN users ON users.id = dashboard_layouts.user_id")
	limit := maxDashboardLayoutRows
	if published {
		limit = maxDashboardLayoutListRows
	} else {
		statement = statement.Where("dashboard_layouts.user_id = ?", userID)
	}
	if query != "" {
		// POSITION avoids wildcard escaping mistakes: the search term is matched
		// literally, case-insensitively, against the owner and the stored text.
		statement = statement.Where(
			`POSITION(lower(?) IN lower(users.username)) > 0 OR `+
				`POSITION(lower(?) IN lower(users.display_name)) > 0 OR `+
				`POSITION(lower(?) IN lower(dashboard_layouts.name)) > 0 OR `+
				`POSITION(lower(?) IN lower(dashboard_layouts.bundle)) > 0`,
			query, query, query, query,
		)
	}
	// The caller's own layouts sort first so they stay pinned above other
	// pilots' layouts even when the listing hits its row cap.
	// Rank published layouts by score = apply_count + like_count * 10.
	if err := statement.
		Order(fmt.Sprintf(
			"CASE WHEN dashboard_layouts.user_id = '%s' THEN 0 ELSE 1 END",
			userID.String(),
		)).
		Order(fmt.Sprintf(
			"(%s * 10 + dashboard_layouts.apply_count) DESC",
			likeCountExpr,
		)).
		Order("dashboard_layouts.updated_at DESC, dashboard_layouts.client_id ASC").
		Limit(limit).
		Find(&records).Error; err != nil {
		return nil, err
	}
	return records, nil
}

func (r *GormDashboardLayoutRepository) Like(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) error {
	like := model.DashboardLayoutLike{
		UserID:      userID,
		OwnerUserID: ownerUserID,
		ClientID:    clientID,
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&like).Error
}

func (r *GormDashboardLayoutRepository) Unlike(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) error {
	return r.db.WithContext(ctx).
		Where("user_id = ? AND owner_user_id = ? AND client_id = ?", userID, ownerUserID, clientID).
		Delete(&model.DashboardLayoutLike{}).Error
}

func (r *GormDashboardLayoutRepository) DeleteLikes(ctx context.Context, ownerUserID uuid.UUID, clientID string) error {
	return r.db.WithContext(ctx).
		Where("owner_user_id = ? AND client_id = ?", ownerUserID, clientID).
		Delete(&model.DashboardLayoutLike{}).Error
}

func (r *GormDashboardLayoutRepository) LikeStats(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) (int64, bool, error) {
	var count int64
	if err := r.db.WithContext(ctx).
		Model(&model.DashboardLayoutLike{}).
		Where("owner_user_id = ? AND client_id = ?", ownerUserID, clientID).
		Count(&count).Error; err != nil {
		return 0, false, err
	}
	var mine int64
	if err := r.db.WithContext(ctx).
		Model(&model.DashboardLayoutLike{}).
		Where("user_id = ? AND owner_user_id = ? AND client_id = ?", userID, ownerUserID, clientID).
		Count(&mine).Error; err != nil {
		return 0, false, err
	}
	return count, mine > 0, nil
}

func (r *GormDashboardLayoutRepository) IncrementApply(ctx context.Context, ownerUserID uuid.UUID, clientID string) error {
	return r.db.WithContext(ctx).
		Model(&model.DashboardLayout{}).
		Where("user_id = ? AND client_id = ?", ownerUserID, clientID).
		UpdateColumn("apply_count", gorm.Expr("apply_count + 1")).Error
}

func (r *GormDashboardLayoutRepository) Get(ctx context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error) {
	var layout model.DashboardLayout
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND client_id = ?", userID, clientID).
		First(&layout).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &layout, nil
}

func (r *GormDashboardLayoutRepository) GetByOwner(ctx context.Context, owner, clientID string) (*model.DashboardLayout, error) {
	var layout model.DashboardLayout
	err := r.db.WithContext(ctx).
		Model(&model.DashboardLayout{}).
		Joins("JOIN users ON users.id = dashboard_layouts.user_id").
		Where("lower(users.username) = lower(?) AND dashboard_layouts.client_id = ?", owner, clientID).
		First(&layout).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &layout, nil
}

func (r *GormDashboardLayoutRepository) Count(ctx context.Context, userID uuid.UUID) (int64, error) {
	var count int64
	if err := r.db.WithContext(ctx).
		Model(&model.DashboardLayout{}).
		Where("user_id = ?", userID).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (r *GormDashboardLayoutRepository) Save(ctx context.Context, layout model.DashboardLayout) error {
	layout.UpdatedAt = time.Now().UTC()
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "client_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "bundle", "updated_at"}),
	}).Create(&layout).Error
}

func (r *GormDashboardLayoutRepository) Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (bool, error) {
	result := r.db.WithContext(ctx).
		Model(&model.DashboardLayout{}).
		Where("user_id = ? AND client_id = ?", userID, clientID).
		Updates(map[string]any{"name": name, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func (r *GormDashboardLayoutRepository) Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error) {
	result := r.db.WithContext(ctx).
		Where("user_id = ? AND client_id = ?", userID, clientID).
		Delete(&model.DashboardLayout{})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

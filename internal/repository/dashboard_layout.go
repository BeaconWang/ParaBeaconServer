package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// maxDashboardLayoutRows mirrors service.MaxDashboardLayouts. It is duplicated
// here (as +1 for over-quota detection) to keep the repository free of service
// imports.
const maxDashboardLayoutRows = 51

type DashboardLayoutRepository interface {
	List(ctx context.Context, userID uuid.UUID) ([]model.DashboardLayout, error)
	Get(ctx context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error)
	Count(ctx context.Context, userID uuid.UUID) (int64, error)
	Save(ctx context.Context, layout model.DashboardLayout) error
	Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (bool, error)
	Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error)
}

type GormDashboardLayoutRepository struct {
	db *gorm.DB
}

func NewDashboardLayoutRepository(db *gorm.DB) *GormDashboardLayoutRepository {
	return &GormDashboardLayoutRepository{db: db}
}

func (r *GormDashboardLayoutRepository) List(ctx context.Context, userID uuid.UUID) ([]model.DashboardLayout, error) {
	layouts := make([]model.DashboardLayout, 0)
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Order("updated_at DESC, client_id ASC").
		Limit(maxDashboardLayoutRows).
		Find(&layouts).Error; err != nil {
		return nil, err
	}
	return layouts, nil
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

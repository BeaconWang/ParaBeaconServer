package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/model"
)

var (
	// ErrInvalidDashboardLayout reports a layout payload (or id/name) that does
	// not satisfy the portable dashboard bundle contract.
	ErrInvalidDashboardLayout = errors.New("invalid dashboard layout")
	// ErrDashboardLayoutLimit reports that the per-user layout quota is full.
	ErrDashboardLayoutLimit = errors.New("dashboard layout limit reached")
)

const (
	// MaxDashboardLayouts caps how many layouts one account may store.
	MaxDashboardLayouts = 50
	// MaxDashboardBundleBytes caps the serialized bundle size (matches the
	// client's `.pblayout` import limit).
	MaxDashboardBundleBytes = 5 << 20
	MaxDashboardPages       = 100
	MaxDashboardControls    = 5000

	maxDashboardLayoutIDRunes   = 64
	maxDashboardLayoutNameRunes = 60
	maxDashboardPageIDRunes     = 128
	maxDashboardTokenRunes      = 128
	maxDashboardPageTitleRunes  = 256
	maxDashboardSettingRunes    = 4096
	maxDashboardSettings        = 256

	dashboardBundleFormat  = "parabeacon.dashboard"
	dashboardBundleVersion = 1
)

// DashboardLayoutSummary describes a stored layout without transferring the
// (potentially large) bundle. PageTitles follows page order and contains an
// empty string for pages the user never titled.
type DashboardLayoutSummary struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	GridSize   float64   `json:"grid_size"`
	PageCount  int       `json:"page_count"`
	PageTitles []string  `json:"page_titles"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// DashboardLayoutDetail is a summary plus the portable bundle itself.
type DashboardLayoutDetail struct {
	DashboardLayoutSummary
	Bundle json.RawMessage `json:"bundle"`
}

type DashboardLayoutRepository interface {
	List(ctx context.Context, userID uuid.UUID) ([]model.DashboardLayout, error)
	Get(ctx context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error)
	Count(ctx context.Context, userID uuid.UUID) (int64, error)
	Save(ctx context.Context, layout model.DashboardLayout) error
	Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (bool, error)
	Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error)
}

type DashboardLayoutService struct {
	layouts DashboardLayoutRepository
}

func NewDashboardLayoutService(layouts DashboardLayoutRepository) *DashboardLayoutService {
	return &DashboardLayoutService{layouts: layouts}
}

func (s *DashboardLayoutService) List(ctx context.Context, userID uuid.UUID) ([]DashboardLayoutSummary, error) {
	if userID == uuid.Nil {
		return nil, ErrInvalidDashboardLayout
	}
	stored, err := s.layouts.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(stored) > MaxDashboardLayouts {
		return nil, ErrInvalidDashboardLayout
	}
	summaries := make([]DashboardLayoutSummary, 0, len(stored))
	for _, layout := range stored {
		summary := summarizeDashboardLayout(layout)
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

func (s *DashboardLayoutService) Get(ctx context.Context, userID uuid.UUID, clientID string) (*DashboardLayoutDetail, error) {
	if userID == uuid.Nil || !validDashboardLayoutID(clientID) {
		return nil, ErrInvalidDashboardLayout
	}
	layout, err := s.layouts.Get(ctx, userID, clientID)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, nil
	}
	summary := summarizeDashboardLayout(*layout)
	return &DashboardLayoutDetail{
		DashboardLayoutSummary: summary,
		Bundle:                 json.RawMessage(layout.Bundle),
	}, nil
}

// Save creates or replaces a layout owned by userID. The client-generated id
// makes re-uploading the same local layout idempotent.
func (s *DashboardLayoutService) Save(ctx context.Context, userID uuid.UUID, clientID, name string, bundle json.RawMessage, now time.Time) (DashboardLayoutSummary, error) {
	if userID == uuid.Nil || !validDashboardLayoutID(clientID) {
		return DashboardLayoutSummary{}, ErrInvalidDashboardLayout
	}
	normalizedName, ok := normalizeDashboardLayoutName(name)
	if !ok {
		return DashboardLayoutSummary{}, ErrInvalidDashboardLayout
	}
	gridSize, pageTitles, err := validateDashboardBundle(bundle)
	if err != nil {
		return DashboardLayoutSummary{}, err
	}

	existing, err := s.layouts.Get(ctx, userID, clientID)
	if err != nil {
		return DashboardLayoutSummary{}, err
	}
	if existing == nil {
		count, err := s.layouts.Count(ctx, userID)
		if err != nil {
			return DashboardLayoutSummary{}, err
		}
		if count >= MaxDashboardLayouts {
			return DashboardLayoutSummary{}, ErrDashboardLayoutLimit
		}
	}

	timestamp := now.UTC()
	layout := model.DashboardLayout{
		UserID:   userID,
		ClientID: clientID,
		Name:     normalizedName,
		Bundle:   string(bundle),
	}
	if existing != nil {
		layout.CreatedAt = existing.CreatedAt
	} else {
		layout.CreatedAt = timestamp
	}
	if err := s.layouts.Save(ctx, layout); err != nil {
		return DashboardLayoutSummary{}, err
	}
	return DashboardLayoutSummary{
		ID:         clientID,
		Name:       normalizedName,
		GridSize:   gridSize,
		PageCount:  len(pageTitles),
		PageTitles: pageTitles,
		CreatedAt:  layout.CreatedAt,
		UpdatedAt:  timestamp,
	}, nil
}

func (s *DashboardLayoutService) Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (*DashboardLayoutSummary, error) {
	if userID == uuid.Nil || !validDashboardLayoutID(clientID) {
		return nil, ErrInvalidDashboardLayout
	}
	normalizedName, ok := normalizeDashboardLayoutName(name)
	if !ok {
		return nil, ErrInvalidDashboardLayout
	}
	found, err := s.layouts.Rename(ctx, userID, clientID, normalizedName)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	layout, err := s.layouts.Get(ctx, userID, clientID)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, nil
	}
	summary := summarizeDashboardLayout(*layout)
	return &summary, nil
}

func (s *DashboardLayoutService) Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error) {
	if userID == uuid.Nil || !validDashboardLayoutID(clientID) {
		return false, ErrInvalidDashboardLayout
	}
	return s.layouts.Delete(ctx, userID, clientID)
}

func summarizeDashboardLayout(layout model.DashboardLayout) DashboardLayoutSummary {
	summary := DashboardLayoutSummary{
		ID:         layout.ClientID,
		Name:       layout.Name,
		CreatedAt:  layout.CreatedAt,
		UpdatedAt:  layout.UpdatedAt,
		PageTitles: []string{},
	}
	gridSize, pageTitles, err := validateDashboardBundle(
		json.RawMessage(layout.Bundle),
	)
	if err != nil {
		// A stored layout that no longer validates is still listed so the user
		// can delete it, but without page details.
		return summary
	}
	summary.GridSize = gridSize
	summary.PageCount = len(pageTitles)
	summary.PageTitles = pageTitles
	return summary
}

type dashboardBundleDocument struct {
	Format      string                `json:"format"`
	Version     int                   `json:"version"`
	GridSize    float64               `json:"gridSize"`
	CurrentPage *int                  `json:"currentPage"`
	Pages       []dashboardBundlePage `json:"pages"`
}

type dashboardBundlePage struct {
	ID            string                   `json:"id"`
	Title         *string                  `json:"title"`
	IconCodePoint *int                     `json:"iconCodePoint"`
	Controls      []dashboardBundleControl `json:"controls"`
}

type dashboardBundleControl struct {
	InstanceID string         `json:"instanceId"`
	TypeID     string         `json:"typeId"`
	Col        *float64       `json:"col"`
	Row        *float64       `json:"row"`
	Cols       *float64       `json:"cols"`
	Rows       *float64       `json:"rows"`
	Settings   map[string]any `json:"settings"`
}

// validateDashboardBundle enforces the portable dashboard bundle contract that
// the client's importer also applies, and returns the grid size plus the page
// titles in page order.
func validateDashboardBundle(bundle json.RawMessage) (float64, []string, error) {
	if len(bundle) == 0 || len(bundle) > MaxDashboardBundleBytes || !json.Valid(bundle) {
		return 0, nil, ErrInvalidDashboardLayout
	}
	decoder := json.NewDecoder(bytes.NewReader(bundle))
	var document dashboardBundleDocument
	if err := decoder.Decode(&document); err != nil {
		return 0, nil, ErrInvalidDashboardLayout
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return 0, nil, ErrInvalidDashboardLayout
	}
	if document.Format != dashboardBundleFormat ||
		document.Version != dashboardBundleVersion ||
		!finiteInRange(document.GridSize, 16, 120) ||
		len(document.Pages) == 0 ||
		len(document.Pages) > MaxDashboardPages {
		return 0, nil, ErrInvalidDashboardLayout
	}
	if document.CurrentPage != nil &&
		(*document.CurrentPage < 0 || *document.CurrentPage >= len(document.Pages)) {
		return 0, nil, ErrInvalidDashboardLayout
	}

	pageIDs := make(map[string]struct{}, len(document.Pages))
	controlIDs := make(map[string]struct{})
	titles := make([]string, 0, len(document.Pages))
	totalControls := 0
	for _, page := range document.Pages {
		if !validDashboardToken(page.ID, maxDashboardPageIDRunes) {
			return 0, nil, ErrInvalidDashboardLayout
		}
		if _, exists := pageIDs[page.ID]; exists {
			return 0, nil, ErrInvalidDashboardLayout
		}
		pageIDs[page.ID] = struct{}{}

		title := ""
		if page.Title != nil {
			if len([]rune(*page.Title)) > maxDashboardPageTitleRunes || hasControl(*page.Title) {
				return 0, nil, ErrInvalidDashboardLayout
			}
			title = *page.Title
		}
		titles = append(titles, title)
		if page.IconCodePoint != nil && (*page.IconCodePoint < 0 || *page.IconCodePoint > 0x10FFFF) {
			return 0, nil, ErrInvalidDashboardLayout
		}

		totalControls += len(page.Controls)
		if len(page.Controls) > MaxDashboardControls || totalControls > MaxDashboardControls {
			return 0, nil, ErrInvalidDashboardLayout
		}
		for _, control := range page.Controls {
			if !validDashboardControl(control, controlIDs) {
				return 0, nil, ErrInvalidDashboardLayout
			}
			controlIDs[control.InstanceID] = struct{}{}
		}
	}
	return document.GridSize, titles, nil
}

func validDashboardControl(control dashboardBundleControl, seen map[string]struct{}) bool {
	if !validDashboardToken(control.InstanceID, maxDashboardTokenRunes) {
		return false
	}
	if _, exists := seen[control.InstanceID]; exists {
		return false
	}
	if !validDashboardToken(control.TypeID, maxDashboardTokenRunes) {
		return false
	}
	if !validDashboardGeometry(control.Col, -10000, 10000) ||
		!validDashboardGeometry(control.Row, -10000, 10000) ||
		!validDashboardGeometry(control.Cols, 1, 10000) ||
		!validDashboardGeometry(control.Rows, 1, 10000) {
		return false
	}
	if len(control.Settings) > maxDashboardSettings {
		return false
	}
	for key, value := range control.Settings {
		if !validDashboardToken(key, maxDashboardTokenRunes) {
			return false
		}
		switch typed := value.(type) {
		case nil, bool:
		case float64:
			if math.IsNaN(typed) || math.IsInf(typed, 0) {
				return false
			}
		case string:
			if len([]rune(typed)) > maxDashboardSettingRunes || hasControl(typed) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validDashboardGeometry(value *float64, minimum, maximum float64) bool {
	if value == nil {
		return true
	}
	return finiteInRange(*value, minimum, maximum) && *value == math.Trunc(*value)
}

func validDashboardLayoutID(value string) bool {
	return validDashboardToken(value, maxDashboardLayoutIDRunes)
}

func validDashboardToken(value string, maxRunes int) bool {
	if value == "" || len([]rune(value)) > maxRunes {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '/' || r == '\\' || r == '?' || r == '#' || r == '%' {
			return false
		}
	}
	return true
}

func normalizeDashboardLayoutName(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len([]rune(trimmed)) > maxDashboardLayoutNameRunes || hasControl(trimmed) {
		return "", false
	}
	return trimmed, true
}

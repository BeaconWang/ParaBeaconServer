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
	"unicode/utf8"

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
	// maxDashboardLayoutQueryRunes caps the listing search term.
	maxDashboardLayoutQueryRunes = 60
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
	Owner      string    `json:"owner"`
	OwnerName  string    `json:"owner_name,omitempty"`
	IsMine     bool      `json:"is_mine"`
	LikeCount  int64     `json:"like_count"`
	LikedByMe  bool      `json:"liked_by_me"`
	ApplyCount int64     `json:"apply_count"`
	GridSize   float64   `json:"grid_size"`
	PageCount  int       `json:"page_count"`
	PageTitles []string  `json:"page_titles"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// DashboardLayoutListOptions selects what a listing should return.
type DashboardLayoutListOptions struct {
	// AllUsers publishes every account's layouts instead of only the caller's.
	AllUsers bool
	// Query filters on owner username/display name, layout name and page text.
	Query string
}

// DashboardLayoutDetail is a summary plus the portable bundle itself.
type DashboardLayoutDetail struct {
	DashboardLayoutSummary
	Bundle json.RawMessage `json:"bundle"`
}

type DashboardLayoutRepository interface {
	List(ctx context.Context, userID uuid.UUID, published bool, query string) ([]model.DashboardLayoutWithOwner, error)
	Get(ctx context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error)
	GetByOwner(ctx context.Context, owner, clientID string) (*model.DashboardLayout, error)
	Count(ctx context.Context, userID uuid.UUID) (int64, error)
	Save(ctx context.Context, layout model.DashboardLayout) error
	Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (bool, error)
	Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error)
	Like(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) error
	Unlike(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) error
	DeleteLikes(ctx context.Context, ownerUserID uuid.UUID, clientID string) error
	LikeStats(ctx context.Context, userID, ownerUserID uuid.UUID, clientID string) (int64, bool, error)
	IncrementApply(ctx context.Context, ownerUserID uuid.UUID, clientID string) error
}

type DashboardLayoutService struct {
	layouts DashboardLayoutRepository
}

func NewDashboardLayoutService(layouts DashboardLayoutRepository) *DashboardLayoutService {
	return &DashboardLayoutService{layouts: layouts}
}

// List returns layout summaries: only the caller's layouts by default, or every
// account's layouts (with the owner's username) when options.AllUsers is set.
// A nil userID (signed-out reader) is accepted for the published listing.
func (s *DashboardLayoutService) List(ctx context.Context, userID uuid.UUID, options DashboardLayoutListOptions) ([]DashboardLayoutSummary, error) {
	if userID == uuid.Nil && !options.AllUsers {
		return nil, ErrInvalidDashboardLayout
	}
	query, ok := normalizeDashboardLayoutQuery(options.Query)
	if !ok {
		return nil, ErrInvalidDashboardLayout
	}
	stored, err := s.layouts.List(ctx, userID, options.AllUsers, query)
	if err != nil {
		return nil, err
	}
	if !options.AllUsers && len(stored) > MaxDashboardLayouts {
		return nil, ErrInvalidDashboardLayout
	}
	summaries := make([]DashboardLayoutSummary, 0, len(stored))
	for _, layout := range stored {
		summary := summarizeDashboardLayout(layout.DashboardLayout)
		summary.Owner = layout.OwnerUsername
		summary.OwnerName = layout.OwnerDisplayName
		summary.IsMine = userID != uuid.Nil && layout.UserID == userID
		summary.LikeCount = layout.LikeCount
		summary.LikedByMe = layout.LikedByMe
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

// normalizeDashboardLayoutQuery trims and validates a listing search term.
func normalizeDashboardLayoutQuery(value string) (string, bool) {
	query := strings.TrimSpace(value)
	if query == "" {
		return "", true
	}
	if utf8.RuneCountInString(query) > maxDashboardLayoutQueryRunes {
		return "", false
	}
	for _, r := range query {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return query, true
}

// Get returns one layout with its bundle. When [owner] is not empty the layout
// is looked up on that account (the published listing shows every pilot's
// layouts); otherwise only the caller's own layouts are readable. A nil userID
// (signed-out reader) may read published layouts by owner.
func (s *DashboardLayoutService) Get(ctx context.Context, userID uuid.UUID, clientID, owner string) (*DashboardLayoutDetail, error) {
	if !validDashboardLayoutID(clientID) || (userID == uuid.Nil && owner == "") {
		return nil, ErrInvalidDashboardLayout
	}
	layout, err := s.lookupLayout(ctx, userID, clientID, owner)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, nil
	}
	summary := summarizeDashboardLayout(*layout)
	summary.Owner = owner
	summary.IsMine = layout.UserID == userID
	likeCount, likedByMe, err := s.layouts.LikeStats(
		ctx,
		userID,
		layout.UserID,
		layout.ClientID,
	)
	if err != nil {
		return nil, err
	}
	summary.LikeCount = likeCount
	summary.LikedByMe = likedByMe
	return &DashboardLayoutDetail{
		DashboardLayoutSummary: summary,
		Bundle:                 json.RawMessage(layout.Bundle),
	}, nil
}

// SetLike likes or unlikes a layout on behalf of userID. [owner] names the
// account that published the layout; omit it for the caller's own layouts.
// Returns nil when the layout does not exist.
func (s *DashboardLayoutService) SetLike(ctx context.Context, userID uuid.UUID, clientID, owner string, liked bool) (*DashboardLayoutSummary, error) {
	if userID == uuid.Nil || !validDashboardLayoutID(clientID) {
		return nil, ErrInvalidDashboardLayout
	}
	layout, err := s.lookupLayout(ctx, userID, clientID, owner)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, nil
	}
	if liked {
		err = s.layouts.Like(ctx, userID, layout.UserID, layout.ClientID)
	} else {
		err = s.layouts.Unlike(ctx, userID, layout.UserID, layout.ClientID)
	}
	if err != nil {
		return nil, err
	}
	count, likedByMe, err := s.layouts.LikeStats(
		ctx,
		userID,
		layout.UserID,
		layout.ClientID,
	)
	if err != nil {
		return nil, err
	}
	summary := summarizeDashboardLayout(*layout)
	summary.Owner = owner
	summary.IsMine = layout.UserID == userID
	summary.LikeCount = count
	summary.LikedByMe = likedByMe
	return &summary, nil
}

// IncrementApply records that the layout was applied to a dashboard and
// returns the updated summary with the new apply count. [owner] names the
// account that published the layout; omit it for the caller's own layouts.
// A signed-out caller must address the layout by its owner's username. Returns
// nil when the layout does not exist.
func (s *DashboardLayoutService) IncrementApply(ctx context.Context, userID uuid.UUID, clientID, owner string) (*DashboardLayoutSummary, error) {
	if !validDashboardLayoutID(clientID) || (userID == uuid.Nil && owner == "") {
		return nil, ErrInvalidDashboardLayout
	}
	layout, err := s.lookupLayout(ctx, userID, clientID, owner)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, nil
	}
	if err := s.layouts.IncrementApply(ctx, layout.UserID, layout.ClientID); err != nil {
		return nil, err
	}
	layout.ApplyCount++
	likeCount, likedByMe, err := s.layouts.LikeStats(
		ctx,
		userID,
		layout.UserID,
		layout.ClientID,
	)
	if err != nil {
		return nil, err
	}
	summary := summarizeDashboardLayout(*layout)
	summary.Owner = owner
	summary.IsMine = userID != uuid.Nil && layout.UserID == userID
	summary.LikeCount = likeCount
	summary.LikedByMe = likedByMe
	return &summary, nil
}

// lookupLayout resolves a layout by the caller's own account or by the
// [owner] username of the pilot who published it.
func (s *DashboardLayoutService) lookupLayout(ctx context.Context, userID uuid.UUID, clientID, owner string) (*model.DashboardLayout, error) {
	if owner == "" {
		return s.layouts.Get(ctx, userID, clientID)
	}
	if !validDashboardLayoutOwner(owner) {
		return nil, ErrInvalidDashboardLayout
	}
	return s.layouts.GetByOwner(ctx, owner, clientID)
}

// validDashboardLayoutOwner accepts a ParaBeacon username (the `users.username`
// column is limited to 32 characters).
func validDashboardLayoutOwner(value string) bool {
	if value == "" || utf8.RuneCountInString(value) > 32 {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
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
		layout.ApplyCount = existing.ApplyCount
	} else {
		layout.CreatedAt = timestamp
	}
	if err := s.layouts.Save(ctx, layout); err != nil {
		return DashboardLayoutSummary{}, err
	}
	// Re-uploading a layout keeps its likes, so report the stored counts.
	likeCount, likedByMe, err := s.layouts.LikeStats(
		ctx,
		userID,
		userID,
		clientID,
	)
	if err != nil {
		return DashboardLayoutSummary{}, err
	}
	return DashboardLayoutSummary{
		ID:         clientID,
		Name:       normalizedName,
		IsMine:     true,
		LikeCount:  likeCount,
		LikedByMe:  likedByMe,
		ApplyCount: layout.ApplyCount,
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
	summary.IsMine = true
	likeCount, likedByMe, err := s.layouts.LikeStats(
		ctx,
		userID,
		layout.UserID,
		layout.ClientID,
	)
	if err != nil {
		return nil, err
	}
	summary.LikeCount = likeCount
	summary.LikedByMe = likedByMe
	return &summary, nil
}

func (s *DashboardLayoutService) Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error) {
	if userID == uuid.Nil || !validDashboardLayoutID(clientID) {
		return false, ErrInvalidDashboardLayout
	}
	deleted, err := s.layouts.Delete(ctx, userID, clientID)
	if err != nil || !deleted {
		return deleted, err
	}
	// Likes point at the layout by (owner, client id), so drop them with it.
	if err := s.layouts.DeleteLikes(ctx, userID, clientID); err != nil {
		return true, err
	}
	return true, nil
}

func summarizeDashboardLayout(layout model.DashboardLayout) DashboardLayoutSummary {
	summary := DashboardLayoutSummary{
		ID:         layout.ClientID,
		Name:       layout.Name,
		ApplyCount: layout.ApplyCount,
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

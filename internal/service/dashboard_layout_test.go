package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/model"
)

type dashboardLayoutTestRepository struct {
	userID  uuid.UUID
	stored  map[string]model.DashboardLayout
	count   int64
	saved   *model.DashboardLayout
	renamed *string
	deleted *string
}

func newDashboardLayoutTestRepository() *dashboardLayoutTestRepository {
	return &dashboardLayoutTestRepository{stored: map[string]model.DashboardLayout{}}
}

func (r *dashboardLayoutTestRepository) List(_ context.Context, userID uuid.UUID) ([]model.DashboardLayout, error) {
	r.userID = userID
	layouts := make([]model.DashboardLayout, 0, len(r.stored))
	for _, layout := range r.stored {
		layouts = append(layouts, layout)
	}
	return layouts, nil
}

func (r *dashboardLayoutTestRepository) Get(_ context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error) {
	r.userID = userID
	layout, ok := r.stored[clientID]
	if !ok {
		return nil, nil
	}
	return &layout, nil
}

func (r *dashboardLayoutTestRepository) Count(_ context.Context, userID uuid.UUID) (int64, error) {
	r.userID = userID
	return r.count, nil
}

func (r *dashboardLayoutTestRepository) Save(_ context.Context, layout model.DashboardLayout) error {
	r.saved = &layout
	r.stored[layout.ClientID] = layout
	return nil
}

func (r *dashboardLayoutTestRepository) Rename(_ context.Context, userID uuid.UUID, clientID, name string) (bool, error) {
	r.userID = userID
	layout, ok := r.stored[clientID]
	if !ok {
		return false, nil
	}
	layout.Name = name
	r.stored[clientID] = layout
	r.renamed = &name
	return true, nil
}

func (r *dashboardLayoutTestRepository) Delete(_ context.Context, userID uuid.UUID, clientID string) (bool, error) {
	r.userID = userID
	if _, ok := r.stored[clientID]; !ok {
		return false, nil
	}
	delete(r.stored, clientID)
	r.deleted = &clientID
	return true, nil
}

func validDashboardBundleJSON(t *testing.T, mutations ...func(map[string]any)) json.RawMessage {
	t.Helper()
	document := map[string]any{
		"format":      "parabeacon.dashboard",
		"version":     1,
		"exportedAt":  "2026-01-01T00:00:00Z",
		"gridSize":    32.0,
		"currentPage": 0,
		"pages": []any{
			map[string]any{
				"id":            "page_0",
				"title":         "Flight",
				"iconCodePoint": 0xe1a3,
				"controls": []any{
					map[string]any{
						"instanceId": "ctrl_1",
						"typeId":     "altitude",
						"col":        1.0,
						"row":        2.0,
						"cols":       3.0,
						"rows":       4.0,
						"settings": map[string]any{
							"showTitle":   false,
							"customLabel": "Altitude",
							"precision":   2.0,
						},
					},
				},
			},
			map[string]any{"id": "page_1", "title": nil, "controls": []any{}},
		},
	}
	for _, mutate := range mutations {
		mutate(document)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshal bundle: %v", err)
	}
	return encoded
}

func TestDashboardLayoutServiceSavesUserScopedLayout(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	service := NewDashboardLayoutService(repository)
	userID := uuid.New()
	now := time.Now().UTC()

	summary, err := service.Save(context.Background(), userID, "layout_1", "  XC machine  ", validDashboardBundleJSON(t), now)
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if repository.userID != userID || repository.saved == nil {
		t.Fatalf("saved = %#v for user %s", repository.saved, repository.userID)
	}
	if repository.saved.Name != "XC machine" || repository.saved.UserID != userID {
		t.Fatalf("stored layout = %#v", repository.saved)
	}
	if !repository.saved.CreatedAt.Equal(now) {
		t.Fatalf("created_at = %v, want %v", repository.saved.CreatedAt, now)
	}
	if summary.PageCount != 2 || len(summary.PageTitles) != 2 || summary.PageTitles[0] != "Flight" || summary.PageTitles[1] != "" {
		t.Fatalf("summary = %#v", summary)
	}
	if summary.GridSize != 32 {
		t.Fatalf("grid size = %v, want 32", summary.GridSize)
	}
}

func TestDashboardLayoutServiceRejectsInvalidPayloads(t *testing.T) {
	userID := uuid.New()
	cases := []struct {
		name       string
		id         string
		layoutName string
		bundle     json.RawMessage
	}{
		{name: "empty id", id: "", layoutName: "Layout", bundle: validDashboardBundleJSON(t)},
		{name: "id with slash", id: "layout/1", layoutName: "Layout", bundle: validDashboardBundleJSON(t)},
		{name: "blank name", id: "layout_1", layoutName: "   ", bundle: validDashboardBundleJSON(t)},
		{name: "name too long", id: "layout_1", layoutName: strings.Repeat("x", 61), bundle: validDashboardBundleJSON(t)},
		{
			name: "wrong format",
			id:   "layout_1",
			bundle: validDashboardBundleJSON(t, func(document map[string]any) {
				document["format"] = "other"
			}),
		},
		{
			name: "no pages",
			id:   "layout_1",
			bundle: validDashboardBundleJSON(t, func(document map[string]any) {
				document["pages"] = []any{}
			}),
		},
		{
			name: "duplicate page ids",
			id:   "layout_1",
			bundle: validDashboardBundleJSON(t, func(document map[string]any) {
				pages := document["pages"].([]any)
				pages[1].(map[string]any)["id"] = "page_0"
			}),
		},
		{
			name: "nested setting",
			id:   "layout_1",
			bundle: validDashboardBundleJSON(t, func(document map[string]any) {
				pages := document["pages"].([]any)
				controls := pages[0].(map[string]any)["controls"].([]any)
				controls[0].(map[string]any)["settings"] = map[string]any{"nested": []any{1.0}}
			}),
		},
		{
			name: "fractional geometry",
			id:   "layout_1",
			bundle: validDashboardBundleJSON(t, func(document map[string]any) {
				pages := document["pages"].([]any)
				controls := pages[0].(map[string]any)["controls"].([]any)
				controls[0].(map[string]any)["cols"] = 2.5
			}),
		},
		{
			name: "current page out of range",
			id:   "layout_1",
			bundle: validDashboardBundleJSON(t, func(document map[string]any) {
				document["currentPage"] = 5.0
			}),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			layoutName := testCase.layoutName
			if layoutName == "" {
				layoutName = "Layout"
			}
			service := NewDashboardLayoutService(newDashboardLayoutTestRepository())
			_, err := service.Save(context.Background(), userID, testCase.id, layoutName, testCase.bundle, time.Now())
			if !errors.Is(err, ErrInvalidDashboardLayout) {
				t.Fatalf("Save() error = %v, want ErrInvalidDashboardLayout", err)
			}
		})
	}
}

func TestDashboardLayoutServiceEnforcesQuotaForNewLayouts(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	repository.count = MaxDashboardLayouts
	service := NewDashboardLayoutService(repository)

	_, err := service.Save(context.Background(), uuid.New(), "layout_new", "Layout", validDashboardBundleJSON(t), time.Now())
	if !errors.Is(err, ErrDashboardLayoutLimit) {
		t.Fatalf("Save() error = %v, want ErrDashboardLayoutLimit", err)
	}

	// Replacing an already stored layout must still be allowed at the quota.
	repository.stored["layout_old"] = model.DashboardLayout{ClientID: "layout_old", Name: "Old"}
	if _, err := service.Save(context.Background(), uuid.New(), "layout_old", "Layout", validDashboardBundleJSON(t), time.Now()); err != nil {
		t.Fatalf("Save(existing) error = %v", err)
	}
}

func TestDashboardLayoutServiceListRenameAndDelete(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	bundle := validDashboardBundleJSON(t)
	repository.stored["layout_1"] = model.DashboardLayout{
		ClientID: "layout_1",
		Name:     "Stored",
		Bundle:   string(bundle),
	}
	service := NewDashboardLayoutService(repository)
	userID := uuid.New()

	summaries, err := service.List(context.Background(), userID)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(summaries) != 1 || summaries[0].PageCount != 2 || summaries[0].Name != "Stored" {
		t.Fatalf("summaries = %#v", summaries)
	}

	renamed, err := service.Rename(context.Background(), userID, "layout_1", "Renamed")
	if err != nil || renamed == nil || renamed.Name != "Renamed" {
		t.Fatalf("Rename() = %#v, %v", renamed, err)
	}

	missing, err := service.Rename(context.Background(), userID, "layout_missing", "Renamed")
	if err != nil || missing != nil {
		t.Fatalf("Rename(missing) = %#v, %v", missing, err)
	}

	deleted, err := service.Delete(context.Background(), userID, "layout_1")
	if err != nil || !deleted {
		t.Fatalf("Delete() = %v, %v", deleted, err)
	}
	if _, err := service.Delete(context.Background(), userID, "layout_1"); err != nil {
		t.Fatalf("Delete(missing) error = %v", err)
	}
}

func TestDashboardLayoutServiceDetailReturnsBundle(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	bundle := validDashboardBundleJSON(t)
	repository.stored["layout_1"] = model.DashboardLayout{ClientID: "layout_1", Name: "Stored", Bundle: string(bundle)}
	service := NewDashboardLayoutService(repository)

	detail, err := service.Get(context.Background(), uuid.New(), "layout_1")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if detail == nil || !strings.Contains(string(detail.Bundle), `"page_0"`) {
		t.Fatalf("detail = %#v", detail)
	}

	missing, err := service.Get(context.Background(), uuid.New(), "layout_missing")
	if err != nil || missing != nil {
		t.Fatalf("Get(missing) = %#v, %v", missing, err)
	}
}

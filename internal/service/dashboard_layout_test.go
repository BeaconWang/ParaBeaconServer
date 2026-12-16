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
	userID        uuid.UUID
	stored        map[string]model.DashboardLayout
	count         int64
	saved         *model.DashboardLayout
	renamed       *string
	deleted       *string
	published     bool
	query         string
	owner         string
	ownerUsername string
	likes         map[string]map[uuid.UUID]bool
}

func newDashboardLayoutTestRepository() *dashboardLayoutTestRepository {
	return &dashboardLayoutTestRepository{
		stored:        map[string]model.DashboardLayout{},
		ownerUsername: "sky_rider",
	}
}

func (r *dashboardLayoutTestRepository) List(_ context.Context, userID uuid.UUID, published bool, query string) ([]model.DashboardLayoutWithOwner, error) {
	r.userID = userID
	r.published = published
	r.query = query
	layouts := make([]model.DashboardLayoutWithOwner, 0, len(r.stored))
	for _, layout := range r.stored {
		likes := r.likes[layout.ClientID]
		layouts = append(layouts, model.DashboardLayoutWithOwner{
			DashboardLayout:  layout,
			OwnerUsername:    r.ownerUsername,
			OwnerDisplayName: "",
			LikeCount:        int64(len(likes)),
			LikedByMe:        likes[userID],
		})
	}
	return layouts, nil
}

func (r *dashboardLayoutTestRepository) Like(_ context.Context, userID, _ uuid.UUID, clientID string) error {
	if r.likes == nil {
		r.likes = map[string]map[uuid.UUID]bool{}
	}
	if r.likes[clientID] == nil {
		r.likes[clientID] = map[uuid.UUID]bool{}
	}
	r.likes[clientID][userID] = true
	return nil
}

func (r *dashboardLayoutTestRepository) Unlike(_ context.Context, userID, _ uuid.UUID, clientID string) error {
	delete(r.likes[clientID], userID)
	return nil
}

func (r *dashboardLayoutTestRepository) DeleteLikes(_ context.Context, _ uuid.UUID, clientID string) error {
	delete(r.likes, clientID)
	return nil
}

func (r *dashboardLayoutTestRepository) LikeStats(_ context.Context, userID, _ uuid.UUID, clientID string) (int64, bool, error) {
	likes := r.likes[clientID]
	return int64(len(likes)), likes[userID], nil
}

func (r *dashboardLayoutTestRepository) IncrementApply(_ context.Context, _ uuid.UUID, clientID string) error {
	layout, ok := r.stored[clientID]
	if !ok {
		return nil
	}
	layout.ApplyCount++
	r.stored[clientID] = layout
	return nil
}

func (r *dashboardLayoutTestRepository) Get(_ context.Context, userID uuid.UUID, clientID string) (*model.DashboardLayout, error) {
	r.userID = userID
	layout, ok := r.stored[clientID]
	if !ok {
		return nil, nil
	}
	return &layout, nil
}

func (r *dashboardLayoutTestRepository) GetByOwner(_ context.Context, owner, clientID string) (*model.DashboardLayout, error) {
	r.owner = owner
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

func TestDashboardLayoutServiceListsEveryAccountWithOwner(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	userID := uuid.New()
	bundle := validDashboardBundleJSON(t)
	repository.stored["layout_1"] = model.DashboardLayout{
		UserID:   userID,
		ClientID: "layout_1",
		Name:     "Mine",
		Bundle:   string(bundle),
	}
	repository.stored["layout_2"] = model.DashboardLayout{
		UserID:   uuid.New(),
		ClientID: "layout_2",
		Name:     "Theirs",
		Bundle:   string(bundle),
	}
	service := NewDashboardLayoutService(repository)

	summaries, err := service.List(
		context.Background(),
		userID,
		DashboardLayoutListOptions{AllUsers: true, Query: "  climb  "},
	)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if !repository.published {
		t.Fatalf("repository published = false, want true")
	}
	if repository.query != "climb" {
		t.Fatalf("repository query = %q, want trimmed term", repository.query)
	}
	if len(summaries) != 2 {
		t.Fatalf("summaries = %#v", summaries)
	}
	for _, summary := range summaries {
		if summary.Owner != "sky_rider" {
			t.Fatalf("owner = %q", summary.Owner)
		}
		if want := summary.ID == "layout_1"; summary.IsMine != want {
			t.Fatalf("is_mine for %s = %v, want %v", summary.ID, summary.IsMine, want)
		}
	}

	if _, err := service.List(
		context.Background(),
		userID,
		DashboardLayoutListOptions{AllUsers: true, Query: strings.Repeat("x", 61)},
	); !errors.Is(err, ErrInvalidDashboardLayout) {
		t.Fatalf("long query error = %v, want ErrInvalidDashboardLayout", err)
	}
}

func TestDashboardLayoutServiceReadsAnotherAccountsLayout(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	repository.stored["layout_1"] = model.DashboardLayout{
		UserID:   uuid.New(),
		ClientID: "layout_1",
		Name:     "Shared",
		Bundle:   string(validDashboardBundleJSON(t)),
	}
	service := NewDashboardLayoutService(repository)
	userID := uuid.New()

	detail, err := service.Get(
		context.Background(),
		userID,
		"layout_1",
		"cloud_nine",
	)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if detail == nil {
		t.Fatalf("Get() = nil for a published layout")
	}
	if repository.owner != "cloud_nine" {
		t.Fatalf("repository owner = %q", repository.owner)
	}
	if detail.IsMine {
		t.Fatalf("is_mine = true for another account's layout")
	}
	if detail.Owner != "cloud_nine" {
		t.Fatalf("owner = %q", detail.Owner)
	}

	if _, err := service.Get(
		context.Background(),
		userID,
		"layout_1",
		strings.Repeat("x", 33),
	); !errors.Is(err, ErrInvalidDashboardLayout) {
		t.Fatalf("long owner error = %v, want ErrInvalidDashboardLayout", err)
	}
}

func TestDashboardLayoutServiceAnonymousReads(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	repository.stored["layout_1"] = model.DashboardLayout{
		UserID:   uuid.New(),
		ClientID: "layout_1",
		Name:     "Shared",
		Bundle:   string(validDashboardBundleJSON(t)),
	}
	service := NewDashboardLayoutService(repository)

	// A signed-out reader lists every published layout, none of them "mine".
	summaries, err := service.List(
		context.Background(),
		uuid.Nil,
		DashboardLayoutListOptions{AllUsers: true},
	)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if !repository.published || repository.userID != uuid.Nil {
		t.Fatalf("published = %v user = %s", repository.published, repository.userID)
	}
	if len(summaries) != 1 || summaries[0].IsMine {
		t.Fatalf("summaries = %#v", summaries)
	}

	// Without an account there is no "my layouts" scope to serve.
	if _, err := service.List(
		context.Background(),
		uuid.Nil,
		DashboardLayoutListOptions{},
	); !errors.Is(err, ErrInvalidDashboardLayout) {
		t.Fatalf("own-scope error = %v, want ErrInvalidDashboardLayout", err)
	}

	detail, err := service.Get(context.Background(), uuid.Nil, "layout_1", "cloud_nine")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if detail == nil || detail.IsMine || detail.Owner != "cloud_nine" {
		t.Fatalf("detail = %#v", detail)
	}

	// A layout without an owner cannot be addressed by a signed-out reader.
	if _, err := service.Get(
		context.Background(),
		uuid.Nil,
		"layout_1",
		"",
	); !errors.Is(err, ErrInvalidDashboardLayout) {
		t.Fatalf("ownerless error = %v, want ErrInvalidDashboardLayout", err)
	}
}

func TestDashboardLayoutServiceLikesAreIdempotentAndCounted(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	bundle := validDashboardBundleJSON(t)
	repository.stored["layout_1"] = model.DashboardLayout{
		UserID:   uuid.New(),
		ClientID: "layout_1",
		Name:     "Popular",
		Bundle:   string(bundle),
	}
	service := NewDashboardLayoutService(repository)
	liker := uuid.New()

	first, err := service.SetLike(
		context.Background(),
		liker,
		"layout_1",
		"cloud_nine",
		true,
	)
	if err != nil {
		t.Fatalf("SetLike() error = %v", err)
	}
	if first == nil || first.LikeCount != 1 || !first.LikedByMe {
		t.Fatalf("after first like = %#v", first)
	}

	// Liking twice must not inflate the count.
	again, err := service.SetLike(
		context.Background(),
		liker,
		"layout_1",
		"cloud_nine",
		true,
	)
	if err != nil {
		t.Fatalf("SetLike(again) error = %v", err)
	}
	if again == nil || again.LikeCount != 1 {
		t.Fatalf("after second like = %#v", again)
	}

	// The count and the caller's own like show up in the listing.
	summaries, err := service.List(
		context.Background(),
		liker,
		DashboardLayoutListOptions{AllUsers: true},
	)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(summaries) != 1 || summaries[0].LikeCount != 1 || !summaries[0].LikedByMe {
		t.Fatalf("summaries = %#v", summaries)
	}

	unliked, err := service.SetLike(
		context.Background(),
		liker,
		"layout_1",
		"cloud_nine",
		false,
	)
	if err != nil {
		t.Fatalf("SetLike(false) error = %v", err)
	}
	if unliked == nil || unliked.LikeCount != 0 || unliked.LikedByMe {
		t.Fatalf("after unlike = %#v", unliked)
	}

	if _, err := service.SetLike(
		context.Background(),
		liker,
		"layout_missing",
		"",
		true,
	); err != nil {
		t.Fatalf("SetLike(missing) error = %v", err)
	}
}

func TestDashboardLayoutServiceIncrementsApplyCount(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	ownerID := uuid.New()
	repository.stored["layout_1"] = model.DashboardLayout{
		UserID:     ownerID,
		ClientID:   "layout_1",
		Name:       "Popular",
		Bundle:     string(validDashboardBundleJSON(t)),
		ApplyCount: 2,
	}
	service := NewDashboardLayoutService(repository)
	caller := uuid.New()

	first, err := service.IncrementApply(
		context.Background(),
		caller,
		"layout_1",
		"cloud_nine",
	)
	if err != nil {
		t.Fatalf("IncrementApply() error = %v", err)
	}
	if first == nil || first.ApplyCount != 3 || first.Owner != "cloud_nine" || first.IsMine {
		t.Fatalf("after first apply = %#v", first)
	}
	if repository.owner != "cloud_nine" {
		t.Fatalf("repository owner = %q", repository.owner)
	}

	// Anonymous readers can record applies when they address the owner.
	second, err := service.IncrementApply(
		context.Background(),
		uuid.Nil,
		"layout_1",
		"cloud_nine",
	)
	if err != nil {
		t.Fatalf("IncrementApply(anonymous) error = %v", err)
	}
	if second == nil || second.ApplyCount != 4 {
		t.Fatalf("after second apply = %#v", second)
	}
	if repository.stored["layout_1"].ApplyCount != 4 {
		t.Fatalf("stored apply count = %d, want 4", repository.stored["layout_1"].ApplyCount)
	}

	if _, err := service.IncrementApply(
		context.Background(),
		uuid.Nil,
		"layout_1",
		"",
	); !errors.Is(err, ErrInvalidDashboardLayout) {
		t.Fatalf("ownerless anonymous error = %v, want ErrInvalidDashboardLayout", err)
	}

	missing, err := service.IncrementApply(
		context.Background(),
		caller,
		"layout_missing",
		"",
	)
	if err != nil || missing != nil {
		t.Fatalf("IncrementApply(missing) = %#v, %v", missing, err)
	}
}

func TestDashboardLayoutServiceDeletingALayoutDropsItsLikes(t *testing.T) {
	repository := newDashboardLayoutTestRepository()
	userID := uuid.New()
	repository.stored["layout_1"] = model.DashboardLayout{
		UserID:   userID,
		ClientID: "layout_1",
		Name:     "Mine",
		Bundle:   string(validDashboardBundleJSON(t)),
	}
	service := NewDashboardLayoutService(repository)
	if _, err := service.SetLike(
		context.Background(),
		userID,
		"layout_1",
		"",
		true,
	); err != nil {
		t.Fatalf("SetLike() error = %v", err)
	}

	if deleted, err := service.Delete(
		context.Background(),
		userID,
		"layout_1",
	); err != nil || !deleted {
		t.Fatalf("Delete() = %v, %v", deleted, err)
	}
	if count, liked, _ := repository.LikeStats(
		context.Background(),
		userID,
		userID,
		"layout_1",
	); count != 0 || liked {
		t.Fatalf("likes survived deletion: %d %v", count, liked)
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

	summaries, err := service.List(
		context.Background(),
		userID,
		DashboardLayoutListOptions{},
	)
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

	detail, err := service.Get(context.Background(), uuid.New(), "layout_1", "")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if detail == nil || !strings.Contains(string(detail.Bundle), `"page_0"`) {
		t.Fatalf("detail = %#v", detail)
	}

	missing, err := service.Get(context.Background(), uuid.New(), "layout_missing", "")
	if err != nil || missing != nil {
		t.Fatalf("Get(missing) = %#v, %v", missing, err)
	}
}

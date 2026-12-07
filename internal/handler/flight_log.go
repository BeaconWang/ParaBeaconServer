package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/middleware"
	"github.com/parabeacon/server/internal/model"
	"github.com/parabeacon/server/internal/repository"
	"github.com/parabeacon/server/internal/service"
)

const (
	maxFlightLogRequestBytes = 25 << 20
	maxFlightLogSyncBytes    = 100 << 20
)

type FlightLogService interface {
	Import(ctx context.Context, userID uuid.UUID, flights []json.RawMessage) (int, int, error)
	Sync(ctx context.Context, userID uuid.UUID, flights []json.RawMessage) (int, error)
	BeginSync(ctx context.Context, userID uuid.UUID, expectedCount int, incremental bool) (uuid.UUID, error)
	UploadSyncBatch(ctx context.Context, userID, syncID uuid.UUID, batchIndex int, flights []json.RawMessage) error
	UploadSyncFlightArchive(ctx context.Context, userID, syncID uuid.UUID, flightIndex int, source io.Reader) (uuid.UUID, error)
	CommitSync(ctx context.Context, userID, syncID uuid.UUID, deleteIdentities []model.FlightLogIdentity) (int, error)
	List(ctx context.Context, userID, after uuid.UUID) ([]model.FlightLog, bool, error)
	ListIdentities(ctx context.Context, userID, after uuid.UUID) ([]model.FlightLogIdentity, bool, error)
}

type FlightLogHandler struct {
	logs FlightLogService
}

func NewFlightLogHandler(logs FlightLogService) *FlightLogHandler {
	return &FlightLogHandler{logs: logs}
}

func (h *FlightLogHandler) Import(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxFlightLogRequestBytes)
	var request struct {
		Flights []json.RawMessage `json:"flights"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(request.Flights) > service.MaxFlightLogBatchSize {
		respondError(c, http.StatusBadRequest, "too many flight logs")
		return
	}
	accepted, skipped, err := h.logs.Import(c.Request.Context(), userID, request.Flights)
	if errors.Is(err, service.ErrInvalidFlightLog) {
		respondError(c, http.StatusBadRequest, "invalid flight log")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accepted": accepted, "skipped": skipped})
}

func (h *FlightLogHandler) BeginSync(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var request struct {
		ExpectedCount *int `json:"expected_count"`
		// Incremental sessions only store the uploaded records instead of
		// replacing the account's whole flight-log snapshot.
		Incremental *bool `json:"incremental"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.ExpectedCount == nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	incremental := request.Incremental != nil && *request.Incremental
	syncID, err := h.logs.BeginSync(c.Request.Context(), userID, *request.ExpectedCount, incremental)
	if err != nil {
		if handleFlightLogSyncError(c, err) {
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"sync_id": syncID.String()})
}

func (h *FlightLogHandler) UploadSyncBatch(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	syncID, err := uuid.Parse(c.Param("sync_id"))
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid sync id")
		return
	}
	batchIndex, err := strconv.Atoi(c.Param("batch_index"))
	if err != nil || batchIndex < 0 {
		respondError(c, http.StatusBadRequest, "invalid batch index")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxFlightLogSyncBatchBytes+(1<<20))
	var request struct {
		Flights []json.RawMessage `json:"flights"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if request.Flights == nil || len(request.Flights) == 0 {
		respondError(c, http.StatusBadRequest, "missing flight records")
		return
	}
	if err := h.logs.UploadSyncBatch(c.Request.Context(), userID, syncID, batchIndex, request.Flights); err != nil {
		if handleFlightLogSyncError(c, err) {
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accepted": len(request.Flights), "batch_index": batchIndex})
}

func (h *FlightLogHandler) UploadSyncFlightArchive(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	syncID, err := uuid.Parse(c.Param("sync_id"))
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid sync id")
		return
	}
	flightIndex, err := strconv.Atoi(c.Param("flight_index"))
	if err != nil || flightIndex < 0 {
		respondError(c, http.StatusBadRequest, "invalid flight index")
		return
	}
	if mediaType := c.GetHeader("Content-Type"); mediaType != "application/zip" && mediaType != "application/octet-stream" {
		respondError(c, http.StatusUnsupportedMediaType, "flight package must be a ZIP archive")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxFlightArchiveBytes+1)
	archiveID, err := h.logs.UploadSyncFlightArchive(c.Request.Context(), userID, syncID, flightIndex, c.Request.Body)
	if err != nil {
		if errors.Is(err, service.ErrInvalidFlightArchive) || handleFlightLogSyncError(c, err) {
			if errors.Is(err, service.ErrInvalidFlightArchive) {
				respondError(c, http.StatusBadRequest, "invalid flight package")
			}
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accepted": true, "flight_index": flightIndex, "archive_id": archiveID.String()})
}

func (h *FlightLogHandler) CommitSync(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	syncID, err := uuid.Parse(c.Param("sync_id"))
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid sync id")
		return
	}
	deleteIdentities, ok := readFlightLogDeleteIdentities(c)
	if !ok {
		return
	}
	synced, err := h.logs.CommitSync(c.Request.Context(), userID, syncID, deleteIdentities)
	if err != nil {
		if handleFlightLogSyncError(c, err) {
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"synced": synced})
}

// readFlightLogDeleteIdentities parses the optional commit body listing the
// server records the client no longer has locally. A missing body means no
// deletions.
func readFlightLogDeleteIdentities(c *gin.Context) ([]model.FlightLogIdentity, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var request struct {
		DeleteIdentities []struct {
			StartedAtMilliseconds *int64 `json:"started_at_ms"`
			PointCount            *int   `json:"point_count"`
		} `json:"delete_identities"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	if len(request.DeleteIdentities) > service.MaxFlightLogSyncDeletes {
		respondError(c, http.StatusBadRequest, "too many deleted flight records")
		return nil, false
	}
	identities := make([]model.FlightLogIdentity, 0, len(request.DeleteIdentities))
	for _, entry := range request.DeleteIdentities {
		if entry.StartedAtMilliseconds == nil || entry.PointCount == nil {
			respondError(c, http.StatusBadRequest, "invalid deleted flight record")
			return nil, false
		}
		identities = append(identities, model.FlightLogIdentity{
			StartedAt:  time.UnixMilli(*entry.StartedAtMilliseconds).UTC(),
			PointCount: *entry.PointCount,
		})
	}
	return identities, true
}

func handleFlightLogSyncError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrInvalidFlightLog):
		respondError(c, http.StatusBadRequest, "invalid flight log sync")
	case errors.Is(err, service.ErrFlightLogSyncNotFound), errors.Is(err, repository.ErrFlightLogSyncNotFound):
		respondError(c, http.StatusNotFound, "flight log sync not found or expired")
	case errors.Is(err, service.ErrFlightLogSyncConflict), errors.Is(err, repository.ErrFlightLogSyncConflict):
		respondError(c, http.StatusConflict, "flight log sync conflict")
	default:
		return false
	}
	return true
}

func (h *FlightLogHandler) Sync(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxFlightLogSyncBytes)
	var request struct {
		Flights []json.RawMessage `json:"flights"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if request.Flights == nil {
		respondError(c, http.StatusBadRequest, "missing flight records")
		return
	}
	synced, err := h.logs.Sync(c.Request.Context(), userID, request.Flights)
	if errors.Is(err, service.ErrInvalidFlightLog) {
		respondError(c, http.StatusBadRequest, "invalid flight records")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"synced": synced})
}

func (h *FlightLogHandler) List(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	var after uuid.UUID
	if cursor := c.Query("cursor"); cursor != "" {
		parsed, err := uuid.Parse(cursor)
		if err != nil {
			respondError(c, http.StatusBadRequest, "invalid cursor")
			return
		}
		after = parsed
	}
	if rawLimit := c.Query("limit"); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit != service.FlightLogPageSize {
			respondError(c, http.StatusBadRequest, "invalid page size")
			return
		}
	}
	logs, hasMore, err := h.logs.List(c.Request.Context(), userID, after)
	if err != nil {
		if errors.Is(err, service.ErrInvalidFlightLog) {
			respondError(c, http.StatusBadRequest, "invalid request")
		} else {
			respondInternalError(c)
		}
		return
	}
	flights := make([]gin.H, 0, len(logs))
	for _, log := range logs {
		flights = append(flights, gin.H{"id": log.ID, "flight": json.RawMessage(log.Data)})
	}
	nextCursor := ""
	if hasMore && len(logs) > 0 {
		nextCursor = logs[len(logs)-1].ID.String()
	}
	c.JSON(http.StatusOK, gin.H{"flights": flights, "next_cursor": nextCursor})
}

// ListIdentities returns the account's stored flight identities (id, start
// time in epoch milliseconds and point count) without their tracklog payload,
// so a client can work out which local flights are not on the server yet.
func (h *FlightLogHandler) ListIdentities(c *gin.Context) {
	userID, ok := flightLogUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	var after uuid.UUID
	if cursor := c.Query("cursor"); cursor != "" {
		parsed, err := uuid.Parse(cursor)
		if err != nil {
			respondError(c, http.StatusBadRequest, "invalid cursor")
			return
		}
		after = parsed
	}
	if rawLimit := c.Query("limit"); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit != service.FlightLogIdentityPageSize {
			respondError(c, http.StatusBadRequest, "invalid page size")
			return
		}
	}
	identities, hasMore, err := h.logs.ListIdentities(c.Request.Context(), userID, after)
	if err != nil {
		if errors.Is(err, service.ErrInvalidFlightLog) {
			respondError(c, http.StatusBadRequest, "invalid request")
		} else {
			respondInternalError(c)
		}
		return
	}
	flights := make([]gin.H, 0, len(identities))
	for _, identity := range identities {
		flights = append(flights, gin.H{
			"id":            identity.ID.String(),
			"started_at_ms": identity.StartedAt.UnixMilli(),
			"point_count":   identity.PointCount,
		})
	}
	nextCursor := ""
	if hasMore && len(identities) > 0 {
		nextCursor = identities[len(identities)-1].ID.String()
	}
	c.JSON(http.StatusOK, gin.H{"flights": flights, "next_cursor": nextCursor})
}

func flightLogUserID(c *gin.Context) (uuid.UUID, bool) {
	value, ok := c.Get(middleware.AuthenticatedUserIDKey)
	if !ok {
		return uuid.Nil, false
	}
	userID, ok := value.(uuid.UUID)
	return userID, ok && userID != uuid.Nil
}

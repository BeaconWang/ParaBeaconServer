package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/middleware"
	"github.com/parabeacon/server/internal/repository"
	"github.com/parabeacon/server/internal/service"
)

type AuthHandler struct {
	auth *service.AuthService
}

func NewAuthHandler(auth *service.AuthService) *AuthHandler {
	return &AuthHandler{auth: auth}
}

type registerRequest struct {
	Username string `json:"username" binding:"required,min=3,max=32"`
	Email    string `json:"email" binding:"omitempty,email,max=254"`
	Password string `json:"password" binding:"required,min=6,max=72"`
}

type loginRequest struct {
	Identifier string `json:"identifier" binding:"omitempty,max=254"`
	Email      string `json:"email" binding:"omitempty,email,max=254"`
	Password   string `json:"password" binding:"required,min=1,max=72"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required,min=32,max=128"`
}

type logoutRequest struct {
	RefreshToken string `json:"refresh_token" binding:"omitempty,min=32,max=128"`
}

type publicUser struct {
	ID              string    `json:"id"`
	Username        string    `json:"username"`
	DisplayName     string    `json:"display_name"`
	Introduction    string    `json:"introduction"`
	Gender          string    `json:"gender"`
	Birthday        string    `json:"birthday"`
	PilotNumber     int       `json:"pilot_number"`
	ChannelNumber   int       `json:"channel_number"`
	AvatarID        int       `json:"avatar_id"`
	ProfileImageURL string    `json:"profile_image_url,omitempty"`
	Email           *string   `json:"email,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func toPublicUser(userID, username, displayName, introduction, gender, birthday string, pilotNumber *int, channelNumber, avatarID int, profileImageKey string, email *string, createdAt time.Time) publicUser {
	var number int
	if pilotNumber != nil {
		number = *pilotNumber
	}
	imageURL := repository.ProfileImageURL(profileImageKey)
	return publicUser{
		ID: userID, Username: username, DisplayName: displayName,
		Introduction: introduction, Gender: gender, Birthday: birthday,
		PilotNumber: number, ChannelNumber: channelNumber, AvatarID: avatarID,
		ProfileImageURL: imageURL, Email: email, CreatedAt: createdAt,
	}
}

func (h *AuthHandler) Register(c *gin.Context) {
	var req registerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	user, err := h.auth.Register(c.Request.Context(), req.Username, req.Email, req.Password)
	if err != nil {
		if errors.Is(err, service.ErrConflict) {
			respondError(c, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, service.ErrInvalidInput) {
			respondError(c, http.StatusBadRequest, "invalid registration details")
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"user": toPublicUser(user.ID.String(), user.Username, user.DisplayName, user.Introduction, user.Gender, user.Birthday, user.PilotNumber, user.ChannelNumber, user.AvatarID, user.ProfileImageKey, user.Email, user.CreatedAt)})
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	identifier := req.Identifier
	if identifier == "" {
		identifier = req.Email
	} else if req.Email != "" {
		respondError(c, http.StatusBadRequest, "provide either identifier or email")
		return
	}
	if identifier == "" {
		respondError(c, http.StatusBadRequest, "login identifier is required")
		return
	}
	result, err := h.auth.Login(c.Request.Context(), identifier, req.Password)
	if err != nil {
		if errors.Is(err, service.ErrInvalidCredentials) {
			respondError(c, http.StatusUnauthorized, "invalid email or password")
			return
		}
		respondInternalError(c)
		return
	}
	response := gin.H{
		"access_token": result.Token,
		"token_type":   "Bearer",
		"expires_at":   result.ExpiresAt,
		"expires_in":   int(time.Until(result.ExpiresAt).Seconds()),
		"user":         toPublicUser(result.User.ID.String(), result.User.Username, result.User.DisplayName, result.User.Introduction, result.User.Gender, result.User.Birthday, result.User.PilotNumber, result.User.ChannelNumber, result.User.AvatarID, result.User.ProfileImageKey, result.User.Email, result.User.CreatedAt),
	}
	if result.RefreshToken != "" {
		response["refresh_token"] = result.RefreshToken
		response["refresh_expires_at"] = result.RefreshExpiresAt
	}
	c.JSON(http.StatusOK, response)
}

func (h *AuthHandler) Refresh(c *gin.Context) {
	var req refreshRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	result, err := h.auth.Refresh(c.Request.Context(), req.RefreshToken)
	if err != nil {
		if errors.Is(err, service.ErrInvalidRefresh) {
			respondError(c, http.StatusUnauthorized, "invalid refresh token")
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"access_token":       result.Token,
		"token_type":         "Bearer",
		"expires_at":         result.ExpiresAt,
		"expires_in":         int(time.Until(result.ExpiresAt).Seconds()),
		"refresh_token":      result.RefreshToken,
		"refresh_expires_at": result.RefreshExpiresAt,
	})
}

func (h *AuthHandler) Logout(c *gin.Context) {
	var req logoutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.auth.Logout(c.Request.Context(), req.RefreshToken); err != nil {
		respondInternalError(c)
		return
	}
	c.Status(http.StatusNoContent)
}

// LogoutOthers ends every session of the account except the one that issued the
// calling access token, which backs the app's "sign out other devices" action.
func (h *AuthHandler) LogoutOthers(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	sessionID, ok := authenticatedSessionID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	revoked, err := h.auth.LogoutOtherSessions(c.Request.Context(), userID, sessionID)
	if err != nil {
		if errors.Is(err, service.ErrInvalidRefresh) {
			respondError(c, http.StatusUnauthorized, "unauthorized")
			return
		}
		if errors.Is(err, service.ErrSessionUnavailable) {
			respondError(c, http.StatusServiceUnavailable, "session management unavailable")
			return
		}
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"revoked_sessions": revoked})
}

func authenticatedSessionID(c *gin.Context) (uuid.UUID, bool) {
	value, ok := c.Get(middleware.AuthenticatedSessionIDKey)
	if !ok {
		return uuid.Nil, false
	}
	sessionID, ok := value.(uuid.UUID)
	return sessionID, ok && sessionID != uuid.Nil
}

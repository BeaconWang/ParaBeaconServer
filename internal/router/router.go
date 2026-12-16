package router

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/config"
	"github.com/parabeacon/server/internal/handler"
	"github.com/parabeacon/server/internal/middleware"
	"github.com/parabeacon/server/internal/model"
	"github.com/parabeacon/server/internal/realtime"
	"github.com/parabeacon/server/internal/repository"
	"github.com/parabeacon/server/internal/service"
	webapp "github.com/parabeacon/server/internal/web"
	"github.com/parabeacon/server/pkg/utils"
	"gorm.io/gorm"
)

func New(cfg config.Config, db *gorm.DB, authService *service.AuthService, tokens *utils.TokenManager, liveHub *realtime.Hub, chatHub *realtime.ChatHub, chatMediaServices ...*service.ChatMediaService) (*gin.Engine, error) {
	if liveHub == nil {
		liveHub = realtime.NewHub(nil, nil, nil)
	}
	if chatHub == nil {
		chatHub = realtime.NewChatHub(nil, nil, nil)
	}
	if cfg.Environment != "development" && cfg.Environment != "test" {
		gin.SetMode(gin.ReleaseMode)
	}
	engine := gin.New()
	if err := engine.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, err
	}
	engine.Use(gin.Logger(), gin.Recovery(), middleware.HTTPHardening(cfg.CORSAllowedOrigin))

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	homePage := gin.WrapH(webapp.HomeHandler())
	releasePage := gin.WrapH(webapp.Handler())
	livePage := gin.WrapH(webapp.LiveHandler())
	clientsPage := gin.WrapH(webapp.ClientsHandler())
	groupsPage := gin.WrapH(webapp.GroupsHandler())
	filesPage := gin.WrapH(webapp.FilesHandler())
	airspacePage := gin.WrapH(webapp.AirspaceHandler())
	certificatePage := gin.WrapH(webapp.CertificateHandler())
	i18nScript := gin.WrapH(webapp.I18nScriptHandler())
	authScript := gin.WrapH(webapp.AuthScriptHandler())
	engine.GET("/", homePage)
	engine.GET("/home", homePage)
	engine.GET("/home/", homePage)
	engine.GET("/release", releasePage)
	engine.GET("/release/", releasePage)
	engine.GET("/live", livePage)
	engine.GET("/live/", livePage)
	engine.GET("/clients", clientsPage)
	engine.GET("/clients/", clientsPage)
	engine.GET("/groups", groupsPage)
	engine.GET("/groups/", groupsPage)
	engine.GET("/files", filesPage)
	engine.GET("/files/", filesPage)
	engine.GET("/airspace", airspacePage)
	engine.GET("/airspace/", airspacePage)
	engine.GET("/certificate", certificatePage)
	engine.GET("/certificate/", certificatePage)
	engine.GET("/assets/i18n.js", i18nScript)
	engine.GET("/assets/auth.js", authScript)
	engine.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	engine.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := sqlDB.PingContext(ctx); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})

	authHandler := handler.NewAuthHandler(authService)
	userHandler := handler.NewUserHandler(authService)
	profileImageStorage, err := service.NewProfileImageStorage(cfg.ProfileImageStorageDir)
	if err != nil {
		return nil, err
	}
	profileImageService := service.NewProfileImageService(repository.NewUserRepository(db), profileImageStorage)
	profileImageHandler := handler.NewProfileImageHandler(profileImageService)
	trackingRepo := repository.NewTrackingRepository(db)
	trackingService := service.NewTrackingService(trackingRepo, liveHub)
	trackingHandler := handler.NewTrackingHandler(trackingService, liveHub)
	chatRepository := repository.NewChatRepository(db)
	chatService := service.NewChatService(chatRepository)
	chatHandler := handler.NewChatHandler(chatService, chatHub)
	var chatMediaService *service.ChatMediaService
	if len(chatMediaServices) > 0 {
		chatMediaService = chatMediaServices[0]
	}
	if chatMediaService == nil {
		chatMediaStorage, err := service.NewChatMediaStorage(cfg.ChatMediaStorageDir)
		if err != nil {
			return nil, err
		}
		chatMediaService = service.NewChatMediaService(chatRepository, chatService, chatMediaStorage)
	}
	chatMediaHandler := handler.NewChatMediaHandler(chatMediaService)
	flightLogRepo := repository.NewFlightLogRepository(db)
	flightArchiveStorage, err := service.NewFlightArchiveStorage(cfg.FlightLogStorageDir)
	if err != nil {
		return nil, err
	}
	flightLogService := service.NewFlightLogService(flightLogRepo, flightArchiveStorage)
	flightLogHandler := handler.NewFlightLogHandler(flightLogService)
	landingPointRepo := repository.NewLandingPointRepository(db)
	landingPointService := service.NewLandingPointService(landingPointRepo)
	landingPointHandler := handler.NewLandingPointHandler(landingPointService)
	dashboardLayoutRepo := repository.NewDashboardLayoutRepository(db)
	dashboardLayoutService := service.NewDashboardLayoutService(dashboardLayoutRepo)
	dashboardLayoutHandler := handler.NewDashboardLayoutHandler(dashboardLayoutService)
	competitionTaskRepository := repository.NewCompetitionTaskRepository(db)
	competitionTaskService := service.NewCompetitionTaskService(competitionTaskRepository)
	competitionTaskHandler := handler.NewCompetitionTaskHandler(competitionTaskService)
	appReleaseRepository := repository.NewAppReleaseRepository(db)
	appReleaseService, err := service.NewAppReleaseService(
		appReleaseRepository,
		cfg.APKStorageDir,
		cfg.APKPackageName,
	)
	if err != nil {
		return nil, err
	}
	appReleaseHandler := handler.NewAppReleaseHandler(appReleaseService)
	accountGroupRepository := repository.NewAccountGroupRepository(db)
	accountGroupHandler := handler.NewAccountGroupHandler(accountGroupRepository)
	sessionMetricsHandler := handler.NewSessionMetricsHandler(
		service.NewSessionMetricsService(repository.NewSessionMetricRepository(db)),
		middleware.NewFixedWindowLimiter(120, time.Minute, 10000),
		middleware.NewFixedWindowLimiter(120, time.Minute, 10000),
	)
	fileManager, err := service.NewFileManager(cfg.FileManagerStorageDir)
	if err != nil {
		return nil, err
	}
	fileManagerHandler := handler.NewFileManagerHandler(fileManager)
	airspaceService, err := service.NewAirspaceService(cfg.AirspaceStorageDir)
	if err != nil {
		return nil, err
	}
	airspaceHandler := handler.NewAirspaceHandler(airspaceService)
	asfcHandler := handler.NewASFCHandler(service.NewASFCService())
	v1 := engine.Group("/api/v1")
	{
		auth := v1.Group("/auth")
		auth.POST("/register", middleware.NewFixedWindowLimiter(5, time.Minute, 10000).Middleware(), authHandler.Register)
		auth.POST("/login", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), authHandler.Login)
		auth.POST("/refresh", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), authHandler.Refresh)
		auth.POST("/logout", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), authHandler.Logout)

		v1.GET("/app/releases", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), appReleaseHandler.List)
		v1.GET("/app/releases/latest", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), appReleaseHandler.Latest)
		v1.GET("/app/releases/:version_code/download", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), appReleaseHandler.Download)
		refreshTokenRepository := repository.NewRefreshTokenRepository(db)
		apkManagementAuth := middleware.RequirePermission(tokens, accountGroupRepository, model.PermissionAPKManagement, refreshTokenRepository)
		groupManagementAuth := middleware.RequirePermission(tokens, accountGroupRepository, model.PermissionAccountGroupManagement, refreshTokenRepository)
		v1.GET("/admin/app/releases", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), apkManagementAuth, appReleaseHandler.List)
		v1.DELETE("/admin/app/releases/:version_code", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), apkManagementAuth, appReleaseHandler.Delete)
		v1.POST("/admin/app/releases", middleware.NewFixedWindowLimiter(5, time.Minute, 10000).Middleware(), apkManagementAuth, appReleaseHandler.Publish)
		v1.GET("/admin/clients", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), apkManagementAuth, sessionMetricsHandler.ListInstalledClients)
		v1.GET("/admin/clients/:hardware_id", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), apkManagementAuth, sessionMetricsHandler.GetInstalledClient)
		airspaceManagementAuth := middleware.RequirePermission(tokens, accountGroupRepository, model.PermissionAirspaceManagement, refreshTokenRepository)
		v1.GET("/admin/airspace", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), airspaceManagementAuth, airspaceHandler.List)
		v1.POST("/admin/airspace", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), airspaceManagementAuth, airspaceHandler.Add)
		v1.PUT("/admin/airspace/current", middleware.NewFixedWindowLimiter(20, time.Minute, 10000).Middleware(), airspaceManagementAuth, airspaceHandler.Select)
		v1.DELETE("/admin/airspace/:filename", middleware.NewFixedWindowLimiter(20, time.Minute, 10000).Middleware(), airspaceManagementAuth, airspaceHandler.Delete)
		v1.GET("/admin/account-groups", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), groupManagementAuth, accountGroupHandler.List)
		v1.POST("/admin/account-groups", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), groupManagementAuth, accountGroupHandler.Create)
		v1.PUT("/admin/account-groups/:group_id/permissions", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), groupManagementAuth, accountGroupHandler.UpdatePermissions)
		v1.PUT("/admin/accounts/:user_id/groups", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), groupManagementAuth, accountGroupHandler.SetAccountGroups)
		v1.GET("/map/active-locations", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), middleware.OptionalAuth(tokens, repository.NewRefreshTokenRepository(db)), trackingHandler.ListPublicLocations)
		v1.GET("/profile-images/:image_key", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), profileImageHandler.Get)
		v1.POST("/metrics/session", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), middleware.OptionalAuth(tokens, repository.NewRefreshTokenRepository(db)), sessionMetricsHandler.Ingest)
		// The shared file manager is intentionally public: anyone with the link can
		// browse, upload, download, and delete inside the sandboxed storage root.
		v1.GET("/files", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), fileManagerHandler.List)
		v1.POST("/files", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), fileManagerHandler.Upload)
		v1.DELETE("/files", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), fileManagerHandler.Delete)
		v1.POST("/files/directories", middleware.NewFixedWindowLimiter(20, time.Minute, 10000).Middleware(), fileManagerHandler.CreateDirectory)
		v1.GET("/files/download", middleware.NewFixedWindowLimiter(240, time.Minute, 10000).Middleware(), fileManagerHandler.Download)
		// The current airspace file is published to every client; ETag
		// revalidation keeps repeat downloads cheap. Clients read the file name
		// from /airspace/current and use it as the title.
		v1.GET("/airspace", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), airspaceHandler.Download)
		v1.HEAD("/airspace", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), airspaceHandler.Download)
		v1.GET("/airspace/current", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), airspaceHandler.CurrentFile)
		v1.GET("/airspace/files/:filename", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), airspaceHandler.DownloadFile)
		// The ASFC certificate console relays fixed 57fly training endpoints.
		// Routes that act on a pilot's ASFC account require the ASFC token in
		// X-ASFC-Token; credentials and tokens are never persisted by the server.
		v1.POST("/asfc/login", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), asfcHandler.Login)
		v1.GET("/asfc/captcha", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), asfcHandler.Captcha)
		v1.POST("/asfc/sms-code", middleware.NewFixedWindowLimiter(5, time.Minute, 10000).Middleware(), asfcHandler.SendSMSCode)
		v1.GET("/asfc/profile", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), asfcHandler.Profile)
		v1.GET("/asfc/certificate", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), asfcHandler.Certificate)
		v1.GET("/asfc/coaches", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), asfcHandler.Coaches)
		v1.POST("/asfc/uploads", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), asfcHandler.UploadImage)
		v1.POST("/asfc/certificate", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), asfcHandler.ApplyCertificate)
		// Dashboard layouts are published read-only: signed-out clients may list
		// and download every pilot's layouts, while uploads, renames and deletes
		// stay behind authentication (see the protected routes below). Likes need
		// an account; applies are recorded for signed-out readers too as long as
		// they address the layout by its owner.
		v1.GET("/dashboard-layouts", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), middleware.OptionalAuth(tokens, repository.NewRefreshTokenRepository(db)), dashboardLayoutHandler.List)
		v1.GET("/dashboard-layouts/:layout_id", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), middleware.OptionalAuth(tokens, repository.NewRefreshTokenRepository(db)), dashboardLayoutHandler.Get)
		v1.POST("/dashboard-layouts/:layout_id/apply", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), middleware.OptionalAuth(tokens, repository.NewRefreshTokenRepository(db)), dashboardLayoutHandler.Apply)
		protected := v1.Group("")
		protected.Use(middleware.RequireAuth(tokens, repository.NewRefreshTokenRepository(db)))
		protected.GET("/user/profile", userHandler.Profile)
		protected.GET("/user/permissions", accountGroupHandler.MyPermissions)
		protected.POST("/auth/logout-others", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), authHandler.LogoutOthers)
		protected.PATCH("/user/profile", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), userHandler.UpdateProfile)
		protected.POST("/user/profile-image", middleware.NewFixedWindowLimiter(10, time.Hour, 10000).Middleware(), profileImageHandler.Upload)
		protected.DELETE("/user/profile-image", middleware.NewFixedWindowLimiter(10, time.Hour, 10000).Middleware(), profileImageHandler.Remove)
		protected.POST("/user/change-password", middleware.NewFixedWindowLimiter(5, time.Minute, 10000).Middleware(), userHandler.ChangePassword)
		protected.GET("/tracking", trackingHandler.ListActive)
		protected.DELETE("/tracking/location-data", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), trackingHandler.DeleteLocationData)
		protected.GET("/tracking/live", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), realtime.NewWebSocketHandler(
			liveHub,
			cfg.CORSAllowedOrigin,
			repository.NewLiveRoomAuthorizer(db),
		))
		protected.POST("/tracking/sessions", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), trackingHandler.Start)
		protected.POST("/tracking/sessions/:session_id/points", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), trackingHandler.AddPoints)
		protected.PATCH("/tracking/sessions/:session_id/public-sharing", middleware.NewFixedWindowLimiter(20, time.Minute, 10000).Middleware(), trackingHandler.SetPublicSharing)
		protected.POST("/tracking/sessions/:session_id/stop", trackingHandler.Stop)
		protected.GET("/flight-logs", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), flightLogHandler.List)
		protected.GET("/flight-logs/identities", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), flightLogHandler.ListIdentities)
		protected.POST("/flight-logs", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), flightLogHandler.Import)
		protected.PUT("/flight-logs/sync", middleware.NewFixedWindowLimiter(5, time.Minute, 10000).Middleware(), flightLogHandler.Sync)
		protected.POST("/flight-logs/syncs", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), flightLogHandler.BeginSync)
		protected.PUT("/flight-logs/syncs/:sync_id/batches/:batch_index", middleware.NewFixedWindowLimiter(600, time.Minute, 10000).Middleware(), flightLogHandler.UploadSyncBatch)
		protected.PUT("/flight-logs/syncs/:sync_id/flights/:flight_index", middleware.NewFixedWindowLimiter(600, time.Minute, 10000).Middleware(), flightLogHandler.UploadSyncFlightArchive)
		protected.POST("/flight-logs/syncs/:sync_id/commit", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), flightLogHandler.CommitSync)
		protected.GET("/landing-points", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), landingPointHandler.List)
		protected.POST("/landing-points", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), landingPointHandler.Import)
		protected.POST("/dashboard-layouts", middleware.NewFixedWindowLimiter(20, time.Minute, 10000).Middleware(), dashboardLayoutHandler.Save)
		protected.PATCH("/dashboard-layouts/:layout_id", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), dashboardLayoutHandler.Rename)
		protected.DELETE("/dashboard-layouts/:layout_id", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), dashboardLayoutHandler.Delete)
		protected.POST("/dashboard-layouts/:layout_id/like", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), dashboardLayoutHandler.Like)
		protected.DELETE("/dashboard-layouts/:layout_id/like", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), dashboardLayoutHandler.Unlike)
		protected.GET("/competition-tasks", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), competitionTaskHandler.List)
		protected.PUT("/user/competition-task", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), competitionTaskHandler.Replace)
		protected.DELETE("/user/competition-task", middleware.NewFixedWindowLimiter(10, time.Minute, 10000).Middleware(), competitionTaskHandler.DeleteOwn)
		protected.GET("/user/current-competition-task", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), competitionTaskHandler.Current)
		protected.PUT("/user/current-competition-task", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), competitionTaskHandler.SetCurrent)
		protected.GET("/chat/messages", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), chatHandler.ListMessages)
		protected.POST("/chat/media", middleware.NewFixedWindowLimiter(20, time.Hour, 10000).Middleware(), chatMediaHandler.Upload)
		protected.GET("/chat/media/:media_id", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), chatMediaHandler.Get)
		protected.GET("/chat/accounts", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), chatHandler.SearchAccounts)
		protected.GET("/chat/conversations", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), chatHandler.ListConversations)
		protected.PUT("/chat/conversations/:pilot_number/pin", middleware.NewFixedWindowLimiter(30, time.Minute, 10000).Middleware(), chatHandler.SetConversationPinned)
		protected.PUT("/chat/conversations/:pilot_number/read", middleware.NewFixedWindowLimiter(120, time.Minute, 10000).Middleware(), chatHandler.MarkConversationRead)
		protected.GET("/chat/pilots/:pilot_number/location-status", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), chatHandler.PilotLocationStatus)
		protected.POST("/chat/socket-ticket", middleware.NewFixedWindowLimiter(20, time.Minute, 10000).Middleware(), chatHandler.IssueSocketTicket)
		v1.GET("/chat/ws", middleware.NewFixedWindowLimiter(60, time.Minute, 10000).Middleware(), chatHandler.WebSocket(cfg.CORSAllowedOrigin))
	}
	return engine, nil
}

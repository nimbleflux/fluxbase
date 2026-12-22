package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/auth"
	"github.com/nimbleflux/fluxbase/internal/config"
	"github.com/nimbleflux/fluxbase/internal/email"
	"github.com/nimbleflux/fluxbase/internal/middleware"
)

type AuthModule struct {
	Service               *auth.Service
	CaptchaService        *auth.CaptchaService
	SystemSettingsService *auth.SystemSettingsService
	UserMgmtService       *auth.UserManagementService
	InvitationService     *auth.InvitationService
	Handlers              *AuthHandlers
	SQLHandler            *SQLHandler
	RequireAuth           fiber.Handler
	OptionalAuth          fiber.Handler
}

func (m *AuthModule) Name() string { return "auth" }

func (m *AuthModule) Init(ctx context.Context, registry *ServiceRegistry) error {
	cfg := registry.Config
	db := registry.DB

	lazyEmailService := GetService[*email.LazyService](registry)
	var emailService email.Service
	if lazyEmailService != nil {
		emailService = lazyEmailService
	}

	authService := auth.NewService(db, &cfg.Auth, emailService, cfg.GetPublicBaseURL(), registry.Metrics,
		auth.WithRedirectOrigins(resetRedirectOrigins(cfg)...),
	)
	authService.SetEncryptionKey(cfg.EncryptionKeyBytes)
	totpRateLimiter := auth.NewTOTPRateLimiter(db, auth.DefaultTOTPRateLimiterConfig())
	authService.SetTOTPRateLimiter(totpRateLimiter)
	m.Service = authService

	clientKeyService := auth.NewClientKeyService(db, authService.GetSettingsCache())

	m.UserMgmtService = auth.NewUserManagementService(
		auth.NewUserRepository(db),
		auth.NewSessionRepository(db),
		auth.NewPasswordHasherWithConfig(auth.PasswordHasherConfig{MinLength: cfg.Auth.PasswordMinLen, Cost: cfg.Auth.BcryptCost}),
		emailService,
		cfg.GetPublicBaseURL(),
	)

	captchaService, err := auth.NewCaptchaService(&cfg.Security.Captcha)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to initialize CAPTCHA service - CAPTCHA protection disabled")
		captchaService = nil
	}
	m.CaptchaService = captchaService

	authHandler := NewAuthHandler(db, authService, captchaService, cfg.GetPublicBaseURL(), resolvePublishableAnonKey(cfg))

	dashboardJWTManager, err := auth.NewJWTManager(cfg.Auth.JWTSecret, 24*time.Hour, 168*time.Hour)
	if err != nil {
		return fmt.Errorf("failed to create dashboard JWT manager: %w", err)
	}
	dashboardAuthService := auth.NewDashboardAuthService(db, dashboardJWTManager, cfg.Auth.TOTPIssuer)
	dashboardAuthService.SetTokenBlacklistService(authService.TokenBlacklistService())

	systemSettingsService := auth.NewSystemSettingsService(db)
	systemSettingsService.SetCache(authService.GetSettingsCache())
	m.SystemSettingsService = systemSettingsService

	adminAuthHandler := NewAdminAuthHandler(authService, auth.NewUserRepository(db), dashboardAuthService, systemSettingsService, cfg)
	clientKeyHandler := NewClientKeyHandler(clientKeyService)

	userMgmtHandler := NewUserManagementHandler(m.UserMgmtService, authService)
	invitationService := auth.NewInvitationService(db)
	m.InvitationService = invitationService
	invitationHandler := NewInvitationHandler(invitationService, dashboardAuthService, emailService, cfg.GetPublicBaseURL())

	oauthProviderHandler := NewOAuthProviderHandler(db, authService.GetSettingsCache(), cfg.EncryptionKeyBytes, cfg.GetPublicBaseURL(), cfg.Auth.OAuthProviders)
	jwtManager, err := auth.NewJWTManager(cfg.Auth.JWTSecret, cfg.Auth.JWTExpiry, cfg.Auth.RefreshExpiry)
	if err != nil {
		return fmt.Errorf("failed to create JWT manager: %w", err)
	}
	oauthHandler := NewOAuthHandler(db, authService, jwtManager, cfg.GetPublicBaseURL(), cfg.EncryptionKeyBytes, cfg.Auth.OAuthProviders)

	samlService, samlErr := auth.NewSAMLService(db, cfg.GetPublicBaseURL(), cfg.Auth.SAMLProviders)
	if samlErr != nil {
		log.Warn().Err(samlErr).Msg("Failed to initialize SAML service from config")
	}
	if samlService != nil {
		if err := samlService.LoadProvidersFromDB(ctx); err != nil {
			log.Warn().Err(err).Msg("Failed to load SAML providers from database")
		}
	}
	samlProviderHandler := NewSAMLProviderHandler(db, samlService)

	var samlHandler *SAMLHandler
	if samlService != nil {
		samlHandler = NewSAMLHandler(samlService, authService)
	}

	dashboardAuthHandler := NewDashboardAuthHandler(dashboardAuthService, dashboardJWTManager, db, samlService, emailService, cfg.GetPublicBaseURL(), cfg.EncryptionKeyBytes, oauthHandler)
	adminSessionHandler := NewAdminSessionHandler(auth.NewSessionRepository(db))

	if err := oauthProviderHandler.EncryptExistingSecrets(ctx); err != nil {
		log.Error().Err(err).Msg("Failed to encrypt existing OAuth provider secrets")
	}

	m.SQLHandler = NewSQLHandler(db, authService)

	m.Handlers = &AuthHandlers{
		Handler:          authHandler,
		AdminHandler:     adminAuthHandler,
		DashboardHandler: dashboardAuthHandler,
		ClientKeyHandler: clientKeyHandler,
		ClientKeyService: clientKeyService,
		OAuthProvider:    oauthProviderHandler,
		OAuth:            oauthHandler,
		SAMLProvider:     samlProviderHandler,
		SAML:             samlHandler,
		SAMLService:      samlService,
		AdminSession:     adminSessionHandler,
		UserManagement:   userMgmtHandler,
		Invitation:       invitationHandler,
		SettingsCache:    authService.GetSettingsCache(),
	}

	m.RequireAuth = middleware.RequireAuthOrServiceKey(authService, clientKeyService, db.Pool(), &cfg.Security, dashboardJWTManager)
	m.OptionalAuth = middleware.OptionalAuthOrServiceKey(authService, clientKeyService, db.Pool(), &cfg.Security, dashboardJWTManager)

	registry.Register(m.Service)
	registry.Register(m.CaptchaService)
	registry.Register(m.SystemSettingsService)
	registry.Register(m.UserMgmtService)
	registry.Register(m.InvitationService)
	registry.Register(authService.JWTManager())
	registry.Register(authService.TokenBlacklistService())
	registry.Register(authService.MFAService())
	registry.Register(authService.IdentityService())
	registry.Register(authService.NonceService())
	registry.Register(authService.PasswordResetService())
	registry.Register(authService.MagicLinkService())

	return nil
}

// resetRedirectOrigins lists the CORS origins a password-reset link may also
// point at: a front end allowed to call the API from its own origin is allowed
// to receive the reset token. A wildcard CORS policy names no such front end,
// so it grants nothing here.
func resetRedirectOrigins(cfg *config.Config) []string {
	origins := make([]string, 0, len(cfg.CORS.AllowedOrigins))
	for _, origin := range cfg.CORS.AllowedOrigins {
		if strings.TrimSpace(origin) != "*" {
			origins = append(origins, origin)
		}
	}
	return origins
}

func (m *AuthModule) Shutdown(ctx context.Context) error {
	if m.Handlers != nil && m.Handlers.OAuth != nil {
		m.Handlers.OAuth.Stop()
	}
	return nil
}

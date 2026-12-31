package admin

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type CheckinHandler struct {
	svc      *service.CheckinService
	settings *service.SettingService
}

func NewCheckinHandler(svc *service.CheckinService, settings *service.SettingService) *CheckinHandler {
	return &CheckinHandler{svc: svc, settings: settings}
}

func requireCheckinAdmin(c *gin.Context) bool {
	role, ok := middleware.GetUserRoleFromContext(c)
	if !ok || role != service.RoleAdmin {
		response.Forbidden(c, "Admin access required")
		return false
	}
	return true
}

func (h *CheckinHandler) GetSwitch(c *gin.Context) {
	if !requireCheckinAdmin(c) {
		return
	}
	enabled, err := h.settings.IsUserCheckinEnabled(c.Request.Context())
	if !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"enabled": enabled})
	}
}

func (h *CheckinHandler) SaveSwitch(c *gin.Context) {
	if !requireCheckinAdmin(c) {
		return
	}
	var input struct {
		Enabled *bool `json:"enabled" binding:"required"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Enabled == nil {
		response.ErrorFrom(c, service.ErrCheckinConfig)
		return
	}
	if err := h.settings.SetUserCheckinEnabled(c.Request.Context(), *input.Enabled); !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"enabled": *input.Enabled})
	}
}

func checkinTierID(c *gin.Context) (int64, bool) {
	if !requireCheckinAdmin(c) {
		return 0, false
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid tier ID")
		return 0, false
	}
	return id, true
}

func (h *CheckinHandler) Get(c *gin.Context) {
	id, ok := checkinTierID(c)
	if !ok {
		return
	}
	cfg, err := h.svc.GetTierConfig(c.Request.Context(), id)
	if !response.ErrorFrom(c, err) {
		response.Success(c, cfg)
	}
}

func (h *CheckinHandler) Save(c *gin.Context) {
	id, ok := checkinTierID(c)
	if !ok {
		return
	}
	var input struct {
		Enabled *bool  `json:"enabled" binding:"required"`
		Min     *int64 `json:"min_cents"`
		Max     *int64 `json:"max_cents"`
		Cap     *int64 `json:"monthly_cap_cents"`
		Days    *int   `json:"validity_days"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Enabled == nil {
		response.ErrorFrom(c, service.ErrCheckinConfig)
		return
	}
	cfg := service.CheckinConfig{Enabled: *input.Enabled}
	if cfg.Enabled || input.Min != nil || input.Max != nil || input.Cap != nil || input.Days != nil {
		if input.Min == nil || input.Max == nil || input.Cap == nil || input.Days == nil || *input.Min < 1 {
			response.ErrorFrom(c, service.ErrCheckinConfig)
			return
		}
		cfg.MinCents = *input.Min
		cfg.MaxCents = *input.Max
		cfg.MonthlyCapCents = *input.Cap
		cfg.ValidityDays = *input.Days
	}
	saved, err := h.svc.SaveTierConfig(c.Request.Context(), id, cfg)
	if !response.ErrorFrom(c, err) {
		response.Success(c, saved)
	}
}

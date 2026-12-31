package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type CheckinHandler struct{ svc *service.CheckinService }

func NewCheckinHandler(svc *service.CheckinService) *CheckinHandler { return &CheckinHandler{svc: svc} }

func (h *CheckinHandler) Status(c *gin.Context) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	status, err := h.svc.GetStatus(c.Request.Context(), subject.UserID)
	if !response.ErrorFrom(c, err) {
		response.Success(c, status)
	}
}

func (h *CheckinHandler) SignIn(c *gin.Context) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	var input struct {
		Date string `json:"checkin_date" binding:"required"`
	}
	if c.ShouldBindJSON(&input) != nil {
		response.ErrorFrom(c, service.ErrCheckinInvalidDate)
		return
	}
	reward, err := h.svc.SignIn(c.Request.Context(), subject.UserID, input.Date)
	if !response.ErrorFrom(c, err) {
		response.Success(c, reward)
	}
}

func (h *CheckinHandler) Claim(c *gin.Context) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	result, err := h.svc.ClaimPending(c.Request.Context(), subject.UserID)
	if !response.ErrorFrom(c, err) {
		response.Success(c, result)
	}
}

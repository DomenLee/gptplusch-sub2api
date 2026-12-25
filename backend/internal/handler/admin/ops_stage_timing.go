package admin

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *OpsHandler) StageTiming(c *gin.Context) {
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	if err := h.opsService.RequireMonitoringEnabled(ctx); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if c.Query("view") == "detail" {
		id := strings.TrimSpace(c.Query("request_id"))
		key, err := strconv.ParseInt(c.Query("api_key_id"), 10, 64)
		if err != nil || key <= 0 || id == "" || len(id) > 512 {
			response.BadRequest(c, "Invalid request_id or api_key_id")
			return
		}
		sample, err := h.opsService.FindStage(ctx, id, key)
		if err != nil {
			response.Error(c, http.StatusInternalServerError, "Stage detail query failed")
			return
		}
		response.Success(c, gin.H{"sample": sample})
		return
	}
	if c.Query("view") != "summary" {
		response.BadRequest(c, "Invalid timing view")
		return
	}
	start, end, err := parseOpsTimeRange(c, "1h")
	if err != nil || !start.Before(end) {
		response.BadRequest(c, "Invalid timing range")
		return
	}
	f := service.StageFilter{Start: start, End: end, Model: strings.TrimSpace(c.Query("model")), Platform: strings.TrimSpace(c.Query("platform"))}
	for name, p := range map[string]*int64{"group_id": &f.Group, "account_id": &f.Account} {
		if v := c.Query(name); v != "" {
			*p, err = strconv.ParseInt(v, 10, 64)
			if err != nil || *p <= 0 {
				response.BadRequest(c, "Invalid "+name)
				return
			}
		}
	}
	result, err := h.opsService.StageSummary(ctx, f)
	if err != nil {
		response.Error(c, http.StatusInternalServerError, "Stage summary query failed")
		return
	}
	response.Success(c, result)
}

package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestStageTimingValidation(t *testing.T) {
	h := &OpsHandler{opsService: &service.OpsService{}}
	for _, q := range []string{"", "view=detail&request_id=test", "view=detail&api_key_id=1", "view=summary&account_id=-1", "view=summary&group_id=0", "view=summary&start_time=invalid"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/ops/response-stages?"+q, nil)
		h.StageTiming(c)
		require.Equal(t, 400, rec.Code, q)
	}
}

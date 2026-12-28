//go:build unit

package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountHandler_QualityRejectsBadInput(t *testing.T) {
	h := &AccountHandler{accountTestService: &service.AccountTestService{}}
	for _, tc := range []struct{ id, body string }{{"0", "{}"}, {"9", "{"}, {"9", `{"model_id":42}`}} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: tc.id}}
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		h.Quality(c)
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
}

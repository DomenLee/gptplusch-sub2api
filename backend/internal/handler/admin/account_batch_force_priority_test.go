package admin

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type forcePriorityCreateRecorder struct {
	*stubAdminService
	flags []*bool
}

func (s *forcePriorityCreateRecorder) CreateAccount(_ context.Context, in *service.CreateAccountInput) (*service.Account, error) {
	s.flags = append(s.flags, in.ForcePriority)
	return &service.Account{ID: int64(len(s.flags)), Platform: in.Platform, Type: in.Type}, nil
}
func TestBatchCreateForcePriority(t *testing.T) {
	svc := &forcePriorityCreateRecorder{stubAdminService: newStubAdminService()}
	handler := &AccountHandler{adminService: svc}
	router := gin.New()
	router.POST("/accounts/batch", handler.BatchCreate)
	body := `{"accounts":[{"name":"on","platform":"anthropic","type":"apikey","credentials":{},"force_priority":true},{"name":"off","platform":"anthropic","type":"apikey","credentials":{},"force_priority":false},{"name":"default","platform":"anthropic","type":"apikey","credentials":{}}]}`
	req := httptest.NewRequest(http.MethodPost, "/accounts/batch", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Len(t, svc.flags, 3)
	require.NotNil(t, svc.flags[0])
	require.True(t, *svc.flags[0])
	require.NotNil(t, svc.flags[1])
	require.False(t, *svc.flags[1])
	require.Nil(t, svc.flags[2])
}

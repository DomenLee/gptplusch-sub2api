package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
)

type accountQualityPromptContextKey struct{}

// AccountQualityResult is the account-scoped quality sample returned to admins.
// Optional visual reviews contribute to Score but never change the sampling Status.
type AccountQualityResult struct {
	AccountID int64                 `json:"account_id"`
	Model     string                `json:"model"`
	Quality   ChannelQuality        `json:"quality"`
	Recent    []ChannelQualityImage `json:"recent"`
}

func accountQualityKey(account *Account, model string) string {
	// Probe snapshots update updated_at on every request. Only identity, credentials
	// and the selected model should partition this account's history.
	credentials, _ := json.Marshal(account.Credentials)
	sum := sha256.Sum256(append([]byte(model+"\x00"), credentials...))
	return fmt.Sprintf("account:v1:%d:%x", account.ID, sum[:16])
}

func (s *AccountTestService) accountQualityTarget(ctx context.Context, accountID int64, modelID string) (*Account, string, error) {
	if s == nil || s.accountRepo == nil || s.qualityCache == nil {
		return nil, "", errors.New("account quality service is unavailable")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if account == nil {
		return nil, "", ErrAccountNotFound
	}
	if account.Platform != PlatformOpenAI || account.IsShadow() {
		return nil, "", infraerrors.BadRequest("INVALID_QUALITY_ACCOUNT", "请选择普通 OpenAI 账号后重试")
	}
	model := strings.TrimSpace(modelID)
	if model == "" {
		model = account.providerDefaultTestModel()
	}
	if model == "" {
		model = openai.DefaultTestModel
	}
	if isQualityMediaModel(model) || isQualityMediaModel(account.GetMappedModel(model)) {
		return nil, "", infraerrors.BadRequest("INVALID_QUALITY_MODEL", "质量测试只支持文本模型，请检查模型映射后重试")
	}
	return account, model, nil
}

// RunAccountQuality executes the same four quality tasks against one concrete
// account. AccountTestService keeps all provider-specific credentials and
// protocol handling in one place. Only the optional review uses a separate monitor.
func (s *AccountTestService) RunAccountQuality(ctx context.Context, accountID int64, modelID string) (*AccountQualityResult, error) {
	account, model, err := s.accountQualityTarget(ctx, accountID, modelID)
	if err != nil {
		return nil, err
	}
	key := accountQualityKey(account, model)
	previous, err := s.qualityCache.Load(ctx, key)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	active := func() bool { return ctx.Err() == nil }
	render := renderPelican
	if s.qualityMonitor != nil && s.qualityMonitor.quality != nil {
		render = s.qualityMonitor.quality.render
	}
	result := sampleQuality(ctx, func(ctx context.Context, prompt string) (string, int, error) {
		return s.runAccountQualityRequest(ctx, accountID, model, prompt)
	}, render, active)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.qualityMonitor.reviewPelican(ctx, &result, account.GroupIDs, model, account.GetMappedModel(model))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	result.CheckedAt = &now
	result.GroupID = accountID
	result.finish(previous)
	if err := s.qualityCache.Save(ctx, key, result, 24*time.Hour); err != nil {
		return nil, err
	}
	return s.accountQualityResult(ctx, account, model, key, result)
}

// AccountQualityDetail loads the latest account result and the recent pelican
// images without performing another upstream request.
func (s *AccountTestService) AccountQualityDetail(ctx context.Context, accountID int64, modelID string) (*AccountQualityResult, error) {
	account, model, err := s.accountQualityTarget(ctx, accountID, modelID)
	if err != nil {
		return nil, err
	}
	key := accountQualityKey(account, model)
	latest, err := s.qualityCache.Load(ctx, key)
	if err != nil {
		return nil, err
	}
	if latest == nil {
		return &AccountQualityResult{AccountID: accountID, Model: model, Recent: []ChannelQualityImage{}}, nil
	}
	return s.accountQualityResult(ctx, account, model, key, *latest)
}

func isQualityMediaModel(model string) bool {
	value := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(value, "image") ||
		strings.Contains(value, "video") ||
		strings.HasPrefix(value, "grok-imagine")
}

func (s *AccountTestService) accountQualityResult(ctx context.Context, account *Account, model, key string, latest ChannelQuality) (*AccountQualityResult, error) {
	rows, err := s.qualityCache.History(ctx, key, account.ID)
	if err != nil {
		return nil, err
	}
	recent := make([]ChannelQualityImage, 0, 3)
	for _, row := range rows {
		if row.CheckedAt == nil || len(recent) >= 3 {
			continue
		}
		stamp := row.CheckedAt.Unix()
		image := ChannelQualityImage{At: stamp, Failure: row.Failures["pelican"], Review: row.Review}
		if row.HasImage {
			image.Image, err = s.qualityCache.Image(ctx, key, account.ID, stamp)
			if err != nil || len(image.Image) == 0 {
				image.Failure = "imageLoad"
			}
		}
		recent = append(recent, image)
	}
	latest = latest.withoutLegacyDrawingScore()
	return &AccountQualityResult{AccountID: account.ID, Model: model, Quality: latest, Recent: recent}, nil
}

func (s *AccountTestService) runAccountQualityRequest(ctx context.Context, accountID int64, model, prompt string) (string, int, error) {
	w := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(w)
	ctx = context.WithValue(ctx, accountQualityPromptContextKey{}, prompt)
	ginCtx.Request = (&http.Request{}).WithContext(ctx)
	ginCtx.Set(accountTestBackgroundKey, true)
	testErr := s.TestAccountConnection(ginCtx, accountID, model, prompt, AccountTestModeDefault)
	text, message := parseTestSSEOutput(w.Body.String())
	if message == "" && testErr != nil {
		message = testErr.Error()
	}
	if message != "" {
		return text, http.StatusBadGateway, errors.New(message)
	}
	return text, http.StatusOK, nil
}

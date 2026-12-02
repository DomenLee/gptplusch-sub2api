package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestForcePriorityFilterByMinPriority(t *testing.T) {
	normalHigh := &Account{ID: 1, Priority: 1, ForcePriority: false}
	forceLow := &Account{ID: 2, Priority: 99, ForcePriority: true}
	forceHigh := &Account{ID: 3, Priority: 10, ForcePriority: true}

	candidates := []accountWithLoad{
		{account: normalHigh, loadInfo: &AccountLoadInfo{AccountID: 1, LoadRate: 0}},
		{account: forceLow, loadInfo: &AccountLoadInfo{AccountID: 2, LoadRate: 50}},
		{account: forceHigh, loadInfo: &AccountLoadInfo{AccountID: 3, LoadRate: 80}},
	}

	selected := filterByMinPriority(candidates)
	require.Len(t, selected, 1)
	require.Equal(t, int64(3), selected[0].account.ID)

	// Removing all force-priority accounts falls back cleanly to normal accounts.
	fallback := filterByMinPriority(candidates[:1])
	require.Len(t, fallback, 1)
	require.Equal(t, int64(1), fallback[0].account.ID)
}

func TestForcePrioritySortingAndShuffleIsolation(t *testing.T) {
	accounts := []*Account{
		{ID: 1, Priority: 1, ForcePriority: false},
		{ID: 2, Priority: 100, ForcePriority: true},
		{ID: 3, Priority: 2, ForcePriority: false},
		{ID: 4, Priority: 50, ForcePriority: true},
	}

	sortAccountsByPriorityAndLastUsed(accounts, false)
	require.Equal(t, int64(4), accounts[0].ID)
	require.Equal(t, int64(2), accounts[1].ID)
	require.Equal(t, int64(1), accounts[2].ID)
	require.Equal(t, int64(3), accounts[3].ID)

	sortAccountsByPriorityOnly(accounts, false)
	shuffleWithinPriority(accounts)
	require.True(t, accounts[0].ForcePriority)
	require.True(t, accounts[1].ForcePriority)
	require.False(t, accounts[2].ForcePriority)
	require.False(t, accounts[3].ForcePriority)
}

func TestForcePriorityOpenAISelectionOrderAndOverflow(t *testing.T) {
	scheduler := &defaultOpenAIAccountScheduler{}
	forceAcc := &Account{ID: 10, Priority: 99, ForcePriority: true}
	normalHighScore := &Account{ID: 20, Priority: 1, ForcePriority: false}
	normalMidScore := &Account{ID: 30, Priority: 2, ForcePriority: false}

	plan := openAIAccountLoadPlan{
		candidates: []openAIAccountCandidateScore{
			{account: normalHighScore, score: 0.99, loadInfo: &AccountLoadInfo{AccountID: 20, LoadRate: 0}},
			{account: forceAcc, score: 0.10, loadInfo: &AccountLoadInfo{AccountID: 10, LoadRate: 80}},
			{account: normalMidScore, score: 0.80, loadInfo: &AccountLoadInfo{AccountID: 30, LoadRate: 10}},
		},
		topK:                    2,
		includeOverflowFallback: true,
	}

	order := scheduler.buildOpenAISelectionOrder(OpenAIAccountScheduleRequest{}, plan)
	require.Len(t, order, 3)
	require.Equal(t, int64(10), order[0].account.ID, "force_priority account must be tried first regardless of score")
	require.False(t, order[1].account.ForcePriority, "normal accounts must follow for immediate overflow fallback")
	require.False(t, order[2].account.ForcePriority)
}

func TestForcePriorityLegacyAndGeminiComparators(t *testing.T) {
	forceAcc := &Account{ID: 1, Priority: 50, ForcePriority: true}
	normalAcc := &Account{ID: 2, Priority: 1, ForcePriority: false}

	openaiSvc := &OpenAIGatewayService{}
	require.True(t, openaiSvc.isBetterAccount(forceAcc, normalAcc))
	require.False(t, openaiSvc.isBetterAccount(normalAcc, forceAcc))

	geminiSvc := &GeminiMessagesCompatService{}
	require.True(t, geminiSvc.isBetterGeminiAccount(forceAcc, normalAcc))
	require.False(t, geminiSvc.isBetterGeminiAccount(normalAcc, forceAcc))
}

func TestForcePriorityOpenAITopKOverflowBeforeNormal(t *testing.T) {
	scheduler := &defaultOpenAIAccountScheduler{}
	forceA := &Account{ID: 1, Priority: 50, ForcePriority: true}
	forceB := &Account{ID: 2, Priority: 60, ForcePriority: true}
	normalC := &Account{ID: 3, Priority: 1, ForcePriority: false}

	plan := openAIAccountLoadPlan{
		candidates: []openAIAccountCandidateScore{
			{account: normalC, score: 0.99, loadInfo: &AccountLoadInfo{AccountID: 3, LoadRate: 0}},
			{account: forceA, score: 0.40, loadInfo: &AccountLoadInfo{AccountID: 1, LoadRate: 50}},
			{account: forceB, score: 0.20, loadInfo: &AccountLoadInfo{AccountID: 2, LoadRate: 80}},
		},
		topK:                    1,
		includeOverflowFallback: false,
	}

	order := scheduler.buildOpenAISelectionOrder(OpenAIAccountScheduleRequest{}, plan)
	require.Len(t, order, 3)
	require.True(t, order[0].account.ForcePriority, "first candidate must be Force")
	require.True(t, order[1].account.ForcePriority, "second candidate must still be Force even when TopK=1 and includeOverflowFallback=false")
	require.False(t, order[2].account.ForcePriority, "normal account must come after all Force accounts")
}

func TestForcePriorityOpenAICompactOrdering(t *testing.T) {
	scheduler := &defaultOpenAIAccountScheduler{}
	forceUnknown := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Priority: 50, ForcePriority: true}
	normalSupported := &Account{
		ID:            2,
		Platform:      PlatformOpenAI,
		Type:          AccountTypeOAuth,
		Priority:      1,
		ForcePriority: false,
		Extra:         map[string]any{"openai_compact_supported": true},
	}

	plan := openAIAccountLoadPlan{
		candidates: []openAIAccountCandidateScore{
			{account: normalSupported, score: 0.99, loadInfo: &AccountLoadInfo{AccountID: 2, LoadRate: 0}},
			{account: forceUnknown, score: 0.20, loadInfo: &AccountLoadInfo{AccountID: 1, LoadRate: 50}},
		},
		topK:                    2,
		includeOverflowFallback: true,
	}

	order := scheduler.buildOpenAISelectionOrder(OpenAIAccountScheduleRequest{RequireCompact: true}, plan)
	require.Len(t, order, 2)
	require.Equal(t, int64(1), order[0].account.ID, "Force account must precede Normal account under RequireCompact")
	require.Equal(t, int64(2), order[1].account.ID)
}

func TestForcePriorityPartitionOpenAIForceAccounts(t *testing.T) {
	a := &Account{ID: 1, ForcePriority: false}
	b := &Account{ID: 2, ForcePriority: true}
	c := &Account{ID: 3, ForcePriority: true}

	force, normal := partitionOpenAIForcePriorityAccounts([]*Account{a, b, c})
	require.Len(t, force, 2)
	require.Len(t, normal, 1)
	require.Equal(t, int64(2), force[0].ID)
	require.Equal(t, int64(3), force[1].ID)
	require.Equal(t, int64(1), normal[0].ID)
}

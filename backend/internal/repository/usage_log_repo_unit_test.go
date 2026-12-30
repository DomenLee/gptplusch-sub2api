//go:build unit

package repository

import (
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSafeDateFormat(t *testing.T) {
	tests := []struct {
		name        string
		granularity string
		expected    string
	}{
		// 合法值
		{"hour", "hour", "YYYY-MM-DD HH24:00"},
		{"day", "day", "YYYY-MM-DD"},
		{"week", "week", "IYYY-IW"},
		{"month", "month", "YYYY-MM"},

		// 非法值回退到默认
		{"空字符串", "", "YYYY-MM-DD"},
		{"未知粒度 year", "year", "YYYY-MM-DD"},
		{"未知粒度 minute", "minute", "YYYY-MM-DD"},

		// 恶意字符串
		{"SQL 注入尝试", "'; DROP TABLE users; --", "YYYY-MM-DD"},
		{"带引号", "day'", "YYYY-MM-DD"},
		{"带括号", "day)", "YYYY-MM-DD"},
		{"Unicode", "日", "YYYY-MM-DD"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := safeDateFormat(tc.granularity)
			require.Equal(t, tc.expected, got, "safeDateFormat(%q)", tc.granularity)
		})
	}
}

func TestBuildUsageLogBatchInsertQuery_UsesConflictDoNothing(t *testing.T) {
	log := &service.UsageLog{
		UserID:       1,
		APIKeyID:     2,
		AccountID:    3,
		RequestID:    "req-batch-no-update",
		Model:        "gpt-5",
		InputTokens:  10,
		OutputTokens: 5,
		TotalCost:    1.2,
		ActualCost:   1.2,
		CreatedAt:    time.Now().UTC(),
	}
	prepared := prepareUsageLogInsert(log)

	query, _ := buildUsageLogBatchInsertQuery([]string{usageLogBatchKey(log.RequestID, log.APIKeyID)}, map[string]usageLogInsertPrepared{
		usageLogBatchKey(log.RequestID, log.APIKeyID): prepared,
	})

	require.Contains(t, query, "ON CONFLICT (request_id, api_key_id) DO NOTHING")
	require.NotContains(t, strings.ToUpper(query), "DO UPDATE")
}

func TestExcludeAdminConditionsAndPreaggregatedGuard(t *testing.T) {
	conds, args := appendExcludeAdminWhereCondition(nil, nil, false, "")
	require.Empty(t, conds)
	require.Empty(t, args)

	conds, args = appendExcludeAdminWhereCondition(nil, nil, true, "")
	require.Len(t, conds, 1)
	require.Equal(t, "NOT EXISTS (SELECT 1 FROM users u_excl WHERE u_excl.id = user_id AND u_excl.role = $1)", conds[0])
	require.Equal(t, []any{service.RoleAdmin}, args)

	query, qArgs := appendExcludeAdminQueryFilter("SELECT 1 FROM usage_logs ul WHERE ul.created_at >= $1", []any{time.Now()}, true, "ul")
	require.Contains(t, query, "AND NOT EXISTS (SELECT 1 FROM users u_excl WHERE u_excl.id = ul.user_id AND u_excl.role = $2)")
	require.Len(t, qArgs, 2)
	require.Equal(t, service.RoleAdmin, qArgs[1])

	require.True(t, shouldUsePreaggregatedTrend("day", 0, 0, 0, 0, "", nil, nil, nil, "", nil, nil, false))
	require.False(t, shouldUsePreaggregatedTrend("day", 0, 0, 0, 0, "", nil, nil, nil, "", nil, nil, true))

	opsWhere, opsArgs := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{ExcludeAdmin: true})
	require.Contains(t, opsWhere, "NOT EXISTS (SELECT 1 FROM users u_excl WHERE u_excl.id = e.user_id AND u_excl.role = $1)")
	require.Equal(t, []any{service.RoleAdmin}, opsArgs)
}

package repository

import (
	"strings"
	"testing"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func TestAccountListOrderPinsForcePriorityFirstAcrossAllSortModes(t *testing.T) {
	cases := []struct {
		name      string
		sortBy    string
		sortOrder string
	}{
		{name: "default", sortBy: "", sortOrder: ""},
		{name: "name_asc", sortBy: "name", sortOrder: pagination.SortOrderAsc},
		{name: "name_desc", sortBy: "name", sortOrder: pagination.SortOrderDesc},
		{name: "priority_asc", sortBy: "priority", sortOrder: pagination.SortOrderAsc},
		{name: "priority_desc", sortBy: "priority", sortOrder: pagination.SortOrderDesc},
		{name: "created_at_desc", sortBy: "created_at", sortOrder: pagination.SortOrderDesc},
		{name: "upstream_billing_rate_asc", sortBy: "upstream_billing_rate", sortOrder: pagination.SortOrderAsc},
		{name: "upstream_billing_rate_desc", sortBy: "upstream_billing_rate", sortOrder: pagination.SortOrderDesc},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel := entsql.Dialect("postgres").Select("id").From(entsql.Table("accounts"))
			for _, apply := range accountListOrder(pagination.PaginationParams{
				SortBy:    tc.sortBy,
				SortOrder: tc.sortOrder,
			}) {
				apply(sel)
			}
			query, _ := sel.Query()
			_, orderClause, hasOrder := strings.Cut(query, " ORDER BY ")
			require.True(t, hasOrder, "expected ORDER BY clause in SQL: %s", query)
			require.True(
				t,
				strings.HasPrefix(orderClause, `"accounts"."force_priority" DESC, `) ||
					strings.HasPrefix(orderClause, `"force_priority" DESC, `),
				"force_priority DESC must be the primary sort key, got: %s",
				orderClause,
			)
		})
	}
}

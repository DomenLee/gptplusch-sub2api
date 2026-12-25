package repository

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Join only the freshly persisted billing row; never attach a replay to an
// older request with the same request_id. PostgreSQL timestamps have µs precision.
const saveStagesSQL = `
INSERT INTO ops_response_stages (usage_id,created_at,sample)
SELECT u.id,u.created_at,r.sample
FROM jsonb_to_recordset($1::jsonb) AS r(request_id text,api_key_id bigint,created_at timestamptz,sample jsonb)
JOIN usage_logs u ON u.api_key_id=r.api_key_id AND u.request_id=r.request_id
 AND u.created_at BETWEEN r.created_at - interval '1 microsecond' AND r.created_at + interval '1 microsecond'
WHERE u.created_at > now() - interval '168 hours'
ON CONFLICT (usage_id) DO NOTHING`

func (r *opsRepository) SaveStages(ctx context.Context, records []service.StageRecord) error {
	if len(records) == 0 {
		return nil
	}
	b, err := json.Marshal(records)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, saveStagesSQL, string(b))
	return err
}

const purgeStagesSQL = `DELETE FROM ops_response_stages WHERE usage_id IN (
 SELECT usage_id FROM ops_response_stages WHERE created_at <= now() - interval '168 hours'
 ORDER BY created_at LIMIT 10000 FOR UPDATE SKIP LOCKED)`

func (r *opsRepository) PurgeStages(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, purgeStagesSQL)
	return err
}

const findStageSQL = `SELECT s.sample FROM ops_response_stages s JOIN usage_logs u ON u.id=s.usage_id
 WHERE u.request_id=$1 AND u.api_key_id=$2 AND s.created_at>now()-interval '168 hours'`

func (r *opsRepository) FindStage(ctx context.Context, id string, key int64) (*service.StageSample, error) {
	var b []byte
	err := r.db.QueryRowContext(ctx, findStageSQL, id, key).Scan(&b)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sample service.StageSample
	if err = json.Unmarshal(b, &sample); err != nil {
		return nil, err
	}
	return &sample, nil
}

const stageSummarySQL = `SELECT m.key,count(*),
 percentile_disc(0.50) WITHIN GROUP (ORDER BY m.value::bigint),
 percentile_disc(0.90) WITHIN GROUP (ORDER BY m.value::bigint),
 percentile_disc(0.99) WITHIN GROUP (ORDER BY m.value::bigint)
 FROM ops_response_stages s JOIN usage_logs u ON u.id=s.usage_id
 LEFT JOIN groups g ON g.id=u.group_id LEFT JOIN accounts a ON a.id=u.account_id
 CROSS JOIN LATERAL jsonb_each_text(s.sample->'ms') m
 WHERE s.created_at>now()-interval '168 hours' AND s.created_at>=$1 AND s.created_at<$2
 AND ($3::bigint=0 OR u.group_id=$3) AND ($4::bigint=0 OR u.account_id=$4)
 AND ($5::text='' OR u.model=$5) AND ($6::text='' OR COALESCE(NULLIF(g.platform,''),a.platform)=$6)
 GROUP BY m.key ORDER BY m.key`

func (r *opsRepository) StageSummary(ctx context.Context, f service.StageFilter) ([]service.StagePercentile, error) {
	rows, err := r.db.QueryContext(ctx, stageSummarySQL, f.Start, f.End, f.Group, f.Account, f.Model, f.Platform)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []service.StagePercentile{}
	for rows.Next() {
		var p service.StagePercentile
		if err := rows.Scan(&p.Stage, &p.Count, &p.P50, &p.P90, &p.P99); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

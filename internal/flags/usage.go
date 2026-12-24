package flags

import (
	"context"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/usage"
	"github.com/jackc/pgx/v5"
)

// DefaultUsageDays is how many days of usage GET .../usage returns by default.
const DefaultUsageDays = 30

// Usage is a flag's daily evaluation totals (SPEC §2, §4.3).
type Usage struct {
	From            string     `json:"from"` // the first UTC day covered, YYYY-MM-DD
	To              string     `json:"to"`   // the last, today
	LastEvaluatedAt *time.Time `json:"last_evaluated_at"`
	// Daily lists the days with evaluations, by day then environment key.
	// Days and environments with none are left out.
	Daily []UsageDay `json:"daily"`
}

// UsageDay is one environment's total for one day.
type UsageDay struct {
	Day         string `json:"day"` // YYYY-MM-DD, UTC
	Environment string `json:"environment"`
	Evaluations int64  `json:"evaluations"`
}

// FlagUsage returns a flag's usage over the last days days, counting today
// (UTC) as the first. days is at most the retention period.
func (s *Service) FlagUsage(ctx context.Context, projectKey, flagKey string, days int) (Usage, error) {
	if days < 1 || days > s.usageDays {
		return Usage{}, apperr.BadRequest("days must be between 1 and %d (USAGE_RETENTION_DAYS)", s.usageDays)
	}
	now := time.Now().UTC()
	from := usage.FirstDay(now, days)
	out := Usage{From: from.Format(time.DateOnly), To: now.Format(time.DateOnly), Daily: []UsageDay{}}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		ref, err := s.findFlag(ctx, tx, projectKey, flagKey, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT to_char(u.day, 'YYYY-MM-DD'), e.key, u.evaluations, u.last_evaluated_at
			  FROM flag_usage_daily u JOIN environments e ON e.id = u.environment_id
			 WHERE u.flag_id = $1 AND u.day >= $2::date
			 ORDER BY u.day, e.sort_order, e.key`, ref.flagID, from)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d UsageDay
			var last time.Time
			if err := rows.Scan(&d.Day, &d.Environment, &d.Evaluations, &last); err != nil {
				return err
			}
			out.Daily = append(out.Daily, d)
			if out.LastEvaluatedAt == nil || last.After(*out.LastEvaluatedAt) {
				out.LastEvaluatedAt = &last
			}
		}
		return rows.Err()
	})
	if err != nil {
		return Usage{}, apperr.Wrap("reading flag usage", err)
	}
	return out, nil
}

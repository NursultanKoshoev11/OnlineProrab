package analytics

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/subscriptions"
)

type DBTX interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

var ErrClientNotFound = errors.New("client not found")

type CurrencyTotal struct {
	Currency string
	Amount   string
	Entries  int64
}

type ProjectSummary struct {
	Name      string
	Address   string
	Status    string
	Budget    string
	Currency  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ClientStats struct {
	Phone             string
	Name              string
	Role              string
	RegisteredAt      time.Time
	SubscriptionPlan  string
	SubscriptionState string
	SubscriptionEnds  *time.Time
	ObjectsTotal      int64
	ObjectsActive     int64
	ObjectsArchived   int64
	TeamMembers       int64
	CostEntries       int64
	ReportCount       int64
	TaskCount         int64
	OpenTaskCount     int64
	DoneTaskCount     int64
	FileCount         int64
	CostTotals        []CurrencyTotal
	Projects          []ProjectSummary
}

func LoadClientStats(ctx context.Context, db DBTX, phone string) (ClientStats, error) {
	var stats ClientStats
	err := db.QueryRow(ctx, `
		SELECT u.phone,
		       COALESCE(NULLIF(u.name, ''), ''),
		       u.role,
		       u.created_at,
		       COALESCE(s.plan_code, ''),
		       COALESCE(`+subscriptions.EffectiveStatusSQL+`, ''),
		       s.current_period_end,
		       (SELECT COUNT(*) FROM projects p
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL),
		       (SELECT COUNT(*) FROM projects p
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND p.status = 'active'),
		       (SELECT COUNT(*) FROM projects p
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND p.status = 'archived'),
		       (SELECT COUNT(DISTINCT pm.user_id)
		        FROM project_members pm
		        JOIN projects p ON p.id = pm.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL),
		       (SELECT COUNT(*)
		        FROM cost_items ci
		        JOIN projects p ON p.id = ci.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND ci.deleted_at IS NULL),
		       (SELECT COUNT(*)
		        FROM daily_reports dr
		        JOIN projects p ON p.id = dr.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND dr.deleted_at IS NULL),
		       (SELECT COUNT(*)
		        FROM tasks t
		        JOIN projects p ON p.id = t.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND t.deleted_at IS NULL),
		       (SELECT COUNT(*)
		        FROM tasks t
		        JOIN projects p ON p.id = t.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND t.deleted_at IS NULL
		          AND t.status IN ('open', 'in_progress')),
		       (SELECT COUNT(*)
		        FROM tasks t
		        JOIN projects p ON p.id = t.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND t.deleted_at IS NULL
		          AND t.status = 'done'),
		       (SELECT COUNT(*)
		        FROM files f
		        JOIN projects p ON p.id = f.project_id
		        WHERE p.owner_id = u.id AND p.deleted_at IS NULL AND f.deleted_at IS NULL)
		FROM users u
		LEFT JOIN account_subscriptions s ON s.user_id = u.id
		WHERE u.phone = $1
	`, phone).Scan(
		&stats.Phone,
		&stats.Name,
		&stats.Role,
		&stats.RegisteredAt,
		&stats.SubscriptionPlan,
		&stats.SubscriptionState,
		&stats.SubscriptionEnds,
		&stats.ObjectsTotal,
		&stats.ObjectsActive,
		&stats.ObjectsArchived,
		&stats.TeamMembers,
		&stats.CostEntries,
		&stats.ReportCount,
		&stats.TaskCount,
		&stats.OpenTaskCount,
		&stats.DoneTaskCount,
		&stats.FileCount,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ClientStats{}, ErrClientNotFound
	}
	if err != nil {
		return ClientStats{}, fmt.Errorf("load client stats: %w", err)
	}

	rows, err := db.Query(ctx, `
		SELECT ci.currency, COALESCE(SUM(ci.amount), 0)::text, COUNT(*)
		FROM cost_items ci
		JOIN projects p ON p.id = ci.project_id
		WHERE p.owner_id = (SELECT id FROM users WHERE phone = $1)
		  AND p.deleted_at IS NULL AND ci.deleted_at IS NULL
		GROUP BY ci.currency
		ORDER BY ci.currency
	`, stats.Phone)
	if err != nil {
		return ClientStats{}, fmt.Errorf("load client cost totals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var total CurrencyTotal
		if err := rows.Scan(&total.Currency, &total.Amount, &total.Entries); err != nil {
			return ClientStats{}, fmt.Errorf("read client cost total: %w", err)
		}
		stats.CostTotals = append(stats.CostTotals, total)
	}
	if err := rows.Err(); err != nil {
		return ClientStats{}, fmt.Errorf("iterate client cost totals: %w", err)
	}

	projectRows, err := db.Query(ctx, `
		SELECT p.name,
		       COALESCE(p.address, ''),
		       p.status,
		       p.budget_amount::text,
		       p.currency,
		       p.created_at,
		       p.updated_at
		FROM projects p
		WHERE p.owner_id = (SELECT id FROM users WHERE phone = $1)
		  AND p.deleted_at IS NULL
		ORDER BY p.created_at DESC
	`, stats.Phone)
	if err != nil {
		return ClientStats{}, fmt.Errorf("load client projects: %w", err)
	}
	defer projectRows.Close()
	for projectRows.Next() {
		var project ProjectSummary
		if err := projectRows.Scan(
			&project.Name,
			&project.Address,
			&project.Status,
			&project.Budget,
			&project.Currency,
			&project.CreatedAt,
			&project.UpdatedAt,
		); err != nil {
			return ClientStats{}, fmt.Errorf("read client project: %w", err)
		}
		stats.Projects = append(stats.Projects, project)
	}
	if err := projectRows.Err(); err != nil {
		return ClientStats{}, fmt.Errorf("iterate client projects: %w", err)
	}
	return stats, nil
}

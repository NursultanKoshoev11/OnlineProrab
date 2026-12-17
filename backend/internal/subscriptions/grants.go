package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	phonePattern    = regexp.MustCompile(`^\+996[0-9]{9}$`)
	durationPattern = regexp.MustCompile(`^(\d+)(d|day|days|m|month|months|y|year|years)?$`)
)

var ErrInvalidPhone = errors.New("invalid phone number")

type DBTX interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type GrantResult struct {
	Phone        string
	PlanCode     string
	DurationDays int
	Status       string
	StartsAt     *time.Time
	EndsAt       *time.Time
	UserExists   bool
}

type AccessStatus struct {
	Phone             string
	UserExists        bool
	PlanCode          string
	Status            string
	CurrentPeriodEnd  *time.Time
	PendingGrantCount int
}

type UserSummary struct {
	Phone            string
	Name             string
	PlanCode         string
	Status           string
	CurrentPeriodEnd *time.Time
}

func NormalizePhone(value string) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), " ", "")
	if value != "" && !strings.HasPrefix(value, "+") {
		value = "+" + value
	}
	return value
}

func ValidatePhone(value string) error {
	if !phonePattern.MatchString(NormalizePhone(value)) {
		return ErrInvalidPhone
	}
	return nil
}

// ParseDuration converts bot-friendly values such as 30d, 3m, 6months, 1y,
// or a bare number of days into a bounded number of days.
func ParseDuration(value string) (int, error) {
	match := durationPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(value)))
	if match == nil {
		return 0, fmt.Errorf("invalid duration %q; use e.g. 30d, 3m, 6m or 1y", value)
	}
	n, err := strconv.Atoi(match[1])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("duration must be positive")
	}
	unit := match[2]
	switch unit {
	case "m", "month", "months":
		n *= 30
	case "y", "year", "years":
		n *= 365
	case "", "d", "day", "days":
		// Already expressed in days.
	default:
		return 0, fmt.Errorf("unsupported duration unit %q", unit)
	}
	if n > 3650 {
		return 0, fmt.Errorf("duration cannot exceed 10 years")
	}
	return n, nil
}

func GrantByPhone(ctx context.Context, db DBTX, phone, planCode string, durationDays int, issuer string) (GrantResult, error) {
	phone = NormalizePhone(phone)
	if err := ValidatePhone(phone); err != nil {
		return GrantResult{}, err
	}
	if planCode != "standard" && planCode != "max" {
		return GrantResult{}, fmt.Errorf("unknown plan %q; use standard or max", planCode)
	}
	if durationDays <= 0 || durationDays > 3650 {
		return GrantResult{}, fmt.Errorf("duration must be between 1 and 3650 days")
	}
	if strings.TrimSpace(issuer) == "" {
		return GrantResult{}, errors.New("grant issuer is required")
	}

	var userID string
	err := db.QueryRow(ctx, `SELECT id::text FROM users WHERE phone = $1`, phone).Scan(&userID)
	userExists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return GrantResult{}, fmt.Errorf("find user by phone: %w", err)
	}

	grant := GrantResult{
		Phone:        phone,
		PlanCode:     planCode,
		DurationDays: durationDays,
		Status:       "pending",
		UserExists:   userExists,
	}
	if userExists {
		startsAt, endsAt, err := activateSubscription(ctx, db, userID, planCode, durationDays)
		if err != nil {
			return GrantResult{}, err
		}
		grant.Status = "active"
		grant.StartsAt = &startsAt
		grant.EndsAt = &endsAt
		if _, err := db.Exec(ctx, `
			INSERT INTO subscription_grants
			    (phone, user_id, plan_code, duration_days, status, starts_at, ends_at, created_by_telegram_id)
			VALUES ($1, $2, $3, $4, 'active', $5, $6, $7)
		`, phone, userID, planCode, durationDays, startsAt, endsAt, issuer); err != nil {
			return GrantResult{}, fmt.Errorf("record active subscription grant: %w", err)
		}
		return grant, nil
	}

	if _, err := db.Exec(ctx, `
		INSERT INTO subscription_grants
		    (phone, plan_code, duration_days, status, created_by_telegram_id)
		VALUES ($1, $2, $3, 'pending', $4)
	`, phone, planCode, durationDays, issuer); err != nil {
		return GrantResult{}, fmt.Errorf("record pending subscription grant: %w", err)
	}
	return grant, nil
}

func ApplyPendingGrants(ctx context.Context, db DBTX, phone, userID string) error {
	phone = NormalizePhone(phone)
	rows, err := db.Query(ctx, `
		SELECT id::text, plan_code, duration_days
		FROM subscription_grants
		WHERE phone = $1 AND status = 'pending'
		ORDER BY created_at, id
		FOR UPDATE
	`, phone)
	if err != nil {
		return fmt.Errorf("load pending subscription grants: %w", err)
	}
	type pendingGrant struct {
		id           string
		planCode     string
		durationDays int
	}
	pending := make([]pendingGrant, 0)
	for rows.Next() {
		var grant pendingGrant
		if err := rows.Scan(&grant.id, &grant.planCode, &grant.durationDays); err != nil {
			rows.Close()
			return fmt.Errorf("read pending subscription grant: %w", err)
		}
		pending = append(pending, grant)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate pending subscription grants: %w", err)
	}
	rows.Close()

	for _, grant := range pending {
		startsAt, endsAt, err := activateSubscription(ctx, db, userID, grant.planCode, grant.durationDays)
		if err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `
			UPDATE subscription_grants
			SET user_id = $2, status = 'active', starts_at = $3, ends_at = $4
			WHERE id = $1 AND status = 'pending'
		`, grant.id, userID, startsAt, endsAt); err != nil {
			return fmt.Errorf("activate pending subscription grant: %w", err)
		}
	}
	return nil
}

// EffectiveStatusSQL is shared by read-only reports. A stored status can lag
// the actual expiry until the next authenticated request. Alias the row as s.
const EffectiveStatusSQL = `CASE
    WHEN s.status='trialing' AND s.trial_ends_at <= now() THEN 'expired'
    WHEN s.status='active' AND s.current_period_end <= now() THEN 'expired'
    ELSE s.status END`

func LoadStatus(ctx context.Context, db DBTX, phone string) (AccessStatus, error) {
	phone = NormalizePhone(phone)
	if err := ValidatePhone(phone); err != nil {
		return AccessStatus{}, err
	}

	status := AccessStatus{Phone: phone}
	var userID string
	err := db.QueryRow(ctx, `SELECT id::text FROM users WHERE phone = $1`, phone).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The pending count below is still useful for a person who has not
		// logged into the application yet.
	} else if err != nil {
		return AccessStatus{}, fmt.Errorf("find user by phone: %w", err)
	} else {
		status.UserExists = true
		var currentEnd *time.Time
		if err := db.QueryRow(ctx, `
			SELECT plan_code, `+EffectiveStatusSQL+`, current_period_end
			FROM account_subscriptions s
			WHERE user_id = $1
		`, userID).Scan(&status.PlanCode, &status.Status, &currentEnd); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return AccessStatus{}, fmt.Errorf("load account subscription: %w", err)
		} else if err == nil {
			status.CurrentPeriodEnd = currentEnd
		}
	}
	if err := db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM subscription_grants
		WHERE phone = $1 AND status = 'pending'
	`, phone).Scan(&status.PendingGrantCount); err != nil {
		return AccessStatus{}, fmt.Errorf("count pending subscription grants: %w", err)
	}
	return status, nil
}

func ListUsers(ctx context.Context, db DBTX, limit int) ([]UserSummary, error) {
	return listUsers(ctx, db, limit, false)
}

func ListUsersWithAccess(ctx context.Context, db DBTX, limit int) ([]UserSummary, error) {
	return listUsers(ctx, db, limit, true)
}

func listUsers(ctx context.Context, db DBTX, limit int, onlyWithAccess bool) ([]UserSummary, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	query := `
		SELECT u.phone,
		       COALESCE(NULLIF(u.name, ''), ''),
		       COALESCE(s.plan_code, ''),
		       COALESCE(` + EffectiveStatusSQL + `, ''),
		       s.current_period_end
		FROM users u
		LEFT JOIN account_subscriptions s ON s.user_id = u.id
		WHERE u.phone ~ '^\+996[0-9]{9}$'`
	if onlyWithAccess {
		query += `
			AND ((` + EffectiveStatusSQL + `) IN ('trialing', 'active') OR EXISTS (
				SELECT 1 FROM subscription_grants g
				WHERE g.phone = u.phone AND g.status = 'pending'
			))`
	}
	query += ` ORDER BY u.updated_at DESC, u.created_at DESC LIMIT $1`

	rows, err := db.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := make([]UserSummary, 0, limit)
	for rows.Next() {
		var user UserSummary
		if err := rows.Scan(&user.Phone, &user.Name, &user.PlanCode, &user.Status, &user.CurrentPeriodEnd); err != nil {
			return nil, fmt.Errorf("read user summary: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user summaries: %w", err)
	}
	return users, nil
}

func RevokeByPhone(ctx context.Context, db DBTX, phone string) (bool, error) {
	phone = NormalizePhone(phone)
	if err := ValidatePhone(phone); err != nil {
		return false, err
	}

	result, err := db.Exec(ctx, `
		UPDATE subscription_grants
		SET status = 'revoked', revoked_at = now()
		WHERE phone = $1 AND status IN ('pending', 'active')
	`, phone)
	if err != nil {
		return false, fmt.Errorf("revoke subscription grants: %w", err)
	}
	grantsChanged := result.RowsAffected() > 0
	var userID string
	err = db.QueryRow(ctx, `SELECT id::text FROM users WHERE phone = $1`, phone).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return grantsChanged, nil
	}
	if err != nil {
		return false, fmt.Errorf("find user by phone: %w", err)
	}
	result, err = db.Exec(ctx, `
		UPDATE account_subscriptions
		SET status = 'canceled', current_period_end = now(), updated_at = now()
		WHERE user_id = $1 AND status IN ('trialing', 'active')
	`, userID)
	if err != nil {
		return false, fmt.Errorf("cancel account subscription: %w", err)
	}
	return result.RowsAffected() > 0 || grantsChanged, nil
}

func activateSubscription(ctx context.Context, db DBTX, userID, planCode string, durationDays int) (time.Time, time.Time, error) {
	if _, err := db.Exec(ctx, `
		INSERT INTO account_subscriptions (user_id, plan_code, status, started_at, trial_ends_at)
		SELECT id, 'trial', 'trialing', created_at, created_at + interval '30 days'
		FROM users WHERE id = $1
		ON CONFLICT (user_id) DO NOTHING
	`, userID); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("ensure account subscription: %w", err)
	}

	var currentStatus string
	var trialEndsAt time.Time
	var currentPeriodEnd *time.Time
	if err := db.QueryRow(ctx, `
		SELECT status, trial_ends_at, current_period_end
		FROM account_subscriptions
		WHERE user_id = $1
		FOR UPDATE
	`, userID).Scan(&currentStatus, &trialEndsAt, &currentPeriodEnd); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("load account subscription for grant: %w", err)
	}

	now := time.Now().UTC()
	startsAt := now
	if currentStatus == "active" && currentPeriodEnd != nil && currentPeriodEnd.After(now) {
		startsAt = *currentPeriodEnd
	} else if currentStatus == "trialing" && trialEndsAt.After(now) {
		startsAt = trialEndsAt
	}
	endsAt := startsAt.Add(time.Duration(durationDays) * 24 * time.Hour)

	if _, err := db.Exec(ctx, `
		UPDATE account_subscriptions
		SET plan_code = $2,
		    status = 'active',
		    billing_period = 'grant',
		    current_period_end = $3,
		    updated_at = now()
		WHERE user_id = $1
	`, userID, planCode, endsAt); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("activate account subscription: %w", err)
	}
	return startsAt, endsAt, nil
}

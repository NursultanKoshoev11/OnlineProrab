package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type subscriptionPlan struct {
	ID                    string
	Name                  string
	PriceKGS              int
	AnnualDiscountPercent int
	MaxProjects           int
	MaxInvitedMembers     int
	TrialDays             int
}

var subscriptionPlans = []subscriptionPlan{
	{
		ID:                    "trial",
		Name:                  "Пробный период",
		PriceKGS:              0,
		AnnualDiscountPercent: 0,
		MaxProjects:           1,
		MaxInvitedMembers:     0,
		TrialDays:             30,
	},
	{
		ID:                    "standard",
		Name:                  "Стандартный",
		PriceKGS:              3000,
		AnnualDiscountPercent: 10,
		MaxProjects:           5,
		MaxInvitedMembers:     5,
	},
	{
		ID:                    "max",
		Name:                  "Максимальный",
		PriceKGS:              5000,
		AnnualDiscountPercent: 15,
		MaxProjects:           20,
		MaxInvitedMembers:     20,
	},
}

var (
	errSubscriptionExpired = errors.New("subscription expired")
	errProjectPlanLimit    = errors.New("project plan limit reached")
	errMemberPlanLimit     = errors.New("member plan limit reached")
)

type subscriptionState struct {
	Plan             subscriptionPlan
	Status           string
	BillingPeriod    string
	StartedAt        time.Time
	TrialEndsAt      time.Time
	CurrentPeriodEnd *time.Time
}

type subscriptionQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func planByCode(code string) (subscriptionPlan, error) {
	for _, plan := range subscriptionPlans {
		if plan.ID == code {
			return plan, nil
		}
	}
	return subscriptionPlan{}, fmt.Errorf("unknown subscription plan %q", code)
}

func planPrice(plan subscriptionPlan, billingPeriod string) (int, error) {
	if appState.IsStaging && appState.SubscriptionPriceOverrideKGS > 0 && plan.ID != "trial" {
		if billingPeriod != "month" && billingPeriod != "year" {
			return 0, fmt.Errorf("unknown billing period %q", billingPeriod)
		}
		return appState.SubscriptionPriceOverrideKGS, nil
	}
	if stagingTestPriceOverrideEnabled() && plan.ID != "trial" {
		if billingPeriod != "month" && billingPeriod != "year" {
			return 0, fmt.Errorf("unknown billing period %q", billingPeriod)
		}
		return appState.StagingTestPaymentPriceKGS, nil
	}
	switch billingPeriod {
	case "month":
		return plan.PriceKGS, nil
	case "year":
		return plan.PriceKGS * 12 * (100 - plan.AnnualDiscountPercent) / 100, nil
	default:
		return 0, fmt.Errorf("unknown billing period %q", billingPeriod)
	}
}

func stagingTestPriceOverrideEnabled() bool {
	return appState.IsStaging && appState.OBank.Enabled && appState.OBank.Test && appState.StagingTestPaymentPriceKGS > 0
}

// trialPeriod is the length of the free trial granted once per phone number.
const trialPeriod = 30 * 24 * time.Hour

// hashTrialPhone keys the trial ledger by a peppered hash, so the ledger that
// outlives a deleted account holds no readable phone number.
func hashTrialPhone(phoneNumber string) string {
	sum := sha256.Sum256([]byte("trial:" + normalizePhone(phoneNumber) + ":" + appState.JWTSecret))
	return hex.EncodeToString(sum[:])
}

// recordTrialGrant claims the trial for a phone number. It reports false when
// that number has already used its trial, including on an account that was
// deleted in the meantime.
func recordTrialGrant(ctx context.Context, db subscriptionQuerier, phoneNumber string) (bool, error) {
	var claimed bool
	err := db.QueryRow(ctx, `
        INSERT INTO trial_grants (phone_hash)
        VALUES ($1)
        ON CONFLICT (phone_hash) DO NOTHING
        RETURNING true
    `, hashTrialPhone(phoneNumber)).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record trial grant: %w", err)
	}
	return claimed, nil
}

// ensureInitialSubscription creates the subscription row of an account that has
// none. Exactly one concurrent caller wins the insert and then decides whether
// the phone number is still entitled to a trial, so parallel first requests
// cannot cost a legitimate new account its trial.
func ensureInitialSubscription(ctx context.Context, db subscriptionQuerier, userID string) error {
	var phoneNumber string
	var createdAt time.Time
	err := db.QueryRow(ctx, `
        INSERT INTO account_subscriptions (user_id, plan_code, status, started_at, trial_ends_at)
        SELECT id, 'trial', 'trialing', created_at, created_at + make_interval(hours => $2::int)
        FROM users
        WHERE id = $1
        ON CONFLICT (user_id) DO NOTHING
        RETURNING (SELECT phone FROM users WHERE id = $1), started_at
    `, userID, int(trialPeriod.Hours())).Scan(&phoneNumber, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// The row already existed, or the account is gone; the caller's own
		// query reports a missing account.
		return nil
	}
	if err != nil {
		return fmt.Errorf("create account subscription: %w", err)
	}

	claimed, err := recordTrialGrant(ctx, db, phoneNumber)
	if err != nil {
		return err
	}
	if claimed {
		return nil
	}
	// This number has already had its free trial.
	if _, err := db.Exec(ctx, `
        UPDATE account_subscriptions
        SET status = 'expired', trial_ends_at = started_at, updated_at = now()
        WHERE user_id = $1
    `, userID); err != nil {
		return fmt.Errorf("close repeated trial: %w", err)
	}
	return nil
}

func ensureSubscription(ctx context.Context, db subscriptionQuerier, userID string, lock bool) (subscriptionState, error) {
	// Only an account without a subscription row needs the insert. Attempting
	// it on every authenticated request left a dead tuple, a WAL record and a
	// transaction id behind each time, for a table with one row per user.
	var exists bool
	if err := db.QueryRow(ctx, `
        SELECT true FROM account_subscriptions WHERE user_id = $1
    `, userID).Scan(&exists); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return subscriptionState{}, fmt.Errorf("load account subscription: %w", err)
		}
		if err := ensureInitialSubscription(ctx, db, userID); err != nil {
			return subscriptionState{}, err
		}
	}

	query := `
        SELECT plan_code, status, billing_period, started_at, trial_ends_at, current_period_end
        FROM account_subscriptions
        WHERE user_id = $1`
	if lock {
		query += " FOR UPDATE"
	}

	var state subscriptionState
	var planCode string
	var currentPeriodEnd *time.Time
	if err := db.QueryRow(ctx, query, userID).Scan(
		&planCode,
		&state.Status,
		&state.BillingPeriod,
		&state.StartedAt,
		&state.TrialEndsAt,
		&currentPeriodEnd,
	); err != nil {
		return subscriptionState{}, fmt.Errorf("load account subscription: %w", err)
	}

	plan, err := planByCode(planCode)
	if err != nil {
		return subscriptionState{}, err
	}
	state.Plan = plan
	state.CurrentPeriodEnd = currentPeriodEnd
	if state.BillingPeriod == "" {
		state.BillingPeriod = "month"
	}

	now := time.Now().UTC()
	expired := state.Status == "trialing" && !state.TrialEndsAt.After(now)
	if state.Status == "active" && state.CurrentPeriodEnd != nil && !state.CurrentPeriodEnd.After(now) {
		expired = true
	}
	if expired {
		if _, err := db.Exec(ctx, `
            UPDATE account_subscriptions
            SET status = 'expired', updated_at = now()
            WHERE user_id = $1
        `, userID); err != nil {
			return subscriptionState{}, fmt.Errorf("expire account subscription: %w", err)
		}
		state.Status = "expired"
	}
	return state, nil
}

func subscriptionHTTPError(err error) (int, string, bool) {
	switch {
	case errors.Is(err, errSubscriptionExpired):
		return http.StatusForbidden, subscriptionExpiredMessage, true
	case errors.Is(err, errProjectPlanLimit):
		return http.StatusForbidden, "Достигнут лимит активных объектов тарифа. Архивируйте другой объект или смените тариф.", true
	case errors.Is(err, errMemberPlanLimit):
		return http.StatusForbidden, "Достигнут лимит участников тарифа. Смените тариф, чтобы добавить больше людей. На пробном периоде участников добавить нельзя.", true
	default:
		return 0, "", false
	}
}

func ensureProjectCreationAllowed(ctx context.Context, tx pgx.Tx, userID string) error {
	state, err := ensureSubscription(ctx, tx, userID, true)
	if err != nil {
		return err
	}
	if state.Status != "trialing" && state.Status != "active" {
		return errSubscriptionExpired
	}

	var projectCount int
	if err := tx.QueryRow(ctx, `
        SELECT COUNT(*)
        FROM projects
        WHERE owner_id = $1
          AND deleted_at IS NULL
          AND status = 'active'
    `, userID).Scan(&projectCount); err != nil {
		return fmt.Errorf("count account projects: %w", err)
	}
	if projectCount >= state.Plan.MaxProjects {
		return errProjectPlanLimit
	}
	return nil
}

func ensureProjectMemberCapacity(ctx context.Context, tx pgx.Tx, projectID, phone string) error {
	var ownerID string
	if err := tx.QueryRow(ctx, `
        SELECT owner_id::text
        FROM projects
        WHERE id = $1 AND deleted_at IS NULL
        FOR UPDATE
    `, projectID).Scan(&ownerID); err != nil {
		return fmt.Errorf("load project owner: %w", err)
	}

	state, err := ensureSubscription(ctx, tx, ownerID, true)
	if err != nil {
		return err
	}
	if state.Status != "trialing" && state.Status != "active" {
		return errSubscriptionExpired
	}

	var participantCount int
	if err := tx.QueryRow(ctx, `
        SELECT
            (SELECT COUNT(*) FROM project_members
             WHERE project_id = $1 AND role <> 'owner')
          + (SELECT COUNT(*) FROM project_invites
             WHERE project_id = $1
               AND accepted_at IS NULL
               AND revoked_at IS NULL
               AND expires_at > now()
               AND phone <> $2)
    `, projectID, phone).Scan(&participantCount); err != nil {
		return fmt.Errorf("count project participants: %w", err)
	}
	if participantCount >= state.Plan.MaxInvitedMembers {
		return errMemberPlanLimit
	}
	return nil
}

-- The access bot grants access by phone number: an administrator can give a
-- number a plan before its owner has ever opened the app, and the grant turns
-- into a subscription at the first login.
--
-- This table and the widened billing_period already exist in production: the
-- bot used to carry its own migrations and applied them there. The repository
-- did not have them, so a fresh environment could not run the bot at all.
-- Every statement is written to be a no-op against the production database.

CREATE TABLE IF NOT EXISTS subscription_grants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    phone TEXT NOT NULL,
    user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    plan_code TEXT NOT NULL
        CHECK (plan_code IN ('standard', 'max')),
    duration_days INTEGER NOT NULL
        CHECK (duration_days > 0 AND duration_days <= 3650),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'active', 'revoked')),
    starts_at TIMESTAMPTZ,
    ends_at TIMESTAMPTZ,
    created_by_telegram_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_subscription_grants_phone_status
    ON subscription_grants(phone, status, created_at);

CREATE INDEX IF NOT EXISTS idx_subscription_grants_user_status
    ON subscription_grants(user_id, status, created_at);

-- A granted subscription is neither bought by the month nor by the year, so
-- 'grant' has to be an allowed billing period. Dropping the constraint first
-- keeps this idempotent whichever of the two shapes the database is in.
ALTER TABLE account_subscriptions
    DROP CONSTRAINT IF EXISTS account_subscriptions_billing_period_check;

ALTER TABLE account_subscriptions
    ADD CONSTRAINT account_subscriptions_billing_period_check
    CHECK (billing_period IN ('month', 'year', 'grant'));

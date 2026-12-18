-- Apply as owner after creating three LOGIN roles. No secrets in this file.
BEGIN;
SET LOCAL lock_timeout = '3s';
SET LOCAL search_path = pg_catalog, public;
DO $$
DECLARE
  runtime text;
BEGIN
  FOREACH runtime IN ARRAY ARRAY['stroy_api','stroy_access_bot','stroy_watchdog'] LOOP
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname=runtime AND rolcanlogin AND
       NOT (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls))
       OR EXISTS (SELECT FROM pg_auth_members WHERE member=runtime::regrole)
       OR has_schema_privilege(runtime,'public','CREATE') THEN
       RAISE EXCEPTION 'Missing or privileged role %', runtime;
    END IF;
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO %I', current_database(), runtime);
  END LOOP;
END $$;
GRANT USAGE ON SCHEMA public TO stroy_api, stroy_access_bot, stroy_watchdog;

-- Review access to future tables in the migrations that introduce them.
GRANT SELECT ON schema_migrations TO stroy_api;
GRANT SELECT, INSERT, UPDATE, DELETE ON account_subscriptions, auth_attempts,
 auth_session_bootstrap_tokens, cost_items, daily_reports, expense_ai_search_attempts,
 file_storage_deletions, files, idempotency_keys, project_invites, project_members,
 projects, push_tokens, refresh_sessions, sms_login_codes, subscription_grants,
 subscription_payment_orders, support_tickets, tasks, trial_grants, users TO stroy_api;
GRANT SELECT, INSERT, DELETE ON audit_logs TO stroy_api;
GRANT USAGE ON SEQUENCE auth_attempts_id_seq, expense_ai_search_attempts_id_seq,
 file_storage_deletions_id_seq, idempotency_keys_id_seq TO stroy_api;

GRANT SELECT (id,phone,name,role,created_at,updated_at) ON users TO stroy_access_bot;
GRANT SELECT (id,name,address,owner_id,status,budget_amount,currency,created_at,updated_at,deleted_at)
 ON projects TO stroy_access_bot;
GRANT SELECT (project_id,user_id) ON project_members TO stroy_access_bot;
GRANT SELECT (project_id,deleted_at,amount,currency) ON cost_items TO stroy_access_bot;
GRANT SELECT (project_id,deleted_at) ON daily_reports TO stroy_access_bot;
GRANT SELECT (project_id,deleted_at,status) ON tasks TO stroy_access_bot;
GRANT SELECT (project_id,deleted_at) ON files TO stroy_access_bot;
GRANT SELECT, INSERT, UPDATE (status, plan_code, billing_period, current_period_end, updated_at)
 ON account_subscriptions TO stroy_access_bot;
GRANT SELECT, INSERT, UPDATE (status, revoked_at) ON subscription_grants TO stroy_access_bot;

ALTER ROLE stroy_watchdog SET default_transaction_read_only=on;
GRANT SELECT (created_at) ON users TO stroy_watchdog;
GRANT SELECT (deleted_at,created_at,status) ON projects TO stroy_watchdog;
GRANT SELECT (deleted_at,created_at,amount,created_by) ON cost_items TO stroy_watchdog;
GRANT SELECT (status,trial_ends_at,current_period_end) ON account_subscriptions TO stroy_watchdog;
GRANT SELECT (created_at,delivery_status) ON support_tickets TO stroy_watchdog;
GRANT SELECT (platform,last_seen_at) ON push_tokens TO stroy_watchdog;
COMMIT;

-- Foreign keys and filters that were doing sequential scans over whole tables.

-- Detaching a receipt scanned every expense of every project.
CREATE INDEX IF NOT EXISTS idx_cost_items_receipt_file
    ON cost_items(receipt_file_id)
    WHERE receipt_file_id IS NOT NULL;

-- The task list is ordered by creation date; only (project_id, status) existed.
CREATE INDEX IF NOT EXISTS idx_tasks_project_created
    ON tasks(project_id, created_at DESC)
    WHERE deleted_at IS NULL;

-- The daily SMS budget counts successful requests in a 24-hour window, and
-- neither indexed column was constrained by that query.
CREATE INDEX IF NOT EXISTS idx_auth_attempts_action_created_succeeded
    ON auth_attempts(action, created_at DESC)
    WHERE succeeded;

-- Deleting an account scanned the audit log, the fastest-growing table.
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor
    ON audit_logs(actor_id)
    WHERE actor_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_files_uploaded_by
    ON files(uploaded_by)
    WHERE uploaded_by IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_cost_items_created_by
    ON cost_items(created_by)
    WHERE created_by IS NOT NULL;

-- The expense list is sorted by spend date, but the only indexes covered the
-- creation date, so a long-running project had to scan and sort every row and
-- could outlive the request deadline.
CREATE INDEX IF NOT EXISTS idx_cost_items_project_spent_at
    ON cost_items(project_id, spent_at DESC, created_at DESC)
    WHERE deleted_at IS NULL;

-- Pending invitations are looked up by the invitee's phone number.
CREATE INDEX IF NOT EXISTS idx_project_invites_phone_pending
    ON project_invites(phone)
    WHERE accepted_at IS NULL AND revoked_at IS NULL;

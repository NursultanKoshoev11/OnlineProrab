-- Two invitations to the same number for the same project could exist at once
-- (the replace-then-insert pair was not atomic). The invitee then saw two
-- cards, possibly with different roles, and the earlier role silently won.
-- Keep the newest of any such pair and let the database enforce the rule.
UPDATE project_invites i
SET revoked_at = now()
WHERE i.accepted_at IS NULL
  AND i.revoked_at IS NULL
  AND EXISTS (
      SELECT 1 FROM project_invites newer
      WHERE newer.project_id = i.project_id
        AND newer.phone = i.phone
        AND newer.accepted_at IS NULL
        AND newer.revoked_at IS NULL
        AND (newer.created_at, newer.id) > (i.created_at, i.id)
  );

CREATE UNIQUE INDEX IF NOT EXISTS idx_project_invites_one_pending_per_phone
    ON project_invites(project_id, phone)
    WHERE accepted_at IS NULL AND revoked_at IS NULL;

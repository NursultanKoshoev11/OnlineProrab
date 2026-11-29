package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// DeleteAccount permanently removes the authenticated user's account.
// Projects the user owns that still have other members are handed over to a
// successor (the longest-standing manager, else worker, else viewer) so the
// team keeps its data; projects without other members are deleted with the
// account. Records the user created in shared projects stay and lose their
// author (ON DELETE SET NULL). Stored-file removals are recorded
// transactionally and processed by the storage deletion worker.
func DeleteAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}

	userID := userIDFromContext(r.Context())
	if userID == "" {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if appState.IsProductionLike && appState.DeletionJournal == nil {
		Error(w, http.StatusServiceUnavailable, "account deletion protection is unavailable")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to start account deletion")
		return
	}
	defer tx.Rollback(ctx)

	var lockedUserID, lockedPhone string
	if err := tx.QueryRow(ctx, `SELECT id::text, phone FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&lockedUserID, &lockedPhone); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusNotFound, "account not found")
			return
		}
		Error(w, http.StatusInternalServerError, "failed to lock account for deletion")
		return
	}

	transferred, err := transferOwnedSharedProjects(ctx, tx, userID)
	if err != nil {
		slog.Error("project_handover_failed", "request_id", requestIDFromContext(r.Context()), "error", err)
		Error(w, http.StatusInternalServerError, "failed to hand over shared projects")
		return
	}

	// Invitations are addressed to a phone number and carry no foreign key to
	// the account, so without this a deleted number that registered again was
	// silently put back into the projects it had been invited to.
	if _, err := tx.Exec(ctx, `
		UPDATE project_invites
		SET revoked_at = now()
		WHERE phone = $1 AND accepted_at IS NULL AND revoked_at IS NULL
	`, lockedPhone); err != nil {
		slog.Error("pending_invite_cleanup_failed", "request_id", requestIDFromContext(r.Context()), "error", err)
		Error(w, http.StatusInternalServerError, "failed to close pending invitations")
		return
	}

	result, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to delete account")
		return
	}
	if result.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "account not found")
		return
	}
	if appState.DeletionJournal != nil {
		// Persist the deletion intent outside both the database and upload snapshots
		// before committing so a restore cannot silently resurrect this account.
		if err := appState.DeletionJournal.RecordAccountDeletion(ctx, lockedUserID); err != nil {
			Error(w, http.StatusServiceUnavailable, "could not secure account deletion")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to complete account deletion")
		return
	}
	for _, handover := range transferred {
		publishProjectEvent(handover.projectID, "project_member", handover.newOwnerID, "owner_transferred")
	}

	JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

type projectHandover struct {
	projectID  string
	newOwnerID string
	archived   bool
}

type handoverCandidate struct {
	projectID   string
	successorID string
	status      string
	updatedAt   time.Time
}

// transferOwnedSharedProjects makes another member the owner of every live
// project the leaving user owns, preferring managers, then workers, then
// viewers, and the earliest member within a role.
//
// An inherited project must not hand the successor more active projects than
// their own plan allows, so the newest projects are handed over as they are
// and everything beyond the plan is archived rather than dropped: archived
// projects keep their data and stop counting against the limit.
func transferOwnedSharedProjects(ctx context.Context, tx pgx.Tx, userID string) ([]projectHandover, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT ON (pm.project_id)
		       pm.project_id::text, pm.user_id::text, p.status, p.updated_at
		FROM project_members pm
		JOIN projects p ON p.id = pm.project_id
		WHERE p.owner_id = $1
		  AND p.deleted_at IS NULL
		  AND pm.user_id <> $1
		ORDER BY pm.project_id,
		         CASE pm.role WHEN 'manager' THEN 0 WHEN 'worker' THEN 1 ELSE 2 END,
		         pm.created_at,
		         pm.user_id
	`, userID)
	if err != nil {
		return nil, err
	}
	var candidates []handoverCandidate
	for rows.Next() {
		var item handoverCandidate
		if err := rows.Scan(&item.projectID, &item.successorID, &item.status, &item.updatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	bySuccessor := make(map[string][]handoverCandidate, len(candidates))
	successors := make([]string, 0, len(candidates))
	for _, item := range candidates {
		if _, seen := bySuccessor[item.successorID]; !seen {
			successors = append(successors, item.successorID)
		}
		bySuccessor[item.successorID] = append(bySuccessor[item.successorID], item)
	}

	var handovers []projectHandover
	for _, successorID := range successors {
		items := bySuccessor[successorID]
		sort.SliceStable(items, func(i, j int) bool {
			return items[i].updatedAt.After(items[j].updatedAt)
		})
		slots, err := freeActiveProjectSlots(ctx, tx, successorID)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			status := item.status
			if status == "active" {
				if slots > 0 {
					slots--
				} else {
					status = "archived"
				}
			}
			if _, err := tx.Exec(ctx, `
				UPDATE projects
				SET owner_id = $2, status = $3, updated_at = now()
				WHERE id = $1
			`, item.projectID, successorID, status); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE project_members
				SET role = 'owner'
				WHERE project_id = $1 AND user_id = $2
			`, item.projectID, successorID); err != nil {
				return nil, err
			}
			handovers = append(handovers, projectHandover{
				projectID:  item.projectID,
				newOwnerID: successorID,
				archived:   status != item.status,
			})
		}
	}
	for _, item := range handovers {
		bestEffortTxExec(ctx, tx, "owner_transfer_audit_log", `
			INSERT INTO audit_logs (project_id, action, entity_type, entity_id, metadata)
			VALUES ($1, 'transfer_owner', 'project', $1, jsonb_build_object(
				'new_owner_id', $2::text, 'reason', 'account_deleted', 'archived_over_plan_limit', $3::boolean))
		`, item.projectID, item.newOwnerID, item.archived)
	}
	return handovers, nil
}

// freeActiveProjectSlots reports how many more active projects the successor's
// plan still allows them to own.
func freeActiveProjectSlots(ctx context.Context, tx pgx.Tx, ownerID string) (int, error) {
	state, err := ensureSubscription(ctx, tx, ownerID, true)
	if err != nil {
		return 0, err
	}
	if state.Status != "trialing" && state.Status != "active" {
		return 0, nil
	}
	var owned int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM projects
		WHERE owner_id = $1 AND deleted_at IS NULL AND status = 'active'
	`, ownerID).Scan(&owned); err != nil {
		return 0, err
	}
	if owned >= state.Plan.MaxProjects {
		return 0, nil
	}
	return state.Plan.MaxProjects - owned, nil
}

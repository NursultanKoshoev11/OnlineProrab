package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// A pending invitation occupies a place in the owner's plan for a week, so the
// team screen has to show the invitations that were sent and let them be taken
// back. Without this, five mistyped numbers blocked the team until they
// expired, and nothing on screen explained why.

type pendingProjectInvite struct {
	ID        string `json:"id"`
	Phone     string `json:"phone"`
	Role      string `json:"role"`
	InvitedBy string `json:"invited_by_name"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}

// PendingProjectInvites lists the unanswered invitations of one project.
func PendingProjectInvites(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		Error(w, http.StatusBadRequest, "project_id is required")
		return
	}
	actorID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !canManageProject(ctx, actorID, projectID) {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}
	rows, err := appState.DB.Pool.Query(ctx, `
		SELECT i.id::text, i.phone, i.role,
		       COALESCE(NULLIF(inviter.name, ''), ''),
		       i.created_at::text, i.expires_at::text
		FROM project_invites i
		LEFT JOIN users inviter ON inviter.id = i.invited_by
		WHERE i.project_id = $1
		  AND i.accepted_at IS NULL
		  AND i.revoked_at IS NULL
		  AND i.expires_at > now()
		ORDER BY i.created_at DESC
		LIMIT 100
	`, projectID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to load invitations")
		return
	}
	defer rows.Close()
	items := make([]pendingProjectInvite, 0)
	for rows.Next() {
		var item pendingProjectInvite
		if err := rows.Scan(&item.ID, &item.Phone, &item.Role, &item.InvitedBy, &item.CreatedAt, &item.ExpiresAt); err != nil {
			Error(w, http.StatusInternalServerError, "failed to read invitations")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "failed to read invitations")
		return
	}
	JSON(w, http.StatusOK, map[string]any{"items": items})
}

// CancelProjectInvite withdraws an invitation that nobody has answered yet and
// frees the place it held in the plan.
func CancelProjectInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}
	var req incomingInviteDecisionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.InviteID = strings.TrimSpace(req.InviteID)
	if !accountIDRe.MatchString(req.InviteID) {
		Error(w, http.StatusBadRequest, "valid invite_id is required")
		return
	}
	actorID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var projectID, phone string
	if err := appState.DB.Pool.QueryRow(ctx, `
		SELECT project_id::text, phone FROM project_invites
		WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL
	`, req.InviteID).Scan(&projectID, &phone); err != nil {
		Error(w, http.StatusNotFound, "invitation not found")
		return
	}
	if !canManageProject(ctx, actorID, projectID) {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}
	if _, err := appState.DB.Pool.Exec(ctx, `
		UPDATE project_invites SET revoked_at = now() WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL
	`, req.InviteID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to cancel invitation")
		return
	}
	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, metadata)
		VALUES ($1, $2, 'cancel_invite', 'project_member', jsonb_build_object('phone', $3::text))
	`, actorID, projectID, phone)
	publishProjectEvent(projectID, "project_member", "", "invite_canceled")
	JSON(w, http.StatusOK, map[string]string{"status": "canceled"})
}

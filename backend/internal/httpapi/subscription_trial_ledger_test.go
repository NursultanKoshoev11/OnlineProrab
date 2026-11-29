package httpapi

import (
	"context"
	"testing"
)

// A deleted account must not restore the free trial: the trial belongs to the
// phone number, so registering the same number again starts expired.
func TestTrialIsGrantedOncePerPhoneNumber(t *testing.T) {
	db := openMigratedTestDB(t)
	previousState := appState
	defer func() { appState = previousState }()
	appState = State{DB: db, JWTSecret: "trial-ledger-test-secret"}

	ctx := context.Background()
	const phone = "+996700000321"
	var firstUserID string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ($1) RETURNING id::text`, phone).Scan(&firstUserID); err != nil {
		t.Fatalf("seed first account: %v", err)
	}
	state, err := ensureSubscription(ctx, db.Pool, firstUserID, false)
	if err != nil {
		t.Fatalf("first subscription: %v", err)
	}
	if state.Status != "trialing" {
		t.Fatalf("first account status=%q, want trialing", state.Status)
	}
	// Repeated calls for the same account keep the running trial.
	if state, err = ensureSubscription(ctx, db.Pool, firstUserID, false); err != nil {
		t.Fatalf("repeated subscription load: %v", err)
	}
	if state.Status != "trialing" {
		t.Fatalf("repeated load status=%q, want trialing", state.Status)
	}

	if _, err := db.Pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, firstUserID); err != nil {
		t.Fatalf("delete first account: %v", err)
	}
	var secondUserID string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ($1) RETURNING id::text`, phone).Scan(&secondUserID); err != nil {
		t.Fatalf("seed second account: %v", err)
	}
	state, err = ensureSubscription(ctx, db.Pool, secondUserID, false)
	if err != nil {
		t.Fatalf("second subscription: %v", err)
	}
	if state.Status != "expired" {
		t.Fatalf("re-registered number status=%q, want expired", state.Status)
	}

	// A different number still gets its own trial.
	var otherUserID string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000322') RETURNING id::text`).Scan(&otherUserID); err != nil {
		t.Fatalf("seed other account: %v", err)
	}
	state, err = ensureSubscription(ctx, db.Pool, otherUserID, false)
	if err != nil {
		t.Fatalf("other subscription: %v", err)
	}
	if state.Status != "trialing" {
		t.Fatalf("other number status=%q, want trialing", state.Status)
	}
}

// Inheriting projects from a deleted owner must not give the successor more
// active projects than their own plan allows; the surplus is archived, never
// lost.
func TestInheritedProjectsBeyondThePlanAreArchived(t *testing.T) {
	db := openMigratedTestDB(t)
	previousState := appState
	defer func() { appState = previousState }()
	appState = State{DB: db, JWTSecret: "handover-test-secret"}

	ctx := context.Background()
	var ownerID, successorID string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000401') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000402') RETURNING id::text`).Scan(&successorID); err != nil {
		t.Fatalf("seed successor: %v", err)
	}
	// The successor stays on the trial plan, which allows a single project.
	if _, err := ensureSubscription(ctx, db.Pool, successorID, false); err != nil {
		t.Fatalf("successor subscription: %v", err)
	}

	projectIDs := make([]string, 0, 3)
	for i, name := range []string{"first", "second", "third"} {
		var projectID string
		if err := db.Pool.QueryRow(ctx, `
			INSERT INTO projects (owner_id, name, status, updated_at)
			VALUES ($1, $2, 'active', now() - make_interval(mins => $3::int))
			RETURNING id::text
		`, ownerID, name, i).Scan(&projectID); err != nil {
			t.Fatalf("seed project %s: %v", name, err)
		}
		if _, err := db.Pool.Exec(ctx, `
			INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'manager')
		`, projectID, ownerID, successorID); err != nil {
			t.Fatalf("seed members of %s: %v", name, err)
		}
		projectIDs = append(projectIDs, projectID)
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin handover: %v", err)
	}
	handovers, err := transferOwnedSharedProjects(ctx, tx, ownerID)
	if err != nil {
		tx.Rollback(ctx)
		t.Fatalf("hand over projects: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit handover: %v", err)
	}
	if len(handovers) != len(projectIDs) {
		t.Fatalf("handed over %d projects, want %d", len(handovers), len(projectIDs))
	}

	var active, archived int
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE status = 'active'), COUNT(*) FILTER (WHERE status = 'archived')
		FROM projects WHERE owner_id = $1 AND deleted_at IS NULL
	`, successorID).Scan(&active, &archived); err != nil {
		t.Fatalf("load successor projects: %v", err)
	}
	if active != 1 || archived != 2 {
		t.Fatalf("successor owns %d active and %d archived projects, want 1 and 2", active, archived)
	}
	// The newest project is the one that stays active.
	var newestStatus string
	if err := db.Pool.QueryRow(ctx, `SELECT status FROM projects WHERE id = $1`, projectIDs[0]).Scan(&newestStatus); err != nil {
		t.Fatalf("load newest project: %v", err)
	}
	if newestStatus != "active" {
		t.Fatalf("newest project status=%q, want active", newestStatus)
	}
	var ownerRoles int
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM project_members WHERE user_id = $1 AND role = 'owner'
	`, successorID).Scan(&ownerRoles); err != nil {
		t.Fatalf("load successor roles: %v", err)
	}
	if ownerRoles != len(projectIDs) {
		t.Fatalf("successor is owner of %d projects, want %d", ownerRoles, len(projectIDs))
	}
}

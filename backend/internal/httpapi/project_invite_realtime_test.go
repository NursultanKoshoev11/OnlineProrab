package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An invitation is the one project event whose recipient is not a project
// member yet, so the membership fan-out used to skip exactly the person who
// needed it: the banner appeared only after the app was restarted.
func TestProjectInviteReachesTheInvitedAccountLive(t *testing.T) {
	db := openMigratedTestDB(t)
	oldState := appState
	defer func() { appState = oldState }()
	appState = State{DB: db, IsProductionLike: true}
	ctx := context.Background()

	var owner, invited, projectID string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000701') RETURNING id::text`).Scan(&owner); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO account_subscriptions (user_id, plan_code, status, billing_period, started_at, trial_ends_at, current_period_end)
		VALUES ($1, 'max', 'active', 'month', now() - interval '40 days', now() - interval '10 days', now() + interval '30 days')
	`, owner); err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000702') RETURNING id::text`).Scan(&invited); err != nil {
		t.Fatalf("seed invited user: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO projects (owner_id, name) VALUES ($1, 'Объект') RETURNING id::text`, owner).Scan(&projectID); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')`, projectID, owner); err != nil {
		t.Fatalf("seed owner membership: %v", err)
	}

	events, unsubscribe, ok := projectRealtime.subscribe(invited, "")
	if !ok {
		t.Fatal("could not subscribe the invited account to realtime")
	}
	defer unsubscribe()

	body := `{"project_id":"` + projectID + `","phone":"+996700000702","role":"worker"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/project-invites", strings.NewReader(body))
	request = request.WithContext(withUserID(request.Context(), owner))
	recorder := httptest.NewRecorder()
	CreateProjectInvite(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("invite failed: %d %s", recorder.Code, recorder.Body.String())
	}

	select {
	case payload := <-events:
		var event struct {
			ProjectID  string `json:"project_id"`
			EntityType string `json:"entity_type"`
			Action     string `json:"action"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			t.Fatalf("decode realtime event: %v", err)
		}
		if event.ProjectID != projectID || event.EntityType != "project_member" || event.Action != "invited" {
			t.Fatalf("unexpected event %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the invited account received no realtime event")
	}
}

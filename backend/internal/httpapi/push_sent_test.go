package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/notifications"
)

type acceptingPushSender struct{}

func (acceptingPushSender) Send(context.Context, []notifications.Target, string, string, map[string]string) error {
	return nil
}

// findLogLine returns the first JSON log record with the given msg.
func findLogLine(t *testing.T, output *bytes.Buffer, msg string) map[string]any {
	t.Helper()
	scanner := bufio.NewScanner(bytes.NewReader(output.Bytes()))
	for scanner.Scan() {
		var record map[string]any
		if json.Unmarshal(scanner.Bytes(), &record) != nil {
			continue
		}
		if record["msg"] == msg {
			return record
		}
	}
	return nil
}

// A delivered notification has to leave a trace. Only failures used to be
// logged, so an empty log could not tell "every phone was reached" from
// "nothing was ever sent" — and the question that followed, whether Android
// phones are reached at all, had no answer anywhere in production.
func TestCostItemPushLogsWhatWasDelivered(t *testing.T) {
	db := openMigratedTestDB(t)
	oldState := appState
	defer func() { appState = oldState }()
	appState = State{DB: db, PushSender: acceptingPushSender{}}

	previousLogger := slog.Default()
	var output bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	ctx := context.Background()
	var actor, phoneOwner, tabletOwner, projectID string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000611') RETURNING id::text`).Scan(&actor); err != nil {
		t.Fatalf("seed actor: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000612') RETURNING id::text`).Scan(&phoneOwner); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (phone) VALUES ('+996700000613') RETURNING id::text`).Scan(&tabletOwner); err != nil {
		t.Fatalf("seed second member: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO projects (owner_id, name) VALUES ($1, 'Объект') RETURNING id::text`, actor).Scan(&projectID); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO project_members (project_id, user_id, role)
		VALUES ($1, $2, 'owner'), ($1, $3, 'worker'), ($1, $4, 'worker')
	`, projectID, actor, phoneOwner, tabletOwner); err != nil {
		t.Fatalf("seed members: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO push_tokens (user_id, token, platform, target_type) VALUES
			($1, 'actor-fid', 'ios', 'fid'),
			($2, 'member-android-fid', 'android', 'fid'),
			($3, 'member-ios-fid', 'ios', 'fid')
	`, actor, phoneOwner, tabletOwner); err != nil {
		t.Fatalf("seed push tokens: %v", err)
	}

	notifyProjectMembers(ctx, projectID, map[string]struct{}{
		actor:       {},
		phoneOwner:  {},
		tabletOwner: {},
	}, actor, "")

	record := findLogLine(t, &output, "push_sent")
	if record == nil {
		t.Fatalf("no push_sent record in %q", output.String())
	}
	if record["project_id"] != projectID {
		t.Fatalf("project_id = %v, want %s", record["project_id"], projectID)
	}
	// The actor's own device is not counted: nobody is notified of their own
	// expense, and a count that included it would overstate the delivery.
	if record["delivered"] != float64(2) {
		t.Fatalf("delivered = %v, want 2", record["delivered"])
	}
	if record["android"] != float64(1) || record["ios"] != float64(1) {
		t.Fatalf("android/ios = %v/%v, want 1/1", record["android"], record["ios"])
	}
}

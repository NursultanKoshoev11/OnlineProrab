package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type TaskDTO struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
	DueDate     string `json:"due_date,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

type createTaskRequest struct {
	ProjectID   string `json:"project_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
	DueDate     string `json:"due_date"`
}

// updateTaskRequest keeps every field optional: an absent field stays as
// stored, an empty string clears the fields that may be empty.
type updateTaskRequest struct {
	ProjectID   string  `json:"project_id"`
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Status      *string `json:"status"`
	DueDate     *string `json:"due_date"`
}

func Tasks(w http.ResponseWriter, r *http.Request) {
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}

	taskID := resourceIDFromPath(r.URL.Path, "/api/v1/tasks/")
	if taskID != "" {
		switch r.Method {
		case http.MethodPatch:
			updateTask(w, r, taskID)
		case http.MethodDelete:
			deleteTask(w, r, taskID)
		default:
			Error(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		listTasks(w, r)
	case http.MethodPost:
		createTask(w, r)
	default:
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func listTasks(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		Error(w, http.StatusBadRequest, "project_id is required")
		return
	}

	limit, offset := listWindow(r)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if !canAccessProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project access denied")
		return
	}

	rows, err := appState.DB.Pool.Query(ctx, `
		SELECT id::text, project_id::text, title, COALESCE(description, ''), status,
		       COALESCE(due_date::text, ''), created_at::text
		FROM tasks
		WHERE project_id = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`, projectID, limit, offset)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to load tasks")
		return
	}
	defer rows.Close()

	items := []TaskDTO{}
	for rows.Next() {
		var item TaskDTO
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Status, &item.DueDate, &item.CreatedAt); err != nil {
			Error(w, http.StatusInternalServerError, "failed to scan task")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "failed to read tasks")
		return
	}
	JSON(w, http.StatusOK, items)
}

func createTask(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	var req createTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := normalizeTaskRequest(&req); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ProjectID == "" || req.Title == "" {
		Error(w, http.StatusBadRequest, "project_id and title are required")
		return
	}
	if !isValidTaskStatus(req.Status) {
		Error(w, http.StatusBadRequest, "invalid task status")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if !canContributeToProject(ctx, userID, req.ProjectID) {
		Error(w, http.StatusForbidden, "project contribution permission required")
		return
	}

	var item TaskDTO
	err := appState.DB.Pool.QueryRow(ctx, `
		INSERT INTO tasks (project_id, created_by, title, description, status, due_date)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, NULLIF($6, '')::date)
		RETURNING id::text, project_id::text, title, COALESCE(description, ''), status,
		          COALESCE(due_date::text, ''), created_at::text
	`, req.ProjectID, userID, req.Title, req.Description, req.Status, req.DueDate).Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Status, &item.DueDate, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create task")
		return
	}

	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
	VALUES ($1, $2, 'create', 'task', $3)
	`, userID, req.ProjectID, item.ID)

	publishProjectEvent(req.ProjectID, "task", item.ID, "created")
	JSON(w, http.StatusCreated, item)
}

func updateTask(w http.ResponseWriter, r *http.Request, taskID string) {
	userID := userIDFromContext(r.Context())
	var req updateTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := normalizeTaskPatch(&req); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	projectID, ok := taskProjectID(ctx, taskID)
	if !ok || !canContributeToProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project contribution permission required")
		return
	}

	var item TaskDTO
	err := appState.DB.Pool.QueryRow(ctx, `
		UPDATE tasks
		SET title = COALESCE($2, title),
		    description = CASE WHEN $3::text IS NULL THEN description ELSE NULLIF($3, '') END,
		    status = COALESCE(NULLIF($4, ''), status),
		    due_date = CASE WHEN $5::text IS NULL THEN due_date ELSE NULLIF($5, '')::date END,
		    updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING id::text, project_id::text, title, COALESCE(description, ''), status,
		          COALESCE(due_date::text, ''), created_at::text
	`, taskID, req.Title, req.Description, req.Status, req.DueDate).Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Status, &item.DueDate, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusNotFound, "task not found")
		return
	}

	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
	VALUES ($1, $2, 'update', 'task', $3)
	`, userID, projectID, taskID)

	publishProjectEvent(projectID, "task", taskID, "updated")
	JSON(w, http.StatusOK, item)
}

func deleteTask(w http.ResponseWriter, r *http.Request, taskID string) {
	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	projectID, ok := taskProjectID(ctx, taskID)
	if !ok || !canManageProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}

	result, err := appState.DB.Pool.Exec(ctx, `
		UPDATE tasks
		SET deleted_at = now(), updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
	`, taskID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to delete task")
		return
	}
	if result.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "task not found")
		return
	}
	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
	VALUES ($1, $2, 'delete', 'task', $3)
	`, userID, projectID, taskID)
	publishProjectEvent(projectID, "task", taskID, "deleted")
	JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func taskProjectID(ctx context.Context, taskID string) (string, bool) {
	var projectID string
	err := appState.DB.Pool.QueryRow(ctx, `
		SELECT project_id::text
		FROM tasks
		WHERE id = $1 AND deleted_at IS NULL
	`, taskID).Scan(&projectID)
	return projectID, err == nil
}

func isValidTaskStatus(status string) bool {
	return status == "open" || status == "in_progress" || status == "done" || status == "cancelled"
}

// normalizeTaskPatch validates only the fields a PATCH carries, so renaming a
// task cannot reopen it or drop its deadline.
func normalizeTaskPatch(req *updateTaskRequest) error {
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	trimOptional(req.Title)
	trimOptional(req.Description)
	trimOptional(req.Status)
	trimOptional(req.DueDate)
	if req.Title != nil && *req.Title == "" {
		return errors.New("title cannot be empty")
	}
	if req.Status != nil && *req.Status != "" && !isValidTaskStatus(*req.Status) {
		return errors.New("invalid task status")
	}
	if req.DueDate != nil && *req.DueDate != "" {
		date, err := normalizeISODate(*req.DueDate, false, "due_date")
		if err != nil {
			return err
		}
		*req.DueDate = date
	}
	return nil
}

func normalizeTaskRequest(req *createTaskRequest) error {
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	req.Title = strings.TrimSpace(req.Title)
	req.Description = strings.TrimSpace(req.Description)
	req.Status = strings.TrimSpace(req.Status)
	req.DueDate = strings.TrimSpace(req.DueDate)
	if req.Status == "" {
		req.Status = "open"
	}
	date, err := normalizeISODate(req.DueDate, false, "due_date")
	if err != nil {
		return err
	}
	req.DueDate = date
	return nil
}

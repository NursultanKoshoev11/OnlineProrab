package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxMoneyAmount = 999999999999.99

type ProjectDTO struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Address      string  `json:"address,omitempty"`
	BudgetAmount float64 `json:"budget_amount"`
	Currency     string  `json:"currency"`
	Status       string  `json:"status"`
	Role         string  `json:"role,omitempty"`
	CoverFileID  string  `json:"cover_file_id,omitempty"`
	StartDate    string  `json:"start_date"`
	CreatedAt    string  `json:"created_at,omitempty"`
}

type createProjectRequest struct {
	Name         string  `json:"name"`
	Address      string  `json:"address"`
	BudgetAmount float64 `json:"budget_amount"`
	Currency     string  `json:"currency"`
	StartDate    string  `json:"start_date"`
}

type updateProjectRequest struct {
	Name         string   `json:"name"`
	Address      string   `json:"address"`
	BudgetAmount *float64 `json:"budget_amount"`
	Currency     string   `json:"currency"`
	Status       string   `json:"status"`
	StartDate    string   `json:"start_date"`
}

func Projects(w http.ResponseWriter, r *http.Request) {
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}

	projectID := resourceIDFromPath(r.URL.Path, "/api/v1/projects/")
	if projectID != "" {
		switch r.Method {
		case http.MethodGet:
			getProject(w, r, projectID)
		case http.MethodPatch:
			updateProject(w, r, projectID)
		case http.MethodDelete:
			deleteProject(w, r, projectID)
		default:
			Error(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		listProjects(w, r)
	case http.MethodPost:
		createProject(w, r)
	default:
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func listProjects(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	includeArchived, _ := strconv.ParseBool(r.URL.Query().Get("include_archived"))
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	rows, err := appState.DB.Pool.Query(ctx, `
		SELECT p.id::text, p.name, COALESCE(p.address, ''), p.budget_amount::float8,
		       p.currency, p.status, pm.role,
		       COALESCE((
		           SELECT f.id::text
		           FROM files f
		           WHERE f.project_id = p.id
		             AND f.deleted_at IS NULL
		             AND f.kind = 'project_cover'
		             AND f.content_type LIKE 'image/%'
		           ORDER BY f.created_at DESC
		           LIMIT 1
		       ), ''),
		       p.start_date::text,
		       p.created_at::text
		FROM projects p
		JOIN project_members pm ON pm.project_id = p.id
		WHERE pm.user_id = $1
		  AND p.deleted_at IS NULL
		  AND ($2 OR p.status = 'active')
		  AND `+ownerSubscriptionCurrentSQL+`
		ORDER BY p.created_at DESC
	`, userID, includeArchived)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to load projects")
		return
	}
	defer rows.Close()

	projects := []ProjectDTO{}
	for rows.Next() {
		var item ProjectDTO
		if err := rows.Scan(&item.ID, &item.Name, &item.Address, &item.BudgetAmount, &item.Currency, &item.Status, &item.Role, &item.CoverFileID, &item.StartDate, &item.CreatedAt); err != nil {
			Error(w, http.StatusInternalServerError, "failed to scan project")
			return
		}
		projects = append(projects, item)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "failed to read projects")
		return
	}
	JSON(w, http.StatusOK, projects)
}

func getProject(w http.ResponseWriter, r *http.Request, projectID string) {
	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if !canAccessProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project access denied")
		return
	}

	item, err := findProject(ctx, appState.DB.Pool, projectID, userID)
	if err != nil {
		Error(w, http.StatusNotFound, "project not found")
		return
	}
	JSON(w, http.StatusOK, item)
}

func findProject(ctx context.Context, db subscriptionQuerier, projectID, userID string) (ProjectDTO, error) {
	var item ProjectDTO
	err := db.QueryRow(ctx, `
		SELECT p.id::text, p.name, COALESCE(p.address, ''), p.budget_amount::float8,
		       p.currency, p.status, pm.role,
		       COALESCE((
		           SELECT f.id::text
		           FROM files f
		           WHERE f.project_id = p.id
		             AND f.deleted_at IS NULL
		             AND f.kind = 'project_cover'
		             AND f.content_type LIKE 'image/%'
		           ORDER BY f.created_at DESC
		           LIMIT 1
		       ), ''),
		       p.start_date::text,
		       p.created_at::text
		FROM projects p
		JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
		WHERE p.id = $1 AND p.deleted_at IS NULL
		  AND `+ownerSubscriptionCurrentSQL+`
	`, projectID, userID).Scan(&item.ID, &item.Name, &item.Address, &item.BudgetAmount, &item.Currency, &item.Status, &item.Role, &item.CoverFileID, &item.StartDate, &item.CreatedAt)
	return item, err
}

func createProject(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	var req createProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Address = strings.TrimSpace(req.Address)
	if req.Name == "" {
		Error(w, http.StatusBadRequest, "project name is required")
		return
	}
	if err := validateProjectBudget(req.BudgetAmount); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	currency, err := normalizeProjectCurrency(req.Currency)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	startDate, err := normalizeProjectStartDate(req.StartDate, true)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)

	retry, ok := prepareWrite(w, r, "projects", req, nil)
	if !ok || retry.lockAndReplay(ctx, w, tx, func(db subscriptionQuerier, id string) (any, error) {
		return findProject(ctx, db, id, userID)
	}) {
		return
	}
	if err := ensureProjectCreationAllowed(ctx, tx, userID); err != nil {
		if status, message, ok := subscriptionHTTPError(err); ok {
			Error(w, status, message)
			return
		}
		Error(w, http.StatusInternalServerError, "failed to enforce subscription limits")
		return
	}

	var item ProjectDTO
	err = tx.QueryRow(ctx, `
		INSERT INTO projects (owner_id, name, address, budget_amount, currency, start_date)
		VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6::date)
		RETURNING id::text, name, COALESCE(address, ''), budget_amount::float8, currency,
		          status, start_date::text, created_at::text
	`, userID, req.Name, req.Address, req.BudgetAmount, currency, startDate).Scan(&item.ID, &item.Name, &item.Address, &item.BudgetAmount, &item.Currency, &item.Status, &item.StartDate, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create project")
		return
	}
	item.Role = ProjectRoleOwner

	if _, err = tx.Exec(ctx, `
		INSERT INTO project_members (project_id, user_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT DO NOTHING
	`, item.ID, userID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to create project membership")
		return
	}
	bestEffortTxExec(ctx, tx, "audit_log", `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
		VALUES ($1, $2, 'create', 'project', $2)
	`, userID, item.ID)

	if err := retry.save(ctx, tx, item.ID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save project status")
		return
	}
	commitCtx, commitCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer commitCancel()
	if err := tx.Commit(commitCtx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to commit project")
		return
	}

	publishProjectEvent(item.ID, "project", item.ID, "created")
	JSON(w, http.StatusCreated, item)
}

func CreateProjectWithCover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}
	if appState.FileStore == nil {
		Error(w, http.StatusServiceUnavailable, "file storage is not configured")
		return
	}

	maxBytes := appState.MaxUploadBytes
	if maxBytes <= 0 {
		maxBytes = 10 * 1024 * 1024
	}
	if !readUploadBody(w, r, maxBytes) {
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	name := strings.TrimSpace(r.FormValue("name"))
	address := strings.TrimSpace(r.FormValue("address"))
	if name == "" {
		Error(w, http.StatusBadRequest, "project name is required")
		return
	}
	budgetAmount, err := parseProjectBudget(r.FormValue("budget_amount"))
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	currency, err := normalizeProjectCurrency(r.FormValue("currency"))
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	startDate, err := normalizeProjectStartDate(r.FormValue("start_date"), true)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	source, header, err := r.FormFile("cover")
	if err != nil {
		Error(w, http.StatusBadRequest, "cover image is required")
		return
	}
	defer source.Close()
	originalName := sanitizeOriginalName(header.Filename)
	if originalName == "" {
		Error(w, http.StatusBadRequest, "invalid cover image name")
		return
	}

	userID := userIDFromContext(r.Context())
	// Writing the cover to object storage happens inside this budget, and a
	// busy pool plus a 10 MB image does not fit in fifteen seconds.
	ctx, cancel := context.WithTimeout(r.Context(), uploadWorkTimeout)
	defer cancel()
	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)

	retry, ok := prepareWrite(w, r, "projects", []any{name, address, budgetAmount, currency, startDate, originalName}, source)
	if !ok || retry.lockAndReplay(ctx, w, tx, func(db subscriptionQuerier, id string) (any, error) {
		return findProject(ctx, db, id, userID)
	}) {
		return
	}
	if err := ensureProjectCreationAllowed(ctx, tx, userID); err != nil {
		if status, message, ok := subscriptionHTTPError(err); ok {
			Error(w, status, message)
			return
		}
		Error(w, http.StatusInternalServerError, "failed to enforce subscription limits")
		return
	}

	var item ProjectDTO
	err = tx.QueryRow(ctx, `
		INSERT INTO projects (owner_id, name, address, budget_amount, currency, start_date)
		VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6::date)
		RETURNING id::text, name, COALESCE(address, ''), budget_amount::float8, currency,
		          status, start_date::text, created_at::text
	`, userID, name, address, budgetAmount, currency, startDate).Scan(&item.ID, &item.Name, &item.Address, &item.BudgetAmount, &item.Currency, &item.Status, &item.StartDate, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create project")
		return
	}
	item.Role = ProjectRoleOwner

	if _, err = tx.Exec(ctx, `
		INSERT INTO project_members (project_id, user_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT DO NOTHING
	`, item.ID, userID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to create project membership")
		return
	}
	bestEffortTxExec(ctx, tx, "audit_log", `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
		VALUES ($1, $2, 'create', 'project', $2)
	`, userID, item.ID)

	stored, err := storeUploadedFile(ctx, appState.FileStore, source, item.ID, maxBytes)
	if err != nil {
		writeUploadError(w, err)
		return
	}
	cleanup := true
	defer func() {
		if cleanup {
			if err := removeStoredFile(stored.relativePath); err != nil {
				slog.Error("uncommitted_project_cover_cleanup_failed", "request_id", requestIDFromContext(r.Context()), "error", err)
			}
		}
	}()
	if !isAllowedProjectCoverType(stored.contentType) {
		Error(w, http.StatusBadRequest, "project cover must be a JPEG, PNG or WebP image")
		return
	}

	// The cover counts against the project's storage quota like any other file.
	if err := reserveProjectStorage(ctx, tx, item.ID, stored.sizeBytes); err != nil {
		if errors.Is(err, errProjectStorageFull) {
			Error(w, http.StatusRequestEntityTooLarge, projectStorageFullMessage)
			return
		}
		Error(w, http.StatusServiceUnavailable, "file storage is temporarily unavailable")
		return
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO files (project_id, uploaded_by, kind, original_name, storage_path, content_type, size_bytes)
		VALUES ($1, $2, 'project_cover', $3, $4, $5, $6)
		RETURNING id::text
	`, item.ID, userID, originalName, stored.relativePath, stored.contentType, stored.sizeBytes).Scan(&item.CoverFileID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to save project cover")
		return
	}

	bestEffortTxExec(ctx, tx, "audit_log", `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id, metadata)
		VALUES ($1, $2, 'upload', 'file', $3, jsonb_build_object('kind', 'project_cover'))
	`, userID, item.ID, item.CoverFileID)

	if err := retry.save(ctx, tx, item.ID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save project status")
		return
	}
	commitCtx, commitCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer commitCancel()
	if err := tx.Commit(commitCtx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to commit project")
		return
	}
	cleanup = false
	publishProjectEvent(item.ID, "project", item.ID, "created")
	publishProjectEvent(item.ID, "file", item.CoverFileID, "created")
	JSON(w, http.StatusCreated, item)
}

func updateProject(w http.ResponseWriter, r *http.Request, projectID string) {
	userID := userIDFromContext(r.Context())
	var req updateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Address = strings.TrimSpace(req.Address)
	req.Status = strings.TrimSpace(req.Status)
	if req.Name == "" {
		Error(w, http.StatusBadRequest, "project name is required")
		return
	}
	if req.Status != "" && req.Status != "active" && req.Status != "archived" {
		Error(w, http.StatusBadRequest, "invalid project status")
		return
	}
	startDate, err := normalizeProjectStartDate(req.StartDate, false)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.BudgetAmount != nil {
		if err := validateProjectBudget(*req.BudgetAmount); err != nil {
			Error(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	currency := ""
	if strings.TrimSpace(req.Currency) != "" {
		currency, err = normalizeProjectCurrency(req.Currency)
		if err != nil {
			Error(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	canUpdate := false
	var storedStatus string
	_ = appState.DB.Pool.QueryRow(ctx, `SELECT status FROM projects WHERE id = $1 AND deleted_at IS NULL`, projectID).Scan(&storedStatus)
	if req.Status == "active" && storedStatus == "archived" {
		// Restoring an archived project is the one lifecycle mutation allowed
		// while the project is inactive. Sending "active" for a project that
		// is already active must not skip the owner-subscription check.
		canUpdate = canManageProjectLifecycle(ctx, userID, projectID)
	} else {
		canUpdate = canManageProject(ctx, userID, projectID)
	}
	if !canUpdate {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}

	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)

	var ownerID string
	var currentStatus string
	if err := tx.QueryRow(ctx, `
		SELECT owner_id::text, status
		FROM projects
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, projectID).Scan(&ownerID, &currentStatus); err != nil {
		Error(w, http.StatusNotFound, "project not found")
		return
	}

	if req.Status == "active" && currentStatus == "archived" {
		// Restoring an archived project consumes an active-project slot owned by
		// the project owner. Check inside this transaction so concurrent creates
		// and restores cannot push the account over its plan limit.
		if err := ensureProjectCreationAllowed(ctx, tx, ownerID); err != nil {
			if status, message, ok := subscriptionHTTPError(err); ok {
				Error(w, status, message)
				return
			}
			Error(w, http.StatusInternalServerError, "failed to enforce subscription limits")
			return
		}
	}

	var item ProjectDTO
	err = tx.QueryRow(ctx, `
		UPDATE projects
		SET name = $2,
		    address = NULLIF($3, ''),
		    status = COALESCE(NULLIF($4, ''), status),
		    budget_amount = COALESCE($5, budget_amount),
		    currency = COALESCE(NULLIF($6, ''), currency),
		    start_date = COALESCE(NULLIF($7, '')::date, start_date),
		    updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING id::text, name, COALESCE(address, ''), budget_amount::float8, currency,
		          status, start_date::text, created_at::text
	`, projectID, req.Name, req.Address, req.Status, req.BudgetAmount, currency, startDate).Scan(&item.ID, &item.Name, &item.Address, &item.BudgetAmount, &item.Currency, &item.Status, &item.StartDate, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusNotFound, "project not found")
		return
	}

	_ = tx.QueryRow(ctx, `
		SELECT role
		FROM project_members
		WHERE project_id = $1 AND user_id = $2
	`, projectID, userID).Scan(&item.Role)
	_ = tx.QueryRow(ctx, `
		SELECT COALESCE((
			SELECT f.id::text FROM files f
			WHERE f.project_id = $1 AND f.deleted_at IS NULL
			  AND f.kind = 'project_cover' AND f.content_type LIKE 'image/%'
			ORDER BY f.created_at DESC LIMIT 1
		), '')
	`, projectID).Scan(&item.CoverFileID)

	bestEffortTxExec(ctx, tx, "audit_log", `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
		VALUES ($1, $2, 'update', 'project', $2)
	`, userID, projectID)
	if err := tx.Commit(ctx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save project")
		return
	}

	publishProjectEvent(projectID, "project", projectID, "updated")
	JSON(w, http.StatusOK, item)
}

func deleteProject(w http.ResponseWriter, r *http.Request, projectID string) {
	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if !canManageProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}

	result, err := appState.DB.Pool.Exec(ctx, `
		UPDATE projects
		SET status = 'archived', updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL AND status <> 'archived'
	`, projectID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to archive project")
		return
	}
	if result.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "project not found or already archived")
		return
	}
	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
		VALUES ($1, $2, 'archive', 'project', $2)
	`, userID, projectID)
	publishProjectEvent(projectID, "project", projectID, "archived")
	JSON(w, http.StatusOK, map[string]string{"status": "archived"})
}

func normalizeProjectStartDate(raw string, fallbackToday bool) (string, error) {
	return normalizeISODate(raw, fallbackToday, "start_date")
}

func normalizeISODate(raw string, fallbackToday bool, fieldName string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		if fallbackToday {
			return time.Now().Format("2006-01-02"), nil
		}
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return "", fmt.Errorf("%s must use YYYY-MM-DD format", fieldName)
	}
	return value, nil
}

func validateProjectBudget(value float64) error {
	return validateMoneyAmount(value, "budget_amount")
}

func validateMoneyAmount(value float64, fieldName string) error {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) || value > maxMoneyAmount {
		return fmt.Errorf("%s must be a finite non-negative number not exceeding 999999999999.99", fieldName)
	}
	// NUMERIC(14,2) rounds values with more than two decimal places before
	// checking precision. Reject values that would round past the column limit.
	if math.Round(value*100)/100 > maxMoneyAmount {
		return fmt.Errorf("%s must be a finite non-negative number not exceeding 999999999999.99", fieldName)
	}
	return nil
}

func parseProjectBudget(raw string) (float64, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("budget_amount must be a valid number")
	}
	if err := validateProjectBudget(parsed); err != nil {
		return 0, err
	}
	return parsed, nil
}

func normalizeProjectCurrency(raw string) (string, error) {
	currency := strings.ToUpper(strings.TrimSpace(raw))
	if currency == "" {
		return "KGS", nil
	}
	switch currency {
	case "KGS", "USD", "KZT":
		return currency, nil
	default:
		return "", fmt.Errorf("currency must be KGS, USD or KZT")
	}
}

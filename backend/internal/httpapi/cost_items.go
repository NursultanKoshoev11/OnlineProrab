package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type CostItemDTO struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"project_id"`
	Title         string  `json:"title"`
	Description   string  `json:"description,omitempty"`
	Category      string  `json:"category"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	Vendor        string  `json:"vendor,omitempty"`
	ReceiptFileID string  `json:"receipt_file_id,omitempty"`
	SpentAt       string  `json:"spent_at"`
	CreatedAt     string  `json:"created_at,omitempty"`
}

type createCostItemRequest struct {
	ProjectID     string  `json:"project_id"`
	Title         string  `json:"title"`
	Description   string  `json:"description"`
	Category      string  `json:"category"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	Vendor        string  `json:"vendor"`
	ReceiptFileID string  `json:"receipt_file_id"`
	SpentAt       string  `json:"spent_at"`
}

// updateCostItemRequest keeps every field optional so a PATCH changes only what
// it carries. An absent field is nil and stays as stored; an empty string
// clears the fields that may be empty.
type updateCostItemRequest struct {
	ProjectID     string   `json:"project_id"`
	Title         *string  `json:"title"`
	Description   *string  `json:"description"`
	Category      *string  `json:"category"`
	Amount        *float64 `json:"amount"`
	Currency      *string  `json:"currency"`
	Vendor        *string  `json:"vendor"`
	ReceiptFileID *string  `json:"receipt_file_id"`
	SpentAt       *string  `json:"spent_at"`
}

func CostItems(w http.ResponseWriter, r *http.Request) {
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}

	costItemID := resourceIDFromPath(r.URL.Path, "/api/v1/cost-items/")
	if costItemID != "" {
		switch r.Method {
		case http.MethodGet:
			getCostItem(w, r, costItemID)
		case http.MethodPatch:
			updateCostItem(w, r, costItemID)
		case http.MethodDelete:
			deleteCostItem(w, r, costItemID)
		default:
			Error(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		listCostItems(w, r)
	case http.MethodPost:
		createCostItem(w, r)
	default:
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func listCostItems(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	projectID := r.URL.Query().Get("project_id")
	if projectID == "" {
		Error(w, http.StatusBadRequest, "project_id is required")
		return
	}

	// A long-running project has thousands of expenses; reading them all in one
	// 3-second request used to time out and leave the app with an empty list.
	limit, offset := listWindow(r)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if !canAccessProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project access denied")
		return
	}

	rows, err := appState.DB.Pool.Query(ctx, `
			SELECT id::text, project_id::text, title, COALESCE(description, ''), category, amount::float8, currency,
			       COALESCE(vendor, ''), COALESCE(receipt_file_id::text, ''),
		       spent_at::text, created_at::text
		FROM cost_items
		WHERE project_id = $1 AND deleted_at IS NULL
		ORDER BY spent_at DESC, created_at DESC
		LIMIT $2 OFFSET $3
	`, projectID, limit+1, offset)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to load cost items")
		return
	}
	defer rows.Close()

	items := []CostItemDTO{}
	for rows.Next() {
		var item CostItemDTO
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Category, &item.Amount, &item.Currency, &item.Vendor, &item.ReceiptFileID, &item.SpentAt, &item.CreatedAt); err != nil {
			Error(w, http.StatusInternalServerError, "failed to scan cost item")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "failed to read cost items")
		return
	}
	// Release the connection before the totals query: holding both at once
	// let a dozen expense lists drain the pool.
	rows.Close()
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}

	// Totals come from the database over every expense, so a page of the list
	// never makes the project's total look smaller than it is.
	totals := map[string]float64{}
	totalCount := 0
	sumRows, err := appState.DB.Pool.Query(ctx, `
		SELECT currency, COUNT(*), SUM(amount)::float8
		FROM cost_items
		WHERE project_id = $1 AND deleted_at IS NULL
		GROUP BY currency
	`, projectID)
	if err == nil {
		for sumRows.Next() {
			var currency string
			var count int
			var sum float64
			if sumRows.Scan(&currency, &count, &sum) == nil {
				totals[currency] = sum
				totalCount += count
			}
		}
		sumRows.Close()
	}

	JSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"has_more":    hasMore,
		"total_count": totalCount,
		"totals":      totals,
	})
}

func getCostItem(w http.ResponseWriter, r *http.Request, costItemID string) {
	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	projectID, ok := costItemProjectID(ctx, costItemID)
	if !ok || !canAccessProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project access denied")
		return
	}

	item, err := findCostItem(ctx, appState.DB.Pool, costItemID, projectID)
	if err != nil {
		Error(w, http.StatusNotFound, "cost item not found")
		return
	}
	JSON(w, http.StatusOK, item)
}

func findCostItem(ctx context.Context, db subscriptionQuerier, costItemID, projectID string) (CostItemDTO, error) {
	var item CostItemDTO
	err := db.QueryRow(ctx, `
		SELECT id::text, project_id::text, title, COALESCE(description, ''), category, amount::float8, currency,
		       COALESCE(vendor, ''), COALESCE(receipt_file_id::text, ''),
		       spent_at::text, created_at::text
		FROM cost_items
		WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL
	`, costItemID, projectID).Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Category, &item.Amount, &item.Currency, &item.Vendor, &item.ReceiptFileID, &item.SpentAt, &item.CreatedAt)
	return item, err
}

func createCostItem(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	var req createCostItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := normalizeCostItemRequest(&req); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ProjectID == "" || req.Title == "" || req.Amount < 0 {
		Error(w, http.StatusBadRequest, "project_id, title and non-negative amount are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if !canContributeToProject(ctx, userID, req.ProjectID) {
		Error(w, http.StatusForbidden, "project contribution permission required")
		return
	}
	if req.ReceiptFileID != "" && !receiptBelongsToProject(ctx, req.ReceiptFileID, req.ProjectID) {
		Error(w, http.StatusBadRequest, "receipt_file_id must reference a receipt from this project")
		return
	}

	retry, ok := prepareWrite(w, r, "cost-items", req, nil)
	if !ok {
		return
	}
	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "failed to start expense transaction")
		return
	}
	defer tx.Rollback(ctx)
	if retry.lockAndReplay(ctx, w, tx, func(db subscriptionQuerier, id string) (any, error) {
		return findCostItem(ctx, db, id, req.ProjectID)
	}) {
		return
	}

	var item CostItemDTO
	err = tx.QueryRow(ctx, `
			INSERT INTO cost_items (project_id, created_by, title, description, category, amount, currency, vendor, receipt_file_id, spent_at)
			VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, NULLIF($8, ''), NULLIF($9, '')::uuid, $10)
			RETURNING id::text, project_id::text, title, COALESCE(description, ''), category, amount::float8, currency,
			          COALESCE(vendor, ''), COALESCE(receipt_file_id::text, ''),
			          spent_at::text, created_at::text
		`, req.ProjectID, userID, req.Title, req.Description, req.Category, req.Amount, req.Currency, req.Vendor, req.ReceiptFileID, req.SpentAt).Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Category, &item.Amount, &item.Currency, &item.Vendor, &item.ReceiptFileID, &item.SpentAt, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create cost item")
		return
	}

	if err := retry.save(ctx, tx, item.ID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save expense status")
		return
	}
	bestEffortTxExec(ctx, tx, "audit_log", `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
		VALUES ($1, $2, 'create', 'cost_item', $3)
	`, userID, req.ProjectID, item.ID)
	if err := tx.Commit(ctx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to commit expense")
		return
	}

	publishProjectEventForActor(req.ProjectID, "cost_item", item.ID, "created", userID)
	JSON(w, http.StatusCreated, item)
}

func updateCostItem(w http.ResponseWriter, r *http.Request, costItemID string) {
	userID := userIDFromContext(r.Context())
	var req updateCostItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := normalizeCostItemPatch(&req); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	projectID, ok := costItemProjectID(ctx, costItemID)
	if !ok || !canContributeToProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project contribution permission required")
		return
	}
	if req.ReceiptFileID != nil && *req.ReceiptFileID != "" && !receiptBelongsToProject(ctx, *req.ReceiptFileID, projectID) {
		Error(w, http.StatusBadRequest, "receipt_file_id must reference a receipt from this project")
		return
	}

	var item CostItemDTO
	err := appState.DB.Pool.QueryRow(ctx, `
		UPDATE cost_items
			SET title = COALESCE($2, title),
			    description = CASE WHEN $3::text IS NULL THEN description ELSE NULLIF($3, '') END,
			    category = COALESCE(NULLIF($4, ''), category),
			    amount = COALESCE($5, amount),
			    currency = COALESCE(NULLIF($6, ''), currency),
			    vendor = CASE WHEN $7::text IS NULL THEN vendor ELSE NULLIF($7, '') END,
			    receipt_file_id = CASE WHEN $8::text IS NULL THEN receipt_file_id ELSE NULLIF($8, '')::uuid END,
			    spent_at = COALESCE(NULLIF($9, '')::date, spent_at), updated_at = now()
			WHERE id = $1 AND deleted_at IS NULL
			RETURNING id::text, project_id::text, title, COALESCE(description, ''), category, amount::float8, currency,
			          COALESCE(vendor, ''), COALESCE(receipt_file_id::text, ''),
			          spent_at::text, created_at::text
		`, costItemID, req.Title, req.Description, req.Category, req.Amount, req.Currency, req.Vendor, req.ReceiptFileID, req.SpentAt).Scan(&item.ID, &item.ProjectID, &item.Title, &item.Description, &item.Category, &item.Amount, &item.Currency, &item.Vendor, &item.ReceiptFileID, &item.SpentAt, &item.CreatedAt)
	if err != nil {
		Error(w, http.StatusNotFound, "cost item not found")
		return
	}

	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
		VALUES ($1, $2, 'update', 'cost_item', $3)
	`, userID, projectID, costItemID)

	publishProjectEvent(projectID, "cost_item", costItemID, "updated")
	JSON(w, http.StatusOK, item)
}

func deleteCostItem(w http.ResponseWriter, r *http.Request, costItemID string) {
	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	projectID, ok := costItemProjectID(ctx, costItemID)
	if !ok || !canManageProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}

	result, err := appState.DB.Pool.Exec(ctx, `
		UPDATE cost_items
		SET deleted_at = now(), updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
	`, costItemID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to delete cost item")
		return
	}
	if result.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "cost item not found")
		return
	}
	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id)
	VALUES ($1, $2, 'delete', 'cost_item', $3)
	`, userID, projectID, costItemID)
	publishProjectEvent(projectID, "cost_item", costItemID, "deleted")
	JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func canAccessProject(ctx context.Context, userID, projectID string) bool {
	return hasProjectPermission(ctx, userID, projectID, PermissionRead)
}

func costItemProjectID(ctx context.Context, costItemID string) (string, bool) {
	var projectID string
	err := appState.DB.Pool.QueryRow(ctx, `
		SELECT project_id::text
		FROM cost_items
		WHERE id = $1 AND deleted_at IS NULL
	`, costItemID).Scan(&projectID)
	return projectID, err == nil
}

func normalizeCostItemRequest(req *createCostItemRequest) error {
	return normalizeCostItemRequestWithDateFallback(req, true)
}

// normalizeCostItemPatch validates the fields a PATCH actually carries. A
// field the client leaves out keeps its stored value: an edit of the title must
// not silently move the expense to another currency or drop its vendor.
func normalizeCostItemPatch(req *updateCostItemRequest) error {
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	trimOptional(req.Title)
	trimOptional(req.Description)
	trimOptional(req.Category)
	trimOptional(req.Vendor)
	trimOptional(req.ReceiptFileID)
	trimOptional(req.SpentAt)
	if req.Currency != nil {
		*req.Currency = strings.ToUpper(strings.TrimSpace(*req.Currency))
		if *req.Currency != "" {
			if _, err := normalizeProjectCurrency(*req.Currency); err != nil {
				return err
			}
		}
	}
	if req.Title != nil && *req.Title == "" {
		return errors.New("title cannot be empty")
	}
	if req.Amount != nil {
		if err := validateMoneyAmount(*req.Amount, "amount"); err != nil {
			return err
		}
	}
	if req.SpentAt != nil && *req.SpentAt != "" {
		spentAt, err := normalizeISODate(*req.SpentAt, false, "spent_at")
		if err != nil {
			return err
		}
		*req.SpentAt = spentAt
	}
	return nil
}

func trimOptional(value *string) {
	if value != nil {
		*value = strings.TrimSpace(*value)
	}
}

func normalizeCostItemRequestWithDateFallback(req *createCostItemRequest, fallbackToday bool) error {
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	req.Title = strings.TrimSpace(req.Title)
	req.Description = strings.TrimSpace(req.Description)
	req.Category = strings.TrimSpace(req.Category)
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	req.Vendor = strings.TrimSpace(req.Vendor)
	req.ReceiptFileID = strings.TrimSpace(req.ReceiptFileID)
	req.SpentAt = strings.TrimSpace(req.SpentAt)
	if req.Category == "" {
		req.Category = "other"
	}
	if req.Currency == "" {
		req.Currency = "KGS"
	}
	if req.SpentAt == "" && fallbackToday {
		req.SpentAt = time.Now().UTC().Format("2006-01-02")
	}
	if _, err := normalizeProjectCurrency(req.Currency); err != nil {
		return err
	}
	if err := validateMoneyAmount(req.Amount, "amount"); err != nil {
		return err
	}
	spentAt, err := normalizeISODate(req.SpentAt, fallbackToday, "spent_at")
	if err != nil {
		return err
	}
	req.SpentAt = spentAt
	return nil
}

func receiptBelongsToProject(ctx context.Context, fileID, projectID string) bool {
	var exists bool
	err := appState.DB.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM files
			WHERE id = $1
			  AND project_id = $2
			  AND kind = 'receipt'
			  AND deleted_at IS NULL
		)
	`, fileID, projectID).Scan(&exists)
	return err == nil && exists
}

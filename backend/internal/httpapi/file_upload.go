package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/storage"
)

const uploadMultipartOverhead int64 = 1 * 1024 * 1024

const (
	// uploadBodyTimeout is how long a client may take to send an upload.
	//
	// The server-wide ReadTimeout is 15 seconds and covers reading the whole
	// request, which is fine for JSON and wrong for a photo: 3 MB at 150 KiB/s
	// — an ordinary weak mobile signal — needs 21 seconds, so the upload was
	// cut off mid-body and the user was told the file was too large. Uploads
	// get their own deadline instead; a client that actually stalls is still
	// disconnected, and the per-user hourly upload limit bounds how many of
	// these an account can hold open.
	uploadBodyTimeout = 3 * time.Minute

	// uploadMemoryBudget is how much of a multipart body stays in memory; the
	// rest spills to a temporary file. Parsing with the full size as the
	// budget kept every concurrent upload in RAM — 40 people sending photos at
	// once took the API from 27 MB to 673 MB on a 2 GB host.
	uploadMemoryBudget int64 = 1 * 1024 * 1024

	// uploadWorkTimeout covers writing to object storage and recording the
	// row. Ten seconds was not enough for a 10 MB file while the pool was
	// busy, and the upload failed after the client had already sent it all.
	uploadWorkTimeout = 60 * time.Second
)

// readUploadBody parses a multipart upload under limits that fit a phone on a
// building site, and tells the three failure cases apart: too large, too slow,
// and malformed. Returns false when it has already answered the request.
func readUploadBody(w http.ResponseWriter, r *http.Request, maxBytes int64) bool {
	// Reading the body may legitimately take minutes, so lift the server-wide
	// read deadline for this request only.
	controller := http.NewResponseController(w)
	// The server write deadline starts when headers arrive. Keep it bounded,
	// but cover the body, object-store operation and final response together.
	if err := controller.SetWriteDeadline(time.Now().Add(uploadBodyTimeout + uploadWorkTimeout + 10*time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Warn("upload_write_deadline_not_set", "request_id", requestIDFromContext(r.Context()), "error", err)
	}
	if err := controller.SetReadDeadline(time.Now().Add(uploadBodyTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Warn("upload_read_deadline_not_set", "request_id", requestIDFromContext(r.Context()), "error", err)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+uploadMultipartOverhead)
	err := r.ParseMultipartForm(uploadMemoryBudget)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		Error(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Файл больше %d МБ. Выберите файл меньшего размера.", maxBytes/(1024*1024)))
	case os.IsTimeout(err):
		Error(w, http.StatusRequestTimeout, "Не удалось загрузить файл: связь прервалась. Попробуйте снова, когда сигнал будет лучше.")
	default:
		Error(w, http.StatusBadRequest, "Файл не удалось прочитать. Попробуйте выбрать его снова.")
	}
	return false
}

// projectStorageQuotaBytes caps the files one project may keep, so a single
// account cannot run up unbounded object-storage cost.
const projectStorageQuotaBytes int64 = 5 * 1024 * 1024 * 1024

const projectStorageFullMessage = "Хранилище проекта заполнено (5 ГБ). Удалите ненужные файлы."

var errProjectStorageFull = errors.New("project storage quota reached")

// projectStorageUsedBytes reports the bytes the project's live files occupy.
// Deleted files are excluded: their objects are queued for removal, so they no
// longer hold the project's quota.
func projectStorageUsedBytes(ctx context.Context, db subscriptionQuerier, projectID string) (int64, error) {
	var usedBytes int64
	if err := db.QueryRow(ctx, `
		SELECT COALESCE(SUM(size_bytes), 0) FROM files
		WHERE project_id = $1 AND deleted_at IS NULL
	`, projectID).Scan(&usedBytes); err != nil {
		return 0, err
	}
	return usedBytes, nil
}

// reserveProjectStorage checks the quota under a per-project lock held until
// the caller's transaction ends. Without the lock, parallel uploads each see
// room for their own file and together pass the quota.
func reserveProjectStorage(ctx context.Context, tx pgx.Tx, projectID string, sizeBytes int64) error {
	if _, err := tx.Exec(ctx, `
		SELECT pg_advisory_xact_lock(hashtextextended($1, 0))
	`, "stroy:project-storage:"+projectID); err != nil {
		return err
	}
	usedBytes, err := projectStorageUsedBytes(ctx, tx, projectID)
	if err != nil {
		return err
	}
	if usedBytes+sizeBytes > projectStorageQuotaBytes {
		return errProjectStorageFull
	}
	return nil
}

func UploadFile(w http.ResponseWriter, r *http.Request) {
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

	projectID := strings.TrimSpace(r.FormValue("project_id"))
	kind := strings.ToLower(strings.TrimSpace(r.FormValue("kind")))
	if kind == "" {
		kind = "document"
	}
	if projectID == "" || !isValidFileKind(kind) {
		Error(w, http.StatusBadRequest, "valid project_id and kind are required")
		return
	}

	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), uploadWorkTimeout)
	defer cancel()
	if kind == "project_cover" && !canManageProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project management permission required")
		return
	}
	if !canContributeToProject(ctx, userID, projectID) {
		Error(w, http.StatusForbidden, "project contribution permission required")
		return
	}

	source, header, err := r.FormFile("file")
	if err != nil {
		Error(w, http.StatusBadRequest, "file field is required")
		return
	}
	defer source.Close()

	originalName := sanitizeOriginalName(header.Filename)
	if originalName == "" {
		Error(w, http.StatusBadRequest, "invalid file name")
		return
	}
	retry, ok := prepareWrite(w, r, "files/upload", []string{projectID, kind, originalName}, source)
	if !ok {
		return
	}
	read := func(db subscriptionQuerier, id string) (any, error) {
		var item FileDTO
		err := db.QueryRow(ctx, `
			SELECT id::text, project_id::text, kind, original_name, content_type, size_bytes, created_at::text
			FROM files WHERE id=$1 AND project_id=$2 AND uploaded_by=$3 AND deleted_at IS NULL
		`, id, projectID, userID).Scan(&item.ID, &item.ProjectID, &item.Kind, &item.OriginalName,
			&item.ContentType, &item.SizeBytes, &item.CreatedAt)
		return item, err
	}
	if retry.replay(ctx, w, appState.DB.Pool, read) {
		return
	}

	// Cheap early rejection; the binding check runs under a lock once the real
	// size of the stored file is known.
	usedBytes, err := projectStorageUsedBytes(ctx, appState.DB.Pool, projectID)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "file storage is temporarily unavailable")
		return
	}
	if usedBytes+header.Size > projectStorageQuotaBytes {
		Error(w, http.StatusRequestEntityTooLarge, projectStorageFullMessage)
		return
	}

	stored, err := storeUploadedFile(ctx, appState.FileStore, source, projectID, maxBytes)
	if err != nil {
		writeUploadError(w, err)
		return
	}
	cleanup := true
	defer func() {
		if cleanup {
			if err := removeStoredFile(stored.relativePath); err != nil {
				slog.Error("uncommitted_upload_cleanup_failed", "request_id", requestIDFromContext(r.Context()), "error", err)
			}
		}
	}()
	if kind == "project_cover" && !isAllowedProjectCoverType(stored.contentType) {
		Error(w, http.StatusBadRequest, "project cover must be a JPEG, PNG or WebP image")
		return
	}

	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "file storage is temporarily unavailable")
		return
	}
	defer tx.Rollback(ctx)
	// A concurrent request may have committed during storage I/O. The
	// deferred cleanup removes the extra object in that case.
	if retry.lockAndReplay(ctx, w, tx, read) {
		return
	}
	if err := reserveProjectStorage(ctx, tx, projectID, stored.sizeBytes); err != nil {
		if errors.Is(err, errProjectStorageFull) {
			Error(w, http.StatusRequestEntityTooLarge, projectStorageFullMessage)
			return
		}
		Error(w, http.StatusServiceUnavailable, "file storage is temporarily unavailable")
		return
	}

	var item FileDTO
	err = tx.QueryRow(ctx, `
		INSERT INTO files (project_id, uploaded_by, kind, original_name, storage_path, content_type, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id::text, COALESCE(project_id::text, ''), kind, original_name,
		          storage_path, content_type, size_bytes, created_at::text
	`, projectID, userID, kind, originalName, stored.relativePath, stored.contentType, stored.sizeBytes).Scan(
		&item.ID,
		&item.ProjectID,
		&item.Kind,
		&item.OriginalName,
		&item.StoragePath,
		&item.ContentType,
		&item.SizeBytes,
		&item.CreatedAt,
	)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to save uploaded file")
		return
	}
	if err := retry.save(ctx, tx, item.ID); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save upload status")
		return
	}
	// A disconnected phone must not cancel an in-flight COMMIT and cause
	// cleanup to remove an object that PostgreSQL already made visible.
	commitCtx, commitCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer commitCancel()
	if err := tx.Commit(commitCtx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save uploaded file")
		return
	}

	_, _ = appState.DB.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id, metadata)
		VALUES ($1, $2, 'upload', 'file', $3, jsonb_build_object('content_type', $4::text, 'size_bytes', $5::bigint))
	`, userID, projectID, item.ID, item.ContentType, item.SizeBytes)
	if kind == "project_cover" {
		archivePreviousProjectCovers(ctx, projectID, item.ID)
	}

	cleanup = false
	publishProjectEvent(projectID, "file", item.ID, "created")
	JSON(w, http.StatusCreated, item)
}

type storedUpload struct {
	relativePath string
	contentType  string
	sizeBytes    int64
}

func storeUploadedFile(ctx context.Context, store storage.ObjectStore, source multipart.File, projectID string, maxBytes int64) (storedUpload, error) {
	if store == nil {
		return storedUpload{}, fmt.Errorf("file storage is not configured")
	}
	buffer := make([]byte, 512)
	readCount, readErr := io.ReadFull(source, buffer)
	if readErr != nil && readErr != io.ErrUnexpectedEOF && readErr != io.EOF {
		return storedUpload{}, fmt.Errorf("failed to inspect file")
	}
	buffer = buffer[:readCount]
	contentType := http.DetectContentType(buffer)
	if !isAllowedFileType(contentType) {
		return storedUpload{}, fmt.Errorf("unsupported file type")
	}

	extension := extensionForContentType(contentType)
	if extension == "" {
		return storedUpload{}, fmt.Errorf("unsupported file type")
	}
	randomName, err := randomUploadName()
	if err != nil {
		return storedUpload{}, fmt.Errorf("failed to generate storage key")
	}

	datePath := time.Now().UTC().Format("2006/01/02")
	relativePath := filepath.ToSlash(filepath.Join(projectID, datePath, randomName+extension))
	destination, err := os.CreateTemp("", ".stroy-upload-*")
	if err != nil {
		return storedUpload{}, fmt.Errorf("failed to prepare temporary file")
	}
	temporaryPath := destination.Name()
	defer os.Remove(temporaryPath)
	defer destination.Close()

	written, err := destination.Write(buffer)
	if err != nil {
		return storedUpload{}, fmt.Errorf("failed to prepare upload")
	}

	remainingLimit := maxBytes - int64(written)
	if remainingLimit < 0 {
		return storedUpload{}, fmt.Errorf("file is too large")
	}
	copied, err := io.Copy(destination, io.LimitReader(source, remainingLimit+1))
	if err != nil {
		return storedUpload{}, fmt.Errorf("failed to read upload")
	}
	totalSize := int64(written) + copied
	if totalSize > maxBytes {
		return storedUpload{}, fmt.Errorf("file is too large")
	}
	if err := destination.Sync(); err != nil {
		return storedUpload{}, fmt.Errorf("failed to finalize upload")
	}
	if _, err := destination.Seek(0, io.SeekStart); err != nil {
		return storedUpload{}, fmt.Errorf("failed to rewind upload")
	}
	if err := store.Put(ctx, relativePath, destination, totalSize, contentType); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if cleanupErr := store.Delete(cleanupCtx, relativePath); cleanupErr != nil {
			if queueErr := queueStorageDeletion(relativePath); queueErr != nil {
				slog.Error("partial_upload_cleanup_queue_failed", "error", queueErr)
			}
			slog.Error("upload_store_and_cleanup_failed", "error", err, "cleanup_error", cleanupErr)
			return storedUpload{}, errUploadStorage
		}
		// Storage errors can contain bucket names, endpoints or paths: log them
		// and give the client a generic message.
		slog.Error("upload_store_failed", "error", err)
		return storedUpload{}, errUploadStorage
	}

	return storedUpload{
		relativePath: relativePath,
		contentType:  contentType,
		sizeBytes:    totalSize,
	}, nil
}

// errUploadStorage marks a server-side storage failure, as opposed to a
// problem with the uploaded file itself.
var errUploadStorage = errors.New("failed to store file")

func writeUploadError(w http.ResponseWriter, err error) {
	if errors.Is(err, errUploadStorage) {
		Error(w, http.StatusServiceUnavailable, errUploadStorage.Error())
		return
	}
	Error(w, http.StatusBadRequest, err.Error())
}

func sanitizeOriginalName(value string) string {
	name := strings.TrimSpace(filepath.Base(strings.ReplaceAll(value, "\\", "/")))
	if name == "." || name == ".." || len(name) > 255 {
		return ""
	}
	return name
}

func randomUploadName() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func extensionForContentType(contentType string) string {
	switch contentType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "application/pdf":
		return ".pdf"
	default:
		return ""
	}
}

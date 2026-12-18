package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var validWriteKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,96}$`)

type writeRetry struct {
	key, user, route, digest string
}

// Multipart boundaries change on each attempt. Bind the key to the logical
// fields and bytes instead. The source is already bounded by readUploadBody.
func prepareWrite(w http.ResponseWriter, r *http.Request, route string, data any, file io.ReadSeeker) (writeRetry, bool) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return writeRetry{}, true // Earlier mobile builds.
	}
	if !validWriteKey.MatchString(key) {
		Error(w, http.StatusBadRequest, "invalid idempotency key")
		return writeRetry{}, false
	}
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(data); err != nil {
		Error(w, http.StatusBadRequest, "invalid request")
		return writeRetry{}, false
	}
	if file != nil {
		if _, err := io.Copy(hash, file); err != nil {
			Error(w, http.StatusBadRequest, "failed to read file")
			return writeRetry{}, false
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			Error(w, http.StatusBadRequest, "failed to rewind file")
			return writeRetry{}, false
		}
	}
	return writeRetry{key: key, user: userIDFromContext(r.Context()), route: route,
		digest: hex.EncodeToString(hash.Sum(nil))}, true
}

// Use the same transaction as the insert. A second request must wait until
// the first either commits its result ID or rolls back both writes.
func (u writeRetry) lockAndReplay(ctx context.Context, w http.ResponseWriter, tx pgx.Tx, read func(subscriptionQuerier, string) (any, error)) bool {
	if u.key == "" {
		return false
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))",
		"stroy:write:"+u.user+":"+u.route+":"+u.key); err != nil {
		Error(w, http.StatusServiceUnavailable, "failed to lock write")
		return true
	}
	return u.replay(ctx, w, tx, read)
}

// Only the ID is retained. Read current data within the authorised scope,
// never an earlier copy of a deleted expense, project, or file.
func (u writeRetry) replay(ctx context.Context, w http.ResponseWriter, db subscriptionQuerier, read func(subscriptionQuerier, string) (any, error)) bool {
	if u.key == "" {
		return false
	}
	var digest, id string
	err := db.QueryRow(ctx, `
		SELECT request_hash, COALESCE(response_body->>'id','')
		FROM idempotency_keys
		WHERE user_id=$1 AND route=$3 AND idempotency_key=$2 AND expires_at > now()
	`, u.user, u.key, u.route).Scan(&digest, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "failed to check write status")
		return true
	}
	if digest != u.digest || id == "" {
		Error(w, http.StatusConflict, "Запись уже сохранялась с другими данными. Проверьте список перед повтором.")
		return true
	}
	item, err := read(db, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		Error(w, http.StatusConflict, "Сохранённая запись больше недоступна.")
	case err != nil:
		Error(w, http.StatusServiceUnavailable, "failed to read saved record")
	default:
		JSON(w, http.StatusCreated, item)
	}
	return true
}

func (u writeRetry) save(ctx context.Context, tx pgx.Tx, id string) error {
	if u.key == "" {
		return nil
	}
	result, err := tx.Exec(ctx, `
		INSERT INTO idempotency_keys (user_id, route, idempotency_key, request_hash,
			response_status, response_body, completed_at, expires_at)
		VALUES ($1, $5, $2, $3, 201, jsonb_build_object('id',$4::text), now(), now()+interval '24 hours')
		ON CONFLICT (user_id, route, idempotency_key) DO UPDATE
		SET request_hash=EXCLUDED.request_hash, response_body=EXCLUDED.response_body,
			completed_at=EXCLUDED.completed_at, expires_at=EXCLUDED.expires_at
		WHERE idempotency_keys.expires_at <= now()
	`, u.user, u.key, u.digest, id, u.route)
	if err == nil && result.RowsAffected() != 1 {
		return errors.New("write key already in use")
	}
	return err
}

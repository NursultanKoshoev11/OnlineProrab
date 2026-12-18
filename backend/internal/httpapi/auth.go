package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/phone"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
)

type requestSMSCodeRequest struct {
	Phone string `json:"phone"`
	Name  string `json:"name"`
}

type verifySMSCodeRequest struct {
	Phone string `json:"phone"`
	Code  string `json:"code"`
}

type authResponse struct {
	Status      string `json:"status"`
	AccessToken string `json:"access_token,omitempty"`
	TokenType   string `json:"token_type,omitempty"`
	ExpiresIn   int64  `json:"expires_in,omitempty"`
	UserID      string `json:"user_id,omitempty"`
}

// phoneRe validates the canonical form produced by phone.Normalize: E.164
// digits after "+", never starting with 0 (no country code starts with 0).
var phoneRe = regexp.MustCompile(`^\+[1-9][0-9]{8,14}$`)
var accountIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// developmentSMSCode is available only when local development explicitly
// enables it, binds the server to loopback, and has no configured SMS sender.
const developmentSMSCode = "111111"
const sessionBootstrapTTL = 2 * time.Minute

func isReviewPhone(phone string) bool {
	if !appState.ReviewOnlyMode {
		return false
	}
	normalized := normalizePhone(phone)
	if normalized == "" {
		return false
	}
	if appState.ReviewSMSPhone != "" && normalized == appState.ReviewSMSPhone {
		return true
	}
	for _, reviewPhone := range appState.ReviewSMSPhones {
		if normalized == reviewPhone {
			return true
		}
	}
	return false
}

func isStagingTestPhone(phone string) bool {
	return appState.IsStaging &&
		appState.StagingTestSMSPhone != "" &&
		normalizePhone(phone) == appState.StagingTestSMSPhone
}

func issueSMSCodeForPhone(phone string) (string, error) {
	if isReviewPhone(phone) && appState.ReviewSMSCode != "" {
		return appState.ReviewSMSCode, nil
	}
	if isStagingTestPhone(phone) && appState.StagingTestSMSCode != "" {
		return appState.StagingTestSMSCode, nil
	}
	return issueSMSCode()
}

func RequestSMSCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}

	var req requestSMSCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Phone = normalizePhone(req.Phone)
	if !phoneRe.MatchString(req.Phone) {
		Error(w, http.StatusBadRequest, "invalid phone number")
		return
	}

	reviewPhone := isReviewPhone(req.Phone)
	stagingTestPhone := isStagingTestPhone(req.Phone)
	if appState.SMSSender == nil && !reviewPhone && !stagingTestPhone && !developmentSMSFallbackEnabled() {
		// A disabled provider must not leave a valid code in the database.
		Error(w, http.StatusServiceUnavailable, "SMS service is unavailable")
		return
	}
	providerDelivery := appState.SMSSender != nil && !reviewPhone && !stagingTestPhone
	if providerDelivery {
		if rejection := smsDeliveryRejection(req.Phone); rejection != "" {
			Error(w, http.StatusBadRequest, rejection)
			return
		}
	}
	if providerDelivery {
		exhausted, err := smsDailyBudgetExhausted(r.Context(), req.Phone)
		if err != nil {
			Error(w, http.StatusServiceUnavailable, "login service is temporarily unavailable")
			return
		}
		if exhausted {
			slog.Error("sms_daily_limit_reached", "limit", smsDailyLimit())
			Error(w, http.StatusServiceUnavailable, "Вход временно недоступен. Попробуйте позже.")
			return
		}
	}
	code, err := issueSMSCodeForPhone(req.Phone)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to generate code")
		return
	}
	codeHash := hashLoginCode(req.Phone, code)
	expiresAt := time.Now().UTC().Add(5 * time.Minute)

	dbCtx, dbCancel := context.WithTimeout(r.Context(), 3*time.Second)
	var codeID string
	err = appState.DB.Pool.QueryRow(dbCtx, `
		INSERT INTO sms_login_codes (phone, code_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id::text
	`, req.Phone, codeHash, expiresAt).Scan(&codeID)
	dbCancel()
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create login code")
		return
	}

	if providerDelivery {
		sendCtx, sendCancel := context.WithTimeout(r.Context(), 12*time.Second)
		err = appState.SMSSender.SendLoginCode(sendCtx, req.Phone, code)
		sendCancel()
		if err != nil {
			// The provider error never contains the phone number or the code.
			slog.Error("sms_delivery_failed", "error", err)
			cleanupSMSCode(codeID)
			Error(w, http.StatusBadGateway, "failed to deliver login code")
			return
		}
	}

	invalidateOlderSMSCodes(req.Phone, codeID)

	response := map[string]any{"status": "code_requested", "expires_in": 300}
	if developmentSMSFallbackEnabled() {
		response["dev_code"] = code
	}
	JSON(w, http.StatusAccepted, response)
}

func developmentSMSFallbackEnabled() bool {
	return appState.IsDevelopment && appState.DevSMSCodeEnabled && appState.SMSSender == nil
}

func issueSMSCode() (string, error) {
	if developmentSMSFallbackEnabled() {
		return developmentSMSCode, nil
	}
	return generateSMSCode()
}

func cleanupSMSCode(codeID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = appState.DB.Pool.Exec(ctx, `DELETE FROM sms_login_codes WHERE id = $1`, codeID)
}

func invalidateOlderSMSCodes(phone, keepCodeID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = appState.DB.Pool.Exec(ctx, `
		UPDATE sms_login_codes
		SET consumed_at = now()
		WHERE phone = $1
		  AND id <> $2
		  AND consumed_at IS NULL
	`, phone, keepCodeID)
}

func VerifySMSCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}

	var req verifySMSCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Phone = normalizePhone(req.Phone)
	req.Code = strings.TrimSpace(req.Code)
	if !phoneRe.MatchString(req.Phone) || len(req.Code) != 6 {
		Error(w, http.StatusBadRequest, "invalid phone or code")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	tx, err := appState.DB.Pool.Begin(ctx)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "login service is temporarily unavailable")
		return
	}
	defer tx.Rollback(ctx)

	var codeID string
	var codeHash string
	var attempts int
	err = tx.QueryRow(ctx, `
		SELECT id::text, code_hash, attempts
		FROM sms_login_codes
		WHERE phone = $1 AND consumed_at IS NULL AND expires_at > now()
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE
	`, req.Phone).Scan(&codeID, &codeHash, &attempts)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			Error(w, http.StatusUnauthorized, "invalid or expired code")
		} else {
			slog.Error("sms_login_code_lock_failed", "error", err)
			Error(w, http.StatusServiceUnavailable, "login service is temporarily unavailable")
		}
		return
	}
	if attempts >= 5 {
		Error(w, http.StatusTooManyRequests, "too many attempts")
		return
	}

	if subtle.ConstantTimeCompare([]byte(hashLoginCode(req.Phone, req.Code)), []byte(codeHash)) != 1 {
		if _, err := tx.Exec(ctx, `UPDATE sms_login_codes SET attempts = attempts + 1 WHERE id = $1`, codeID); err != nil {
			slog.Error("sms_invalid_code_attempt_record_failed", "error", err)
			Error(w, http.StatusServiceUnavailable, "login service is temporarily unavailable")
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("sms_invalid_code_attempt_commit_failed", "error", err)
			Error(w, http.StatusServiceUnavailable, "login service is temporarily unavailable")
			return
		}
		Error(w, http.StatusUnauthorized, "invalid or expired code")
		return
	}

	var userID string
	var newAccount bool
	err = tx.QueryRow(ctx, `
		INSERT INTO users (phone)
		VALUES ($1)
		ON CONFLICT (phone) DO UPDATE SET updated_at = now()
		RETURNING id::text, (xmax = 0)
	`, req.Phone).Scan(&userID, &newAccount)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create user")
		return
	}

	// A person signing up because they were invited joins those projects on
	// their first login. Existing accounts decide in the app instead
	// (IncomingProjectInvites), so logging in never joins a project silently.
	rows, err := tx.Query(ctx, `
		SELECT id::text, project_id::text, phone, role
		FROM project_invites
		WHERE phone = $1
		  AND accepted_at IS NULL
		  AND revoked_at IS NULL
		  AND expires_at > now()
		ORDER BY created_at
		FOR UPDATE
	`, req.Phone)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to load project invitations")
		return
	}
	type pendingProjectInvite struct {
		id        string
		projectID string
		phone     string
		role      string
	}
	pendingInvites := make([]pendingProjectInvite, 0)
	for rows.Next() {
		var invite pendingProjectInvite
		if err := rows.Scan(&invite.id, &invite.projectID, &invite.phone, &invite.role); err != nil {
			rows.Close()
			Error(w, http.StatusInternalServerError, "failed to read project invitation")
			return
		}
		pendingInvites = append(pendingInvites, invite)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		Error(w, http.StatusInternalServerError, "failed to read project invitations")
		return
	}
	rows.Close()
	if !newAccount {
		pendingInvites = nil
	}

	for _, invite := range pendingInvites {
		if err := ensureProjectMemberCapacity(ctx, tx, invite.projectID, invite.phone); err != nil {
			if _, message, ok := subscriptionHTTPError(err); ok {
				slog.Warn("sms_project_invitation_skipped", "invite_id", invite.id, "reason", message)
				continue
			}
			Error(w, http.StatusInternalServerError, "failed to enforce subscription limits")
			return
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_members (project_id, user_id, role)
			VALUES ($1, $2, $3)
			ON CONFLICT (project_id, user_id) DO NOTHING
		`, invite.projectID, userID, invite.role); err != nil {
			Error(w, http.StatusInternalServerError, "failed to apply project invitation")
			return
		}
		if _, err := tx.Exec(ctx, `
			UPDATE project_invites SET accepted_at = now() WHERE id = $1
		`, invite.id); err != nil {
			Error(w, http.StatusInternalServerError, "failed to complete project invitation")
			return
		}
		bestEffortTxExec(ctx, tx, "sms_invitation_audit_log", `
			INSERT INTO audit_logs (actor_id, project_id, action, entity_type, entity_id, metadata)
			VALUES ($1, $2, 'accept_invite', 'project_member', $1, jsonb_build_object('role', $3::text, 'source', 'sms_login'))
		`, userID, invite.projectID, invite.role)
	}

	if _, err := tx.Exec(ctx, `UPDATE sms_login_codes SET consumed_at = now() WHERE id = $1`, codeID); err != nil {
		slog.Error("sms_login_code_completion_failed", "error", err)
		Error(w, http.StatusInternalServerError, "failed to complete login code")
		return
	}
	bootstrapID, err := newSessionBootstrapID()
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create session token")
		return
	}
	token, err := signSessionBootstrapToken(userID, bootstrapID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to sign session token")
		return
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM auth_session_bootstrap_tokens WHERE expires_at <= now()
	`); err != nil {
		Error(w, http.StatusInternalServerError, "failed to clean up login session tokens")
		return
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO auth_session_bootstrap_tokens (token_hash, user_id, expires_at)
		VALUES ($1, $2, now() + make_interval(secs => $3::double precision))
	`, hashSessionBootstrapID(bootstrapID), userID, sessionBootstrapTTL.Seconds()); err != nil {
		Error(w, http.StatusInternalServerError, "failed to save login session token")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		Error(w, http.StatusInternalServerError, "failed to complete login")
		return
	}

	JSON(w, http.StatusOK, authResponse{
		Status:      "verified",
		AccessToken: token,
		TokenType:   "Bearer",
		ExpiresIn:   int64(sessionBootstrapTTL.Seconds()),
		UserID:      userID,
	})
}

func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			Error(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		identity, err := parseAuthenticatedToken(strings.TrimPrefix(header, "Bearer "))
		if err != nil {
			Error(w, http.StatusUnauthorized, "invalid token")
			return
		}
		if identity.BootstrapID != "" {
			if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/session" {
				Error(w, http.StatusUnauthorized, "invalid token")
				return
			}
			if !requireActiveAccount(w, r, identity.UserID) {
				return
			}
			r = r.WithContext(withSessionBootstrapID(r.Context(), identity.BootstrapID))
		} else if !requireActiveSession(w, r, identity.UserID, identity.SessionID) {
			return
		}
		ctx := withUserID(r.Context(), identity.UserID)
		if identity.SessionID != "" {
			ctx = withSessionID(ctx, identity.SessionID)
		}
		next(w, r.WithContext(ctx))
	}
}

func optionalAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
			next(w, r)
			return
		}
		requireAuth(next)(w, r)
	}
}

func requireActiveAccount(w http.ResponseWriter, r *http.Request, userID string) bool {
	if !accountIDRe.MatchString(userID) {
		Error(w, http.StatusUnauthorized, "invalid token")
		return false
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "authentication service is unavailable")
		return false
	}

	// Access JWTs are stateless, so checking the account row is what makes
	// account deletion revoke existing tokens before their expiration time.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var exists bool
	if err := appState.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid)`, userID).Scan(&exists); err != nil {
		Error(w, http.StatusServiceUnavailable, "authentication service is unavailable")
		return false
	}
	if !exists {
		Error(w, http.StatusUnauthorized, "invalid token")
		return false
	}
	return true
}

func requireActiveSession(w http.ResponseWriter, r *http.Request, userID, sessionID string) bool {
	if !accountIDRe.MatchString(userID) || !accountIDRe.MatchString(sessionID) {
		Error(w, http.StatusUnauthorized, "invalid token")
		return false
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "authentication service is unavailable")
		return false
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var active bool
	err := appState.DB.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM refresh_sessions s
			JOIN users u ON u.id = s.user_id
			WHERE s.id = $1::uuid AND s.user_id = $2::uuid
			  AND s.revoked_at IS NULL AND s.expires_at > now()
		)
	`, sessionID, userID).Scan(&active)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "authentication service is unavailable")
		return false
	}
	if !active {
		Error(w, http.StatusUnauthorized, "invalid token")
		return false
	}
	return true
}

func signAccessToken(userID string) (string, error) {
	claims := jwt.MapClaims{
		"sub": userID,
		"exp": time.Now().Add(appState.AccessTokenTTL).Unix(),
		"iat": time.Now().Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(appState.JWTSecret))
}

func signSessionAccessToken(userID, sessionID string) (string, error) {
	claims := jwt.MapClaims{
		"sub": userID,
		"sid": sessionID,
		"exp": time.Now().Add(appState.AccessTokenTTL).Unix(),
		"iat": time.Now().Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(appState.JWTSecret))
}

func signSessionBootstrapToken(userID, bootstrapID string) (string, error) {
	claims := jwt.MapClaims{
		"sub":   userID,
		"scope": "session_bootstrap",
		"jti":   bootstrapID,
		"exp":   time.Now().Add(sessionBootstrapTTL).Unix(),
		"iat":   time.Now().Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(appState.JWTSecret))
}

type authenticatedTokenIdentity struct {
	UserID      string
	SessionID   string
	BootstrapID string
}

func parseAuthenticatedToken(rawToken string) (authenticatedTokenIdentity, error) {
	token, err := jwt.Parse(
		rawToken,
		func(token *jwt.Token) (any, error) {
			if token.Method.Alg() != jwt.SigningMethodHS256.Alg() {
				return nil, fmt.Errorf("unexpected signing method")
			}
			return []byte(appState.JWTSecret), nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
	if err != nil || !token.Valid {
		return authenticatedTokenIdentity{}, fmt.Errorf("invalid token")
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return authenticatedTokenIdentity{}, fmt.Errorf("invalid claims")
	}
	userID, ok := claims["sub"].(string)
	if !ok || userID == "" {
		return authenticatedTokenIdentity{}, fmt.Errorf("missing subject")
	}
	switch claims["scope"] {
	case nil:
		sessionID, ok := claims["sid"].(string)
		if !ok || sessionID == "" {
			return authenticatedTokenIdentity{}, fmt.Errorf("missing session")
		}
		return authenticatedTokenIdentity{UserID: userID, SessionID: sessionID}, nil
	case "session_bootstrap":
		bootstrapID, ok := claims["jti"].(string)
		if !ok || bootstrapID == "" {
			return authenticatedTokenIdentity{}, fmt.Errorf("missing bootstrap id")
		}
		return authenticatedTokenIdentity{UserID: userID, BootstrapID: bootstrapID}, nil
	default:
		return authenticatedTokenIdentity{}, fmt.Errorf("unsupported token scope")
	}
}

func parseAccessToken(rawToken string) (string, error) {
	token, err := jwt.Parse(
		rawToken,
		func(token *jwt.Token) (any, error) {
			if token.Method.Alg() != jwt.SigningMethodHS256.Alg() {
				return nil, fmt.Errorf("unexpected signing method")
			}
			return []byte(appState.JWTSecret), nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
	if err != nil || !token.Valid {
		return "", fmt.Errorf("invalid token")
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return "", fmt.Errorf("invalid claims")
	}
	if _, scoped := claims["scope"]; scoped {
		return "", fmt.Errorf("scoped token is not an access token")
	}
	sub, ok := claims["sub"].(string)
	if !ok || sub == "" {
		return "", fmt.Errorf("missing subject")
	}
	return sub, nil
}

func generateSMSCode() (string, error) {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	value := int(buf[0])<<24 | int(buf[1])<<16 | int(buf[2])<<8 | int(buf[3])
	if value < 0 {
		value = -value
	}
	return fmt.Sprintf("%06d", value%1000000), nil
}

func hashLoginCode(phone, code string) string {
	sum := sha256.Sum256([]byte(phone + ":" + code + ":" + appState.JWTSecret))
	return hex.EncodeToString(sum[:])
}

func normalizePhone(value string) string {
	return phone.Normalize(value)
}

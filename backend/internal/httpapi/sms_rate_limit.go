package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/phone"
)

const (
	smsRequestCooldown          = 45 * time.Second
	smsHourlyLimit              = 6
	smsRequestRemoteHourlyLimit = 30
	smsDailyBudgetWindow        = 24 * time.Hour
	// Login SMS are only sent to Kyrgyz mobile numbers: the service is local,
	// a landline cannot receive an SMS at all, and foreign or premium-rate
	// destinations are the usual SMS-pumping target. The mobile blocks live in
	// internal/phone, next to the normalizer that produces this form.
	smsSupportedCountryPrefix = "+996"
	fallbackSMSDailyLimit     = 300
	// Numbers without an account (new sign-ups, and anything an attacker
	// sprays) may use only this share of the daily budget. The rest stays
	// available to existing users, so a flood of fake sign-ups cannot lock
	// every customer out of login for a day.
	smsNewNumberBudgetPercent = 70
)

// smsDeliveryRejection reports why a login code cannot be sent to a canonical
// phone number, or "" when the number can receive one. Only a Kyrgyz mobile
// number can: a landline burns provider balance on a message that never
// arrives, and a foreign number costs several times as much on a service with
// no customers abroad. Each answer names the one thing that is wrong, because
// "invalid phone number" leaves the caller guessing which part to fix.
func smsDeliveryRejection(number string) string {
	if !strings.HasPrefix(number, smsSupportedCountryPrefix) {
		return "Вход доступен только по номерам Кыргызстана (+996)"
	}
	nsn := phone.KyrgyzNSN(number)
	if nsn == "" {
		return "После +996 должно быть девять цифр. Проверьте номер"
	}
	block := nsn[:3]
	if phone.IsKyrgyzMobileBlock(block) || smsBlockAllowedByOperator(block) {
		return ""
	}
	// The block, never the number: this line says which allocation may be
	// missing from the list without putting a subscriber number in the logs.
	slog.Warn("sms_non_mobile_block_rejected", "block", block)
	return "Вход только с мобильного номера: на городской номер SMS не приходит"
}

// smsBlockAllowedByOperator reports whether SMS_EXTRA_MOBILE_BLOCKS adds this
// block. It is the escape hatch for a block the regulator allocated after the
// built-in list was written.
func smsBlockAllowedByOperator(block string) bool {
	for _, allowed := range appState.SMSExtraMobileBlocks {
		if allowed == block {
			return true
		}
	}
	return false
}

func smsDailyLimit() int {
	if appState.SMSDailyLimit > 0 {
		return appState.SMSDailyLimit
	}
	return fallbackSMSDailyLimit
}

// smsPhoneDailyLimit caps the codes one number may receive in a day. The
// hourly limit alone lets a single number spend the whole provider budget and
// lock everyone else out of logging in, so each number also has its own share.
const smsPhoneDailyLimit = 10

// smsDailyBudgetExhausted reports whether the daily login-code budget is spent.
// Two budgets apply: the provider-wide daily cap (SMS_DAILY_LIMIT), of which
// unregistered numbers may use only a part so existing accounts can still sign
// in, and a per-number daily cap.
func smsDailyBudgetExhausted(parent context.Context, phone string) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	var sent, sentToPhone int
	var registered bool
	if err := appState.DB.Pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM auth_attempts
			 WHERE action = 'sms_request'
			   AND succeeded
			   AND created_at > now() - make_interval(secs => $1)),
			(SELECT COUNT(*) FROM auth_attempts
			 WHERE action = 'sms_request'
			   AND succeeded
			   AND phone = $3
			   AND created_at > now() - make_interval(secs => $1)),
			EXISTS (SELECT 1 FROM users WHERE phone = $2)
	`, int(smsDailyBudgetWindow.Seconds()), phone, smsRateLimitPhone(phone)).Scan(&sent, &sentToPhone, &registered); err != nil {
		return false, err
	}
	limit := smsDailyLimit()
	if sent >= limit/2 {
		slog.Warn("sms_daily_budget_mostly_used", "sent", sent, "limit", limit)
	}
	if sentToPhone >= smsPhoneDailyLimit {
		slog.Warn("sms_phone_daily_limit_reached", "limit", smsPhoneDailyLimit)
		return true, nil
	}
	if !registered {
		limit = limit * smsNewNumberBudgetPercent / 100
	}
	return sent >= limit, nil
}

func withSMSRequestRateLimit(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next(w, r)
			return
		}
		if appState.DB == nil || appState.DB.Pool == nil {
			Error(w, http.StatusServiceUnavailable, "database is not available")
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			Error(w, http.StatusBadRequest, "invalid request body")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		var payload struct {
			Phone string `json:"phone"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			Error(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		phone := normalizePhone(strings.TrimSpace(payload.Phone))
		if !phoneRe.MatchString(phone) {
			next(w, r)
			return
		}
		// A review phone receives no SMS at all: its code is fixed, so there is
		// no provider spend to protect and no reason to lock a store reviewer
		// out after a few sign-ins.
		if isReviewPhone(phone) {
			next(w, r)
			return
		}
		phone = smsRateLimitPhone(phone)

		remoteKey, err := requestRemoteKey(r)
		if err != nil {
			Error(w, http.StatusBadRequest, "invalid client address")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		attemptID, retryAfter, err := reserveAuthAttempt(
			ctx,
			"sms_request",
			phone,
			remoteKey,
			time.Hour,
			smsHourlyLimit,
			smsRequestRemoteHourlyLimit,
			smsRequestCooldown,
		)
		cancel()
		if err != nil {
			Error(w, http.StatusServiceUnavailable, "login service is temporarily unavailable")
			return
		}
		if retryAfter > 0 {
			retrySeconds := int(retryAfter.Seconds())
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))
			Error(w, http.StatusTooManyRequests, "too many code requests")
			return
		}
		pruneAuthHistoryIfDue()

		recorder := &authStatusRecorder{ResponseWriter: w}
		next(recorder, r)
		completeAuthAttempt(attemptID, recorder.status >= 200 && recorder.status < 300)
	}
}

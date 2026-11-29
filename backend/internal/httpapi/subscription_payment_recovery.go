package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/payment/obank"
)

// Money can be taken by the bank and the plan still not switch on: the result
// callback can be lost (a deploy, a network blip) and the person can close the
// tab, after which nobody holds the order id any more. Two things close that
// gap: a periodic reconciliation of unfinished orders against the bank, and a
// cancel endpoint so an abandoned checkout stops blocking the next one.

const (
	paymentReconcileInterval = 5 * time.Minute
	paymentReconcileAge      = 36 * time.Hour
	paymentReconcileBatch    = 20
)

// RunSubscriptionPaymentReconciler asks the bank about orders that were left
// unfinished and activates the ones that were in fact paid.
func RunSubscriptionPaymentReconciler(ctx context.Context) {
	if appState.DB == nil || appState.DB.Pool == nil || !appState.OBank.Enabled {
		return
	}
	ticker := time.NewTicker(paymentReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcileUnfinishedPayments(ctx)
		}
	}
}

func reconcileUnfinishedPayments(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	rows, err := appState.DB.Pool.Query(ctx, `
		SELECT order_id, COALESCE(provider_invoice_id, ''), amount_kopecks
		FROM subscription_payment_orders
		WHERE status IN ('pending', 'processing')
		  AND provider_invoice_id IS NOT NULL
		  AND created_at > now() - make_interval(secs => $1)
		ORDER BY created_at
		LIMIT $2
	`, int(paymentReconcileAge.Seconds()), paymentReconcileBatch)
	if err != nil {
		slog.Error("payment_reconcile_query_failed", "error", err)
		return
	}
	type pending struct {
		orderID       string
		invoiceID     string
		amountKopecks int64
	}
	orders := make([]pending, 0, paymentReconcileBatch)
	for rows.Next() {
		var item pending
		if rows.Scan(&item.orderID, &item.invoiceID, &item.amountKopecks) == nil && item.invoiceID != "" {
			orders = append(orders, item)
		}
	}
	rows.Close()

	for _, order := range orders {
		if ctx.Err() != nil {
			return
		}
		status, err := obank.GetStatus(ctx, appState.OBank, order.invoiceID, order.orderID)
		if err != nil {
			continue
		}
		switch status.Status {
		case "approved":
			if status.AmountKopecks != order.amountKopecks || status.TransactionID == "" {
				slog.Error("payment_reconcile_amount_mismatch", "order_id", order.orderID)
				continue
			}
			if err := markSubscriptionPaymentPaid(ctx, order.orderID, status.TransactionID, status.AmountKopecks, order.invoiceID); err != nil {
				slog.Error("payment_reconcile_activation_failed", "order_id", order.orderID, "error", err)
				continue
			}
			slog.Info("payment_reconciled", "order_id", order.orderID)
		case "canceled", "cancelled":
			_ = updateSubscriptionPaymentStatus(ctx, order.orderID, "canceled")
		case "processing":
			_ = updateSubscriptionPaymentStatus(ctx, order.orderID, "processing")
		}
	}
}

// CancelSubscriptionCheckout closes the caller's unfinished checkout so they
// can choose another plan without waiting a day for the old one to age out.
func CancelSubscriptionCheckout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if appState.DB == nil || appState.DB.Pool == nil {
		Error(w, http.StatusServiceUnavailable, "database is not available")
		return
	}
	userID := userIDFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var orderID string
	err := appState.DB.Pool.QueryRow(ctx, `
		UPDATE subscription_payment_orders
		SET status = 'canceled', updated_at = now()
		WHERE order_id = (
			SELECT order_id FROM subscription_payment_orders
			WHERE user_id = $1 AND status IN ('pending', 'processing')
			ORDER BY created_at DESC
			LIMIT 1
		)
		RETURNING order_id
	`, userID).Scan(&orderID)
	if err != nil {
		Error(w, http.StatusNotFound, "Незавершённых платежей нет.")
		return
	}
	slog.Info("subscription_checkout_canceled_by_user", "order_id", orderID)
	JSON(w, http.StatusOK, map[string]string{"status": "canceled", "order_id": orderID})
}

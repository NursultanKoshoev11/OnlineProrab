package httpapi

import (
	"encoding/json"
	"net/http"
)

type ErrorResponse struct {
	Error string `json:"error"`
	// Code is a stable machine-readable reason for errors clients act on.
	Code string `json:"code,omitempty"`
}

const subscriptionExpiredMessage = "subscription is expired; choose a paid plan"

// ownerSubscriptionExpiredMessage is for an invited member: they have nothing
// to pay for, so telling them their own subscription ended sends them to a
// dead end. Russian, because this one is read by the person on the screen.
const ownerSubscriptionExpiredMessage = "Владелец объекта не продлил подписку, поэтому доступ к его объектам приостановлен. Попросите владельца продлить доступ."

// errorCodes maps messages that clients branch on to stable codes, so apps do
// not have to match human-readable text.
var errorCodes = map[string]string{
	subscriptionExpiredMessage:      "subscription_expired",
	ownerSubscriptionExpiredMessage: "owner_subscription_expired",
}

func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	JSON(w, status, value)
}

// NoContent answers 204. A 204 may not carry a body, so net/http refuses the
// write and logs "request method or response status code does not allow body"
// for every call that sent one through JSON.
func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func Error(w http.ResponseWriter, status int, message string) {
	JSON(w, status, ErrorResponse{Error: message, Code: errorCodes[message]})
}

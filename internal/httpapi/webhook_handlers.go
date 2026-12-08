package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/webhook"
)

type createWebhookRequest struct {
	URL              string   `json:"url"`
	Events           []string `json:"events"`
	SigningSecretRef string   `json:"signing_secret_ref,omitempty"`
}

type webhookSubscriptionDTO struct {
	ID               string   `json:"id"`
	URL              string   `json:"url"`
	Events           []string `json:"events"`
	HasSigningSecret bool     `json:"has_signing_secret"`
	Active           bool     `json:"active"`
	CreatedAt        string   `json:"created_at"`
}

type webhooksListResponse struct {
	Timestamp string                   `json:"timestamp"`
	Count     int                      `json:"count"`
	Webhooks  []webhookSubscriptionDTO `json:"webhooks"`
}

type webhookDeliveryDTO struct {
	ID             string  `json:"id"`
	SubscriptionID string  `json:"subscription_id"`
	EventID        string  `json:"event_id"`
	EventType      string  `json:"event_type"`
	Status         string  `json:"status"`
	Attempts       int     `json:"attempts"`
	NextAttemptAt  string  `json:"next_attempt_at"`
	LastHTTPStatus *int    `json:"last_http_status,omitempty"`
	LastError      string  `json:"last_error,omitempty"`
	CreatedAt      string  `json:"created_at"`
	DeliveredAt    *string `json:"delivered_at,omitempty"`
}

type webhookDeliveriesResponse struct {
	Timestamp  string               `json:"timestamp"`
	Count      int                  `json:"count"`
	Deliveries []webhookDeliveryDTO `json:"deliveries"`
}

func (h *handlers) createWebhook(w http.ResponseWriter, r *http.Request) {
	if h.webhooks == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Webhook service is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())

	var req createWebhookRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "invalid JSON request body", h.nowFn())
		return
	}

	created, err := h.webhooks.CreateSubscription(r.Context(), campus.ID, webhook.CreateSubscriptionInput{
		URL:              req.URL,
		Events:           req.Events,
		SigningSecretRef: req.SigningSecretRef,
	})
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	writeJSON(w, http.StatusCreated, toWebhookSubscriptionDTO(created))
}

func (h *handlers) listWebhooks(w http.ResponseWriter, r *http.Request) {
	if h.webhooks == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Webhook service is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())

	subs, err := h.webhooks.ListSubscriptions(r.Context(), campus.ID)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	dtos := make([]webhookSubscriptionDTO, 0, len(subs))
	for _, s := range subs {
		dtos = append(dtos, toWebhookSubscriptionDTO(s))
	}
	writeJSON(w, http.StatusOK, webhooksListResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Count:     len(dtos),
		Webhooks:  dtos,
	})
}

func (h *handlers) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	if h.webhooks == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Webhook service is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))

	if err := h.webhooks.DeleteSubscription(r.Context(), campus.ID, id); err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) listWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	if h.webhooks == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Webhook service is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))

	limit := 50
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v < 1 || v > 100 {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "limit must be between 1 and 100", h.nowFn())
			return
		}
		limit = v
	}

	items, err := h.webhooks.ListDeliveries(r.Context(), campus.ID, id, limit)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	dtos := make([]webhookDeliveryDTO, 0, len(items))
	for _, d := range items {
		dto := webhookDeliveryDTO{
			ID:             d.ID,
			SubscriptionID: d.SubscriptionID,
			EventID:        d.EventID,
			EventType:      d.EventType,
			Status:         string(d.Status),
			Attempts:       d.Attempts,
			NextAttemptAt:  d.NextAttemptAt.UTC().Format(time.RFC3339),
			LastHTTPStatus: d.LastHTTPStatus,
			LastError:      d.LastError,
			CreatedAt:      d.CreatedAt.UTC().Format(time.RFC3339),
		}
		if d.DeliveredAt != nil {
			s := d.DeliveredAt.UTC().Format(time.RFC3339)
			dto.DeliveredAt = &s
		}
		dtos = append(dtos, dto)
	}

	writeJSON(w, http.StatusOK, webhookDeliveriesResponse{
		Timestamp:  h.nowFn().UTC().Format(time.RFC3339),
		Count:      len(dtos),
		Deliveries: dtos,
	})
}

func toWebhookSubscriptionDTO(s domain.WebhookSubscription) webhookSubscriptionDTO {
	return webhookSubscriptionDTO{
		ID:               s.ID,
		URL:              s.URL,
		Events:           s.Events,
		HasSigningSecret: s.SigningSecretRef != "",
		Active:           s.Active,
		CreatedAt:        s.CreatedAt.UTC().Format(time.RFC3339),
	}
}

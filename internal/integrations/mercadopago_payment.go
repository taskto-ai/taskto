package integrations

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/currency"
)

// readMercadoPagoNotice accepts only the ID obtained from a verified notice. The
// expected account must come from the integration's independently checked account.
func readMercadoPagoNotice(ctx context.Context, creds Credentials, c *Client, id, account string) ([]Event, error) {
	if !digitsRe.MatchString(id) || !digitsRe.MatchString(account) || (creds.Mode != ModeLive && creds.Mode != ModeTest) {
		return nil, &CallError{Kind: CallRefused, NotExecuted: true}
	}
	req, err := c.NewRequest(ctx, http.MethodGet, c.BaseURL(mercadoPagoAPIHost)+"/v1/payments/"+id, nil)
	if err != nil {
		return nil, &CallError{Kind: CallRefused, NotExecuted: true}
	}
	req.Header.Set("Authorization", "Bearer "+creds.APIKey.Reveal())
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return nil, &CallError{Kind: CallUnreachable}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(body) > maxAnswer {
		return nil, &CallError{Kind: CallUnreachable, Status: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, squareFailure(resp.StatusCode)
	}
	var p mercadoPagoPayment
	if json.Unmarshal(body, &p) != nil || string(p.ID) != id || string(p.CollectorID) != account || p.LiveMode == nil || *p.LiveMode != (creds.Mode == ModeLive) {
		return nil, &CallError{Kind: CallRefused, Status: resp.StatusCode}
	}
	event, ok := p.event()
	if !ok {
		return nil, nil
	}
	return []Event{event}, nil
}

type mercadoPagoPayment struct {
	ID          json.Number `json:"id"`
	CollectorID json.Number `json:"collector_id"`
	LiveMode    *bool       `json:"live_mode"`
	Status      string      `json:"status"`
	Reference   string      `json:"external_reference"`
	Amount      json.Number `json:"transaction_amount"`
	Refunded    json.Number `json:"transaction_amount_refunded"`
	Currency    string      `json:"currency_id"`
	Approved    string      `json:"date_approved"`
	Updated     string      `json:"date_last_updated"`
}

func (p mercadoPagoPayment) event() (Event, bool) {
	kind, date := "", p.Approved
	switch p.Status {
	case "approved":
		kind = EventPaymentSucceeded
	case "refunded":
		kind, date = EventPaymentRefunded, p.Updated
	default:
		return Event{}, false
	}
	if !digitsRe.MatchString(string(p.ID)) || !refTokenRe.MatchString(p.Reference) || p.LiveMode == nil {
		return Event{}, false
	}
	amount, err := currency.Minor(string(p.Amount), p.Currency)
	if err != nil {
		return Event{}, false
	}
	if kind == EventPaymentRefunded {
		refunded, err := currency.Minor(string(p.Refunded), p.Currency)
		if err != nil || refunded != amount {
			return Event{}, false
		}
	}
	at, err := time.Parse(time.RFC3339, date)
	if err != nil || at.IsZero() {
		return Event{}, false
	}
	id := string(p.ID)
	return Event{ID: "mp:" + id + ":" + p.Status, Kind: kind, RefToken: p.Reference, PaymentID: id, AmountMinor: amount, Currency: p.Currency, OccurredAt: at.UTC(), Livemode: *p.LiveMode}, true
}

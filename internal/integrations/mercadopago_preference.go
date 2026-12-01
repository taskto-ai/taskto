package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/currency"
)

const mercadoPagoAPIHost = "api.mercadopago.com"

var mercadoPagoPreferenceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,192}$`)

type mercadoPagoItem struct {
	Title     string      `json:"title"`
	Quantity  int         `json:"quantity"`
	UnitPrice json.Number `json:"unit_price"`
	Currency  string      `json:"currency_id"`
}
type mercadoPagoPreference struct {
	ID                string              `json:"id,omitempty"`
	Items             []mercadoPagoItem   `json:"items"`
	ExternalReference string              `json:"external_reference"`
	Metadata          map[string]string   `json:"metadata"`
	BackURLs          mercadoPagoBackURLs `json:"back_urls"`
	AutoReturn        string              `json:"auto_return,omitempty"`
	BinaryMode        bool                `json:"binary_mode"`
	Expires           bool                `json:"expires"`
	ExpirationDateTo  string              `json:"expiration_date_to"`
	PaymentMethods    struct {
		Installments int `json:"installments"`
	} `json:"payment_methods"`
	InitPoint        string `json:"init_point,omitempty"`
	SandboxInitPoint string `json:"sandbox_init_point,omitempty"`
}
type mercadoPagoBackURLs struct {
	Success string `json:"success,omitempty"`
	Failure string `json:"failure,omitempty"`
}

func mercadoPagoCheckoutHost(settings map[string]string) string {
	var domain string
	switch settings["country"] {
	case "BR":
		domain = "mercadopago.com.br"
	case "AR":
		domain = "mercadopago.com"
	default:
		return ""
	}
	switch settings["environment"] {
	case "production":
		return "www." + domain
	case "sandbox":
		return "sandbox." + domain
	default:
		return ""
	}
}

func createMercadoPagoPreference(ctx context.Context, creds Credentials, c *Client, l NewLink, now time.Time) (Link, error) {
	host := mercadoPagoCheckoutHost(creds.Settings)
	expectedCurrency := map[string]string{"BR": "BRL", "AR": "ARS"}[creds.Settings["country"]]
	if host == "" || l.Currency != expectedCurrency || l.AmountMinor <= 0 || l.Token == "" {
		return Link{}, &CallError{Kind: CallRefused, NotExecuted: true}
	}
	name := strings.TrimSpace(l.Description)
	if name == "" {
		name = fallbackProductName
	}
	if utf8.RuneCountInString(name) > 256 {
		name = string([]rune(name)[:256])
	}
	p := mercadoPagoPreference{Items: []mercadoPagoItem{{Title: name, Quantity: 1, UnitPrice: json.Number(currency.Format(l.AmountMinor, l.Currency)), Currency: l.Currency}}, ExternalReference: l.Token, Metadata: map[string]string{"taskto_ref": l.Token}, BackURLs: mercadoPagoBackURLs{Success: l.SuccessURL, Failure: l.CancelURL}, BinaryMode: true, Expires: true, ExpirationDateTo: now.UTC().Add(24 * time.Hour).Format(time.RFC3339)}
	if l.SuccessURL != "" {
		p.AutoReturn = "approved"
	}
	p.PaymentMethods.Installments = 1
	raw, err := json.Marshal(p)
	if err != nil {
		return Link{}, &CallError{Kind: CallRefused, NotExecuted: true}
	}
	req, err := c.NewRequest(ctx, http.MethodPost, c.BaseURL(mercadoPagoAPIHost)+"/checkout/preferences", bytes.NewReader(raw))
	if err != nil {
		return Link{}, &CallError{Kind: CallRefused, NotExecuted: true}
	}
	req.Header.Set("Authorization", "Bearer "+creds.APIKey.Reveal())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, sent, err := sendOnce(c, req)
	if err != nil {
		return Link{}, &CallError{Kind: CallUnreachable, NotExecuted: !sent, OutcomeUnknown: sent}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(body) > maxAnswer {
		return Link{}, &CallError{Kind: CallUnreachable, Status: resp.StatusCode, OutcomeUnknown: true}
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return Link{}, squareFailure(resp.StatusCode)
	}
	var out mercadoPagoPreference
	if json.Unmarshal(body, &out) != nil {
		return Link{}, &CallError{Kind: CallRefused, Status: resp.StatusCode, OutcomeUnknown: true}
	}
	link, ok := mercadoPagoPreferenceLink(creds.Settings, l, p, out)
	if !ok {
		return Link{}, &CallError{Kind: CallRefused, Status: resp.StatusCode, OutcomeUnknown: true}
	}
	return link, nil
}

func mercadoPagoPreferenceLink(settings map[string]string, l NewLink, requested, p mercadoPagoPreference) (Link, bool) {
	if !p.BinaryMode || !p.Expires || p.PaymentMethods.Installments != 1 || p.BackURLs != requested.BackURLs || p.AutoReturn != requested.AutoReturn || !mercadoPagoPreferenceID.MatchString(p.ID) || p.ExternalReference != l.Token || p.Metadata["taskto_ref"] != l.Token || len(p.Items) != 1 {
		return Link{}, false
	}
	expiry, err := time.Parse(time.RFC3339, p.ExpirationDateTo)
	requestedExpiry, requestErr := time.Parse(time.RFC3339, requested.ExpirationDateTo)
	if err != nil || requestErr != nil || !expiry.Equal(requestedExpiry) {
		return Link{}, false
	}
	item := p.Items[0]
	amount, err := currency.Minor(string(item.UnitPrice), item.Currency)
	if err != nil || amount != l.AmountMinor || item.Currency != l.Currency || item.Quantity != 1 {
		return Link{}, false
	}
	raw := p.InitPoint
	if settings["environment"] == "sandbox" {
		raw = p.SandboxInitPoint
	}
	u, err := url.Parse(raw)
	host := mercadoPagoCheckoutHost(settings)
	if err != nil || host == "" || u.Scheme != "https" || u.Host != host || u.User != nil || u.Opaque != "" || u.Fragment != "" || len(raw) > maxLinkURL {
		return Link{}, false
	}
	return Link{URL: raw, ObjectID: p.ID}, true
}

package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
)

// SendMessage is called after the app has authorized and reserved the effect in
// the send ledger. It never retries a provider request.
func (s *Service) SendMessage(ctx context.Context, req msgsend.Request) (msgsend.Sent, error) {
	var creds Credentials
	err := s.store.read(ctx, func(tx *sql.Tx) error {
		usable, err := s.store.usableIn(ctx, tx, req.WorkspaceID, req.IntegrationID, req.SpaceID)
		if err != nil {
			return err
		}
		if !usable {
			return errNotFound
		}
		creds, err = s.store.openCredentials(ctx, tx, req.WorkspaceID, req.IntegrationID)
		return err
	})
	if err != nil {
		var unreadable unreadableError
		if errors.Is(err, errNotFound) || errors.As(err, &unreadable) {
			return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationUnavailable)
		}
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationUnavailable)
	}
	if creds.Provider != "meta" || creds.Extra["access_token"] == "" || creds.Settings["graph_version"] != MetaGraphVersion {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationUnavailable)
	}
	return sendMeta(ctx, s.Client(meta{}, creds.Settings, s.clientOpts...), creds, req)
}

func metaRefusal(code apierr.Code) error { return &msgsend.Error{Code: code, Definite: true} }

func sendMeta(ctx context.Context, client *Client, creds Credentials, req msgsend.Request) (msgsend.Sent, error) {
	// Meta documents phone numbers for this endpoint. A BSUID must not be
	// transformed into a phone number; its outbound contract is unverified.
	if req.Channel != inbound.ChannelWhatsApp || !strings.HasPrefix(req.To, "+") || len(req.To) < 3 || len(req.To) > 16 || !metaDigits.MatchString(req.To[1:]) || req.To[1] == '0' || !metaPhoneRe.MatchString(creds.Settings["whatsapp_phone_number_id"]) || !utf8.ValidString(req.Text) || len(req.Text) == 0 || utf8.RuneCountInString(req.Text) > 4096 {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	body, err := json.Marshal(map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": req.To[1:], "type": "text", "text": map[string]string{"body": req.Text}})
	if err != nil {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	endpoint := client.BaseURL("graph.facebook.com") + "/" + MetaGraphVersion + "/" + creds.Settings["whatsapp_phone_number_id"] + "/messages"
	httpReq, err := client.NewRequest(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationUnavailable)
	}
	httpReq.Header.Set("Authorization", "Bearer "+creds.Extra["access_token"].Reveal())
	httpReq.Header.Set("Content-Type", "application/json")
	response, err := client.Do(httpReq)
	if err != nil {
		return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil || len(raw) > 65536 {
		return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
	}
	var result struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
	}
	if response.StatusCode == http.StatusOK && result.Error.Code == 0 && len(result.Messages) == 1 && len(result.Messages[0].ID) > 0 && len(result.Messages[0].ID) <= 255 {
		return msgsend.Sent{ProviderID: result.Messages[0].ID}, nil
	}
	if response.StatusCode >= 400 && response.StatusCode < 500 {
		switch result.Error.Code {
		case 190:
			return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationCredentialsRefused)
		case 131047:
			return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
		}
	}
	return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
}

package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
)

func (s *Service) SendMessage(ctx context.Context, req msgsend.Request) (msgsend.Sent, error) {
	var creds Credentials
	var receipt emailReceipt
	var receiptErr error
	err := s.store.read(ctx, func(tx *sql.Tx) error {
		usable, err := s.store.usableIn(ctx, tx, req.WorkspaceID, req.IntegrationID, req.SpaceID)
		if err != nil {
			return err
		}
		if !usable {
			return errNotFound
		}
		creds, err = s.store.openCredentials(ctx, tx, req.WorkspaceID, req.IntegrationID)
		if err == nil && creds.Provider == emailProvider {
			receipt, receiptErr = readEmailReceipt(ctx, tx, req)
		}
		return err
	})
	if err != nil {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationUnavailable)
	}
	if creds.Provider == emailProvider {
		if receiptErr != nil {
			return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
		}
		return s.sendEmail(ctx, creds, receipt, req)
	}
	if creds.Provider != "meta" || creds.Extra["access_token"] == "" || creds.Settings["graph_version"] != MetaGraphVersion {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationUnavailable)
	}
	return sendMeta(ctx, s.Client(meta{}, creds.Settings, s.clientOpts...), creds, req)
}

func channelApproved(req msgsend.Request, creds Credentials) bool {
	if !req.FirstChannelOnly {
		return true
	}
	channels := metaReplyChannels(creds)
	return len(channels) > 0 && channels[0] == req.Channel
}

func echoesBearer(providerID string, token Secret) bool {
	return token != "" && strings.Contains(providerID, token.Reveal())
}

func metaRefusal(code apierr.Code) error { return &msgsend.Error{Code: code, Definite: true} }

func metaUnsent(code apierr.Code) error {
	return &msgsend.Error{Code: code, Definite: true, Unsent: true}
}

var metaBusinessScopedID = regexp.MustCompile(`^[A-Z]{2}\.(ENT\.)?[A-Za-z0-9]{1,128}$`)

func metaRecipient(req msgsend.Request) (field, value string, businessScoped, ok bool) {
	if req.Channel != inbound.ChannelWhatsApp {
		return "", "", false, false
	}
	if id, found := strings.CutPrefix(req.To, "bsuid:"); found {
		return "recipient", id, true, metaBusinessScopedID.MatchString(id)
	}
	phone := len(req.To) >= 3 && len(req.To) <= 16 && strings.HasPrefix(req.To, "+") && metaDigits.MatchString(req.To[1:]) && req.To[1] != '0'
	if !phone {
		return "", "", false, false
	}
	return "to", req.To[1:], false, true
}

func sendMeta(ctx context.Context, client *Client, creds Credentials, req msgsend.Request) (msgsend.Sent, error) {
	if req.Channel == inbound.ChannelInstagram {
		return sendInstagram(ctx, client, creds, req)
	}
	field, recipient, businessScoped, ok := metaRecipient(req)
	if !ok || !metaPhoneRe.MatchString(creds.Settings["whatsapp_phone_number_id"]) || !utf8.ValidString(req.Text) || len(req.Text) == 0 || utf8.RuneCountInString(req.Text) > 4096 {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	body, err := json.Marshal(map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", field: recipient, "type": "text", "text": map[string]string{"body": req.Text}})
	if err != nil {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	if !channelApproved(req, creds) {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationMessageRefused)
	}
	client, host := client.forMetaChannel(req.Channel)
	endpoint := client.BaseURL(host) + "/" + MetaGraphVersion + "/" + creds.Settings["whatsapp_phone_number_id"] + "/messages"
	httpReq, err := client.NewRequest(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationUnavailable)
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
	if response.StatusCode == http.StatusOK && result.Error.Code == 0 && len(result.Messages) == 1 && len(result.Messages[0].ID) > 0 && len(result.Messages[0].ID) <= 255 && !echoesBearer(result.Messages[0].ID, creds.Extra["access_token"]) {
		return msgsend.Sent{ProviderID: result.Messages[0].ID}, nil
	}
	if response.StatusCode >= 400 && response.StatusCode < 500 {
		switch result.Error.Code {
		case 190:
			return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationCredentialsRefused)
		case 131047:
			return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageWindowClosed)
		case 131062:
			if businessScoped {
				return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationBusinessScopedReply)
			}
		}
	}
	return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
}

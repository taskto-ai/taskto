package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
)

const (
	instagramHost          = "graph.instagram.com"
	instagramAddressPrefix = "ig:"
	instagramMaxTextBytes  = 1000

	metaFacebookHost           = "graph.facebook.com"
	secretInstagramAccessToken = "instagram_access_token"
)

func metaInstagramOnly(settings map[string]string) bool {
	return settings["instagram_account_id"] != "" && settings["whatsapp_phone_number_id"] == ""
}

func metaInstagramTokenApplies(settings map[string]string) bool {
	return settings["instagram_account_id"] != "" && settings["whatsapp_phone_number_id"] != ""
}

func metaInstagramToken(creds Credentials) Secret {
	if creds.Settings["whatsapp_phone_number_id"] == "" {
		return creds.Extra["access_token"]
	}
	return creds.Extra[secretInstagramAccessToken]
}

func metaInstagramReplies(creds Credentials) bool {
	return creds.Provider == "meta" &&
		metaInstagramToken(creds) != "" &&
		creds.Settings["graph_version"] == MetaGraphVersion &&
		metaPhoneRe.MatchString(creds.Settings["instagram_account_id"])
}

func instagramRecipient(address string) (string, bool) {
	id, ok := strings.CutPrefix(address, instagramAddressPrefix)
	if !ok || !metaPhoneRe.MatchString(id) {
		return "", false
	}
	return id, true
}

func echoesRecipient(echo json.RawMessage, recipient string) bool {
	if echo == nil {
		return true
	}
	var id string
	return json.Unmarshal(echo, &id) == nil && id == recipient
}

func repeatsRecipientEcho(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	seen := 0
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return false
		}
		if name, ok := key.(string); ok && strings.EqualFold(name, "recipient_id") {
			seen++
		}
		var skipped json.RawMessage
		if decoder.Decode(&skipped) != nil {
			return false
		}
	}
	return seen > 1
}

func instagramRefusal(code, subcode int) (apierr.Code, bool) {
	switch {
	case code == 190:
		return apierr.CodeIntegrationCredentialsRefused, true
	case code == 10 && (subcode == 2534022 || subcode == 2018278):
		return apierr.CodeIntegrationMessageRefused, true
	case code == 100 && subcode == 2534014:
		return apierr.CodeIntegrationMessageRefused, true
	case code == 200 && subcode == 2534041:
		return apierr.CodeIntegrationMessageRefused, true
	}
	return "", false
}

func sendInstagram(ctx context.Context, client *Client, creds Credentials, req msgsend.Request) (msgsend.Sent, error) {
	if creds.Provider != "meta" || creds.Extra["access_token"] == "" || creds.Settings["graph_version"] != MetaGraphVersion {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationUnavailable)
	}
	if !metaInstagramReplies(creds) {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationInstagramReply)
	}
	if !channelApproved(req, creds) {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationMessageRefused)
	}
	client, host := client.forMetaChannel(req.Channel)
	recipient, ok := instagramRecipient(req.To)
	if !ok || !utf8.ValidString(req.Text) || len(req.Text) == 0 || len(req.Text) > instagramMaxTextBytes {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	body, err := json.Marshal(map[string]any{"recipient": map[string]string{"id": recipient}, "message": map[string]string{"text": req.Text}})
	if err != nil {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	endpoint := client.BaseURL(host) + "/" + MetaGraphVersion + "/" + creds.Settings["instagram_account_id"] + "/messages"
	httpReq, err := client.NewRequest(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return msgsend.Sent{}, metaUnsent(apierr.CodeIntegrationUnavailable)
	}
	httpReq.Header.Set("Authorization", "Bearer "+metaInstagramToken(creds).Reveal())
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
		RecipientID json.RawMessage `json:"recipient_id"`
		MessageID   string          `json:"message_id"`
		Error       *struct {
			Code    int `json:"code"`
			Subcode int `json:"error_subcode"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &result) != nil || repeatsRecipientEcho(raw) {
		return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
	}
	if response.StatusCode == http.StatusOK && result.Error == nil && len(result.MessageID) > 0 && len(result.MessageID) <= 255 && !echoesBearer(result.MessageID, metaInstagramToken(creds)) && echoesRecipient(result.RecipientID, recipient) {
		return msgsend.Sent{ProviderID: result.MessageID}, nil
	}
	if response.StatusCode >= 400 && response.StatusCode < 500 && result.Error != nil && result.MessageID == "" {
		if code, ok := instagramRefusal(result.Error.Code, result.Error.Subcode); ok {
			return msgsend.Sent{}, metaRefusal(code)
		}
	}
	return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
}

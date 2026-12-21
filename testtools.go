package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/kataras/iris/v12"
)

// Admin test tools: ping a web client's webhook, check a carrier's
// credentials, and send a real test message through the normal router.
// All are POSTs, so the audit log records who ran them.

// Base URLs for credential checks; tests point these at a local server.
var (
	telnyxAPIBase       = "https://api.telnyx.com/v2"
	twilioAPIBase       = "https://api.twilio.com/2010-04-01"
	onevoiceplusAPIBase = ovpBaseURL
	testToolHTTPClient  = &http.Client{Timeout: 10 * time.Second}
)

// describeNetErr turns a transport error into something an operator can act on.
func describeNetErr(err error) string {
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return "timed out waiting for a response"
	case errors.As(err, &dnsErr):
		return "the host name doesn't resolve (" + dnsErr.Name + ")"
	case errors.As(err, &certErr), strings.Contains(err.Error(), "x509:"), strings.Contains(err.Error(), "tls:"):
		return "TLS failed: " + err.Error()
	case errors.As(err, &opErr) && strings.Contains(err.Error(), "refused"):
		return "connection refused: nothing is listening at that address"
	}
	return err.Error()
}

// --- webhook ping --------------------------------------------------------------

// POST /admin/test/webhook {"client_id": 1, "number": "15550100"}
//
// Resolves the webhook the router would use (the number's own, else the
// client's default) and sends it a GET with no message, so nothing reaches
// the customer's inbox. Any HTTP response means the server is reachable.
func (gateway *Gateway) adminTestWebhook(ctx iris.Context) {
	var req struct {
		ClientID uint   `json:"client_id"`
		Number   string `json:"number"`
	}
	if err := ctx.ReadJSON(&req); err != nil || req.ClientID == 0 {
		adminError(ctx, iris.StatusBadRequest, "client_id is required")
		return
	}
	var client *Client
	gateway.mu.RLock()
	for _, c := range gateway.Clients {
		if c.ID == req.ClientID {
			client = c
		}
	}
	hook, source, timeout := "", "", gateway.Config.WebhookTimeoutSecs
	if client != nil {
		if req.Number != "" {
			d := digitsOnly(req.Number)
			for _, n := range client.Numbers {
				if strings.TrimPrefix(n.Number, "+") == d && n.WebHook != "" {
					hook, source = n.WebHook, "number"
				}
			}
		}
		if hook == "" && client.Settings != nil && client.Settings.DefaultWebhook != "" {
			hook, source = client.Settings.DefaultWebhook, "client"
		}
		if client.Settings != nil && client.Settings.WebhookTimeoutSecs > 0 {
			timeout = client.Settings.WebhookTimeoutSecs
		}
	}
	gateway.mu.RUnlock()
	if client == nil {
		adminError(ctx, iris.StatusNotFound, "client not found")
		return
	}
	if hook == "" {
		adminError(ctx, iris.StatusBadRequest, "no webhook is set for this number or client")
		return
	}
	if timeout <= 0 {
		timeout = 10
	}

	out := iris.Map{"url": hook, "source": source, "method": "GET"}
	u, err := url.Parse(hook)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out["reachable"] = false
		out["error"] = "not a valid http(s) URL"
		ctx.JSON(out)
		return
	}
	httpReq, _ := http.NewRequest(http.MethodGet, hook, nil)
	httpReq.Header.Set("User-Agent", "gomsggw-webhook-check")
	c := &http.Client{
		Timeout: time.Duration(timeout) * time.Second,
		// Report redirects instead of following them: the router's POST
		// wouldn't be re-sent as a POST to the new location either.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	start := time.Now()
	resp, err := c.Do(httpReq)
	out["latency_ms"] = time.Since(start).Milliseconds()
	out["timeout_secs"] = timeout
	if err != nil {
		out["reachable"] = false
		out["error"] = describeNetErr(err)
		ctx.JSON(out)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	out["reachable"] = true
	out["status_code"] = resp.StatusCode
	if loc := resp.Header.Get("Location"); loc != "" {
		out["redirect"] = loc
	}
	if utf8.Valid(body) {
		out["body"] = strings.TrimSpace(string(body))
	}
	ctx.JSON(out)
}

// --- carrier credentials ---------------------------------------------------

// POST /carriers/{id}/test — call a read-only endpoint at the provider with
// the stored credentials. Never sends a message.
func (gateway *Gateway) adminTestCarrier(ctx iris.Context) {
	id, _ := strconv.ParseUint(ctx.Params().Get("id"), 10, 64)
	var c Carrier
	if err := gateway.DB.First(&c, id).Error; err != nil {
		adminError(ctx, iris.StatusNotFound, "carrier not found")
		return
	}
	secret, err := DecryptAES256(c.Password, gateway.EncryptionKey)
	if err != nil {
		ctx.JSON(iris.Map{"ok": false, "detail": "The stored secret can't be decrypted. Was ENCRYPTION_KEY changed? Enter the secret again."})
		return
	}
	start := time.Now()
	ok, detail := checkCarrierCredentials(c, secret)
	ctx.JSON(iris.Map{"ok": ok, "detail": detail, "latency_ms": time.Since(start).Milliseconds()})
}

func checkCarrierCredentials(c Carrier, secret string) (bool, string) {
	do := func(req *http.Request) (int, map[string]interface{}, error) {
		resp, err := testToolHTTPClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		var body map[string]interface{}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
		return resp.StatusCode, body, nil
	}
	unreachable := func(err error) (bool, string) {
		return false, "Couldn't reach the provider: " + describeNetErr(err)
	}

	switch c.Type {
	case "telnyx":
		req, _ := http.NewRequest(http.MethodGet, telnyxAPIBase+"/balance", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		code, _, err := do(req)
		if err != nil {
			return unreachable(err)
		}
		if code == 401 || code == 403 {
			return false, fmt.Sprintf("Telnyx rejected the API key (HTTP %d).", code)
		}
		if code >= 300 {
			return false, fmt.Sprintf("Telnyx answered HTTP %d.", code)
		}
		if c.ProfileID == "" {
			return true, "Telnyx accepted the API key."
		}
		req, _ = http.NewRequest(http.MethodGet, telnyxAPIBase+"/messaging_profiles/"+url.PathEscape(c.ProfileID), nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		code, body, err := do(req)
		if err != nil {
			return unreachable(err)
		}
		if code == 404 {
			return false, "The API key works, but messaging profile " + c.ProfileID + " doesn't exist on this account."
		}
		if code >= 300 {
			return false, fmt.Sprintf("The API key works, but looking up the messaging profile returned HTTP %d.", code)
		}
		name := ""
		if d, ok := body["data"].(map[string]interface{}); ok {
			name, _ = d["name"].(string)
		}
		if name != "" {
			return true, "Telnyx accepted the API key and found messaging profile “" + name + "”."
		}
		return true, "Telnyx accepted the API key and found the messaging profile."

	case "twilio":
		if c.Username == "" {
			return false, "No Account SID is stored."
		}
		req, _ := http.NewRequest(http.MethodGet, twilioAPIBase+"/Accounts/"+url.PathEscape(c.Username)+".json", nil)
		req.SetBasicAuth(c.Username, secret)
		code, body, err := do(req)
		if err != nil {
			return unreachable(err)
		}
		if code == 401 || code == 403 || code == 404 {
			return false, fmt.Sprintf("Twilio rejected the Account SID or Auth token (HTTP %d).", code)
		}
		if code >= 300 {
			return false, fmt.Sprintf("Twilio answered HTTP %d.", code)
		}
		status, _ := body["status"].(string)
		name, _ := body["friendly_name"].(string)
		if status != "" && status != "active" {
			return false, "The credentials work, but the Twilio account is " + status + "."
		}
		if name != "" {
			return true, "Twilio accepted the credentials for “" + name + "”."
		}
		return true, "Twilio accepted the credentials."

	case "onevoiceplus":
		// No read-only endpoint, so send an empty request that can't be a
		// valid message: a 401/403 means the key was refused, a 400-range
		// validation error means it was accepted.
		req, _ := http.NewRequest(http.MethodPost, onevoiceplusAPIBase+"/sms/outbound", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-TELUS-SDF-Developer-Key", secret)
		code, _, err := do(req)
		if err != nil {
			return unreachable(err)
		}
		switch {
		case code == 401 || code == 403:
			return false, fmt.Sprintf("OneVoicePlus rejected the developer key (HTTP %d).", code)
		case code >= 400 && code < 500:
			return true, "OneVoicePlus accepted the developer key (it refused an empty test request, as expected)."
		default:
			return false, fmt.Sprintf("OneVoicePlus answered HTTP %d to an empty test request, so the key couldn't be confirmed.", code)
		}
	}
	return false, "Unsupported carrier type " + c.Type + "."
}

// --- test send -----------------------------------------------------------------

// POST /admin/test/send {"from": "15550100", "to": "+15551234567", "text": "..."}
//
// Queues a real SMS from one of the gateway's numbers, exactly as if its
// client had sent it: the same limits, carrier and records apply. Returns
// the log ID so the caller can follow the outcome.
func (gateway *Gateway) adminTestSend(ctx iris.Context) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
		Text string `json:"text"`
	}
	if err := ctx.ReadJSON(&req); err != nil {
		adminError(ctx, iris.StatusBadRequest, "invalid JSON")
		return
	}
	from, to := digitsOnly(req.From), digitsOnly(req.To)
	if len(to) == 10 {
		to = "1" + to
	}
	req.Text = strings.TrimSpace(req.Text)
	switch {
	case len(from) < 7:
		adminError(ctx, iris.StatusBadRequest, "from must be one of the gateway's numbers")
		return
	case len(to) < 7 || len(to) > 15:
		adminError(ctx, iris.StatusBadRequest, "to must be a full phone number")
		return
	case req.Text == "":
		adminError(ctx, iris.StatusBadRequest, "text is required")
		return
	case utf8.RuneCountInString(req.Text) > 640:
		adminError(ctx, iris.StatusBadRequest, "text is limited to 640 characters for a test")
		return
	}
	num, client := gateway.findNumberOwner(from)
	if num == nil || strings.TrimPrefix(num.Number, "+") != from {
		adminError(ctx, iris.StatusBadRequest, "from isn't assigned to any client")
		return
	}
	if gateway.Router == nil {
		adminError(ctx, iris.StatusServiceUnavailable, "router isn't running")
		return
	}
	logID := uuid.New().String()
	item := MsgQueueItem{
		LogID:             logID,
		From:              num.Number,
		To:                "+" + to,
		Type:              MsgQueueItemType.SMS,
		message:           req.Text,
		ReceivedTimestamp: time.Now(),
		SourceIP:          ctx.RemoteAddr(),
	}
	select {
	case gateway.Router.ClientMsgChan <- item:
	case <-time.After(5 * time.Second):
		adminError(ctx, iris.StatusServiceUnavailable, "the router queue is full; try again")
		return
	}
	gateway.Ops.AddEvent(OpsEvent{Level: OpsLevelInfo, Category: OpsCategoryAdmin, LogID: logID, ClientID: client.ID,
		Client: client.Username, Number: num.Number, Message: fmt.Sprintf("test SMS queued from %s to +%s", num.Number, to)})
	ctx.StatusCode(iris.StatusAccepted)
	ctx.JSON(iris.Map{"log_id": logID, "from": num.Number, "to": "+" + to, "client_id": client.ID})
}

package main

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/kataras/iris/v12"
)

// Number diagnostics: "why didn't this arrive?"
//
// GET /admin/numbers/{number}/check walks the same decisions the router makes
// for a message to or from one number, and reports each as a check with a
// level, so an operator can see which one is stopping delivery without
// reading logs. The logic mirrors router.processMessage; keep them in step.

const (
	checkOK       = "ok"
	checkInfo     = "info"
	checkWarn     = "warn"
	checkCritical = "critical"
)

type numberCheck struct {
	Key       string `json:"key"`
	Direction string `json:"direction"` // "inbound", "outbound" or "both"
	Level     string `json:"level"`
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
}

type numberLimitUse struct {
	Type   string `json:"type"`
	Period string `json:"period"`
	Scope  string `json:"scope"` // "number" or "client"
	Used   int64  `json:"used"`
	Limit  int64  `json:"limit"`
	Resets string `json:"resets,omitempty"`
}

type failoverState struct {
	ClientID uint   `json:"client_id"`
	Name     string `json:"name"`
	Priority int    `json:"priority"`
	Online   bool   `json:"online"`
}

func digitsOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// findNumberOwner finds the number the router would match for a full
// number: an exact match first, then the same containment match the router
// uses (stored numbers may omit the country code).
func (gateway *Gateway) findNumberOwner(digits string) (*ClientNumber, *Client) {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()
	var partialNum *ClientNumber
	var partialClient *Client
	for _, c := range gateway.Clients {
		for i := range c.Numbers {
			n := c.Numbers[i]
			stored := strings.TrimPrefix(n.Number, "+")
			if stored == digits {
				return &n, c
			}
			if partialNum == nil && stored != "" && strings.Contains(digits, stored) {
				partialNum, partialClient = &n, c
			}
		}
	}
	return partialNum, partialClient
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (gateway *Gateway) adminNumberCheck(ctx iris.Context) {
	raw, _ := url.PathUnescape(ctx.Params().Get("number"))
	digits := digitsOnly(raw)
	if len(digits) < 7 || len(digits) > 15 {
		adminError(ctx, iris.StatusBadRequest, "enter a full phone number")
		return
	}
	now := time.Now()
	var checks []numberCheck
	add := func(key, dir, level, title, detail string) {
		checks = append(checks, numberCheck{key, dir, level, title, detail})
	}

	num, client := gateway.findNumberOwner(digits)

	// Recent traffic for this number, whatever its state.
	var recent []MsgRecordDBItem
	gateway.DB.Model(&MsgRecordDBItem{}).
		Where(`("from" IN ? OR "to" IN ?)`, numberVariants(digits), numberVariants(digits)).
		Order("id DESC").Limit(10).Find(&recent)

	var events []OpsEvent
	for _, e := range gateway.Ops.Events(OpsEventFilter{Limit: 1000}) {
		if e.Number != "" && digitsOnly(e.Number) == digits {
			events = append(events, e)
			if len(events) == 10 {
				break
			}
		}
	}
	if events == nil {
		events = []OpsEvent{}
	}

	resp := iris.Map{
		"number":   digits,
		"assigned": num != nil,
		"messages": annotateMessages(recent, gateway.clientRefs()),
		"events":   events,
	}

	if num == nil {
		add("assigned", "both", checkCritical, "Not assigned to any client",
			"Messages sent to this number are dropped when they arrive, and nothing can be sent from it. Add it to a client's Numbers to fix this.")
		resp["checks"] = checks
		resp["summary"] = iris.Map{"inbound": checkCritical, "outbound": checkCritical}
		ctx.JSON(resp)
		return
	}

	gateway.mu.RLock()
	clientName := client.Name
	if clientName == "" {
		clientName = client.Username
	}
	clientType := client.Type
	clientUsername := client.Username
	clientAddress := client.Address
	settings := client.Settings
	failovers := append([]ClientFailover(nil), client.Failovers...)
	defaultWebhook := ""
	if settings != nil {
		defaultWebhook = settings.DefaultWebhook
	}
	gateway.mu.RUnlock()

	resp["client"] = iris.Map{"id": client.ID, "name": client.Name, "username": clientUsername, "type": clientType}
	resp["number_id"] = num.ID
	resp["stored_number"] = num.Number
	resp["carrier"] = num.Carrier
	resp["tag"] = num.Tag
	resp["group"] = num.Group

	add("assigned", "both", checkOK, "Assigned to "+clientName,
		map[bool]string{true: "Web/API client", false: "PBX client (SMPP/MM4)"}[clientType == "web"])

	// ── Inbound: what happens to a message arriving for this number ────────
	ns := num.Settings
	autoReply, _ := gateway.ResolveAutoReply(ns)
	emailOn, emailAddrs, emailMode := gateway.ResolveEmailDelivery(ns)
	inboundHeld := false

	switch {
	case autoReply && !num.IgnoreStopCmdSending:
		inboundHeld = true
		add("auto_reply", "inbound", checkWarn, "Auto-reply is on, so inbound messages aren't delivered",
			"The sender gets the auto-reply instead and "+clientName+" never sees the message. Turn auto-reply off in the number's settings to deliver them again.")
	case autoReply && num.IgnoreStopCmdSending:
		add("auto_reply", "inbound", checkInfo, "Auto-reply is on but not sending",
			"The STOP-text setting on this number also mutes auto-replies, so messages are delivered normally.")
	}

	if emailOn {
		recips := strings.Join(emailAddrs, ", ")
		if emailMode == EmailDeliveryModeEmailOnly {
			inboundHeld = true
			add("email", "inbound", checkWarn, "Email only: inbound messages go to email, not to "+clientName, "Sent to "+recips+".")
		} else {
			add("email", "inbound", checkInfo, "Inbound messages are also emailed", "Sent to "+recips+".")
		}
	}

	var failoverStates []failoverState
	if clientType == "web" {
		hook, source := num.WebHook, "this number"
		if hook == "" {
			hook, source = defaultWebhook, "the client's default"
		}
		if hook == "" {
			add("endpoint", "inbound", checkCritical, "No webhook to deliver to",
				"Neither this number nor "+clientName+" has a webhook URL, so inbound messages fail. Set one on the number or in the client's settings.")
		} else {
			add("endpoint", "inbound", checkOK, "Delivers to a webhook", hook+" (from "+source+")")
		}
	} else {
		online := gateway.smppOnline(clientUsername)
		for _, f := range failovers {
			fs := failoverState{ClientID: f.FallbackClientID, Priority: f.Priority}
			gateway.mu.RLock()
			for _, c := range gateway.Clients {
				if c.ID == f.FallbackClientID {
					fs.Name = c.Name
					if fs.Name == "" {
						fs.Name = c.Username
					}
					fs.Online = gateway.SMPPServer != nil && gateway.SMPPServer.isSessionActive(c.Username)
				}
			}
			gateway.mu.RUnlock()
			failoverStates = append(failoverStates, fs)
		}
		var fallback *failoverState
		for i := range failoverStates {
			if failoverStates[i].Online {
				fallback = &failoverStates[i]
				break
			}
		}
		switch {
		case online:
			add("endpoint", "inbound", checkOK, clientName+" is connected (SMPP)", "Text messages go straight to the PBX.")
		case fallback != nil:
			add("endpoint", "inbound", checkWarn, clientName+" is offline; texts go to failover "+fallback.Name,
				"The PBX has no SMPP session, so text messages are delivered to the failover client instead.")
		case len(failoverStates) > 0:
			add("endpoint", "inbound", checkCritical, clientName+" and its failovers are offline",
				"No SMPP session is connected, so text messages are retried and then fail. Check the PBX's SMPP connection.")
		default:
			add("endpoint", "inbound", checkCritical, clientName+" is offline",
				"The PBX has no SMPP session and no failover is set, so text messages are retried and then fail. Check the PBX's SMPP connection.")
		}
		if strings.TrimSpace(clientAddress) == "" {
			add("mm4", "inbound", checkCritical, "No MM4 address for picture messages",
				clientName+" has no address set, so inbound picture messages (MMS) fail. Set the PBX address on the client.")
		} else {
			add("mm4", "inbound", checkInfo, "Picture messages go to "+clientAddress+" (MM4)",
				"The gateway connects out to the PBX for each MMS. Failover doesn't apply to MMS.")
		}
	}
	if failoverStates == nil {
		failoverStates = []failoverState{}
	}
	resp["failovers"] = failoverStates

	// ── Outbound: what happens to a message sent from this number ───────────
	gateway.mu.RLock()
	_, carrierLoaded := gateway.Carriers[num.Carrier]
	carrierKnown := false
	for _, c := range gateway.CarrierUUIDs {
		if c.Name == num.Carrier {
			carrierKnown = true
		}
	}
	gateway.mu.RUnlock()
	var health CarrierHealth
	for _, h := range gateway.Ops.CarrierSnapshot() {
		if h.Name == num.Carrier {
			health = h
		}
	}
	switch {
	case num.Carrier == "":
		add("carrier", "outbound", checkCritical, "No carrier set",
			"Messages from this number to outside phones fail. Pick a carrier on the number.")
	case !carrierKnown:
		add("carrier", "outbound", checkCritical, "Carrier "+num.Carrier+" doesn't exist",
			"It may have been deleted or renamed. Pick another carrier on the number.")
	case !carrierLoaded:
		add("carrier", "outbound", checkCritical, "Carrier "+num.Carrier+" isn't loaded",
			"The gateway couldn't start it. Reload carriers, then check its credentials.")
	default:
		switch carrierHealthStatus(health, true) {
		case "degraded":
			add("carrier", "outbound", checkCritical, "Carrier "+num.Carrier+": last send failed", health.LastError)
		case "idle":
			add("carrier", "outbound", checkOK, "Sends through "+num.Carrier, "No sends through it since the gateway started.")
		default:
			add("carrier", "outbound", checkOK, "Sends through "+num.Carrier, "")
		}
	}

	// Limits apply to messages this number sends (and receives, when the
	// client counts both directions).
	var limits []numberLimitUse
	limitIssue := false
	for _, t := range []string{"sms", "mms"} {
		for _, period := range []string{"burst", "daily", "monthly"} {
			limit, numberLevel, _ := getEffectiveLimit(settings, ns, t, period)
			if limit <= 0 {
				continue
			}
			scope, countNumber := "client", ""
			if numberLevel {
				scope, countNumber = "number", digits
			}
			start := GetPeriodStart(client, period)
			used, err := gateway.GetUsageCountByType(client.ID, countNumber, t, start)
			if err != nil {
				continue
			}
			u := numberLimitUse{Type: t, Period: period, Scope: scope, Used: used, Limit: limit}
			if period != "burst" {
				u.Resets = periodReset(start, period).Format(time.RFC3339)
			}
			limits = append(limits, u)
			label := fmt.Sprintf("%s %s limit (%s): %d of %d", strings.ToUpper(t), period, scope, used, limit)
			if used >= limit {
				limitIssue = true
				add("limit_"+t+"_"+period, "outbound", checkCritical, "Hit the "+label, "Further "+strings.ToUpper(t)+" messages are rejected until the limit resets.")
			} else if float64(used) >= 0.8*float64(limit) {
				limitIssue = true
				add("limit_"+t+"_"+period, "outbound", checkWarn, "Close to the "+label, "")
			}
		}
	}
	if limits == nil {
		limits = []numberLimitUse{}
	}
	resp["limits"] = limits
	if !limitIssue && len(limits) > 0 {
		add("limits", "outbound", checkOK, "Within its limits", "")
	}

	// STOP: recipients who replied STOP are blocked by the carrier.
	type stopRow struct {
		To   string
		Last time.Time
	}
	var stops []stopRow
	gateway.DB.Model(&MsgRecordDBItem{}).
		Select(`"to" AS "to", MAX(received_timestamp) AS last`).
		Where(`"from" IN ? AND status_reason LIKE ? AND received_timestamp >= ?`,
			numberVariants(digits), "%opted out (STOP)%", now.AddDate(0, 0, -90)).
		Group(`"to"`).Order("last DESC").Limit(20).Scan(&stops)
	optedOut := make([]iris.Map, 0, len(stops))
	for _, s := range stops {
		optedOut = append(optedOut, iris.Map{"number": s.To, "last_blocked_at": s.Last})
	}
	resp["opted_out"] = optedOut
	if len(stops) > 0 {
		add("stop", "outbound", checkWarn, plural(int64(len(stops)), "recipient has", "recipients have")+" opted out",
			"They replied STOP, so the carrier blocks messages from this number to them until they text START.")
	}
	if num.IgnoreStopCmdSending {
		add("stop_text", "outbound", checkInfo, "The PBX's “Reply STOP to end messages.” text is dropped", "Auto-replies are muted on this number too.")
	}

	// Recent failures, so a check that passes now doesn't hide a past problem.
	var failed int64
	gateway.DB.Model(&MsgRecordDBItem{}).
		Where(`("from" IN ? OR "to" IN ?) AND status IN ? AND received_timestamp >= ?`,
			numberVariants(digits), numberVariants(digits), []string{MsgStatusFailed, MsgStatusRejected}, now.Add(-24*time.Hour)).
		Count(&failed)
	resp["failed_24h"] = failed

	// Summaries per direction: the worst level among checks that apply.
	rank := map[string]int{checkOK: 0, checkInfo: 0, checkWarn: 1, checkCritical: 2}
	summary := map[string]string{"inbound": checkOK, "outbound": checkOK}
	for _, c := range checks {
		for _, dir := range []string{"inbound", "outbound"} {
			if (c.Direction == dir || c.Direction == "both") && rank[c.Level] > rank[summary[dir]] {
				summary[dir] = c.Level
			}
		}
	}
	if inboundHeld && summary["inbound"] == checkOK {
		summary["inbound"] = checkWarn
	}
	resp["summary"] = summary

	// Critical first, then warnings, keeping the router's order within a level.
	order := map[string]int{checkCritical: 0, checkWarn: 1, checkOK: 2, checkInfo: 3}
	sort.SliceStable(checks, func(i, j int) bool { return order[checks[i].Level] < order[checks[j].Level] })
	resp["checks"] = checks
	ctx.JSON(resp)
}

// periodReset is when a daily or monthly period that started at start ends.
func periodReset(start time.Time, period string) time.Time {
	if period == "monthly" {
		return start.AddDate(0, 1, 0)
	}
	return start.AddDate(0, 0, 1)
}

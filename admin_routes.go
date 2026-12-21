package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kataras/iris/v12"
	"github.com/sirupsen/logrus"
)

// SetupAdminRoutes registers the admin-portal endpoints (master-key auth).
// See docs/api_reference.md, "Admin portal".
func SetupAdminRoutes(app *iris.Application, gateway *Gateway) {
	admin := app.Party("/admin", gateway.basicAuthMiddleware)
	{
		admin.Get("/overview", gateway.adminOverview)
		admin.Get("/health", gateway.adminHealth)
		admin.Get("/messages", gateway.adminListMessages)
		admin.Get("/audit", gateway.adminAuditLog)
		admin.Get("/messages/{log_id}", gateway.adminMessageDetail)
		admin.Get("/numbers", gateway.adminNumberLookup)
		admin.Get("/numbers/{number}/check", gateway.adminNumberCheck)
		admin.Get("/events", gateway.adminEvents)
		admin.Get("/events/stream", gateway.adminEventStream)
		admin.Get("/sessions", gateway.adminSessions)
		admin.Get("/clients", gateway.adminClientSummaries)
		admin.Post("/test/webhook", gateway.adminTestWebhook)
		admin.Post("/test/send", gateway.adminTestSend)
	}

	clients := app.Party("/clients", gateway.basicAuthMiddleware)
	{
		clients.Get("/{id}", gateway.adminGetClient)
		clients.Get("/{id}/usage", gateway.adminClientUsage)
		clients.Post("/{id}/numbers/{number_id}/move", gateway.adminMoveNumber)
	}
	carriers := app.Party("/carriers", gateway.basicAuthMiddleware)
	{
		carriers.Post("/{id}/reassign", gateway.adminReassignCarrier)
		carriers.Post("/{id}/test", gateway.adminTestCarrier)
	}
}

// --- helpers ---------------------------------------------------------------

func adminError(ctx iris.Context, status int, msg string) {
	ctx.StatusCode(status)
	ctx.JSON(iris.Map{"error": msg})
}

// parseAdminTime accepts RFC3339 or YYYY-MM-DD. endOfDay pushes a bare date
// to the end of that day (for "until").
func parseAdminTime(v string, endOfDay bool) (time.Time, bool) {
	if v == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		if endOfDay {
			t = t.Add(24 * time.Hour)
		}
		return t, true
	}
	return time.Time{}, false
}

func clampInt(v, def, min, max int) int {
	if v == 0 {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// clientRefs maps client ID → client for annotating rows with names.
func (gateway *Gateway) clientRefs() map[uint]*Client {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()
	out := make(map[uint]*Client, len(gateway.Clients))
	for _, c := range gateway.Clients {
		out[c.ID] = c
	}
	return out
}

func (gateway *Gateway) smppOnline(username string) bool {
	return gateway.SMPPServer != nil && gateway.SMPPServer.isSessionActive(username)
}

func (gateway *Gateway) smppSessionCount() int {
	if gateway.SMPPServer == nil {
		return 0
	}
	gateway.SMPPServer.mu.RLock()
	defer gateway.SMPPServer.mu.RUnlock()
	return len(gateway.SMPPServer.conns)
}

func (gateway *Gateway) mm4ClientCount() int {
	if gateway.MM4Server == nil {
		return 0
	}
	gateway.MM4Server.mu.RLock()
	defer gateway.MM4Server.mu.RUnlock()
	return len(gateway.MM4Server.clientStates)
}

// --- overview --------------------------------------------------------------

type overviewWindow struct {
	Duration      time.Duration
	BucketSeconds int
}

var overviewWindows = map[string]overviewWindow{
	"1h":  {time.Hour, 60},
	"6h":  {6 * time.Hour, 300},
	"24h": {24 * time.Hour, 1800},
	"7d":  {7 * 24 * time.Hour, 4 * 3600},
	"30d": {30 * 24 * time.Hour, 24 * 3600},
}

// OverviewTotals counts msg_records rows. A client-to-client message has two
// rows (the sender's outbound and the recipient's inbound).
type OverviewTotals struct {
	Total       int64   `json:"total"`
	Outbound    int64   `json:"outbound"`
	Inbound     int64   `json:"inbound"`
	SMS         int64   `json:"sms"`
	MMS         int64   `json:"mms"`
	Sent        int64   `json:"sent"`
	Delivered   int64   `json:"delivered"`
	Failed      int64   `json:"failed"`
	Rejected    int64   `json:"rejected"`
	FailureRate float64 `json:"failure_rate"` // (failed + rejected) / total
}

type overviewGroupRow struct {
	Direction string
	Type      string
	Status    string
	Count     int64
}

func (gateway *Gateway) overviewTotals(from, to time.Time) (OverviewTotals, error) {
	var rows []overviewGroupRow
	err := gateway.DB.Model(&MsgRecordDBItem{}).
		Select("direction, type, status, COUNT(*) AS count").
		Where("received_timestamp >= ? AND received_timestamp < ?", from, to).
		Group("direction, type, status").
		Scan(&rows).Error
	if err != nil {
		return OverviewTotals{}, err
	}
	var t OverviewTotals
	for _, r := range rows {
		t.Total += r.Count
		switch r.Direction {
		case "outbound":
			t.Outbound += r.Count
		case "inbound":
			t.Inbound += r.Count
		}
		switch r.Type {
		case "sms":
			t.SMS += r.Count
		case "mms":
			t.MMS += r.Count
		}
		switch r.Status {
		case MsgStatusDelivered:
			t.Delivered += r.Count
		case MsgStatusFailed:
			t.Failed += r.Count
		case MsgStatusRejected:
			t.Rejected += r.Count
		default:
			t.Sent += r.Count
		}
	}
	if t.Total > 0 {
		t.FailureRate = float64(t.Failed+t.Rejected) / float64(t.Total)
	}
	return t, nil
}

type overviewBucket struct {
	Time     time.Time `json:"t"`
	Outbound int64     `json:"outbound"`
	Inbound  int64     `json:"inbound"`
	Failed   int64     `json:"failed"` // failed + rejected
}

type countRow struct {
	Key   string `json:"reason"`
	Count int64  `json:"count"`
}

// GET /admin/overview?window=1h|6h|24h|7d|30d
func (gateway *Gateway) adminOverview(ctx iris.Context) {
	windowKey := ctx.URLParamDefault("window", "24h")
	w, ok := overviewWindows[windowKey]
	if !ok {
		adminError(ctx, iris.StatusBadRequest, "window must be one of 1h, 6h, 24h, 7d, 30d")
		return
	}
	now := time.Now()
	since := now.Add(-w.Duration)

	current, err := gateway.overviewTotals(since, now)
	if err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}
	previous, err := gateway.overviewTotals(since.Add(-w.Duration), since)
	if err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}

	// Time series, bucketed on epoch seconds (portable across Postgres versions).
	var seriesRows []struct {
		Bucket    int64
		Direction string
		Status    string
		Count     int64
	}
	bucketExpr := fmt.Sprintf("(FLOOR(EXTRACT(EPOCH FROM received_timestamp) / %d) * %d)::bigint", w.BucketSeconds, w.BucketSeconds)
	err = gateway.DB.Model(&MsgRecordDBItem{}).
		Select(bucketExpr+" AS bucket, direction, status, COUNT(*) AS count").
		Where("received_timestamp >= ?", since).
		Group("bucket, direction, status").
		Scan(&seriesRows).Error
	if err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}
	// Pre-fill every bucket so charts get a continuous axis.
	buckets := map[int64]*overviewBucket{}
	step := int64(w.BucketSeconds)
	first := (since.Unix() / step) * step
	for b := first; b <= now.Unix(); b += step {
		buckets[b] = &overviewBucket{Time: time.Unix(b, 0).UTC()}
	}
	for _, r := range seriesRows {
		b, ok := buckets[r.Bucket]
		if !ok {
			continue
		}
		if r.Status == MsgStatusFailed || r.Status == MsgStatusRejected {
			b.Failed += r.Count
		}
		if r.Direction == "outbound" {
			b.Outbound += r.Count
		} else if r.Direction == "inbound" {
			b.Inbound += r.Count
		}
	}
	series := make([]overviewBucket, 0, len(buckets))
	for _, b := range buckets {
		series = append(series, *b)
	}
	sort.Slice(series, func(i, j int) bool { return series[i].Time.Before(series[j].Time) })

	failedStatuses := []string{MsgStatusFailed, MsgStatusRejected}

	// Clients with the most failures.
	var failingClientRows []struct {
		ClientID uint
		Count    int64
	}
	gateway.DB.Model(&MsgRecordDBItem{}).
		Select("client_id, COUNT(*) AS count").
		Where("received_timestamp >= ? AND status IN ?", since, failedStatuses).
		Group("client_id").Order("count DESC").Limit(5).
		Scan(&failingClientRows)
	refs := gateway.clientRefs()
	topFailingClients := make([]iris.Map, 0, len(failingClientRows))
	for _, r := range failingClientRows {
		entry := iris.Map{"client_id": r.ClientID, "failures": r.Count}
		if c := refs[r.ClientID]; c != nil {
			entry["username"], entry["name"] = c.Username, c.Name
		}
		topFailingClients = append(topFailingClients, entry)
	}

	// Most common failure reasons.
	var reasonRows []countRow
	gateway.DB.Model(&MsgRecordDBItem{}).
		Select("status_reason AS key, COUNT(*) AS count").
		Where("received_timestamp >= ? AND status IN ?", since, failedStatuses).
		Group("status_reason").Order("count DESC").Limit(10).
		Scan(&reasonRows)

	// Per-carrier volume and failures.
	var carrierRows []struct {
		Carrier string
		Status  string
		Count   int64
	}
	gateway.DB.Model(&MsgRecordDBItem{}).
		Select("carrier, status, COUNT(*) AS count").
		Where("received_timestamp >= ? AND carrier <> ''", since).
		Group("carrier, status").
		Scan(&carrierRows)
	byCarrier := map[string]iris.Map{}
	for _, r := range carrierRows {
		m, ok := byCarrier[r.Carrier]
		if !ok {
			m = iris.Map{"carrier": r.Carrier, "total": int64(0), "failed": int64(0), "delivered": int64(0)}
			byCarrier[r.Carrier] = m
		}
		m["total"] = m["total"].(int64) + r.Count
		switch r.Status {
		case MsgStatusFailed, MsgStatusRejected:
			m["failed"] = m["failed"].(int64) + r.Count
		case MsgStatusDelivered:
			m["delivered"] = m["delivered"].(int64) + r.Count
		}
	}
	carriers := make([]iris.Map, 0, len(byCarrier))
	for _, m := range byCarrier {
		carriers = append(carriers, m)
	}
	sort.Slice(carriers, func(i, j int) bool { return carriers[i]["carrier"].(string) < carriers[j]["carrier"].(string) })

	ctx.JSON(iris.Map{
		"window":              windowKey,
		"since":               since.UTC(),
		"until":               now.UTC(),
		"bucket_seconds":      w.BucketSeconds,
		"totals":              current,
		"previous":            previous,
		"series":              series,
		"top_failing_clients": topFailingClients,
		"top_failure_reasons": reasonRows,
		"carriers":            carriers,
		"live": iris.Map{
			"smpp_sessions":    gateway.smppSessionCount(),
			"mm4_clients":      gateway.mm4ClientCount(),
			"retrying":         gateway.Ops.Retrying(),
			"errors_last_hour": countRecentEvents(gateway.Ops, OpsLevelError, time.Hour),
		},
	})
}

func countRecentEvents(o *OpsState, level string, within time.Duration) int {
	cutoff := time.Now().Add(-within)
	n := 0
	for _, e := range o.Events(OpsEventFilter{Level: level, Limit: opsEventCapacity}) {
		if e.Time.Before(cutoff) {
			break
		}
		n++
	}
	return n
}

// --- health ----------------------------------------------------------------

// GET /admin/health
func (gateway *Gateway) adminHealth(ctx iris.Context) {
	overall := "ok"
	degrade := func(s string) {
		if overall == "ok" || s == "down" {
			overall = s
		}
	}

	// Database
	db := iris.Map{"status": "ok"}
	if sqlDB, err := gateway.DB.DB(); err != nil {
		db["status"], db["error"] = "down", err.Error()
	} else {
		pingCtx, cancel := context.WithTimeout(ctx.Request().Context(), 2*time.Second)
		start := time.Now()
		err := sqlDB.PingContext(pingCtx)
		cancel()
		db["latency_ms"] = time.Since(start).Milliseconds()
		if err != nil {
			db["status"], db["error"] = "down", err.Error()
		}
		stats := sqlDB.Stats()
		db["open_connections"], db["in_use"] = stats.OpenConnections, stats.InUse
	}
	if db["status"] != "ok" {
		degrade("down")
	}

	// Carriers: configured carriers merged with live send/receive health.
	healthByName := map[string]CarrierHealth{}
	for _, h := range gateway.Ops.CarrierSnapshot() {
		healthByName[h.Name] = h
	}
	gateway.mu.RLock()
	carriers := make([]iris.Map, 0, len(gateway.CarrierUUIDs))
	for _, c := range gateway.CarrierUUIDs {
		h := healthByName[c.Name]
		_, loaded := gateway.Carriers[c.Name]
		status := carrierHealthStatus(h, loaded)
		if status == "degraded" || status == "down" {
			degrade("degraded")
		}
		carriers = append(carriers, iris.Map{
			"name":   c.Name,
			"type":   c.Type,
			"status": status,
			"health": h,
		})
	}
	gateway.mu.RUnlock()
	sort.Slice(carriers, func(i, j int) bool { return carriers[i]["name"].(string) < carriers[j]["name"].(string) })

	smtp := iris.Map{"enabled": gateway.EmailDeliveryEnabled, "configured": gateway.SMTPConfigured(), "status": "ok"}
	if gateway.EmailDeliveryEnabled && !gateway.SMTPConfigured() {
		smtp["status"] = "misconfigured"
		degrade("degraded")
	}

	lokiEnabled := gateway.LogManager != nil && gateway.LogManager.LokiEnabled

	ctx.JSON(iris.Map{
		"status":         overall,
		"server_id":      gateway.ServerID,
		"started_at":     gateway.Ops.startedAt(),
		"uptime_seconds": int64(time.Since(gateway.Ops.startedAt()).Seconds()),
		"database":       db,
		"carriers":       carriers,
		"smtp":           smtp,
		"loki":           iris.Map{"enabled": lokiEnabled},
		"smpp":           iris.Map{"sessions": gateway.smppSessionCount()},
		"mm4":            iris.Map{"clients": gateway.mm4ClientCount()},
		"retrying":       gateway.Ops.Retrying(),
	})
}

// carrierHealthStatus: "ok", "degraded" (latest send failed), "idle" (no
// sends since start), or "down" (handler not loaded).
func carrierHealthStatus(h CarrierHealth, loaded bool) string {
	switch {
	case !loaded:
		return "down"
	case h.LastFailureAt != nil && (h.LastSuccessAt == nil || h.LastFailureAt.After(*h.LastSuccessAt)):
		return "degraded"
	case h.LastSuccessAt == nil:
		return "idle"
	}
	return "ok"
}

func (o *OpsState) startedAt() time.Time {
	if o == nil {
		return time.Time{}
	}
	return o.StartedAt
}

// --- messages --------------------------------------------------------------

type adminMessageRow struct {
	MsgRecordDBItem
	ClientUsername string `json:"client_username,omitempty"`
	ClientName     string `json:"client_name,omitempty"`
}

func annotateMessages(records []MsgRecordDBItem, refs map[uint]*Client) []adminMessageRow {
	out := make([]adminMessageRow, len(records))
	for i, r := range records {
		out[i].MsgRecordDBItem = r
		if c := refs[r.ClientID]; c != nil {
			out[i].ClientUsername, out[i].ClientName = c.Username, c.Name
		}
	}
	return out
}

// GET /admin/messages — newest first, cursor-paginated with before_id.
// Filters: client_id, number (from or to), from, to, carrier, direction,
// type, status (comma-separated), log_id, since, until.
func (gateway *Gateway) adminListMessages(ctx iris.Context) {
	limit := clampInt(ctx.URLParamIntDefault("limit", 50), 50, 1, 200)
	q := gateway.DB.Model(&MsgRecordDBItem{})

	if v := ctx.URLParam("client_id"); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			adminError(ctx, iris.StatusBadRequest, "client_id must be a number")
			return
		}
		q = q.Where("client_id = ?", id)
	}
	if v := ctx.URLParam("number"); v != "" {
		q = q.Where(`("from" IN ? OR "to" IN ?)`, numberVariants(v), numberVariants(v))
	}
	if v := ctx.URLParam("from"); v != "" {
		q = q.Where(`"from" IN ?`, numberVariants(v))
	}
	if v := ctx.URLParam("to"); v != "" {
		q = q.Where(`"to" IN ?`, numberVariants(v))
	}
	for _, f := range []string{"carrier", "direction", "type", "log_id"} {
		if v := ctx.URLParam(f); v != "" {
			q = q.Where(f+" = ?", v)
		}
	}
	if v := ctx.URLParam("status"); v != "" {
		q = q.Where("status IN ?", strings.Split(v, ","))
	}
	if v, ok := ctx.URLParams()["reason"]; ok {
		q = q.Where("status_reason = ?", v)
	}
	if t, ok := parseAdminTime(ctx.URLParam("since"), false); ok {
		q = q.Where("received_timestamp >= ?", t)
	}
	if t, ok := parseAdminTime(ctx.URLParam("until"), true); ok {
		q = q.Where("received_timestamp < ?", t)
	}
	if v := ctx.URLParam("before_id"); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			adminError(ctx, iris.StatusBadRequest, "before_id must be a number")
			return
		}
		q = q.Where("id < ?", id)
	}

	var records []MsgRecordDBItem
	if err := q.Order("id DESC").Limit(limit + 1).Find(&records).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}
	var next interface{}
	if len(records) > limit {
		records = records[:limit]
		next = records[len(records)-1].ID
	}
	ctx.JSON(iris.Map{
		"messages":       annotateMessages(records, gateway.clientRefs()),
		"next_before_id": next,
	})
}

// GET /admin/messages/{log_id} — every record and recent event for one message.
func (gateway *Gateway) adminMessageDetail(ctx iris.Context) {
	logID := ctx.Params().Get("log_id")
	var records []MsgRecordDBItem
	if err := gateway.DB.Where("log_id = ?", logID).Order("id ASC").Find(&records).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}
	events := gateway.Ops.Events(OpsEventFilter{LogID: logID, Limit: 100})
	if len(records) == 0 && len(events) == 0 {
		adminError(ctx, iris.StatusNotFound, "no records or recent events for this log_id")
		return
	}
	// Oldest first reads as a timeline.
	sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })

	resp := iris.Map{
		"log_id":   logID,
		"records":  annotateMessages(records, gateway.clientRefs()),
		"events":   events,
		"log_link": logSearchURL(logID),
	}
	ctx.JSON(resp)
}

// logSearchURL builds a link to the log search UI (e.g. Grafana Explore)
// from LOG_SEARCH_URL_TEMPLATE, replacing {log_id}. Empty when unset.
func logSearchURL(logID string) string {
	tpl := os.Getenv("LOG_SEARCH_URL_TEMPLATE")
	if tpl == "" {
		return ""
	}
	return strings.ReplaceAll(tpl, "{log_id}", logID)
}

// --- number lookup ---------------------------------------------------------

// GET /admin/numbers?q= — find numbers across all clients by digits, tag or group.
func (gateway *Gateway) adminNumberLookup(ctx iris.Context) {
	q := strings.TrimSpace(ctx.URLParam("q"))
	if len(q) < 3 {
		adminError(ctx, iris.StatusBadRequest, "q must be at least 3 characters")
		return
	}
	limit := clampInt(ctx.URLParamIntDefault("limit", 50), 50, 1, 200)
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, q)
	lower := strings.ToLower(q)

	type hit struct {
		num    ClientNumber
		client *Client
	}
	var hits []hit
	gateway.mu.RLock()
	for _, c := range gateway.Clients {
		for _, n := range c.Numbers {
			match := (len(digits) >= 3 && strings.Contains(n.Number, digits)) ||
				strings.Contains(strings.ToLower(n.Tag), lower) ||
				strings.Contains(strings.ToLower(n.Group), lower)
			if match {
				hits = append(hits, hit{n, c})
			}
		}
	}
	gateway.mu.RUnlock()
	sort.Slice(hits, func(i, j int) bool { return hits[i].num.Number < hits[j].num.Number })
	if len(hits) > limit {
		hits = hits[:limit]
	}

	out := make([]iris.Map, 0, len(hits))
	for _, h := range hits {
		ns := h.num.Settings
		autoReply, _ := gateway.ResolveAutoReply(ns)
		emailOn, _, emailMode := gateway.ResolveEmailDelivery(ns)
		entry := iris.Map{
			"id":                      h.num.ID,
			"number":                  h.num.Number,
			"carrier":                 h.num.Carrier,
			"tag":                     h.num.Tag,
			"group":                   h.num.Group,
			"webhook":                 h.num.WebHook,
			"ignore_stop_cmd_sending": h.num.IgnoreStopCmdSending,
			"auto_reply_active":       autoReply,
			"email_delivery_active":   emailOn,
			"email_delivery_mode":     emailMode,
			"client": iris.Map{
				"id":       h.client.ID,
				"username": h.client.Username,
				"name":     h.client.Name,
				"type":     h.client.Type,
			},
		}
		if h.client.Type != "web" {
			entry["client_online"] = gateway.smppOnline(h.client.Username)
		}
		out = append(out, entry)
	}
	ctx.JSON(iris.Map{"numbers": out})
}

// --- events ----------------------------------------------------------------

func eventFilterFromQuery(ctx iris.Context) OpsEventFilter {
	sinceID, _ := strconv.ParseUint(ctx.URLParam("since_id"), 10, 64)
	clientID, _ := strconv.ParseUint(ctx.URLParam("client_id"), 10, 64)
	return OpsEventFilter{
		SinceID:  sinceID,
		Level:    ctx.URLParam("level"),
		MinLevel: ctx.URLParam("min_level"),
		Category: ctx.URLParam("category"),
		ClientID: uint(clientID),
		LogID:    ctx.URLParam("log_id"),
		Carrier:  ctx.URLParam("carrier"),
		Number:   digitsOnly(ctx.URLParam("number")),
		Query:    strings.TrimSpace(ctx.URLParam("q")),
		Limit:    ctx.URLParamIntDefault("limit", 100),
	}
}

// GET /admin/events — recent in-memory events (last 1000, since restart), newest first.
func (gateway *Gateway) adminEvents(ctx iris.Context) {
	ctx.JSON(iris.Map{"events": gateway.Ops.Events(eventFilterFromQuery(ctx))})
}

// GET /admin/events/stream — Server-Sent Events of new events, with the same
// filters as /admin/events. It also carries successful-message events
// (traffic: true), which are never stored; traffic=0 leaves them out. Browsers' EventSource can't send Authorization,
// so read it with fetch() and a stream reader.
func (gateway *Gateway) adminEventStream(ctx iris.Context) {
	flusher, ok := ctx.ResponseWriter().Flusher()
	if !ok {
		adminError(ctx, iris.StatusInternalServerError, "streaming not supported")
		return
	}
	filter := eventFilterFromQuery(ctx)
	traffic := ctx.URLParamDefault("traffic", "1") != "0"
	events, unsubscribe := gateway.Ops.Subscribe()
	defer unsubscribe()

	ctx.ContentType("text/event-stream")
	ctx.Header("Cache-Control", "no-cache")
	ctx.Header("Connection", "keep-alive")
	ctx.Header("X-Accel-Buffering", "no") // disable nginx buffering
	ctx.StatusCode(iris.StatusOK)
	ctx.WriteString(": connected\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	done := ctx.Request().Context().Done()
	for {
		select {
		case <-done:
			return
		case <-keepalive.C:
			ctx.WriteString(": keepalive\n\n")
			flusher.Flush()
		case e := <-events:
			if !filter.matches(e) || (e.Traffic && !traffic) {
				continue
			}
			b, _ := json.Marshal(e)
			ctx.WriteString(fmt.Sprintf("id: %d\nevent: ops\ndata: %s\n\n", e.ID, b))
			flusher.Flush()
		}
	}
}

// --- sessions --------------------------------------------------------------

// GET /admin/sessions — SMPP/MM4 connect/disconnect history, newest first.
// Filters: client_id, username, protocol, before_id, limit.
func (gateway *Gateway) adminSessions(ctx iris.Context) {
	limit := clampInt(ctx.URLParamIntDefault("limit", 100), 100, 1, 500)
	q := gateway.DB.Model(&SessionEvent{})
	if v := ctx.URLParam("client_id"); v != "" {
		q = q.Where("client_id = ?", v)
	}
	if v := ctx.URLParam("username"); v != "" {
		q = q.Where("username = ?", v)
	}
	if v := ctx.URLParam("protocol"); v != "" {
		q = q.Where("protocol = ?", v)
	}
	if v := ctx.URLParam("before_id"); v != "" {
		q = q.Where("id < ?", v)
	}
	var rows []SessionEvent
	if err := q.Order("id DESC").Limit(limit).Find(&rows).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}
	ctx.JSON(iris.Map{"sessions": rows})
}

// --- clients ---------------------------------------------------------------

func (gateway *Gateway) clientFromParam(ctx iris.Context) *Client {
	id, err := strconv.ParseUint(ctx.Params().Get("id"), 10, 64)
	if err != nil {
		adminError(ctx, iris.StatusBadRequest, "invalid client id")
		return nil
	}
	c := gateway.getClientByID(uint(id))
	if c == nil {
		adminError(ctx, iris.StatusNotFound, "client not found")
	}
	return c
}

// GET /clients/{id} — one client, same shape as GET /clients entries.
func (gateway *Gateway) adminGetClient(ctx iris.Context) {
	client := gateway.clientFromParam(ctx)
	if client == nil {
		return
	}
	gateway.mu.RLock()
	c := Client{
		ID:         client.ID,
		Username:   client.Username,
		Name:       client.Name,
		Address:    client.Address,
		Type:       client.Type,
		Timezone:   client.Timezone,
		LogPrivacy: client.LogPrivacy,
		Settings:   client.Settings,
		Numbers:    client.Numbers,
	}
	gateway.mu.RUnlock()
	ctx.JSON(c)
}

// GET /clients/{id}/usage — same body as the client-facing /messages/usage.
func (gateway *Gateway) adminClientUsage(ctx iris.Context) {
	client := gateway.clientFromParam(ctx)
	if client == nil {
		return
	}
	ctx.JSON(gateway.buildClientUsage(client))
}

// --- client summaries ------------------------------------------------------

// limitUse is a client's closest approach to one of its daily or monthly limits.
type limitUse struct {
	Type   string  `json:"type"`   // "sms" or "mms"
	Period string  `json:"period"` // "daily" or "monthly"
	Used   int64   `json:"used"`
	Limit  int64   `json:"limit"`
	Ratio  float64 `json:"ratio"`
}

type clientSummary struct {
	ClientID      uint       `json:"client_id"`
	Messages      int64      `json:"messages"`
	Outbound      int64      `json:"outbound"`
	Inbound       int64      `json:"inbound"`
	Failed        int64      `json:"failed"` // failed + rejected
	LastMessageAt *time.Time `json:"last_message_at,omitempty"`
	LimitUse      *limitUse  `json:"limit_use,omitempty"`
}

// GET /admin/clients?window=24h — traffic and limit pressure for every
// client in one call, for the clients list. Clients with no traffic are
// included with zero counts. last_message_at looks back at most 30 days.
func (gateway *Gateway) adminClientSummaries(ctx iris.Context) {
	windowKey := ctx.URLParamDefault("window", "24h")
	w, ok := overviewWindows[windowKey]
	if !ok {
		adminError(ctx, iris.StatusBadRequest, "window must be one of 1h, 6h, 24h, 7d, 30d")
		return
	}
	now := time.Now()
	since := now.Add(-w.Duration)

	type row struct {
		ClientID uint
		Messages int64
		Outbound int64
		Inbound  int64
		Failed   int64
	}
	var rows []row
	if err := gateway.DB.Model(&MsgRecordDBItem{}).
		Select(`client_id,
			COUNT(*) AS messages,
			SUM(CASE WHEN direction = 'outbound' THEN 1 ELSE 0 END) AS outbound,
			SUM(CASE WHEN direction = 'inbound' THEN 1 ELSE 0 END) AS inbound,
			SUM(CASE WHEN status IN ('failed','rejected') THEN 1 ELSE 0 END) AS failed`).
		Where("received_timestamp >= ?", since).
		Group("client_id").
		Scan(&rows).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}

	type lastRow struct {
		ClientID uint
		Last     time.Time
	}
	var lasts []lastRow
	if err := gateway.DB.Model(&MsgRecordDBItem{}).
		Select("client_id, MAX(received_timestamp) AS last").
		Where("received_timestamp >= ?", now.Add(-30*24*time.Hour)).
		Group("client_id").
		Scan(&lasts).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}

	refs := gateway.clientRefs()
	byID := make(map[uint]*clientSummary, len(refs))
	for id := range refs {
		byID[id] = &clientSummary{ClientID: id}
	}
	for _, r := range rows {
		if s := byID[r.ClientID]; s != nil {
			s.Messages, s.Outbound, s.Inbound, s.Failed = r.Messages, r.Outbound, r.Inbound, r.Failed
		}
	}
	for _, l := range lasts {
		if s := byID[l.ClientID]; s != nil && !l.Last.IsZero() {
			t := l.Last
			s.LastMessageAt = &t
		}
	}
	for id, c := range refs {
		byID[id].LimitUse = gateway.highestLimitUse(c)
	}

	out := make([]*clientSummary, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ClientID < out[j].ClientID })
	ctx.JSON(iris.Map{"window": windowKey, "clients": out})
}

// highestLimitUse returns the client-level daily/monthly limit the client
// is closest to, or nil when it has none set. It counts the same way limit
// enforcement does (see buildClientUsage). Only clients with limits cost
// queries, at most four each.
func (gateway *Gateway) highestLimitUse(c *Client) *limitUse {
	gateway.mu.RLock()
	settings := c.Settings
	gateway.mu.RUnlock()
	if settings == nil {
		return nil
	}
	var best *limitUse
	for _, msgType := range []string{"sms", "mms"} {
		for _, period := range []string{"daily", "monthly"} {
			limit, _, _ := getEffectiveLimit(settings, nil, msgType, period)
			if limit <= 0 {
				continue
			}
			used, err := gateway.GetUsageCountByType(c.ID, "", msgType, GetPeriodStart(c, period))
			if err != nil {
				continue
			}
			u := &limitUse{Type: msgType, Period: period, Used: used, Limit: limit, Ratio: float64(used) / float64(limit)}
			if best == nil || u.Ratio > best.Ratio {
				best = u
			}
		}
	}
	return best
}

// --- moving numbers ----------------------------------------------------------

// POST /clients/{id}/numbers/{number_id}/move {"to_client_id": N}
//
// Reassigns a number, with its settings (auto-reply, email delivery,
// per-number limits), to another client. Message history stays with the
// client that sent or received it.
//
// API-key number restrictions on the old client are left in place on
// purpose: removing the last one would turn a key scoped to this number
// into a key allowed to use every number. Sends already require the number
// to belong to the key's client, so a stale restriction only fails closed.
// The keys affected are returned so the caller can tell the user.
func (gateway *Gateway) adminMoveNumber(ctx iris.Context) {
	from := gateway.clientFromParam(ctx)
	if from == nil {
		return
	}
	numberID, err := strconv.ParseUint(ctx.Params().Get("number_id"), 10, 64)
	if err != nil {
		adminError(ctx, iris.StatusBadRequest, "invalid number id")
		return
	}
	var req struct {
		ToClientID uint `json:"to_client_id"`
	}
	if err := ctx.ReadJSON(&req); err != nil || req.ToClientID == 0 {
		adminError(ctx, iris.StatusBadRequest, "to_client_id is required")
		return
	}
	if req.ToClientID == from.ID {
		adminError(ctx, iris.StatusBadRequest, "the number already belongs to this client")
		return
	}
	to := gateway.getClientByID(req.ToClientID)
	if to == nil {
		adminError(ctx, iris.StatusNotFound, "target client not found")
		return
	}

	gateway.mu.RLock()
	idx := -1
	for i := range from.Numbers {
		if from.Numbers[i].ID == uint(numberID) {
			idx = i
			break
		}
	}
	gateway.mu.RUnlock()
	if idx < 0 {
		adminError(ctx, iris.StatusNotFound, "number not found for this client")
		return
	}

	if err := gateway.DB.Model(&ClientNumber{}).Where("id = ?", numberID).Update("client_id", to.ID).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, "failed to move number: "+err.Error())
		return
	}

	gateway.mu.Lock()
	// Re-find under the write lock: the slice may have changed since the read.
	var moved ClientNumber
	found := false
	for i := range from.Numbers {
		if from.Numbers[i].ID == uint(numberID) {
			moved = from.Numbers[i]
			from.Numbers = append(from.Numbers[:i:i], from.Numbers[i+1:]...)
			found = true
			break
		}
	}
	if found {
		moved.ClientID = to.ID
		to.Numbers = append(to.Numbers, moved)
		if n := gateway.Numbers[moved.Number]; n != nil {
			n.ClientID = to.ID
		}
	}
	gateway.mu.Unlock()

	var keys []TenantAPIKey
	gateway.DB.Joins("JOIN api_key_numbers ON api_key_numbers.api_key_id = tenant_api_keys.id").
		Where("tenant_api_keys.client_id = ? AND api_key_numbers.number_id = ?", from.ID, numberID).
		Find(&keys)
	scoped := make([]iris.Map, 0, len(keys))
	for _, k := range keys {
		scoped = append(scoped, iris.Map{"id": k.ID, "name": k.Name})
	}

	if gateway.LogManager != nil {
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"Admin.Numbers", "Moved", logrus.InfoLevel,
			map[string]interface{}{"number": moved.Number, "from_client": from.Username, "to_client": to.Username},
		))
	}
	gateway.Ops.AddEvent(OpsEvent{
		Level:    OpsLevelInfo,
		Category: OpsCategoryAdmin,
		Message:  fmt.Sprintf("Number %s moved from %s to %s", moved.Number, from.Username, to.Username),
		ClientID: to.ID,
		Client:   to.Username,
	})

	ctx.JSON(iris.Map{"number": moved, "from_client_id": from.ID, "to_client_id": to.ID, "scoped_api_keys": scoped})
}

// POST /carriers/{id}/reassign {"to": "other-carrier"} — move every number
// that sends through this carrier to another one, e.g. before deleting it.
func (gateway *Gateway) adminReassignCarrier(ctx iris.Context) {
	var from Carrier
	if err := gateway.DB.First(&from, ctx.Params().Get("id")).Error; err != nil {
		adminError(ctx, iris.StatusNotFound, "carrier not found")
		return
	}
	var req struct {
		To string `json:"to"`
	}
	if err := ctx.ReadJSON(&req); err != nil || strings.TrimSpace(req.To) == "" {
		adminError(ctx, iris.StatusBadRequest, `body must be {"to": "<carrier name>"}`)
		return
	}
	to := strings.TrimSpace(req.To)
	if to == from.Name {
		adminError(ctx, iris.StatusBadRequest, "numbers already use this carrier")
		return
	}
	var target Carrier
	if err := gateway.DB.Where("name = ?", to).First(&target).Error; err != nil {
		adminError(ctx, iris.StatusNotFound, fmt.Sprintf("carrier %q not found", to))
		return
	}

	res := gateway.DB.Model(&ClientNumber{}).Where("carrier = ?", from.Name).Update("carrier", target.Name)
	if res.Error != nil {
		adminError(ctx, iris.StatusInternalServerError, res.Error.Error())
		return
	}

	// Routing reads the client copies; the number index is read by other paths.
	gateway.mu.Lock()
	for _, c := range gateway.Clients {
		for i := range c.Numbers {
			if c.Numbers[i].Carrier == from.Name {
				c.Numbers[i].Carrier = target.Name
			}
		}
	}
	for _, n := range gateway.Numbers {
		if n != nil && n.Carrier == from.Name {
			n.Carrier = target.Name
		}
	}
	gateway.mu.Unlock()

	if gateway.Ops != nil {
		gateway.Ops.AddEvent(OpsEvent{
			Level:    OpsLevelInfo,
			Category: OpsCategoryAdmin,
			Message:  fmt.Sprintf("Moved %d number(s) from carrier %s to %s", res.RowsAffected, from.Name, target.Name),
			Carrier:  target.Name,
		})
	}
	ctx.JSON(iris.Map{"from": from.Name, "to": target.Name, "moved": res.RowsAffected})
}

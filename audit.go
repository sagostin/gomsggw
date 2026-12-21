package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kataras/iris/v12"
	"github.com/sirupsen/logrus"
)

// AdminAuditLog is a permanent record of one change made through the admin
// API: who made it, what it touched and whether it worked. Request bodies are
// stored with secrets redacted; response bodies are never stored.
type AdminAuditLog struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	CreatedAt   time.Time `gorm:"index" json:"created_at"`
	Actor       string    `gorm:"size:64" json:"actor"`
	IP          string    `gorm:"size:64" json:"ip"`
	Method      string    `gorm:"size:8" json:"method"`
	Path        string    `gorm:"size:255" json:"path"`  // the actual path, e.g. /clients/3/numbers/12
	Route       string    `gorm:"size:255" json:"route"` // the route template, e.g. /clients/{id}/numbers/{number_id}
	Action      string    `gorm:"size:48;index" json:"action"`
	ClientID    *uint     `gorm:"index" json:"client_id,omitempty"`
	TargetLabel string    `gorm:"size:255" json:"target_label,omitempty"`
	Summary     string    `gorm:"size:500" json:"summary"`
	Details     string    `gorm:"type:text" json:"details,omitempty"` // redacted request body (JSON)
	Changes     string    `gorm:"type:text" json:"changes,omitempty"` // {"field":{"from":…,"to":…}} for edits, redacted
	Status      int       `json:"status"`
}

const auditMaxBody = 64 << 10

// auditSecretWords marks a body field as secret when any of its
// underscore-separated words is one of these, e.g. "password", "api_key",
// "auth_token", "account_sid".
var auditSecretWords = map[string]bool{
	"password": true, "pass": true, "passwd": true, "secret": true, "token": true,
	"key": true, "apikey": true, "credential": true, "credentials": true,
	"auth": true, "sid": true, "pin": true, "private": true,
}

func auditIsSecret(field string) bool {
	for _, w := range strings.FieldsFunc(strings.ToLower(field), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	}) {
		if auditSecretWords[w] {
			return true
		}
	}
	return false
}

// auditRedact replaces secret values (at any depth) with "[redacted]" and
// truncates long strings. It returns the cleaned value and the top-level
// field names, sorted, for the summary.
func auditRedact(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			if auditIsSecret(k) {
				if val == nil || val == "" {
					out[k] = val
				} else {
					out[k] = "[redacted]"
				}
				continue
			}
			out[k] = auditRedact(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, val := range t {
			out[i] = auditRedact(val)
		}
		return out
	case string:
		if len(t) > 500 {
			return t[:500] + "…"
		}
		return t
	default:
		return v
	}
}

// auditTarget is what an audited request refers to, resolved before the
// handler runs so deletes can still be named afterwards.
type auditTarget struct {
	clientID    *uint
	clientLabel string
	numberLabel string
	otherLabel  string
	// before is the edited object as it was, for routes that edit one thing
	// in place; it lets the record say what actually changed.
	before map[string]interface{}
}

// toAuditMap turns a struct into the same shape a JSON request body has,
// so old and new values compare like for like.
func toAuditMap(v interface{}) map[string]interface{} {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	m := map[string]interface{}{}
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

// auditSame reports whether a stored value and a submitted one are the same,
// treating a missing value as equal to an empty one.
func auditSame(old, new interface{}) bool {
	empty := func(v interface{}) bool {
		switch t := v.(type) {
		case nil:
			return true
		case string:
			return t == ""
		case bool:
			return !t
		case float64:
			return t == 0
		}
		return false
	}
	if empty(old) && empty(new) {
		return true
	}
	a, _ := json.Marshal(old)
	b, _ := json.Marshal(new)
	return bytes.Equal(a, b)
}

// auditDiff returns the submitted fields that differ from before. Fields the
// snapshot doesn't know are kept, without a "from".
func auditDiff(before, body map[string]interface{}) (changed map[string]interface{}, changes map[string]interface{}) {
	changed = map[string]interface{}{}
	changes = map[string]interface{}{}
	for k, nv := range body {
		ov, known := before[k]
		if known && auditSame(ov, nv) {
			continue
		}
		changed[k] = nv
		c := map[string]interface{}{"to": auditRedact(map[string]interface{}{k: nv}).(map[string]interface{})[k]}
		if known {
			c["from"] = auditRedact(map[string]interface{}{k: ov}).(map[string]interface{})[k]
		}
		changes[k] = c
	}
	return changed, changes
}

// snapshotBefore captures the object an edit route is about to change.
func (gateway *Gateway) snapshotBefore(method, route string, ctx iris.Context) map[string]interface{} {
	if method != http.MethodPut && method != http.MethodPatch {
		return nil
	}
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()
	findClient := func() *Client {
		id, ok := paramUint(ctx, "id")
		if !ok {
			return nil
		}
		for _, c := range gateway.Clients {
			if c.ID == id {
				return c
			}
		}
		return nil
	}
	findNumber := func(id uint) *ClientNumber {
		for _, c := range gateway.Clients {
			for i := range c.Numbers {
				if c.Numbers[i].ID == id {
					return &c.Numbers[i]
				}
			}
		}
		return nil
	}
	withSettings := func(n *ClientNumber) map[string]interface{} {
		m := toAuditMap(n)
		delete(m, "settings")
		if n.Settings != nil {
			for k, v := range toAuditMap(n.Settings) {
				if _, clash := m[k]; !clash {
					m[k] = v
				}
			}
		}
		return m
	}
	switch route {
	case "/clients/{id}":
		if c := findClient(); c != nil {
			m := toAuditMap(c)
			for _, k := range []string{"numbers", "settings", "failovers"} {
				delete(m, k)
			}
			return m
		}
	case "/clients/{id}/settings":
		if c := findClient(); c != nil && c.Settings != nil {
			return toAuditMap(c.Settings)
		}
	case "/clients/{id}/numbers/{number_id}":
		if id, ok := paramUint(ctx, "number_id"); ok {
			if n := findNumber(id); n != nil {
				return withSettings(n)
			}
		}
	case "/numbers/{id}/settings":
		if id, ok := paramUint(ctx, "id"); ok {
			if n := findNumber(id); n != nil && n.Settings != nil {
				return toAuditMap(n.Settings)
			}
		}
	}
	return nil
}

func (gateway *Gateway) auditClientLabel(id uint) string {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()
	for _, c := range gateway.Clients {
		if c.ID == id {
			if c.Name != "" {
				return c.Name
			}
			return c.Username
		}
	}
	return fmt.Sprintf("#%d", id)
}

// auditNumberByID finds a number and its owner by number row ID.
func (gateway *Gateway) auditNumberByID(id uint) (number string, clientID uint, ok bool) {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()
	for _, c := range gateway.Clients {
		for _, n := range c.Numbers {
			if n.ID == id {
				return n.Number, c.ID, true
			}
		}
	}
	return "", 0, false
}

func paramUint(ctx iris.Context, name string) (uint, bool) {
	v := ctx.Params().Get(name)
	if v == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint(n), true
}

func (gateway *Gateway) resolveAuditTarget(ctx iris.Context, route string) auditTarget {
	var t auditTarget
	setClient := func(id uint) {
		t.clientID = &id
		t.clientLabel = gateway.auditClientLabel(id)
	}
	switch {
	case strings.HasPrefix(route, "/clients/{client_id}"):
		if id, ok := paramUint(ctx, "client_id"); ok {
			setClient(id)
		}
	case strings.HasPrefix(route, "/clients/{id}"):
		if id, ok := paramUint(ctx, "id"); ok {
			setClient(id)
		}
	case strings.HasPrefix(route, "/numbers/{id}"):
		if id, ok := paramUint(ctx, "id"); ok {
			if num, owner, found := gateway.auditNumberByID(id); found {
				setClient(owner)
				t.numberLabel = num
			}
		}
	case strings.HasPrefix(route, "/carriers/{id}"):
		if id, ok := paramUint(ctx, "id"); ok {
			var c Carrier
			if gateway.DB.Select("name").First(&c, id).Error == nil {
				t.otherLabel = c.Name
			}
		}
	}
	if id, ok := paramUint(ctx, "number_id"); ok {
		if num, _, found := gateway.auditNumberByID(id); found {
			t.numberLabel = num
		}
	}
	t.before = gateway.snapshotBefore(ctx.Method(), route, ctx)
	if t.before == nil && ctx.Method() == http.MethodPut && route == "/carriers/{id}" {
		if id, ok := paramUint(ctx, "id"); ok {
			var c Carrier
			if gateway.DB.First(&c, id).Error == nil {
				t.before = toAuditMap(c)
			}
		}
	}
	return t
}

func str(m map[string]interface{}, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func fieldList(body map[string]interface{}) string {
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	if len(keys) > 6 {
		return strings.Join(keys[:6], ", ") + fmt.Sprintf(" and %d more", len(keys)-6)
	}
	return strings.Join(keys, ", ")
}

// describeAudit names the action and writes a one-line summary for a request.
func (gateway *Gateway) describeAudit(method, route string, t auditTarget, body, resp map[string]interface{}) (action, label, summary string) {
	fieldsFrom := body
	if t.before != nil {
		fieldsFrom, _ = auditDiff(t.before, body)
	}
	fields := fieldList(fieldsFrom)
	changed := func(what string) string {
		if t.before != nil && fields == "" {
			return what + " (no changes)"
		}
		if fields == "" {
			return what
		}
		return what + ": " + fields
	}
	num := t.numberLabel
	switch method + " " + route {
	case "POST /carriers":
		return "carrier.create", str(body, "name"), "Added carrier " + str(body, "name")
	case "POST /carriers/reload":
		return "carrier.reload", "", "Reloaded carriers from the database"
	case "PUT /carriers/{id}":
		return "carrier.update", t.otherLabel, changed("Changed carrier " + t.otherLabel)
	case "POST /carriers/{id}/reassign":
		return "carrier.reassign", t.otherLabel, fmt.Sprintf("Moved all numbers from carrier %s to %s", t.otherLabel, str(body, "to"))
	case "POST /carriers/{id}/test":
		return "test.carrier", t.otherLabel, "Tested credentials for carrier " + t.otherLabel
	case "POST /admin/test/webhook":
		id, _ := body["client_id"].(float64)
		return "test.webhook", "", "Pinged the webhook for " + gateway.auditClientLabel(uint(id))
	case "POST /admin/test/send":
		to := digitsOnly(str(body, "to"))
		if len(to) == 10 {
			to = "1" + to
		}
		return "test.send", str(body, "from"), fmt.Sprintf("Sent a test SMS from %s to %s", digitsOnly(str(body, "from")), to)
	case "DELETE /carriers/{id}":
		return "carrier.delete", t.otherLabel, "Deleted carrier " + t.otherLabel
	case "POST /clients":
		name := str(body, "name")
		if name == "" {
			name = str(body, "username")
		}
		return "client.create", name, fmt.Sprintf("Created client %s (%s)", name, str(body, "username"))
	case "POST /clients/reload":
		return "client.reload", "", "Reloaded clients from the database"
	case "PATCH /clients/{id}":
		return "client.update", t.clientLabel, changed("Edited details")
	case "PATCH /clients/{id}/password":
		return "client.password", t.clientLabel, "Reset password"
	case "DELETE /clients/{id}":
		return "client.delete", t.clientLabel, "Deleted client " + t.clientLabel
	case "PUT /clients/{id}/settings":
		return "client.settings", t.clientLabel, changed("Changed settings")
	case "POST /clients/{id}/numbers":
		n := str(body, "number")
		return "number.add", n, fmt.Sprintf("Added number %s on %s", n, str(body, "carrier"))
	case "PUT /clients/{id}/numbers/{number_id}":
		return "number.update", num, changed("Changed number " + num)
	case "DELETE /clients/{id}/numbers/{number_id}":
		return "number.delete", num, "Deleted number " + num
	case "POST /clients/{id}/numbers/{number_id}/move":
		to := "another client"
		if f, ok := body["to_client_id"].(float64); ok {
			to = gateway.auditClientLabel(uint(f))
		}
		return "number.move", num, fmt.Sprintf("Moved number %s to %s", num, to)
	case "POST /clients/{id}/failovers":
		return "failover.create", t.clientLabel, changed("Added a failover")
	case "PUT /clients/{id}/failovers/{failover_id}":
		return "failover.update", t.clientLabel, changed("Changed a failover")
	case "DELETE /clients/{id}/failovers/{failover_id}":
		return "failover.delete", t.clientLabel, "Removed a failover"
	case "PUT /numbers/{id}/settings":
		return "number.settings", num, changed("Changed settings for " + num)
	case "PUT /numbers/{id}/auto-reply":
		state := "Changed"
		if on, ok := body["enabled"].(bool); ok {
			state = map[bool]string{true: "Turned on", false: "Turned off"}[on]
		}
		return "number.auto_reply", num, fmt.Sprintf("%s auto-reply for %s", state, num)
	case "PUT /numbers/{id}/email-delivery":
		state := "Changed"
		if on, ok := body["enabled"].(bool); ok {
			state = map[bool]string{true: "Turned on", false: "Turned off"}[on]
		}
		return "number.email", num, fmt.Sprintf("%s email delivery for %s", state, num)
	case "POST /clients/{client_id}/api-keys":
		name := str(body, "name")
		if name == "" {
			name = str(resp, "name")
		}
		return "apikey.create", name, "Created API key " + strconvQuote(name)
	case "DELETE /clients/{client_id}/api-keys/{key_id}":
		return "apikey.delete", t.clientLabel, "Revoked an API key"
	}
	return "other", "", changed(method + " " + route)
}

func strconvQuote(s string) string {
	if s == "" {
		return "(unnamed)"
	}
	return "“" + s + "”"
}

// auditActor names who made the request: the Basic auth username when the
// operator set one, else "admin". The API key itself is never recorded.
func auditActor(ctx iris.Context) string {
	user, _, ok := ctx.Request().BasicAuth()
	user = strings.TrimSpace(user)
	if !ok || user == "" || strings.EqualFold(user, "apikey") || strings.EqualFold(user, "admin") {
		return "admin"
	}
	if len(user) > 64 {
		user = user[:64]
	}
	return user
}

func isAuditedMethod(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

// auditAndNext runs the rest of the handler chain and, for changes, records
// the result. Reads pass straight through.
func (gateway *Gateway) auditAndNext(ctx iris.Context) {
	method := ctx.Method()
	if !isAuditedMethod(method) || gateway.DB == nil {
		ctx.Next()
		return
	}

	// Keep a copy of the body for the record, and give the handler the original.
	var raw []byte
	if ctx.Request().Body != nil {
		b, err := io.ReadAll(io.LimitReader(ctx.Request().Body, auditMaxBody+1))
		if err == nil {
			rest, _ := io.ReadAll(ctx.Request().Body)
			full := append(b, rest...)
			ctx.Request().Body = io.NopCloser(bytes.NewReader(full))
			if len(b) <= auditMaxBody {
				raw = b
			}
		}
	}

	route := ""
	if r := ctx.GetCurrentRoute(); r != nil {
		route = strings.TrimSuffix(r.Path(), "/")
		if route == "" {
			route = "/"
		}
	}
	target := gateway.resolveAuditTarget(ctx, route)

	ctx.Record()
	ctx.Next()

	body := map[string]interface{}{}
	var details string
	if len(bytes.TrimSpace(raw)) > 0 {
		var parsed interface{}
		if json.Unmarshal(raw, &parsed) == nil {
			if m, ok := parsed.(map[string]interface{}); ok {
				body = m
			}
			if b, err := json.Marshal(auditRedact(parsed)); err == nil {
				details = string(b)
			}
		} else {
			details = `"(not JSON)"`
		}
	}
	// Only identifiers are read from the response, never its content.
	resp := map[string]interface{}{}
	if rec := ctx.Recorder(); rec != nil {
		var full map[string]interface{}
		if json.Unmarshal(rec.Body(), &full) == nil {
			for _, k := range []string{"id", "name", "client_id", "log_id"} {
				if v, ok := full[k]; ok {
					resp[k] = v
				}
			}
		}
	}

	status := ctx.GetStatusCode()
	action, label, summary := gateway.describeAudit(method, route, target, body, resp)
	var changesJSON string
	if target.before != nil && len(body) > 0 {
		if _, changes := auditDiff(target.before, body); len(changes) > 0 {
			if b, err := json.Marshal(changes); err == nil {
				changesJSON = string(b)
			}
		}
	}

	clientID := target.clientID
	if action == "client.create" && status < 400 {
		if f, ok := resp["id"].(float64); ok {
			id := uint(f)
			clientID = &id
		}
	}
	if clientID == nil && (action == "test.webhook" || action == "test.send") {
		src := body
		if action == "test.send" {
			src = resp
		}
		if f, ok := src["client_id"].(float64); ok && f > 0 {
			id := uint(f)
			clientID = &id
		}
	}
	if label == "" {
		label = target.clientLabel
	}

	entry := AdminAuditLog{
		CreatedAt:   time.Now(),
		Actor:       auditActor(ctx),
		IP:          ctx.RemoteAddr(),
		Method:      method,
		Path:        ctx.Path(),
		Route:       route,
		Action:      action,
		ClientID:    clientID,
		TargetLabel: label,
		Summary:     summary,
		Details:     details,
		Changes:     changesJSON,
		Status:      status,
	}
	if ip := ctx.Values().GetString("client_ip"); ip != "" {
		entry.IP = ip
	}
	if err := gateway.DB.Create(&entry).Error; err != nil && gateway.LogManager != nil {
		lm := gateway.LogManager
		lm.SendLog(lm.BuildLog("Server.Web.Audit", "Failed to write audit log", logrus.ErrorLevel, map[string]interface{}{
			"error": err.Error(), "action": action, "path": entry.Path,
		}))
	}
}

// GET /admin/audit — recorded admin changes, newest first.
func (gateway *Gateway) adminAuditLog(ctx iris.Context) {
	limit := clampInt(ctx.URLParamIntDefault("limit", 50), 50, 1, 200)
	q := gateway.DB.Model(&AdminAuditLog{})
	if v := ctx.URLParam("client_id"); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			adminError(ctx, iris.StatusBadRequest, "client_id must be a number")
			return
		}
		q = q.Where("client_id = ?", id)
	}
	if v := ctx.URLParam("action"); v != "" {
		// "number" matches every number.* action; "number.move" matches one.
		if strings.Contains(v, ".") {
			q = q.Where("action = ?", v)
		} else {
			q = q.Where("action LIKE ?", v+".%")
		}
	}
	if v := strings.TrimSpace(ctx.URLParam("actor")); v != "" {
		q = q.Where("actor = ?", v)
	}
	if v := strings.TrimSpace(ctx.URLParam("q")); v != "" {
		like := "%" + strings.ToLower(v) + "%"
		q = q.Where("(LOWER(summary) LIKE ? OR LOWER(target_label) LIKE ? OR LOWER(path) LIKE ?)", like, like, like)
	}
	switch ctx.URLParam("outcome") {
	case "failed":
		q = q.Where("status >= 400")
	case "ok":
		q = q.Where("status < 400")
	}
	if t, ok := parseAdminTime(ctx.URLParam("since"), false); ok {
		q = q.Where("created_at >= ?", t)
	}
	if v := ctx.URLParam("before_id"); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			adminError(ctx, iris.StatusBadRequest, "before_id must be a number")
			return
		}
		q = q.Where("id < ?", id)
	}

	var rows []AdminAuditLog
	if err := q.Order("id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		adminError(ctx, iris.StatusInternalServerError, err.Error())
		return
	}
	var next interface{}
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID
	}
	ctx.JSON(iris.Map{"entries": rows, "next_before_id": next})
}

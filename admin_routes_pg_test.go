package main

// Integration tests against a real PostgreSQL. Skipped unless
// TEST_POSTGRES_DSN is set, e.g.:
//
//	docker run --rm -d -p 55432:5432 -e POSTGRES_PASSWORD=test postgres:16
//	TEST_POSTGRES_DSN="host=localhost port=55432 user=postgres password=test dbname=postgres sslmode=disable" go test -run PG .
//
// Each test resets the schema, so never point this at a real database.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kataras/iris/v12"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const testAdminKey = "test-admin-key"

func newPGGateway(t *testing.T) *Gateway {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public;").Error)

	gw := &Gateway{
		DB:            db,
		Clients:       map[string]*Client{},
		Numbers:       map[string]*ClientNumber{},
		Carriers:      map[string]CarrierHandler{},
		CarrierUUIDs:  map[string]Carrier{},
		LogManager:    NewLogManager(NewLokiClient("", "", ""), false),
		Ops:           NewOpsState(),
		MsgRecordChan: make(chan MsgRecord, 16),
	}
	return gw
}

func adminGet(t *testing.T, gw *Gateway, path string, out interface{}) int {
	t.Helper()
	return adminDo(t, gw, http.MethodGet, path, "", out)
}

func adminDo(t *testing.T, gw *Gateway, method, path, body string, out interface{}) int {
	t.Helper()
	return adminDoAs(t, gw, "apikey", method, path, body, out)
}

// adminDoAs sends an admin request with user as the Basic auth username,
// which the audit log records as the actor.
func adminDoAs(t *testing.T, gw *Gateway, user, method, path, body string, out interface{}) int {
	t.Helper()
	t.Setenv("API_KEY", testAdminKey)
	app := iris.New()
	SetupAdminRoutes(app, gw)
	SetupClientRoutes(app, gw)
	SetupCarrierRoutes(app, gw)
	require.NoError(t, app.Build())

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+testAdminKey)))
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if out != nil && rec.Code >= 200 && rec.Code < 300 {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out), rec.Body.String())
	}
	return rec.Code
}

// legacyMsgRecord is msg_record_db_items as it existed before the status columns.
type legacyMsgRecord struct {
	ID                uint `gorm:"primaryKey"`
	ClientID          uint `gorm:"index;not null"`
	To                string
	From              string
	ReceivedTimestamp time.Time
	Type              string
	Direction         string
}

func (legacyMsgRecord) TableName() string { return "msg_record_db_items" }

func TestPG_MigrationBackfillsStatusOnExistingRows(t *testing.T) {
	gw := newPGGateway(t)
	require.NoError(t, gw.DB.AutoMigrate(&legacyMsgRecord{}))
	require.NoError(t, gw.DB.Create(&legacyMsgRecord{ClientID: 1, From: "+15550001", To: "+15550002",
		ReceivedTimestamp: time.Now(), Type: "sms", Direction: "outbound"}).Error)

	require.NoError(t, gw.migrateSchema())

	var rec MsgRecordDBItem
	require.NoError(t, gw.DB.First(&rec).Error)
	assert.Equal(t, MsgStatusSent, rec.Status, "pre-existing rows must default to sent")

	// Usage still counts the old row.
	n, err := gw.GetUsageCountByType(1, "", "sms", time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
}

func TestPG_UsageCountsSkipFailuresAndMatchNumberForms(t *testing.T) {
	gw := newPGGateway(t)
	require.NoError(t, gw.migrateSchema())
	now := time.Now()
	for _, status := range []string{"", MsgStatusDelivered, MsgStatusFailed, MsgStatusRejected} {
		require.NoError(t, gw.InsertMsgRecord(MsgRecord{
			MsgQueueItem: MsgQueueItem{From: "+15550001", To: "+15559999", Type: MsgQueueItemType.SMS, ReceivedTimestamp: now},
			ClientID:     1, Direction: "outbound", Status: status,
		}))
	}

	n, err := gw.GetUsageCountByType(1, "", "sms", now.Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(2), n, "failed and rejected don't count toward usage")

	// Client numbers are stored without "+"; records with it. Both must match.
	n, err = gw.GetUsageCountByType(1, "15550001", "sms", now.Add(-time.Minute))
	require.NoError(t, err, "per-number usage query must be valid Postgres")
	assert.Equal(t, int64(2), n)

	n, err = gw.GetUsageCountWithDirection(1, "15559999", "sms", "inbound", now.Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)
	n, err = gw.GetUsageCountWithDirection(1, "+15559999", "sms", "", now.Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
}

func TestPG_ApplyCarrierStatus(t *testing.T) {
	gw := newPGGateway(t)
	require.NoError(t, gw.migrateSchema())
	require.NoError(t, gw.InsertMsgRecord(MsgRecord{
		MsgQueueItem: MsgQueueItem{From: "+15550001", To: "+15550002", Type: MsgQueueItemType.SMS, ReceivedTimestamp: time.Now(), LogID: "L9"},
		ClientID:     1, Direction: "outbound", Carrier: "telnyx", CarrierMsgID: "tx-1",
	}))

	gw.ApplyCarrierStatus("telnyx", "tx-1", MsgStatusFailed, "carrier: delivery_failed")

	require.Eventually(t, func() bool {
		var rec MsgRecordDBItem
		gw.DB.Where("carrier_msg_id = ?", "tx-1").First(&rec)
		return rec.Status == MsgStatusFailed && rec.StatusReason == "carrier: delivery_failed"
	}, 3*time.Second, 50*time.Millisecond)
	require.Eventually(t, func() bool {
		return len(gw.Ops.Events(OpsEventFilter{LogID: "L9"})) == 1
	}, 3*time.Second, 50*time.Millisecond, "failed report adds an event linked to the message")
}

func seedAdminData(t *testing.T, gw *Gateway) {
	t.Helper()
	require.NoError(t, gw.migrateSchema())
	gw.Clients["acme"] = &Client{ID: 1, Username: "acme", Name: "Acme", Type: "legacy",
		Numbers: []ClientNumber{{ID: 10, ClientID: 1, Number: "15550001", Carrier: "telnyx", Tag: "front-desk"}}}
	gw.Clients["webco"] = &Client{ID: 2, Username: "webco", Name: "WebCo", Type: "web"}

	now := time.Now()
	add := func(client uint, logID, dir, status, carrier string, ago time.Duration) {
		reason := ""
		if status == MsgStatusFailed {
			reason = "carrier send failed"
		}
		require.NoError(t, gw.InsertMsgRecord(MsgRecord{
			MsgQueueItem: MsgQueueItem{From: "+15550001", To: "+15557777", Type: MsgQueueItemType.SMS,
				ReceivedTimestamp: now.Add(-ago), LogID: logID},
			ClientID: client, Direction: dir, Status: status, StatusReason: reason,
			Carrier: carrier,
		}))
	}
	add(1, "m1", "outbound", MsgStatusSent, "telnyx", time.Minute)
	add(1, "m2", "outbound", MsgStatusFailed, "telnyx", 2*time.Minute)
	add(1, "m3", "outbound", MsgStatusDelivered, "telnyx", 3*time.Minute)
	add(2, "m4", "inbound", MsgStatusSent, "", 4*time.Minute)
	add(1, "old", "outbound", MsgStatusSent, "telnyx", 30*time.Hour) // previous window
}

func TestPG_AdminOverview(t *testing.T) {
	gw := newPGGateway(t)
	seedAdminData(t, gw)

	var resp struct {
		Totals            OverviewTotals   `json:"totals"`
		Previous          OverviewTotals   `json:"previous"`
		Series            []overviewBucket `json:"series"`
		TopFailingClients []map[string]any `json:"top_failing_clients"`
		TopFailureReasons []countRow       `json:"top_failure_reasons"`
		Carriers          []map[string]any `json:"carriers"`
	}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/overview?window=24h", &resp))

	assert.Equal(t, int64(4), resp.Totals.Total)
	assert.Equal(t, int64(3), resp.Totals.Outbound)
	assert.Equal(t, int64(1), resp.Totals.Inbound)
	assert.Equal(t, int64(1), resp.Totals.Failed)
	assert.Equal(t, int64(1), resp.Totals.Delivered)
	assert.InDelta(t, 0.25, resp.Totals.FailureRate, 0.001)
	assert.Equal(t, int64(1), resp.Previous.Total)

	var sumOut, sumFailed int64
	for _, b := range resp.Series {
		sumOut += b.Outbound
		sumFailed += b.Failed
	}
	assert.Equal(t, int64(3), sumOut, "series covers every outbound row in the window")
	assert.Equal(t, int64(1), sumFailed)
	assert.GreaterOrEqual(t, len(resp.Series), 48, "buckets are pre-filled")

	require.Len(t, resp.TopFailingClients, 1)
	assert.Equal(t, "acme", resp.TopFailingClients[0]["username"])
	require.Len(t, resp.TopFailureReasons, 1)
	assert.Equal(t, "carrier send failed", resp.TopFailureReasons[0].Key)
	require.Len(t, resp.Carriers, 1)
	assert.Equal(t, float64(3), resp.Carriers[0]["total"])

	assert.Equal(t, http.StatusBadRequest, adminGet(t, gw, "/admin/overview?window=2h", nil))
}

func TestPG_AdminMessagesFiltersAndCursor(t *testing.T) {
	gw := newPGGateway(t)
	seedAdminData(t, gw)

	type page struct {
		Messages     []adminMessageRow `json:"messages"`
		NextBeforeID *uint             `json:"next_before_id"`
	}
	var p page
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/messages?status=failed", &p))
	require.Len(t, p.Messages, 1)
	assert.Equal(t, "m2", p.Messages[0].LogID)
	assert.Equal(t, "acme", p.Messages[0].ClientUsername)

	p = page{}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/messages?number=15550001&client_id=1&limit=2", &p))
	require.Len(t, p.Messages, 2)
	require.NotNil(t, p.NextBeforeID)
	first := p.Messages

	p = page{}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/messages?number=15550001&client_id=1&limit=2&before_id="+strconv.FormatUint(uint64(first[1].ID), 10), &p))
	require.Len(t, p.Messages, 2, "second page")
	assert.Less(t, p.Messages[0].ID, first[1].ID)
	assert.Nil(t, p.NextBeforeID, "no more pages")

	var detail struct {
		Records []adminMessageRow `json:"records"`
		LogLink string            `json:"log_link"`
	}
	t.Setenv("LOG_SEARCH_URL_TEMPLATE", "https://grafana/explore?q={log_id}")
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/messages/m2", &detail))
	require.Len(t, detail.Records, 1)
	assert.Equal(t, "https://grafana/explore?q=m2", detail.LogLink)
	assert.Equal(t, http.StatusNotFound, adminGet(t, gw, "/admin/messages/nope", nil))
}

func TestPG_AdminNumbersSessionsAndClient(t *testing.T) {
	gw := newPGGateway(t)
	seedAdminData(t, gw)

	var nums struct {
		Numbers []map[string]any `json:"numbers"`
	}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/numbers?q=%2B1%20(555)%200001", &nums))
	require.Len(t, nums.Numbers, 1)
	assert.Equal(t, "acme", nums.Numbers[0]["client"].(map[string]any)["username"])
	nums.Numbers = nil
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/numbers?q=front", &nums), "matches tag")
	assert.Len(t, nums.Numbers, 1)
	assert.Equal(t, http.StatusBadRequest, adminGet(t, gw, "/admin/numbers?q=1", nil))

	gw.recordSessionEvent("smpp", "connect", "acme", "10.0.0.5:4000")
	gw.recordSessionEvent("smpp", "disconnect", "acme", "10.0.0.5:4000")
	var sess struct {
		Sessions []SessionEvent `json:"sessions"`
	}
	require.Eventually(t, func() bool {
		sess.Sessions = nil
		adminGet(t, gw, "/admin/sessions?client_id=1", &sess)
		return len(sess.Sessions) == 2
	}, 3*time.Second, 50*time.Millisecond)
	assert.Equal(t, "disconnect", sess.Sessions[0].Event, "newest first")
	assert.Len(t, gw.Ops.Events(OpsEventFilter{Category: OpsCategorySession}), 2)

	var c Client
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/clients/1", &c))
	assert.Equal(t, "acme", c.Username)
	assert.Equal(t, http.StatusNotFound, adminGet(t, gw, "/clients/99", nil))
	assert.Equal(t, http.StatusOK, adminGet(t, gw, "/clients/1/usage", nil))

	var health map[string]any
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/health", &health))
	assert.Equal(t, "ok", health["status"])
	assert.Equal(t, "ok", health["database"].(map[string]any)["status"])
}

func TestPG_AdminClientSummaries(t *testing.T) {
	gw := newPGGateway(t)
	seedAdminData(t, gw)
	// acme has a daily SMS limit of 4; the three rows from today count, minus the failed one.
	gw.Clients["acme"].Settings = &ClientSettings{ClientID: 1, SMSDailyLimit: 4, SMSMonthlyLimit: 100}

	var resp struct {
		Clients []clientSummary `json:"clients"`
	}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/clients?window=24h", &resp))
	require.Len(t, resp.Clients, 2, "every client is listed, traffic or not")

	acme, web := resp.Clients[0], resp.Clients[1]
	assert.Equal(t, uint(1), acme.ClientID)
	assert.Equal(t, int64(3), acme.Messages, "the 30h-old row is outside the window")
	assert.Equal(t, int64(3), acme.Outbound)
	assert.Equal(t, int64(1), acme.Failed)
	require.NotNil(t, acme.LastMessageAt)
	assert.WithinDuration(t, time.Now().Add(-time.Minute), *acme.LastMessageAt, 5*time.Second)
	require.NotNil(t, acme.LimitUse)
	assert.Equal(t, "daily", acme.LimitUse.Period)
	assert.Equal(t, int64(4), acme.LimitUse.Limit)
	assert.Greater(t, acme.LimitUse.Ratio, 0.0)

	assert.Equal(t, int64(1), web.Inbound)
	assert.Nil(t, web.LimitUse, "no limits set")

	assert.Equal(t, http.StatusBadRequest, adminGet(t, gw, "/admin/clients?window=2h", nil))
}

func TestPG_AdminMoveNumber(t *testing.T) {
	gw := newPGGateway(t)
	seedAdminData(t, gw)
	acme, webco := gw.Clients["acme"], gw.Clients["webco"]
	for _, c := range []*Client{acme, webco} {
		row := Client{ID: c.ID, Username: c.Username, Name: c.Name, Type: c.Type, Password: "x"}
		require.NoError(t, gw.DB.Omit("Numbers", "Settings").Create(&row).Error)
	}
	require.NoError(t, gw.DB.Create(&acme.Numbers[0]).Error)
	n := acme.Numbers[0]
	gw.Numbers[n.Number] = &ClientNumber{ID: n.ID, ClientID: 1, Number: n.Number}
	key := TenantAPIKey{ClientID: 1, Name: "front desk only", KeyHash: "h1", KeyPrefix: "gw_live_x", Active: true,
		AllowedNumbers: []APIKeyNumber{{NumberID: n.ID, Number: n.Number}}}
	require.NoError(t, gw.DB.Create(&key).Error)

	var resp struct {
		Number        ClientNumber     `json:"number"`
		ScopedAPIKeys []map[string]any `json:"scoped_api_keys"`
	}
	path := "/clients/1/numbers/10/move"
	require.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodPost, path, `{"to_client_id":2}`, &resp))
	assert.Equal(t, uint(2), resp.Number.ClientID)
	assert.Equal(t, "front-desk", resp.Number.Tag, "settings and labels travel with the number")
	require.Len(t, resp.ScopedAPIKeys, 1)
	assert.Equal(t, "front desk only", resp.ScopedAPIKeys[0]["name"])

	assert.Empty(t, acme.Numbers)
	require.Len(t, webco.Numbers, 1)
	assert.Equal(t, uint(2), gw.Numbers[n.Number].ClientID)
	var stored ClientNumber
	require.NoError(t, gw.DB.First(&stored, n.ID).Error)
	assert.Equal(t, uint(2), stored.ClientID)
	var links int64
	gw.DB.Model(&APIKeyNumber{}).Where("number_id = ?", n.ID).Count(&links)
	assert.Equal(t, int64(1), links, "key restriction is kept so the key stays fail-closed")

	assert.Equal(t, http.StatusNotFound, adminDo(t, gw, http.MethodPost, path, `{"to_client_id":2}`, nil), "no longer on client 1")
	assert.Equal(t, http.StatusBadRequest, adminDo(t, gw, http.MethodPost, "/clients/2/numbers/10/move", `{"to_client_id":2}`, nil))
	assert.Equal(t, http.StatusNotFound, adminDo(t, gw, http.MethodPost, "/clients/2/numbers/10/move", `{"to_client_id":99}`, nil))
}

func TestPG_AdminAuditLog(t *testing.T) {
	gw := newPGGateway(t)
	seedAdminData(t, gw)
	acme, webco := gw.Clients["acme"], gw.Clients["webco"]
	for _, c := range []*Client{acme, webco} {
		row := Client{ID: c.ID, Username: c.Username, Name: c.Name, Type: c.Type, Password: "x"}
		require.NoError(t, gw.DB.Omit("Numbers", "Settings").Create(&row).Error)
	}
	require.NoError(t, gw.DB.Create(&acme.Numbers[0]).Error)
	n := acme.Numbers[0]
	gw.Numbers[n.Number] = &ClientNumber{ID: n.ID, ClientID: 1, Number: n.Number}

	// Reads are not recorded.
	adminGet(t, gw, "/admin/overview", nil)

	// A change, made by a named operator.
	require.Equal(t, http.StatusOK, adminDoAs(t, gw, "dana", http.MethodPost, "/clients/1/numbers/10/move", `{"to_client_id":2}`, nil))
	// The same change again fails, and the failure is recorded too.
	require.Equal(t, http.StatusNotFound, adminDo(t, gw, http.MethodPost, "/clients/1/numbers/10/move", `{"to_client_id":2}`, nil))
	// Secrets in bodies are redacted, whatever the handler does with them.
	adminDo(t, gw, http.MethodPatch, "/clients/2/password", `{"password":"hunter2-secret"}`, nil)
	adminDo(t, gw, http.MethodPost, "/carriers", `{"name":"backup","type":"telnyx","username":"acct","password":"tok-123","profile_id":"p1"}`, nil)

	var rows []AdminAuditLog
	require.NoError(t, gw.DB.Order("id").Find(&rows).Error)
	require.Len(t, rows, 4, "one row per change, none for reads")

	move := rows[0]
	assert.Equal(t, "number.move", move.Action)
	assert.Equal(t, "dana", move.Actor)
	assert.Equal(t, http.StatusOK, move.Status)
	require.NotNil(t, move.ClientID)
	assert.Equal(t, uint(1), *move.ClientID)
	assert.Equal(t, n.Number, move.TargetLabel)
	assert.Contains(t, move.Summary, "Moved number "+n.Number+" to "+webco.Name)
	assert.Equal(t, "/clients/{id}/numbers/{number_id}/move", move.Route)

	assert.Equal(t, "admin", rows[1].Actor, "the default apikey username records as admin")
	assert.Equal(t, http.StatusNotFound, rows[1].Status)

	assert.Equal(t, "client.password", rows[2].Action)
	assert.NotContains(t, rows[2].Details, "hunter2")
	assert.Contains(t, rows[2].Details, "[redacted]")

	assert.Equal(t, "carrier.create", rows[3].Action)
	assert.NotContains(t, rows[3].Details, "tok-123")
	assert.Contains(t, rows[3].Details, `"profile_id":"p1"`, "ordinary fields are kept")
	for _, r := range rows {
		assert.NotContains(t, r.Details, testAdminKey)
	}

	// The endpoint: newest first, filters, cursor.
	var page struct {
		Entries      []AdminAuditLog `json:"entries"`
		NextBeforeID *uint           `json:"next_before_id"`
	}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/audit?client_id=1", &page))
	require.Len(t, page.Entries, 2)
	assert.Equal(t, rows[1].ID, page.Entries[0].ID)

	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/audit?outcome=failed", &page))
	require.NotEmpty(t, page.Entries)
	failedIDs := map[uint]bool{}
	for _, e := range page.Entries {
		assert.GreaterOrEqual(t, e.Status, 400)
		failedIDs[e.ID] = true
	}
	assert.True(t, failedIDs[rows[1].ID], "the failed move is listed")
	assert.False(t, failedIDs[rows[0].ID], "the successful move is not")

	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/audit?action=number", &page))
	assert.Len(t, page.Entries, 2)
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/audit?actor=dana", &page))
	assert.Len(t, page.Entries, 1)

	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/audit?limit=3", &page))
	require.Len(t, page.Entries, 3)
	require.NotNil(t, page.NextBeforeID)
	require.Equal(t, http.StatusOK, adminGet(t, gw, fmt.Sprintf("/admin/audit?before_id=%d", *page.NextBeforeID), &page))
	require.Len(t, page.Entries, 1)
	assert.Equal(t, rows[0].ID, page.Entries[0].ID)

	// Reading the log is not itself recorded.
	var count int64
	gw.DB.Model(&AdminAuditLog{}).Count(&count)
	assert.Equal(t, int64(4), count)

	// An edit that resubmits every field records only the one that changed.
	require.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodPut, "/clients/2/numbers/10",
		`{"carrier":"telnyx","tag":"reception","group":"","webhook":"","ignore_stop_cmd_sending":false}`, nil))
	var edit AdminAuditLog
	require.NoError(t, gw.DB.Order("id DESC").First(&edit).Error)
	assert.Equal(t, "number.update", edit.Action)
	assert.Equal(t, "Changed number "+n.Number+": tag", edit.Summary)
	assert.JSONEq(t, `{"tag":{"from":"front-desk","to":"reception"}}`, edit.Changes)
}

func TestAuditDiff(t *testing.T) {
	before := map[string]interface{}{"tag": "front-desk", "group": "main", "carrier": "telnyx", "webhook": "", "ignore_stop_cmd_sending": false, "password": "old"}
	body := map[string]interface{}{"tag": "reception", "group": "main", "carrier": "telnyx", "webhook": nil, "ignore_stop_cmd_sending": false, "password": "new", "brand_new": "x"}
	changed, changes := auditDiff(before, body)
	assert.ElementsMatch(t, []string{"tag", "password", "brand_new"}, mapKeys(changed))
	assert.Equal(t, map[string]interface{}{"from": "front-desk", "to": "reception"}, changes["tag"])
	assert.Equal(t, map[string]interface{}{"from": "[redacted]", "to": "[redacted]"}, changes["password"])
	_, hasFrom := changes["brand_new"].(map[string]interface{})["from"]
	assert.False(t, hasFrom, "unknown fields have no from value")
}

func mapKeys(m map[string]interface{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestAuditRedact(t *testing.T) {
	in := map[string]interface{}{
		"password": "p", "api_key": "k", "auth_token": "t", "account_sid": "s", "username": "u",
		"to_client_id": 2.0, "nested": map[string]interface{}{"secret": "x", "name": "n"}, "empty_password": "",
	}
	out := auditRedact(in).(map[string]interface{})
	for _, k := range []string{"password", "api_key", "auth_token", "account_sid"} {
		assert.Equal(t, "[redacted]", out[k], k)
	}
	assert.Equal(t, "u", out["username"])
	assert.Equal(t, 2.0, out["to_client_id"])
	assert.Equal(t, "[redacted]", out["nested"].(map[string]interface{})["secret"])
	assert.Equal(t, "n", out["nested"].(map[string]interface{})["name"])
	assert.Equal(t, "", out["empty_password"], "an empty secret stays visibly empty")
}

func TestPG_CarrierCreateValidationAndReassign(t *testing.T) {
	gw := newPGGateway(t)
	require.NoError(t, gw.migrateSchema())
	gw.EncryptionKey = "0123456789abcdef0123456789abcdef"

	// Rejected before anything is saved, so later reloads keep working.
	for _, body := range []string{
		`{"name":"bw","type":"bandwidth","username":"u","password":"p"}`,
		`{"name":"tw","type":"twilio","password":"p"}`,
		`{"name":"tx","type":"telnyx","username":"u"}`,
	} {
		assert.Equal(t, http.StatusBadRequest, adminDo(t, gw, http.MethodPost, "/carriers", body, nil), body)
	}
	var count int64
	gw.DB.Model(&Carrier{}).Count(&count)
	assert.Zero(t, count, "nothing saved for invalid carriers")

	// Telnyx needs no username.
	require.Equal(t, http.StatusCreated, adminDo(t, gw, http.MethodPost, "/carriers", `{"name":"old","type":"telnyx","password":"KEY1"}`, nil))
	require.Equal(t, http.StatusCreated, adminDo(t, gw, http.MethodPost, "/carriers", `{"name":"new","type":"telnyx","password":"KEY2"}`, nil))
	require.NoError(t, gw.reloadCarriers())
	var oldC Carrier
	require.NoError(t, gw.DB.Where("name = ?", "old").First(&oldC).Error)

	c := &Client{ID: 1, Username: "acme", Name: "Acme", Type: "legacy", Password: "x"}
	require.NoError(t, gw.DB.Omit("Numbers", "Settings").Create(c).Error)
	nums := []ClientNumber{{ClientID: 1, Number: "15550001", Carrier: "old"}, {ClientID: 1, Number: "15550002", Carrier: "old"}, {ClientID: 1, Number: "15550003", Carrier: "new"}}
	require.NoError(t, gw.DB.Create(&nums).Error)
	c.Numbers = nums
	gw.Clients["acme"] = c
	for i := range nums {
		n := nums[i]
		gw.Numbers[n.Number] = &n
	}

	// Delete is refused while numbers use it.
	assert.Equal(t, http.StatusConflict, adminDo(t, gw, http.MethodDelete, fmt.Sprintf("/carriers/%d", oldC.ID), "", nil))

	path := fmt.Sprintf("/carriers/%d/reassign", oldC.ID)
	assert.Equal(t, http.StatusNotFound, adminDo(t, gw, http.MethodPost, path, `{"to":"nope"}`, nil))
	assert.Equal(t, http.StatusBadRequest, adminDo(t, gw, http.MethodPost, path, `{"to":"old"}`, nil))
	var out struct {
		Moved int64 `json:"moved"`
	}
	require.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodPost, path, `{"to":"new"}`, &out))
	assert.Equal(t, int64(2), out.Moved)
	for _, n := range c.Numbers {
		assert.Equal(t, "new", n.Carrier)
		assert.Equal(t, "new", gw.Numbers[n.Number].Carrier)
	}
	var left int64
	gw.DB.Model(&ClientNumber{}).Where("carrier = ?", "old").Count(&left)
	assert.Zero(t, left)

	// Now it can go.
	assert.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodPost, "/carriers/reload", "", nil))
	assert.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodDelete, fmt.Sprintf("/carriers/%d", oldC.ID), "", nil))

	var audit AdminAuditLog
	require.NoError(t, gw.DB.Where("action = ?", "carrier.reassign").Order("id DESC").First(&audit).Error)
	assert.Equal(t, "Moved all numbers from carrier old to new", audit.Summary)
}

func TestPG_AdminNumberCheck(t *testing.T) {
	gw := newPGGateway(t)
	require.NoError(t, gw.migrateSchema())
	gw.AutoReplyEnabled = true

	type check struct{ Key, Direction, Level, Title string }
	type result struct {
		Assigned  bool              `json:"assigned"`
		Summary   map[string]string `json:"summary"`
		Checks    []check           `json:"checks"`
		OptedOut  []map[string]any  `json:"opted_out"`
		Failovers []failoverState   `json:"failovers"`
		Messages  []map[string]any  `json:"messages"`
	}
	level := func(r result, key string) string {
		for _, c := range r.Checks {
			if c.Key == key {
				return c.Level
			}
		}
		return ""
	}

	var r result
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/numbers/+1%20(555)%20999-0000/check", &r))
	assert.False(t, r.Assigned)
	assert.Equal(t, "critical", r.Summary["inbound"])
	assert.Equal(t, http.StatusBadRequest, adminGet(t, gw, "/admin/numbers/123/check", nil))

	// A web client with no webhook, auto-reply on, and a hit daily limit.
	web := &Client{ID: 1, Username: "webco", Name: "Web Co", Type: "web", Password: "x",
		Settings: &ClientSettings{ClientID: 1, SMSDailyLimit: 2}}
	require.NoError(t, gw.DB.Omit("Numbers").Create(web).Error)
	wn := ClientNumber{ClientID: 1, Number: "15550100", Carrier: "ghost",
		Settings: &NumberSettings{AutoReplyEnabled: true, AutoReplyMessage: "closed"}}
	require.NoError(t, gw.DB.Create(&wn).Error)
	web.Numbers = []ClientNumber{wn}
	gw.Clients["webco"] = web

	now := time.Now()
	recs := []MsgRecordDBItem{
		{ClientID: 1, From: "15550100", To: "15551111", ReceivedTimestamp: now, Type: "sms", Direction: "outbound", Status: MsgStatusSent},
		{ClientID: 1, From: "15550100", To: "15552222", ReceivedTimestamp: now, Type: "sms", Direction: "outbound", Status: MsgStatusDelivered},
		{ClientID: 1, From: "15550100", To: "15553333", ReceivedTimestamp: now, Type: "sms", Direction: "outbound",
			Status: MsgStatusFailed, StatusReason: "blocked: recipient has opted out (STOP)"},
	}
	require.NoError(t, gw.DB.Create(&recs).Error)

	r = result{}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/numbers/15550100/check", &r))
	assert.True(t, r.Assigned)
	assert.Equal(t, "critical", level(r, "endpoint"), "no webhook")
	assert.Equal(t, "warn", level(r, "auto_reply"))
	assert.Equal(t, "critical", level(r, "carrier"), "unknown carrier")
	assert.Equal(t, "critical", level(r, "limit_sms_daily"), "2 of 2 used; the STOP failure doesn't count")
	assert.Equal(t, "warn", level(r, "stop"))
	require.Len(t, r.OptedOut, 1)
	assert.Equal(t, "15553333", r.OptedOut[0]["number"])
	assert.Len(t, r.Messages, 3)
	assert.Equal(t, "critical", r.Checks[0].Level, "problems first")

	// A PBX client that's offline with one offline failover.
	pbx := &Client{ID: 2, Username: "pbx", Name: "PBX", Type: "legacy", Password: "x",
		Failovers: []ClientFailover{{PrimaryClientID: 2, FallbackClientID: 3, Priority: 1, Enabled: true}}}
	backup := &Client{ID: 3, Username: "backup", Name: "Backup", Type: "legacy", Password: "x", Address: "10.0.0.9"}
	gw.Clients["pbx"], gw.Clients["backup"] = pbx, backup
	pbx.Numbers = []ClientNumber{{ID: 50, ClientID: 2, Number: "15550200"}}

	r = result{}
	require.Equal(t, http.StatusOK, adminGet(t, gw, "/admin/numbers/15550200/check", &r))
	assert.Equal(t, "critical", level(r, "endpoint"), "offline, failover offline too")
	assert.Equal(t, "critical", level(r, "mm4"), "no address")
	assert.Equal(t, "critical", level(r, "carrier"), "no carrier")
	require.Len(t, r.Failovers, 1)
	assert.Equal(t, "Backup", r.Failovers[0].Name)
	assert.False(t, r.Failovers[0].Online)
}

func TestPG_AdminTestWebhookAndSend(t *testing.T) {
	gw := newPGGateway(t)
	require.NoError(t, gw.migrateSchema())
	gw.Router = &Router{gateway: gw, ClientMsgChan: make(chan MsgQueueItem, 1)}

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
		w.Write([]byte("POST only"))
	}))
	defer hook.Close()

	c := &Client{ID: 1, Username: "webco", Name: "Web Co", Type: "web", Password: "x",
		Settings: &ClientSettings{ClientID: 1, DefaultWebhook: hook.URL}}
	c.Numbers = []ClientNumber{{ID: 5, ClientID: 1, Number: "15550100"}, {ID: 6, ClientID: 1, Number: "15550101", WebHook: "http://127.0.0.1:1/x"}}
	gw.Clients["webco"] = c

	var r map[string]interface{}
	require.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodPost, "/admin/test/webhook", `{"client_id":1,"number":"15550100"}`, &r))
	assert.Equal(t, true, r["reachable"])
	assert.Equal(t, float64(405), r["status_code"])
	assert.Equal(t, "client", r["source"])
	assert.Equal(t, "POST only", r["body"])

	r = nil
	require.Equal(t, http.StatusOK, adminDo(t, gw, http.MethodPost, "/admin/test/webhook", `{"client_id":1,"number":"+1 555 0101"}`, &r))
	assert.Equal(t, false, r["reachable"], "the number's own webhook is used, and it refuses connections")
	assert.Equal(t, "number", r["source"])
	assert.Contains(t, r["error"], "refused")
	assert.Equal(t, http.StatusNotFound, adminDo(t, gw, http.MethodPost, "/admin/test/webhook", `{"client_id":9}`, nil))

	// Test send: validated, then queued for the router like a client send.
	for _, body := range []string{
		`{"from":"15559999","to":"6045550000","text":"hi"}`,
		`{"from":"15550100","to":"12","text":"hi"}`,
		`{"from":"15550100","to":"6045550000","text":"  "}`,
	} {
		assert.Equal(t, http.StatusBadRequest, adminDo(t, gw, http.MethodPost, "/admin/test/send", body, nil), body)
	}
	r = nil
	require.Equal(t, http.StatusAccepted, adminDoAs(t, gw, "Dana", http.MethodPost, "/admin/test/send", `{"from":"15550100","to":"(604) 555-0000","text":"Test from the gateway"}`, &r))
	item := <-gw.Router.ClientMsgChan
	assert.Equal(t, "15550100", item.From)
	assert.Equal(t, "+16045550000", item.To)
	assert.Equal(t, "Test from the gateway", item.message)
	assert.Equal(t, r["log_id"], item.LogID)

	var audit []AdminAuditLog
	require.NoError(t, gw.DB.Where("action = ? AND status < 400", "test.send").Find(&audit).Error)
	require.Len(t, audit, 1)
	assert.Equal(t, "Dana", audit[0].Actor)
	require.NotNil(t, audit[0].ClientID)
	assert.Equal(t, uint(1), *audit[0].ClientID)
	var pings int64
	gw.DB.Model(&AdminAuditLog{}).Where("action = ? AND client_id = ?", "test.webhook", 1).Count(&pings)
	assert.Equal(t, int64(2), pings)
}

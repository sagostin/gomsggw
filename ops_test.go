package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kataras/iris/v12"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpsState_NilReceiverIsSafe(t *testing.T) {
	var o *OpsState
	o.AddEvent(OpsEvent{Message: "x"})
	o.CarrierSuccess("telnyx")
	o.CarrierFailure("telnyx", errors.New("boom"))
	o.RetryStarted()
	o.RetryDone()
	assert.Empty(t, o.Events(OpsEventFilter{}))
	assert.Empty(t, o.CarrierSnapshot())
	assert.Equal(t, int64(0), o.Retrying())
}

func TestOpsState_EventsNewestFirstAndRingWraps(t *testing.T) {
	o := NewOpsState()
	for i := 1; i <= opsEventCapacity+10; i++ {
		o.AddEvent(OpsEvent{Message: fmt.Sprint(i)})
	}
	got := o.Events(OpsEventFilter{Limit: opsEventCapacity})
	require.Len(t, got, opsEventCapacity, "ring keeps only the last capacity events")
	assert.Equal(t, fmt.Sprint(opsEventCapacity+10), got[0].Message, "newest first")
	assert.Equal(t, "11", got[len(got)-1].Message, "oldest 10 were overwritten")
}

func TestOpsState_EventFilters(t *testing.T) {
	o := NewOpsState()
	o.AddEvent(OpsEvent{Level: OpsLevelError, Category: OpsCategoryMessage, ClientID: 1, LogID: "a"})
	o.AddEvent(OpsEvent{Level: OpsLevelWarn, Category: OpsCategorySession, ClientID: 2})
	o.AddEvent(OpsEvent{Level: OpsLevelError, Category: OpsCategoryCarrier, ClientID: 2, LogID: "b"})

	assert.Len(t, o.Events(OpsEventFilter{Level: OpsLevelError}), 2)
	assert.Len(t, o.Events(OpsEventFilter{Category: OpsCategorySession}), 1)
	assert.Len(t, o.Events(OpsEventFilter{ClientID: 2}), 2)
	assert.Len(t, o.Events(OpsEventFilter{LogID: "a"}), 1)
	assert.Len(t, o.Events(OpsEventFilter{SinceID: 2}), 1, "since_id returns only newer events")
}

func TestOpsState_SubscribeReceivesNewEvents(t *testing.T) {
	o := NewOpsState()
	ch, stop := o.Subscribe()
	o.AddEvent(OpsEvent{Message: "hello"})
	select {
	case e := <-ch:
		assert.Equal(t, "hello", e.Message)
		assert.NotZero(t, e.ID)
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive event")
	}
	stop()
	o.AddEvent(OpsEvent{Message: "after stop"}) // must not block or panic
}

func TestCarrierHealthStatus(t *testing.T) {
	o := NewOpsState()
	assert.Equal(t, "down", carrierHealthStatus(CarrierHealth{}, false))
	assert.Equal(t, "idle", carrierHealthStatus(CarrierHealth{}, true))

	o.CarrierSuccess("c")
	assert.Equal(t, "ok", carrierHealthStatus(o.CarrierSnapshot()[0], true))

	time.Sleep(time.Millisecond)
	o.CarrierFailure("c", errors.New("401 unauthorized"))
	h := o.CarrierSnapshot()[0]
	assert.Equal(t, "degraded", carrierHealthStatus(h, true), "latest send failed")
	assert.Equal(t, "401 unauthorized", h.LastError)
	assert.Equal(t, uint64(1), h.Successes)
	assert.Equal(t, uint64(1), h.Failures)
}

func newRecordingRouter() (*Router, *Gateway) {
	r, gw := newTestRouter(4)
	gw.MsgRecordChan = make(chan MsgRecord, 16)
	gw.Ops = NewOpsState()
	return r, gw
}

func drainRecords(gw *Gateway) []MsgRecord {
	var out []MsgRecord
	for {
		select {
		case r := <-gw.MsgRecordChan:
			out = append(out, r)
		default:
			return out
		}
	}
}

func TestBuildRecords_ClientToClient(t *testing.T) {
	from := &Client{ID: 1, Type: "legacy"}
	to := &Client{ID: 2, Type: "web"}
	m := &MsgQueueItem{Type: MsgQueueItemType.SMS, message: "hi", From: "+15550001", To: "+15550002", LogID: "L"}

	recs := buildRecords(m, deliveryCtx{from: from, to: to, deliveryMethod: "webhook"}, MsgStatusSent, "")
	require.Len(t, recs, 2)
	assert.Equal(t, uint(1), recs[0].ClientID)
	assert.Equal(t, "outbound", recs[0].Direction)
	assert.Equal(t, uint(2), recs[1].ClientID)
	assert.Equal(t, "inbound", recs[1].Direction)
	for _, r := range recs {
		assert.True(t, r.Internal)
		assert.Equal(t, "legacy", r.FromClientType)
		assert.Equal(t, "web", r.ToClientType)
		assert.Equal(t, "", r.Carrier, "client-to-client has no carrier")
		assert.Equal(t, 1, r.TotalSegments)
		assert.Equal(t, 2, r.OriginalBytesLength)
	}
}

func TestBuildRecords_CarrierInboundAndOutbound(t *testing.T) {
	cl := &Client{ID: 7, Type: ""}
	in := &MsgQueueItem{Type: MsgQueueItemType.MMS, SourceCarrier: "telnyx", OriginalSizeBytes: 900}
	recs := buildRecords(in, deliveryCtx{to: cl, deliveryMethod: "mm4"}, MsgStatusSent, "")
	require.Len(t, recs, 1)
	assert.Equal(t, "inbound", recs[0].Direction)
	assert.Equal(t, "telnyx", recs[0].Carrier)
	assert.Equal(t, "carrier", recs[0].FromClientType)
	assert.Equal(t, "legacy", recs[0].ToClientType, "empty client type means legacy")
	assert.Equal(t, 900, recs[0].OriginalSizeBytes)

	out := &MsgQueueItem{Type: MsgQueueItemType.SMS, message: "x"}
	recs = buildRecords(out, deliveryCtx{from: cl, carrier: "twilio", carrierMsgID: "SM1", deliveryMethod: "carrier_api"}, MsgStatusSent, "")
	require.Len(t, recs, 1)
	assert.Equal(t, "outbound", recs[0].Direction)
	assert.Equal(t, "twilio", recs[0].Carrier)
	assert.Equal(t, "carrier", recs[0].ToClientType)
	assert.Equal(t, "SM1", recs[0].CarrierMsgID)
}

func TestBuildRecords_SenderOnlySkipsRecipient(t *testing.T) {
	recs := buildRecords(&MsgQueueItem{Type: MsgQueueItemType.SMS},
		deliveryCtx{from: &Client{ID: 1}, to: &Client{ID: 2}, senderOnly: true}, MsgStatusRejected, "limit")
	require.Len(t, recs, 1)
	assert.Equal(t, uint(1), recs[0].ClientID)
	assert.Equal(t, MsgStatusRejected, recs[0].Status)
	assert.Equal(t, "limit", recs[0].StatusReason)
}

func TestRecordOutcome_FailureAddsEvent(t *testing.T) {
	r, gw := newRecordingRouter()
	m := &MsgQueueItem{Type: MsgQueueItemType.SMS, LogID: "L1", From: "+1555"}
	r.recordOutcome(m, deliveryCtx{from: &Client{ID: 3, Username: "acme"}}, MsgStatusFailed, "no carrier")

	recs := drainRecords(gw)
	require.Len(t, recs, 1)
	assert.Equal(t, MsgStatusFailed, recs[0].Status)

	evs := gw.Ops.Events(OpsEventFilter{})
	require.Len(t, evs, 1)
	assert.Equal(t, OpsLevelError, evs[0].Level)
	assert.Equal(t, "L1", evs[0].LogID)
	assert.Equal(t, "acme", evs[0].Client)
	assert.Contains(t, evs[0].Message, "no carrier")
}

func TestRecordOutcome_SentAddsNoEvent(t *testing.T) {
	r, gw := newRecordingRouter()
	r.recordOutcome(&MsgQueueItem{}, deliveryCtx{from: &Client{ID: 3}}, MsgStatusSent, "")
	assert.Len(t, drainRecords(gw), 1)
	assert.Empty(t, gw.Ops.Events(OpsEventFilter{}))
}

func TestRetryOrFail_ExhaustedRecordsFailure(t *testing.T) {
	r, gw := newRecordingRouter()
	m := &MsgQueueItem{Type: MsgQueueItemType.SMS, Delivery: &MsgQueueDelivery{RetryCount: 3}}
	gaveUp := r.retryOrFail(m, "SMPP send failed", r.ClientMsgChan, deliveryCtx{to: &Client{ID: 9}})

	assert.True(t, gaveUp)
	recs := drainRecords(gw)
	require.Len(t, recs, 1)
	assert.Equal(t, MsgStatusFailed, recs[0].Status)
	assert.Equal(t, "SMPP send failed (gave up after 3 retries)", recs[0].StatusReason)
	assert.Equal(t, int64(0), gw.Ops.Retrying())
	assert.Empty(t, r.ClientMsgChan, "an exhausted message is not re-queued")
}

func TestRetryOrFail_BounceMessagesFailWithoutRetry(t *testing.T) {
	r, gw := newRecordingRouter()
	m := &MsgQueueItem{Delivery: &MsgQueueDelivery{RetryCount: 666}}
	gaveUp := r.retryOrFail(m, "webhook delivery failed", r.ClientMsgChan, deliveryCtx{to: &Client{ID: 9}})

	assert.False(t, gaveUp, "bounces must not trigger another bounce")
	recs := drainRecords(gw)
	require.Len(t, recs, 1)
	assert.Equal(t, MsgStatusFailed, recs[0].Status)
	assert.Equal(t, 0, retryCountOf(recs[0].MsgQueueItem), "666 sentinel is not a retry count")
}

func TestNumberVariants(t *testing.T) {
	assert.Equal(t, []string{"+15551234", "15551234"}, numberVariants("+15551234"))
	assert.Equal(t, []string{"+15551234", "15551234"}, numberVariants("15551234"))
}

func TestCarrierStatusMapping(t *testing.T) {
	assert.Equal(t, MsgStatusDelivered, telnyxFinalStatus("delivered"))
	assert.Equal(t, MsgStatusFailed, telnyxFinalStatus("delivery_failed"))
	assert.Equal(t, MsgStatusFailed, telnyxFinalStatus("sending_failed"))
	assert.Equal(t, "", telnyxFinalStatus("delivery_unconfirmed"))

	assert.Equal(t, MsgStatusDelivered, twilioFinalStatus("delivered"))
	assert.Equal(t, MsgStatusFailed, twilioFinalStatus("undelivered"))
	assert.Equal(t, MsgStatusFailed, twilioFinalStatus("failed"))
	assert.Equal(t, "", twilioFinalStatus("sent"))
	assert.Equal(t, "", twilioFinalStatus("queued"))
}

func TestTelnyxErrorReason(t *testing.T) {
	assert.Equal(t, "carrier: delivery_failed", telnyxErrorReason("delivery_failed", nil))
	errs := []interface{}{map[string]interface{}{"code": "40008", "title": "Undeliverable"}}
	assert.Equal(t, "carrier: delivery_failed: 40008 Undeliverable", telnyxErrorReason("delivery_failed", errs))
}

func TestCarrierStatusCallbackURL(t *testing.T) {
	t.Setenv("SERVER_ADDRESS", "")
	assert.Equal(t, "", carrierStatusCallbackURL(&Carrier{UUID: "u1"}))
	t.Setenv("SERVER_ADDRESS", "https://gw.example.com/")
	assert.Equal(t, "https://gw.example.com/inbound/u1", carrierStatusCallbackURL(&Carrier{UUID: "u1"}))
	assert.Equal(t, "", carrierStatusCallbackURL(nil))
}

func TestAdminEventStream_DeliversFilteredEvents(t *testing.T) {
	t.Setenv("API_KEY", "k")
	gw := &Gateway{LogManager: NewLogManager(NewLokiClient("", "", ""), false), Ops: NewOpsState()}
	app := iris.New()
	SetupAdminRoutes(app, gw)
	require.NoError(t, app.Build())
	srv := httptest.NewServer(app)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin/events/stream?level=error", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("apikey:k")))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.True(t, strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream"))

	reader := bufio.NewReader(resp.Body)
	line, _ := reader.ReadString('\n')
	require.Equal(t, ": connected\n", line, "subscribed before reading")

	gw.Ops.AddEvent(OpsEvent{Level: OpsLevelWarn, Message: "filtered out"})
	gw.Ops.AddEvent(OpsEvent{Level: OpsLevelError, Message: "boom"})

	var data string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && data == "" {
		l, err := reader.ReadString('\n')
		require.NoError(t, err)
		if strings.HasPrefix(l, "data: ") {
			data = strings.TrimPrefix(strings.TrimSpace(l), "data: ")
		}
	}
	var e OpsEvent
	require.NoError(t, json.Unmarshal([]byte(data), &e))
	assert.Equal(t, "boom", e.Message, "warn event was filtered; first data is the error")
}

func TestReplaceCarrierRoutes_KeepsOtherRoutes(t *testing.T) {
	r := &Router{}
	r.AddRoute("other", "x", nil)
	r.AddRoute("carrier", "telnyx", nil)
	r.ReplaceCarrierRoutes(map[string]CarrierHandler{"twilio": &TwilioHandler{BaseCarrierHandler: BaseCarrierHandler{name: "twilio"}}})

	assert.NotNil(t, r.findRouteByName("other", "x"))
	assert.Nil(t, r.findRouteByName("carrier", "telnyx"), "stale carrier route removed")
	assert.NotNil(t, r.findRouteByName("carrier", "twilio"))
}

func TestOpsEventFilterMatches(t *testing.T) {
	e := OpsEvent{Level: OpsLevelWarn, Category: OpsCategoryMessage, ClientID: 1, ToClientID: 2,
		Carrier: "telnyx", Number: "15550100", Peer: "+16045550000", Client: "acme", Message: "SMS retry 1 scheduled", LogID: "abc"}
	yes := []OpsEventFilter{
		{}, {MinLevel: OpsLevelWarn}, {MinLevel: OpsLevelInfo}, {ClientID: 2}, {Carrier: "telnyx"},
		{Number: "0100"}, {Number: "16045550000"}, {Query: "RETRY"}, {Query: "acme"},
	}
	no := []OpsEventFilter{
		{MinLevel: OpsLevelError}, {ClientID: 3}, {Carrier: "twilio"}, {Number: "9999"}, {Query: "delivered"}, {Level: OpsLevelInfo},
	}
	for _, f := range yes {
		assert.True(t, f.matches(e), "%+v", f)
	}
	for _, f := range no {
		assert.False(t, f.matches(e), "%+v", f)
	}
}

func TestOpsPublishIsLiveOnly(t *testing.T) {
	o := NewOpsState()
	o.Publish(OpsEvent{Message: "nobody listening"})
	assert.False(t, o.HasSubscribers())
	ch, stop := o.Subscribe()
	defer stop()
	assert.True(t, o.HasSubscribers())
	o.AddEvent(OpsEvent{Message: "stored"})
	o.Publish(OpsEvent{Message: "live", Traffic: true})
	first, second := <-ch, <-ch
	assert.Equal(t, "stored", first.Message)
	assert.Equal(t, "live", second.Message)
	assert.Greater(t, second.ID, first.ID)
	got := o.Events(OpsEventFilter{})
	require.Len(t, got, 1, "published events aren't kept")
	assert.Equal(t, "stored", got[0].Message)
}

func TestRecordOutcomePublishesTraffic(t *testing.T) {
	gw := &Gateway{Ops: NewOpsState(), MsgRecordChan: make(chan MsgRecord, 8)}
	r := &Router{gateway: gw}
	ch, stop := gw.Ops.Subscribe()
	defer stop()
	from := &Client{ID: 1, Username: "a"}
	to := &Client{ID: 2, Username: "b"}
	m := &MsgQueueItem{LogID: "L1", From: "15550100", To: "15550200", Type: MsgQueueItemType.SMS}
	r.recordOutcome(m, deliveryCtx{from: from, to: to, deliveryMethod: "smpp"}, MsgStatusSent, "")
	e := <-ch
	assert.True(t, e.Traffic)
	assert.Equal(t, "SMS sent to the PBX (SMPP)", e.Message)
	assert.Equal(t, uint(1), e.ClientID)
	assert.Equal(t, uint(2), e.ToClientID)
	assert.Equal(t, "15550200", e.Peer)
	assert.Empty(t, gw.Ops.Events(OpsEventFilter{}))
}

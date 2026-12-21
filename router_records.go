package main

import (
	"fmt"
	"strings"
)

// deliveryCtx describes one delivery attempt for building msg_records rows.
type deliveryCtx struct {
	from *Client // sending client; nil when the message came from a carrier
	to   *Client // receiving client; nil when the message goes out to a carrier

	deliveryMethod   string // "smpp" | "mm4" | "webhook" | "carrier_api"
	carrier          string // outbound carrier name (only when to == nil)
	carrierMsgID     string // carrier's message ID for delivery reports
	failoverClientID *uint  // client that received it via failover

	// senderOnly records just the sender's (outbound) row. Use it for
	// messages refused before delivery was attempted, which the recipient
	// never saw.
	senderOnly bool
}

func (d deliveryCtx) toClientType() string {
	if d.to == nil {
		return "carrier"
	}
	if d.to.Type == "web" {
		return "web"
	}
	return "legacy"
}

// buildRecords returns the msg_records rows for an attempt: an outbound row
// for the sending client and an inbound row for the receiving client.
func buildRecords(m *MsgQueueItem, d deliveryCtx, status, reason string) []MsgRecord {
	base := MsgRecord{
		MsgQueueItem:     *m,
		Internal:         d.from != nil && d.to != nil,
		FromClientType:   "carrier",
		ToClientType:     d.toClientType(),
		DeliveryMethod:   d.deliveryMethod,
		SourceIP:         m.SourceIP,
		Status:           status,
		StatusReason:     reason,
		CarrierMsgID:     d.carrierMsgID,
		FailoverClientID: d.failoverClientID,
	}
	if d.from != nil {
		base.FromClientType = d.from.Type
	}
	switch m.Type {
	case MsgQueueItemType.SMS:
		base.Encoding = GetSMSEncoding(m.message)
		base.TotalSegments = GetSMSSegmentCount(m.message)
		base.OriginalBytesLength = len([]byte(m.message))
	case MsgQueueItemType.MMS:
		base.MediaCount = len(m.files)
		base.OriginalSizeBytes = m.OriginalSizeBytes
	}

	var out []MsgRecord
	if d.from != nil {
		r := base
		r.ClientID = d.from.ID
		r.Direction = "outbound"
		if d.to == nil {
			r.Carrier = d.carrier
		}
		out = append(out, r)
	}
	if d.to != nil && !d.senderOnly {
		r := base
		r.ClientID = d.to.ID
		r.Direction = "inbound"
		if d.from == nil {
			r.Carrier = m.SourceCarrier
		}
		out = append(out, r)
	}
	return out
}

// recordOutcome writes msg_records rows for an attempt and, for failures,
// adds an event to the live ops feed.
func (router *Router) recordOutcome(m *MsgQueueItem, d deliveryCtx, status, reason string) {
	for _, r := range buildRecords(m, d, status, reason) {
		router.gateway.MsgRecordChan <- r
	}
	if status == MsgStatusSent || status == MsgStatusDelivered {
		if router.gateway.Ops.HasSubscribers() {
			e := messageEvent(m, d, OpsLevelInfo, trafficText(m, d, status))
			e.Traffic = true
			router.gateway.Ops.Publish(e)
		}
		return
	}
	if status == MsgStatusFailed || status == MsgStatusRejected {
		level := OpsLevelError
		if status == MsgStatusRejected {
			level = OpsLevelWarn
		}
		router.gateway.Ops.AddEvent(messageEvent(m, d, level, fmt.Sprintf("%s %s: %s", strings.ToUpper(string(m.Type)), status, reason)))
	}
}

// retryOrFail schedules another attempt for m, or records it as failed once
// retries are used up. It returns true when the message was given up on
// (the caller may then notify the sender).
func (router *Router) retryOrFail(m *MsgQueueItem, reason string, retryChan chan MsgQueueItem, d deliveryCtx) bool {
	// One-shot bounce messages are never retried; Retry() drops them silently.
	if m.Delivery != nil && m.Delivery.RetryCount == 666 {
		router.recordOutcome(m, d, MsgStatusFailed, reason)
		return false
	}

	ops := router.gateway.Ops
	willRetry := m.Delivery == nil || m.Delivery.RetryCount < 3 // mirrors Retry()
	if willRetry {
		attempt := 1
		if m.Delivery != nil {
			attempt = m.Delivery.RetryCount + 1
		}
		ops.AddEvent(messageEvent(m, d, OpsLevelWarn, fmt.Sprintf("%s retry %d scheduled: %s", strings.ToUpper(string(m.Type)), attempt, reason)))
		ops.RetryStarted()
		defer ops.RetryDone()
	}

	// Retry sleeps before re-queueing, or returns true at once when out of retries.
	if m.Retry(reason, retryChan) {
		router.recordOutcome(m, d, MsgStatusFailed, fmt.Sprintf("%s (gave up after %d retries)", reason, retryCountOf(*m)))
		return true
	}
	return false
}

// messageEvent builds an ops event about m, attributed to the client the
// failure matters to most (the sender, else the recipient).
func messageEvent(m *MsgQueueItem, d deliveryCtx, level, msg string) OpsEvent {
	e := OpsEvent{
		Level:    level,
		Category: OpsCategoryMessage,
		Message:  msg,
		LogID:    m.LogID,
		Number:   m.From,
		Carrier:  d.carrier,
	}
	switch {
	case d.from != nil:
		e.ClientID, e.Client = d.from.ID, d.from.Username
	case d.to != nil:
		e.ClientID, e.Client, e.Number = d.to.ID, d.to.Username, m.To
	}
	if e.Carrier == "" {
		e.Carrier = m.SourceCarrier
	}
	if e.Number == m.From {
		e.Peer = m.To
	} else {
		e.Peer = m.From
	}
	if d.from != nil && d.to != nil {
		e.ToClientID = d.to.ID
	}
	return e
}

var trafficMethodLabel = map[string]string{
	"smpp": "to the PBX (SMPP)", "mm4": "to the PBX (MM4)", "webhook": "to the webhook", "carrier_api": "to the carrier",
}

// trafficText describes a successful hand-off for the live feed.
func trafficText(m *MsgQueueItem, d deliveryCtx, status string) string {
	how := trafficMethodLabel[d.deliveryMethod]
	if how == "" {
		how = "on"
	}
	if d.deliveryMethod == "carrier_api" && d.carrier != "" {
		how = "to " + d.carrier
	}
	verb := "sent"
	if status == MsgStatusDelivered {
		verb = "delivered"
	}
	s := fmt.Sprintf("%s %s %s", strings.ToUpper(string(m.Type)), verb, how)
	if d.failoverClientID != nil {
		s += " via failover"
	}
	return s
}

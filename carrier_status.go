package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

// carrierStatusRetryDelays covers the race where a delivery report arrives
// before the record (written asynchronously via MsgRecordChan) is in the DB.
var carrierStatusRetryDelays = []time.Duration{0, 2 * time.Second, 5 * time.Second, 15 * time.Second}

// ApplyCarrierStatus updates the record(s) matching a carrier message ID with
// a final delivery status from a carrier delivery report. It returns
// immediately; the update runs in the background.
func (gateway *Gateway) ApplyCarrierStatus(carrier, carrierMsgID, status, reason string) {
	if gateway == nil || carrierMsgID == "" || status == "" {
		return
	}
	gateway.Ops.CarrierStatusCallback(carrier)

	go func() {
		for _, delay := range carrierStatusRetryDelays {
			time.Sleep(delay)
			if gateway.DB == nil {
				return
			}
			res := gateway.DB.Model(&MsgRecordDBItem{}).
				Where("carrier_msg_id = ?", carrierMsgID).
				Updates(map[string]interface{}{"status": status, "status_reason": reason})
			if res.Error != nil {
				gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
					"Carrier.Status", "UpdateError", logrus.ErrorLevel,
					map[string]interface{}{"carrier": carrier, "carrierMsgID": carrierMsgID}, res.Error,
				))
				return
			}
			if res.RowsAffected > 0 {
				if status == MsgStatusDelivered && gateway.Ops.HasSubscribers() {
					var rec MsgRecordDBItem
					gateway.DB.Where("carrier_msg_id = ?", carrierMsgID).First(&rec)
					gateway.Ops.Publish(OpsEvent{
						Level: OpsLevelInfo, Category: OpsCategoryCarrier, Traffic: true,
						Message:  fmt.Sprintf("%s delivered to the handset (carrier report)", strings.ToUpper(rec.Type)),
						LogID:    rec.LogID,
						ClientID: rec.ClientID,
						Carrier:  carrier,
						Number:   rec.From,
						Peer:     rec.To,
					})
				}
				if status == MsgStatusFailed {
					var rec MsgRecordDBItem
					gateway.DB.Where("carrier_msg_id = ?", carrierMsgID).First(&rec)
					gateway.Ops.AddEvent(OpsEvent{
						Level: OpsLevelError, Category: OpsCategoryCarrier,
						Message:  fmt.Sprintf("%s undelivered (carrier report): %s", rec.Type, reason),
						LogID:    rec.LogID,
						ClientID: rec.ClientID,
						Carrier:  carrier,
						Number:   rec.From,
					})
				}
				return
			}
		}
		// Not ours (e.g. sent outside the gateway) or the record was never written.
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"Carrier.Status", "NoMatchingRecord", logrus.DebugLevel,
			map[string]interface{}{"carrier": carrier, "carrierMsgID": carrierMsgID, "status": status},
		))
	}()
}

// telnyxFinalStatus maps a Telnyx message.finalized recipient status to a
// MsgStatus. Empty means "not a final outcome we track".
func telnyxFinalStatus(s string) string {
	switch strings.ToLower(s) {
	case "delivered":
		return MsgStatusDelivered
	case "sending_failed", "delivery_failed":
		return MsgStatusFailed
	}
	return "" // e.g. delivery_unconfirmed: leave as sent
}

// telnyxErrorReason flattens Telnyx's errors array into a short reason.
func telnyxErrorReason(status string, errs []interface{}) string {
	if len(errs) == 0 {
		return "carrier: " + status
	}
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		if m, ok := e.(map[string]interface{}); ok {
			code, _ := m["code"].(string)
			title, _ := m["title"].(string)
			detail, _ := m["detail"].(string)
			p := strings.TrimSpace(strings.Join(nonEmpty(code, title, detail), " "))
			if p != "" {
				parts = append(parts, p)
				continue
			}
		}
		b, _ := json.Marshal(e)
		parts = append(parts, string(b))
	}
	return "carrier: " + status + ": " + strings.Join(parts, "; ")
}

// twilioFinalStatus maps a Twilio MessageStatus to a MsgStatus. Empty means
// "not a final outcome we track" (queued, sending, sent, ...).
func twilioFinalStatus(s string) string {
	switch strings.ToLower(s) {
	case "delivered":
		return MsgStatusDelivered
	case "undelivered", "failed":
		return MsgStatusFailed
	}
	return ""
}

// carrierStatusCallbackURL is where a carrier should POST delivery reports:
// the carrier's normal inbound route. Empty when SERVER_ADDRESS is not set.
func carrierStatusCallbackURL(carrier *Carrier) string {
	base := strings.TrimRight(os.Getenv("SERVER_ADDRESS"), "/")
	if base == "" || carrier == nil || carrier.UUID == "" {
		return ""
	}
	return base + "/inbound/" + carrier.UUID
}

func nonEmpty(ss ...string) []string {
	out := ss[:0:0]
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

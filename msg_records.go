package main

import (
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

func (gateway *Gateway) processMsgRecords() {
	for {
		msg := <-gateway.MsgRecordChan
		if msg.ClientID == 0 {
			continue
		}
		err := gateway.InsertMsgRecord(msg)
		if err != nil {
			gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
				"MsgRecords",
				"InsertError",
				logrus.ErrorLevel,
				map[string]interface{}{
					"logID":    msg.MsgQueueItem.LogID,
					"clientID": msg.ClientID,
				}, err,
			))
			continue
		}

		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"MsgRecords",
			"InsertSuccess",
			logrus.DebugLevel,
			map[string]interface{}{
				"logID":    msg.MsgQueueItem.LogID,
				"clientID": msg.ClientID,
			},
		))
	}
}

// MsgRecordDBItem represents the structure for storing messages in the database.
type MsgRecordDBItem struct {
	ID                uint      `gorm:"primaryKey" json:"id"`
	ClientID          uint      `gorm:"index;index:idx_msg_client_time,priority:1;not null" json:"client_id"`
	To                string    `gorm:"index" json:"to_number"`
	From              string    `gorm:"index" json:"from_number"`
	ReceivedTimestamp time.Time `gorm:"index;index:idx_msg_client_time,priority:2;index:idx_msg_status_time,priority:2" json:"received_timestamp"`
	Type              string    `json:"type"`              // "mms" or "sms"
	Carrier           string    `json:"carrier,omitempty"` // Carrier name (optional)
	Internal          bool      `json:"internal"`          // Whether the message is internal (client to client)
	LogID             string    `gorm:"index" json:"log_id"`
	ServerID          string    `json:"server_id"`

	// Enhanced tracking fields
	Direction      string `json:"direction"`           // "inbound" or "outbound" relative to gateway
	FromClientType string `json:"from_client_type"`    // "legacy", "web", or "carrier"
	ToClientType   string `json:"to_client_type"`      // "legacy", "web", or "carrier"
	DeliveryMethod string `json:"delivery_method"`     // "smpp", "mm4", "webhook", "carrier_api"
	SourceIP       string `json:"source_ip,omitempty"` // Originating IP address (for web/API messages)

	// SMS specific
	Encoding            string `json:"encoding,omitempty"`              // "gsm7", "ucs2", "ascii"
	TotalSegments       int    `json:"total_segments"`                  // Total segments in this message (all share same LogID)
	OriginalBytesLength int    `json:"original_bytes_length,omitempty"` // Original SMS byte length

	// MMS specific
	OriginalSizeBytes    int  `json:"original_size_bytes,omitempty"`   // Total media size before transcoding
	TranscodedSizeBytes  int  `json:"transcoded_size_bytes,omitempty"` // Total media size after transcoding
	MediaCount           int  `json:"media_count,omitempty"`           // Number of media attachments
	TranscodingPerformed bool `json:"transcoding_performed,omitempty"` // Whether transcoding was applied

	// Delivery outcome. Rows written before this column existed default to "sent".
	Status           string    `gorm:"size:16;default:sent;not null;index:idx_msg_status_time,priority:1" json:"status"` // MsgStatus* constants
	StatusReason     string    `json:"status_reason,omitempty"`                                                          // why it failed / was rejected
	RetryCount       int       `json:"retry_count"`                                                                      // retries before the final outcome
	FailoverClientID *uint     `json:"failover_client_id,omitempty"`                                                     // client that actually received it via failover
	CarrierMsgID     string    `gorm:"index" json:"carrier_msg_id,omitempty"`                                            // carrier's ID, matched by delivery reports
	UpdatedAt        time.Time `json:"updated_at"`
}

// usageCountable restricts a msg_records query to rows that count toward
// usage and limits: failed and rejected messages were never delivered.
func usageCountable(q *gorm.DB) *gorm.DB {
	return q.Where("status NOT IN ?", []string{MsgStatusFailed, MsgStatusRejected})
}

// numberVariants returns the stored forms a number may have: records keep the
// E.164 form with "+", while client numbers are stored without it.
func numberVariants(number string) []string {
	digits := strings.TrimPrefix(number, "+")
	return []string{"+" + digits, digits}
}

// PartiallyRedactMessage redacts part of the message for privacy.
func PartiallyRedactMessage(message string) string {
	if len(message) <= 10 {
		return "**********" // Fully redacted for short messages.
	}
	return message[:5] + "*****" // Partially redact, keep first 5 characters.
}

// InsertMsgQueueItem inserts a MsgQueueItem into the database with enhanced tracking.
func (gateway *Gateway) InsertMsgRecord(record MsgRecord) error {
	item := record.MsgQueueItem

	// Calculate media sizes if MMS
	var transcodedSize, mediaCount int
	if item.Type == MsgQueueItemType.MMS && len(item.files) > 0 {
		mediaCount = len(item.files)
		for _, f := range item.files {
			// Prefer raw Content if available, otherwise estimate from Base64Data
			if len(f.Content) > 0 {
				transcodedSize += len(f.Content)
			} else if len(f.Base64Data) > 0 {
				// Base64 decodes to ~75% of encoded size
				transcodedSize += len(f.Base64Data) * 3 / 4
			}
		}
	}

	dbItem := &MsgRecordDBItem{
		To:                item.To,
		From:              item.From,
		ClientID:          record.ClientID,
		ReceivedTimestamp: item.ReceivedTimestamp,
		Type:              string(item.Type),
		Carrier:           record.Carrier,
		Internal:          record.Internal,
		LogID:             item.LogID,
		ServerID:          gateway.ServerID,

		// Enhanced tracking
		Direction:            record.Direction,
		FromClientType:       record.FromClientType,
		ToClientType:         record.ToClientType,
		DeliveryMethod:       record.DeliveryMethod,
		SourceIP:             record.SourceIP,
		Encoding:             record.Encoding,
		TotalSegments:        record.TotalSegments,
		OriginalBytesLength:  record.OriginalBytesLength,
		OriginalSizeBytes:    record.OriginalSizeBytes,
		TranscodedSizeBytes:  transcodedSize,
		MediaCount:           mediaCount,
		TranscodingPerformed: record.TranscodingPerformed,

		Status:           record.Status,
		StatusReason:     record.StatusReason,
		RetryCount:       retryCountOf(item),
		FailoverClientID: record.FailoverClientID,
		CarrierMsgID:     record.CarrierMsgID,
	}
	if dbItem.Status == "" {
		dbItem.Status = MsgStatusSent
	}

	if err := gateway.DB.Create(dbItem).Error; err != nil {
		return err
	}

	return nil
}

// InsertMsgQueueItem inserts a MsgQueueItem into the database (legacy compatibility).
func (gateway *Gateway) InsertMsgQueueItem(item MsgQueueItem, clientID uint, carrier string, internal bool) error {
	return gateway.InsertMsgRecord(MsgRecord{
		MsgQueueItem: item,
		ClientID:     clientID,
		Carrier:      carrier,
		Internal:     internal,
	})
}

// retryCountOf returns how many retries a message went through. The 666
// sentinel marks one-shot bounce messages, which are never retried.
func retryCountOf(item MsgQueueItem) int {
	if item.Delivery == nil || item.Delivery.RetryCount == 666 {
		return 0
	}
	return item.Delivery.RetryCount
}

func swapToAndFrom(item MsgQueueItem) MsgQueueItem {
	newMsg := item
	newMsg.From = item.To
	newMsg.To = item.From
	return newMsg
}

// GetUsageCount retrieves the number of messages sent by a client or from a specific number within a time period.
// If number is empty, it returns the total count for the client.
func (gateway *Gateway) GetUsageCount(clientID uint, number string, since time.Time) (int64, error) {
	var count int64
	query := gateway.DB.Model(&MsgRecordDBItem{}).
		Where("client_id = ? AND received_timestamp >= ?", clientID, since)

	// If scanning for a specific number, filter by 'From' address
	if number != "" {
		query = query.Where(`"from" IN ?`, numberVariants(number))
	}

	if err := usageCountable(query).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// GetUsageCountByType retrieves usage filtered by message type (sms/mms).
func (gateway *Gateway) GetUsageCountByType(clientID uint, number string, msgType string, since time.Time) (int64, error) {
	var count int64
	query := gateway.DB.Model(&MsgRecordDBItem{}).
		Where("client_id = ? AND received_timestamp >= ? AND type = ?", clientID, since, msgType)

	if number != "" {
		query = query.Where(`"from" IN ?`, numberVariants(number))
	}

	if err := usageCountable(query).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// GetUsageCountWithDirection retrieves usage filtered by message type and direction.
// direction can be "outbound", "inbound", or "" for both
func (gateway *Gateway) GetUsageCountWithDirection(clientID uint, number string, msgType string, direction string, since time.Time) (int64, error) {
	var count int64
	query := gateway.DB.Model(&MsgRecordDBItem{}).
		Where("client_id = ? AND received_timestamp >= ? AND type = ?", clientID, since, msgType)

	if number != "" {
		if direction == "outbound" {
			query = query.Where(`"from" IN ?`, numberVariants(number))
		} else if direction == "inbound" {
			query = query.Where(`"to" IN ?`, numberVariants(number))
		} else {
			// Both: either from or to matches
			query = query.Where(`("from" IN ? OR "to" IN ?)`, numberVariants(number), numberVariants(number))
		}
	}

	if direction != "" && direction != "both" {
		query = query.Where("direction = ?", direction)
	}

	if err := usageCountable(query).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

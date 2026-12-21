package main

import (
	"fmt"
	"time"

	"github.com/sirupsen/logrus"
)

// SessionEvent is a persisted SMPP/MM4 connect or disconnect, so the admin
// portal can show when a legacy client dropped rather than only "offline now".
//
// For MM4, which opens a short-lived SMTP session per message, "connect" is
// recorded when a client goes from zero to one active session and
// "disconnect" when its last session ends.
type SessionEvent struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	ClientID  uint      `gorm:"index" json:"client_id"`
	Username  string    `gorm:"index" json:"username"`
	Protocol  string    `gorm:"size:8" json:"protocol"` // "smpp" | "mm4"
	Event     string    `gorm:"size:16" json:"event"`   // "connect" | "disconnect"
	IP        string    `json:"ip,omitempty"`
	ServerID  string    `json:"server_id"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

// recordSessionEvent persists a session event (queued, in order) and adds it to the live
// event feed. Safe to call with a partially initialised gateway.
func (gateway *Gateway) recordSessionEvent(protocol, event, username, ip string) {
	if gateway == nil || username == "" {
		return
	}

	var clientID uint
	gateway.mu.RLock()
	if c, ok := gateway.Clients[username]; ok && c != nil {
		clientID = c.ID
	}
	gateway.mu.RUnlock()

	level := OpsLevelInfo
	if event == "disconnect" {
		level = OpsLevelWarn
	}
	msg := fmt.Sprintf("%s %s", protocolLabel(protocol), event)
	if ip != "" {
		msg += " from " + ip
	}
	gateway.Ops.AddEvent(OpsEvent{
		Level:    level,
		Category: OpsCategorySession,
		Message:  msg,
		ClientID: clientID,
		Client:   username,
	})

	if gateway.DB == nil {
		return
	}
	ev := &SessionEvent{
		ClientID:  clientID,
		Username:  username,
		Protocol:  protocol,
		Event:     event,
		IP:        ip,
		ServerID:  gateway.ServerID,
		CreatedAt: time.Now(),
	}
	select {
	case gateway.sessionEventWriter() <- ev:
	default:
		// Writer is backed up (DB down or slow); drop rather than block a session lock holder.
		if gateway.LogManager != nil {
			gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
				"SessionEvents", "QueueFull", logrus.WarnLevel,
				map[string]interface{}{"username": username, "protocol": protocol, "event": event},
			))
		}
	}
}

// sessionEventWriter returns the queue of the single goroutine that saves
// session events. One writer keeps row ids in the order events happened,
// which the admin API relies on for "newest first".
func (gateway *Gateway) sessionEventWriter() chan<- *SessionEvent {
	gateway.sessionEventsOnce.Do(func() {
		ch := make(chan *SessionEvent, 1024)
		gateway.sessionEvents = ch
		go func() {
			for ev := range ch {
				if err := gateway.DB.Create(ev).Error; err != nil && gateway.LogManager != nil {
					gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
						"SessionEvents", "InsertError", logrus.ErrorLevel,
						map[string]interface{}{"username": ev.Username, "protocol": ev.Protocol}, err,
					))
				}
			}
		}()
	})
	return gateway.sessionEvents
}

func protocolLabel(p string) string {
	switch p {
	case "smpp":
		return "SMPP"
	case "mm4":
		return "MM4"
	}
	return p
}

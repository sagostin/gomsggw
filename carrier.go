// carrier.go
package main

import (
	"fmt"
	"strings"

	"github.com/kataras/iris/v12"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// Carrier represents a messaging carrier in the database.
type Carrier struct {
	ID        uint   `gorm:"primaryKey" json:"id"`
	Name      string `gorm:"unique;not null" json:"name"` // e.g., "twilio", "telnyx"
	Type      string `gorm:"not null" json:"type"`        // e.g., "twilio", "telnyx"
	Username  string `gorm:"not null" json:"username"`    // e.g., Account SID for Twilio (plaintext)
	Password  string `gorm:"not null" json:"password"`    // e.g., Auth Token for Twilio (encrypted)
	UUID      string `gorm:"unique;not null" json:"uuid"` // Internal UUID for webhook routing
	ProfileID string `json:"profile_id,omitempty"`        // Carrier-specific ID (e.g., Telnyx messaging_profile_id)
	// Add any carrier-specific configuration fields here
}

// Name returns the name of the carrier handler
func (h *BaseCarrierHandler) Name() string {
	return h.name
}

/*func (h *BaseCarrierHandler) Password() string {
	return h.password
}*/

/*func (h *BaseCarrierHandler) UUID() string {
	return h.UUID
}*/

/*func (h *BaseCarrierHandler) Username() string {
	return h.username
}*/

// BaseCarrierHandler provides common functionality for carriers
type BaseCarrierHandler struct {
	name string
	/*UUID string
	username string
	password string*/
}

// CarrierHandler interface for different carrier handlers
type CarrierHandler interface {
	Inbound(c iris.Context) error
	SendSMS(sms *MsgQueueItem) (string, error)
	SendMMS(sms *MsgQueueItem) (string, error)
	Name() string
	/*UUID()
	Password()
	Username()*/
}

// loadCarriers loads carriers from the database and initializes their handlers.
func (gateway *Gateway) loadCarriers() error {
	var carriers []Carrier

	// Fetch all carriers from the database
	if err := gateway.DB.Find(&carriers).Error; err != nil {
		return err
	}

	carriersMap := make(map[string]CarrierHandler)
	carriersMapUUIDs := make(map[string]Carrier)

	// Initialize carrier handlers based on their type
	for _, carrier := range carriers {
		// Decrypt password (username is stored as plaintext)
		decryptedPassword, err := DecryptAES256(carrier.Password, gateway.EncryptionKey)
		if err != nil {
			return fmt.Errorf("failed to decrypt password for carrier %s: %w", carrier.Name, err)
		}

		var handler CarrierHandler
		switch strings.ToLower(carrier.Type) {
		case "twilio":
			handler = NewTwilioHandler(gateway, &carrier, carrier.Username, decryptedPassword)
		case "telnyx":
			handler = NewTelnyxHandler(gateway, &carrier, carrier.Username, decryptedPassword)
		case "onevoiceplus":
			handler = NewOneVoicePlusHandler(gateway, &carrier, carrier.Username, decryptedPassword)
		default:
			return fmt.Errorf("unknown carrier type: %s", carrier.Type)
		}
		carriersMap[carrier.Name] = handler
		carriersMapUUIDs[carrier.UUID] = carrier
	}

	// Update the Gateway's Carriers map
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	gateway.Carriers = carriersMap
	gateway.CarrierUUIDs = carriersMapUUIDs

	return nil
}

// supportedCarrierTypes are the types loadCarriers can build a handler for.
var supportedCarrierTypes = map[string]bool{"telnyx": true, "twilio": true, "onevoiceplus": true}

// validateNewCarrier returns why a carrier can't be created, or "" if it can.
// Only Twilio uses the username (its Account SID); Telnyx and OneVoicePlus
// authenticate with the password field alone.
func validateNewCarrier(c *Carrier) string {
	switch {
	case c.Name == "":
		return "name is required"
	case !supportedCarrierTypes[c.Type]:
		return fmt.Sprintf("unsupported carrier type %q: use telnyx, twilio or onevoiceplus", c.Type)
	case c.Password == "":
		return "password (the carrier's API key or auth token) is required"
	case c.Type == "twilio" && c.Username == "":
		return "username (the Twilio Account SID) is required"
	}
	return ""
}

// addCarrier adds a new carrier to the database and initializes its handler.
func (gateway *Gateway) addCarrier(carrier *Carrier) error {
	// Encrypt password only (username is stored as plaintext)
	encryptedPassword, err := EncryptAES256(carrier.Password, gateway.EncryptionKey)
	if err != nil {
		return fmt.Errorf("failed to encrypt password: %w", err)
	}

	// Store the original username for handler initialization
	plaintextUsername := carrier.Username
	plaintextPassword := carrier.Password

	carrier.Password = encryptedPassword
	carrier.UUID = primitive.NewObjectID().Hex()

	// Create the carrier in the database
	if err := gateway.DB.Create(carrier).Error; err != nil {
		return err
	}

	// Initialize the carrier handler based on its type
	var handler CarrierHandler
	switch strings.ToLower(carrier.Type) {
	case "twilio":
		handler = NewTwilioHandler(gateway, carrier, plaintextUsername, plaintextPassword)
	case "telnyx":
		handler = NewTelnyxHandler(gateway, carrier, plaintextUsername, plaintextPassword)
	case "onevoiceplus":
		handler = NewOneVoicePlusHandler(gateway, carrier, plaintextUsername, plaintextPassword)
	default:
		return fmt.Errorf("unknown carrier type: %s", carrier.Type)
	}

	// Add the handler to the in-memory map
	gateway.mu.Lock()
	gateway.Carriers[carrier.Name] = handler
	gateway.CarrierUUIDs[carrier.UUID] = *carrier
	gateway.mu.Unlock()

	gateway.rebuildCarrierRoutes()
	return nil
}

// FindCarrierByUUID searches for an item with the given UUID in a slice of items
func (gateway *Gateway) FindCarrierByUUID(uuid string) (*Carrier, bool) {
	for _, item := range gateway.CarrierUUIDs {
		if item.UUID == uuid {
			return &item, true
		}
	}
	return nil, false
}

// reloadCarriers reloads carriers from the database and reinitializes their handlers.
// reloadCarriers reloads carriers from the database and rebuilds the
// outbound carrier routes from them.
func (gateway *Gateway) reloadCarriers() error {
	if err := gateway.loadCarriers(); err != nil {
		return err
	}
	gateway.rebuildCarrierRoutes()
	return nil
}

func (gateway *Gateway) rebuildCarrierRoutes() {
	if gateway.Router == nil {
		return
	}
	gateway.mu.RLock()
	handlers := make(map[string]CarrierHandler, len(gateway.Carriers))
	for name, h := range gateway.Carriers {
		handlers[name] = h
	}
	gateway.mu.RUnlock()
	gateway.Router.ReplaceCarrierRoutes(handlers)
}

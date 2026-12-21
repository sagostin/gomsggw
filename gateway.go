package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// GatewayConfig holds global configuration defaults
type GatewayConfig struct {
	// Web client defaults (can be overridden per-client)
	WebhookRetries        int `json:"webhook_retries"`          // Default: 3
	WebhookTimeoutSecs    int `json:"webhook_timeout_secs"`     // Default: 10
	WebhookRetryDelaySecs int `json:"webhook_retry_delay_secs"` // Default: 5

	// SMPP (SMS) defaults
	SMPPRetries     int `json:"smpp_retries"`      // Default: 3
	SMPPTimeoutSecs int `json:"smpp_timeout_secs"` // Default: 30

	// MM4 (MMS) defaults
	MM4Retries     int `json:"mm4_retries"`      // Default: 3
	MM4TimeoutSecs int `json:"mm4_timeout_secs"` // Default: 60

	// Failure notification
	NotifySenderOnFailure bool `json:"notify_sender_on_failure"` // Send error back to original sender
}

// Gateway handles SMS processing for different carriers
type Gateway struct {
	Config       GatewayConfig
	Carriers     map[string]CarrierHandler
	CarrierUUIDs map[string]Carrier
	DB           *gorm.DB
	SMPPServer   *SMPPServer
	Router       *Router
	MM4Server    *MM4Server
	//AMPQClient    *AMPQClient
	Clients       map[string]*Client
	Numbers       map[string]*ClientNumber
	APIKeys       map[string]*TenantAPIKey // Keyed by SHA-256 hash of raw key
	LogManager    *LogManager
	mu            sync.RWMutex
	MsgRecordChan chan MsgRecord
	ServerID      string
	EncryptionKey string // PSK for encryption/decryption
	// AckTracker for carrier acknowledgments.
	ConvoManager *ConvoManager
	// Ops holds live operational state (event feed, carrier health) for the admin portal.
	Ops *OpsState
	// sessionEvents feeds the single writer that saves SessionEvents in order.
	sessionEvents     chan *SessionEvent
	sessionEventsOnce sync.Once

	// Auto-reply master controls (env-driven)
	AutoReplyEnabled    bool   // AUTO_REPLY_ENABLED — global kill switch
	AutoReplyDefaultMsg string // AUTO_REPLY_DEFAULT_MESSAGE — fallback body

	// Email delivery master controls (env-driven)
	EmailDeliveryEnabled bool   // EMAIL_DELIVERY_ENABLED — global kill switch
	SMTPHost             string // SMTP_HOST
	SMTPPort             int    // SMTP_PORT (default 587)
	SMTPUsername         string // SMTP_USERNAME (optional)
	SMTPPassword         string // SMTP_PASSWORD (optional)
	SMTPFrom             string // SMTP_FROM — sender address
	SMTPEncryption       string // SMTP_TLS_MODE — "starttls" (default) | "tls" (implicit) | "none" (plaintext)
	SMTPInsecureSkipTLS  bool   // SMTP_TLS_INSECURE — skip server certificate verification (testing / internal relays)
}

// SMTPConfigured returns true when the minimum SMTP settings (host + from)
// are present for email delivery to function.
func (gateway *Gateway) SMTPConfigured() bool {
	return gateway.SMTPHost != "" && gateway.SMTPFrom != ""
}

type MsgRecord struct {
	MsgQueueItem MsgQueueItem
	ClientID     uint
	Carrier      string
	Internal     bool

	// Enhanced tracking
	Direction      string // "inbound" or "outbound"
	FromClientType string // "legacy", "web", or "carrier"
	ToClientType   string // "legacy", "web", or "carrier"
	DeliveryMethod string // "smpp", "mm4", "webhook", "carrier_api"
	Encoding       string // For SMS: "gsm7", "ucs2", etc.
	SourceIP       string // Originating IP address (for web/API messages)

	// SMS tracking
	TotalSegments       int // Total number of segments in this message (1 for single-part)
	OriginalBytesLength int // Original message byte length

	// MMS transcoding
	OriginalSizeBytes    int
	TranscodedSizeBytes  int
	MediaCount           int
	TranscodingPerformed bool

	// Delivery outcome (empty Status means MsgStatusSent)
	Status           string
	StatusReason     string
	CarrierMsgID     string // carrier's message ID, used to match delivery reports
	FailoverClientID *uint  // set when delivery went to a failover client
}

func getPostgresDSN() string {
	host := os.Getenv("POSTGRES_HOST")
	if host == "" {
		host = "localhost"
	}

	port := os.Getenv("POSTGRES_PORT")
	if port == "" {
		port = "5432"
	}

	user := os.Getenv("POSTGRES_USER")
	password := os.Getenv("POSTGRES_PASSWORD")
	dbName := os.Getenv("POSTGRES_DB")
	sslMode := os.Getenv("POSTGRES_SSLMODE")
	if sslMode == "" {
		sslMode = "disable"
	}

	timeZone := os.Getenv("POSTGRES_TIMEZONE")
	if timeZone == "" {
		timeZone = "America/Vancouver"
	}

	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s TimeZone=%s",
		host, port, user, password, dbName, sslMode, timeZone,
	)

	return dsn
}

// loadGatewayConfig loads global configuration from environment variables
func loadGatewayConfig() GatewayConfig {
	config := GatewayConfig{
		WebhookRetries:        3,
		WebhookTimeoutSecs:    10,
		WebhookRetryDelaySecs: 5,
		SMPPRetries:           3,
		SMPPTimeoutSecs:       30,
		MM4Retries:            3,
		MM4TimeoutSecs:        60,
		NotifySenderOnFailure: true,
	}

	if val := os.Getenv("WEBHOOK_RETRIES"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.WebhookRetries = v
		}
	}
	if val := os.Getenv("WEBHOOK_TIMEOUT_SECS"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.WebhookTimeoutSecs = v
		}
	}
	if val := os.Getenv("WEBHOOK_RETRY_DELAY_SECS"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.WebhookRetryDelaySecs = v
		}
	}
	if val := os.Getenv("SMPP_RETRIES"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.SMPPRetries = v
		}
	}
	if val := os.Getenv("SMPP_TIMEOUT_SECS"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.SMPPTimeoutSecs = v
		}
	}
	if val := os.Getenv("MM4_RETRIES"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.MM4Retries = v
		}
	}
	if val := os.Getenv("MM4_TIMEOUT_SECS"); val != "" {
		if v, err := strconv.Atoi(val); err == nil {
			config.MM4TimeoutSecs = v
		}
	}
	if val := os.Getenv("NOTIFY_SENDER_ON_FAILURE"); val != "" {
		config.NotifySenderOnFailure = strings.ToLower(val) == "true" || val == "1"
	}

	return config
}

// NewGateway creates a new Gateway instance
func NewGateway() (*Gateway, error) {
	// Load environment variables or configuration for the database
	dsn := getPostgresDSN() // e.g., "host=localhost user=postgres password=yourpassword dbname=yourdb port=5432 sslmode=disable TimeZone=Asia/Shanghai"

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to PostgreSQL: %v", err)
	}

	gateway := &Gateway{
		Config:       loadGatewayConfig(),
		Carriers:     make(map[string]CarrierHandler),
		CarrierUUIDs: make(map[string]Carrier),
		Router: &Router{
			Routes:         make([]*Route, 0),
			ClientMsgChan:  make(chan MsgQueueItem),
			CarrierMsgChan: make(chan MsgQueueItem),
		},
		// Buffered so a burst of rejected or failed messages (each now writes a
		// record) doesn't stall the router on the single DB writer. Delivery
		// reports retry for ~20s, which covers a backlog clearing.
		MsgRecordChan: make(chan MsgRecord, 1000),
		Clients:       make(map[string]*Client),
		Numbers:       make(map[string]*ClientNumber),
		APIKeys:       make(map[string]*TenantAPIKey),
		ServerID:      os.Getenv("SERVER_ID"),
		EncryptionKey: os.Getenv("ENCRYPTION_KEY"),
		DB:            db,

		// Auto-reply master controls (env-driven)
		AutoReplyEnabled:    strings.ToLower(os.Getenv("AUTO_REPLY_ENABLED")) == "true" || os.Getenv("AUTO_REPLY_ENABLED") == "1",
		AutoReplyDefaultMsg: os.Getenv("AUTO_REPLY_DEFAULT_MESSAGE"),

		// Email delivery master controls (env-driven)
		EmailDeliveryEnabled: strings.ToLower(os.Getenv("EMAIL_DELIVERY_ENABLED")) == "true" || os.Getenv("EMAIL_DELIVERY_ENABLED") == "1",
		SMTPHost:             os.Getenv("SMTP_HOST"),
		SMTPPort:             envIntOrDefault("SMTP_PORT", 587),
		SMTPUsername:         os.Getenv("SMTP_USERNAME"),
		SMTPPassword:         os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:             os.Getenv("SMTP_FROM"),
		SMTPEncryption:       parseSMTPEncryption(),
		SMTPInsecureSkipTLS:  strings.ToLower(os.Getenv("SMTP_TLS_INSECURE")) == "true" || os.Getenv("SMTP_TLS_INSECURE") == "1",
	}

	gateway.ConvoManager = NewConvoManager()
	gateway.Ops = NewOpsState()

	gateway.Router.gateway = gateway

	// Initialize Loki Client and Log Manager
	lokiClient := NewLokiClient(os.Getenv("LOKI_URL"), os.Getenv("LOKI_USERNAME"), os.Getenv("LOKI_PASSWORD"))
	lokiEnabled := strings.ToLower(os.Getenv("LOKI_ENABLED")) == "true" || os.Getenv("LOKI_ENABLED") == "1"
	logManager := NewLogManager(lokiClient, lokiEnabled)
	// Define Templates
	logManager.LoadTemplates()
	gateway.LogManager = logManager

	// Migrate the schema
	if err := gateway.migrateSchema(); err != nil {
		return nil, err
	}

	// Load clients and numbers from the database
	if err := gateway.loadClients(); err != nil {
		return nil, fmt.Errorf("failed to load clients: %v", err)
	}

	if err := gateway.loadNumbers(); err != nil {
		return nil, fmt.Errorf("failed to load numbers: %v", err)
	}

	// Load API keys into memory
	if err := gateway.loadAPIKeys(); err != nil {
		return nil, fmt.Errorf("failed to load API keys: %v", err)
	}

	return gateway, nil
}

func (gateway *Gateway) getCarrier(number string) (string, error) {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()

	num, exists := gateway.Numbers[number]
	if !exists {
		return "", fmt.Errorf("no carrier found for number: %s", number)
	}
	return num.Carrier, nil
}

// getClient returns the client associated with a phone number.
func (gateway *Gateway) getClient(number string) *Client {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()

	for _, client := range gateway.Clients {
		for _, num := range client.Numbers {
			if strings.Contains(number, num.Number) {
				return client
			}
		}
	}
	return nil
}

// getClient returns the client associated with a phone number.
func (gateway *Gateway) getNumber(number string) *ClientNumber {
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()

	for _, client := range gateway.Clients {
		for _, num := range client.Numbers {
			if strings.Contains(number, num.Number) {
				return &num
			}
		}
	}
	return nil
}

func (gateway *Gateway) getClientCarrier(number string) (string, error) {
	for _, client := range gateway.Clients {
		for _, num := range client.Numbers {
			if strings.Contains(number, num.Number) {
				return num.Carrier, nil
			}
		}
	}

	return "", nil
}

// resolveFailoverSession finds the first active fallback SMPP session for a client
// whose primary session is offline or failed. Returns the session, the fallback client
// that owns the session, and any error. Failovers are tried in priority order (lowest first).
func (gateway *Gateway) resolveFailoverSession(primaryClient *Client) (*Client, error) {
	if primaryClient == nil || len(primaryClient.Failovers) == 0 {
		return nil, fmt.Errorf("no failovers configured for client %s", primaryClient.Username)
	}

	lm := gateway.LogManager

	gateway.mu.RLock()
	defer gateway.mu.RUnlock()

	for _, failover := range primaryClient.Failovers {
		// Find the fallback client in memory
		var fallbackClient *Client
		for _, c := range gateway.Clients {
			if c.ID == failover.FallbackClientID {
				fallbackClient = c
				break
			}
		}

		if fallbackClient == nil {
			lm.SendLog(lm.BuildLog(
				"Gateway.Failover",
				"FallbackClientNotFound",
				logrus.WarnLevel,
				map[string]interface{}{
					"primaryClient":    primaryClient.Username,
					"fallbackClientID": failover.FallbackClientID,
					"priority":         failover.Priority,
				},
			))
			continue
		}

		// Check if the fallback client has an active SMPP session
		if gateway.SMPPServer.isSessionActive(fallbackClient.Username) {
			lm.SendLog(lm.BuildLog(
				"Gateway.Failover",
				"FailoverActivated",
				logrus.InfoLevel,
				map[string]interface{}{
					"primaryClient":  primaryClient.Username,
					"fallbackClient": fallbackClient.Username,
					"priority":       failover.Priority,
				},
			))
			return fallbackClient, nil
		}

		lm.SendLog(lm.BuildLog(
			"Gateway.Failover",
			"FallbackClientOffline",
			logrus.WarnLevel,
			map[string]interface{}{
				"primaryClient":  primaryClient.Username,
				"fallbackClient": fallbackClient.Username,
				"priority":       failover.Priority,
			},
		))
	}

	return nil, fmt.Errorf("all failover clients offline for %s", primaryClient.Username)
}

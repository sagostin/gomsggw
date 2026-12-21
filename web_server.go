package main

import (
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kataras/iris/v12"
	"github.com/sirupsen/logrus"
)

// --- API Key Rate Limiter (sliding window, in-memory) ---

type apiKeyRateLimiter struct {
	mu      sync.Mutex
	windows map[uint][]time.Time // keyID -> request timestamps within current window
}

var globalAPIKeyRateLimiter = &apiKeyRateLimiter{
	windows: make(map[uint][]time.Time),
}

// checkRateLimit returns true if the request is allowed, false if rate limited.
// windowSize is 1 minute. maxRequests is the key's RateLimit.
func (rl *apiKeyRateLimiter) checkRateLimit(keyID uint, maxRequests int) bool {
	if maxRequests <= 0 {
		return true // no limit
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	windowStart := now.Add(-1 * time.Minute)

	// Prune old entries
	var active []time.Time
	for _, t := range rl.windows[keyID] {
		if t.After(windowStart) {
			active = append(active, t)
		}
	}

	if len(active) >= maxRequests {
		rl.windows[keyID] = active
		return false // rate limited
	}

	rl.windows[keyID] = append(active, now)
	return true
}

// PasswordUpdateRequest defines the expected JSON request body
type PasswordUpdateRequest struct {
	NewPassword string `json:"new_password"`
}

// StatsResponse represents the overall statistics response.
type StatsResponse struct {
	SMPPConnectedClients int              `json:"smpp_connected_clients"`
	SMPPClients          []SMPPClientInfo `json:"smpp_clients"`
	MM4ConnectedClients  int              `json:"mm4_connected_clients"`
	MM4Clients           []MM4ClientInfo  `json:"mm4_clients"`
}

// SMPPClientInfo contains information about a connected SMPP client.
type SMPPClientInfo struct {
	Username  string    `json:"username"`
	IPAddress string    `json:"ip_address"`
	LastSeen  time.Time `json:"last_seen"`
}

// MM4ClientInfo contains information about a connected MM4 client.
type MM4ClientInfo struct {
	ClientID       string    `json:"client_id"`
	Username       string    `json:"username"`
	ActiveSessions int       `json:"active_sessions"`
	FirstConnectAt time.Time `json:"first_connect_at"`
	LastActivityAt time.Time `json:"last_activity_at"`
}

// SetupStatsRoutes sets up the HTTP routes for statistics.
func SetupStatsRoutes(app *iris.Application, gateway *Gateway) {
	stats := app.Party("/stats", gateway.basicAuthMiddleware)
	{
		stats.Get("/", func(ctx iris.Context) {
			statsResponse := StatsResponse{}

			// Collect SMPP Server Stats
			gateway.SMPPServer.mu.RLock()
			smppConnCount := len(gateway.SMPPServer.conns)
			statsResponse.SMPPConnectedClients = smppConnCount

			smppClients := make([]SMPPClientInfo, 0, smppConnCount)
			for username, session := range gateway.SMPPServer.conns {
				ip, err := gateway.SMPPServer.GetClientIP(session)
				if err != nil {
					logrus.WithFields(logrus.Fields{
						"username": username,
						"error":    err,
					}).Error("Failed to get IP for SMPP session")
					ip = "unknown"
				}

				smppClients = append(smppClients, SMPPClientInfo{
					Username:  username,
					IPAddress: ip,
					LastSeen:  session.LastSeen,
				})
			}
			gateway.SMPPServer.mu.RUnlock()
			statsResponse.SMPPClients = smppClients

			// Collect MM4 Server Stats
			gateway.MM4Server.mu.RLock()
			mm4Clients := make([]MM4ClientInfo, 0)
			totalMM4Sessions := 0
			for clientID, state := range gateway.MM4Server.clientStates {
				sessionCount := state.SessionCount()
				totalMM4Sessions += sessionCount
				mm4Clients = append(mm4Clients, MM4ClientInfo{
					ClientID:       clientID,
					Username:       state.Username,
					ActiveSessions: sessionCount,
					FirstConnectAt: state.FirstConnectAt,
					LastActivityAt: state.LastActivityAt,
				})
			}
			gateway.MM4Server.mu.RUnlock()
			statsResponse.MM4ConnectedClients = totalMM4Sessions
			statsResponse.MM4Clients = mm4Clients

			// Return the stats as JSON
			ctx.JSON(statsResponse)
		})
	}
}

// basicAuthMiddleware is a middleware that enforces Basic Authentication using an API key
func (gateway *Gateway) basicAuthMiddleware(ctx iris.Context) {
	// Retrieve the expected API key from environment variables
	var lm = gateway.LogManager

	expectedAPIKey := os.Getenv("API_KEY")
	if expectedAPIKey == "" {
		lm.SendLog(lm.BuildLog(
			"Server.Web.AuthMiddleware",
			"Authenticated web client",
			logrus.ErrorLevel,
			map[string]interface{}{
				"ip": ctx.Values().GetString("client_ip"),
			},
		))
		// Log the error
		/*logf := LoggingFormat{
			Type:    "middleware_auth",
			Level:   logrus.ErrorLevel,
			message: "API_KEY environment variable not set",
		}
		logf.Print()*/

		// Respond with 500 Internal Server Error
		ctx.StatusCode(http.StatusInternalServerError)
		ctx.WriteString("Internal Server Error")
		return
	}

	// Get the Authorization header
	authHeader := ctx.GetHeader("Authorization")
	if authHeader == "" {
		// Missing Authorization header
		unauthorized(ctx, gateway, "Authorization header missing")
		return
	}

	// Check if the Authorization header starts with "Basic "
	const prefix = "Basic "
	if len(authHeader) < len(prefix) || authHeader[:len(prefix)] != prefix {
		// Invalid Authorization header format
		unauthorized(ctx, gateway, "Invalid Authorization header format")
		return
	}

	// Decode the Base64 encoded credentials
	encodedCredentials := authHeader[len(prefix):]
	decodedBytes, err := base64.StdEncoding.DecodeString(encodedCredentials)
	if err != nil {
		// Failed to decode credentials
		unauthorized(ctx, gateway, "Failed to decode credentials")
		return
	}
	credentials := string(decodedBytes)

	// In Basic Auth, credentials are in the format "username:password"
	colonIndex := indexOf(credentials, ':')
	if colonIndex < 0 {
		// Invalid credentials format
		unauthorized(ctx, gateway, "Invalid credentials format")
		return
	}

	// Extract the API key (password) from the credentials
	// Username can be ignored or used as needed
	// For this example, we'll assume the API key is the password
	apiKey := credentials[colonIndex+1:]

	// Compare the provided API key with the expected one
	if apiKey != expectedAPIKey {
		// Invalid API key
		unauthorized(ctx, gateway, "Invalid API key")
		return
	}

	// Authentication successful: run the handler, recording changes in the audit log.
	gateway.auditAndNext(ctx)
}

// SetupCarrierRoutes sets up the HTTP routes for carrier management
func SetupCarrierRoutes(app *iris.Application, gateway *Gateway) {
	carriers := app.Party("/carriers", gateway.basicAuthMiddleware)
	{
		// Add a new carrier
		carriers.Post("/", func(ctx iris.Context) {
			var carrier Carrier
			if err := ctx.ReadJSON(&carrier); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid carrier data"})
				return
			}

			// Validate before saving: an unknown type stored in the database
			// makes loadCarriers fail for every carrier on the next reload.
			carrier.Name = strings.TrimSpace(carrier.Name)
			carrier.Type = strings.ToLower(strings.TrimSpace(carrier.Type))
			if msg := validateNewCarrier(&carrier); msg != "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": msg})
				return
			}

			if err := gateway.addCarrier(&carrier); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}

			// Return the carrier without exposing encrypted fields
			responseCarrier := Carrier{
				ID:   carrier.ID,
				Name: carrier.Name,
				Type: carrier.Type,
			}

			ctx.StatusCode(iris.StatusCreated)
			ctx.JSON(responseCarrier)
		})

		// Reload carriers from the database
		carriers.Post("/reload", func(ctx iris.Context) {
			if err := gateway.reloadCarriers(); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}

			ctx.JSON(iris.Map{"status": "Carriers reloaded"})
		})

		// Update a carrier's credentials or profile ID. Name and type are fixed
		// because numbers reference carriers by name.
		carriers.Put("/{id}", func(ctx iris.Context) {
			var req struct {
				Username  *string `json:"username"`
				Password  *string `json:"password"`
				ProfileID *string `json:"profile_id"`
			}
			if err := ctx.ReadJSON(&req); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}
			var carrier Carrier
			if err := gateway.DB.First(&carrier, ctx.Params().Get("id")).Error; err != nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Carrier not found"})
				return
			}
			updates := map[string]interface{}{}
			if req.Username != nil {
				if *req.Username == "" {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"error": "username cannot be empty"})
					return
				}
				updates["username"] = *req.Username
			}
			if req.Password != nil && *req.Password != "" {
				enc, err := EncryptAES256(*req.Password, gateway.EncryptionKey)
				if err != nil {
					ctx.StatusCode(iris.StatusInternalServerError)
					ctx.JSON(iris.Map{"error": "failed to encrypt password"})
					return
				}
				updates["password"] = enc
			}
			if req.ProfileID != nil {
				updates["profile_id"] = *req.ProfileID
			}
			if len(updates) == 0 {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Nothing to update (username, password, profile_id)"})
				return
			}
			if err := gateway.DB.Model(&carrier).Updates(updates).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}
			if err := gateway.reloadCarriers(); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "saved, but reload failed: " + err.Error()})
				return
			}
			ctx.JSON(iris.Map{"status": "Carrier updated", "id": carrier.ID, "name": carrier.Name})
		})

		// Delete a carrier. Refused while numbers still route through it.
		carriers.Delete("/{id}", func(ctx iris.Context) {
			var carrier Carrier
			if err := gateway.DB.First(&carrier, ctx.Params().Get("id")).Error; err != nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Carrier not found"})
				return
			}
			var inUse int64
			gateway.DB.Model(&ClientNumber{}).Where("carrier = ?", carrier.Name).Count(&inUse)
			if inUse > 0 {
				ctx.StatusCode(iris.StatusConflict)
				ctx.JSON(iris.Map{
					"error":        fmt.Sprintf("%d number(s) still use carrier %q; move them first", inUse, carrier.Name),
					"number_count": inUse,
				})
				return
			}
			if err := gateway.DB.Delete(&carrier).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}
			if err := gateway.reloadCarriers(); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "deleted, but reload failed: " + err.Error()})
				return
			}
			ctx.JSON(iris.Map{"status": "Carrier deleted"})
		})

		// Get all carriers
		carriers.Get("/", func(ctx iris.Context) {
			gateway.mu.RLock()
			defer gateway.mu.RUnlock()

			numberCounts := map[string]int{}
			for _, n := range gateway.Numbers {
				numberCounts[n.Carrier]++
			}
			healthByName := map[string]CarrierHealth{}
			for _, h := range gateway.Ops.CarrierSnapshot() {
				healthByName[h.Name] = h
			}

			// Credentials are never returned. The UUID is the inbound webhook path.
			carrierList := make([]iris.Map, 0, len(gateway.CarrierUUIDs))
			for _, carrier := range gateway.CarrierUUIDs {
				inboundURL := "/inbound/" + carrier.UUID
				if base := strings.TrimRight(os.Getenv("SERVER_ADDRESS"), "/"); base != "" {
					inboundURL = base + inboundURL
				}
				_, loaded := gateway.Carriers[carrier.Name]
				carrierList = append(carrierList, iris.Map{
					"id":           carrier.ID,
					"name":         carrier.Name,
					"type":         carrier.Type,
					"uuid":         carrier.UUID,
					"profile_id":   carrier.ProfileID,
					"inbound_url":  inboundURL,
					"number_count": numberCounts[carrier.Name],
					"status":       carrierHealthStatus(healthByName[carrier.Name], loaded),
					"health":       healthByName[carrier.Name],
				})
			}
			sort.Slice(carrierList, func(i, j int) bool {
				return carrierList[i]["name"].(string) < carrierList[j]["name"].(string)
			})

			ctx.JSON(carrierList)
		})
	}
}

// indexOf finds the index of the first occurrence of sep in s
func indexOf(s string, sep byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			return i
		}
	}
	return -1
}

// unauthorized responds with a 401 status and a WWW-Authenticate header
func unauthorized(ctx iris.Context, gateway *Gateway, message string) {
	// Log the unauthorized access attempt
	var lm = gateway.LogManager
	clientIP := ctx.Values().GetString("client_ip")
	if clientIP == "" {
		clientIP = ctx.RemoteAddr()
	}
	lm.SendLog(lm.BuildLog(
		"Server.Web.AuthMiddleware",
		"Unauthorized web client",
		logrus.ErrorLevel,
		map[string]interface{}{
			"ip":        clientIP,
			"method":    ctx.Method(),
			"path":      ctx.Path(),
			"userAgent": ctx.GetHeader("User-Agent"),
			"reason":    message,
		},
	))

	// Set the WWW-Authenticate header to indicate Basic Auth is required
	ctx.Header("WWW-Authenticate", `Basic realm="Restricted"`)

	// Respond with 401 Unauthorized
	ctx.StatusCode(http.StatusUnauthorized)
	ctx.WriteString(message)
}

// logWebAuthFailure emits a detailed log for a failed web-client authentication
// so auth breakage (e.g. Bicom) is diagnosable: which user, which auth method,
// which URL, and exactly which check failed. Never logs the password/token.
func logWebAuthFailure(ctx iris.Context, gateway *Gateway, reason string, username string, authMethod string, client *Client) {
	lm := gateway.LogManager
	clientIP := ctx.Values().GetString("client_ip")
	if clientIP == "" {
		clientIP = ctx.RemoteAddr()
	}
	fields := map[string]interface{}{
		"ip":         clientIP,
		"method":     ctx.Method(),
		"path":       ctx.Path(),
		"userAgent":  ctx.GetHeader("User-Agent"),
		"reason":     reason,
		"username":   username,
		"authMethod": authMethod,
	}
	if client != nil {
		fields["clientID"] = client.ID
		fields["clientType"] = client.Type
		if client.Settings != nil {
			fields["apiFormat"] = client.Settings.APIFormat
			fields["expectedAuthMethod"] = client.Settings.AuthMethod
		}
	}
	lm.SendLog(lm.BuildLog(
		"Server.Web.AuthMiddleware",
		"WebClientAuthFailed",
		logrus.ErrorLevel,
		fields,
	))
}

// SetupClientRoutes sets up the HTTP routes for client management.
func SetupClientRoutes(app *iris.Application, gateway *Gateway) {
	clients := app.Party("/clients", gateway.basicAuthMiddleware)
	{
		// Add a new client
		clients.Post("/", func(ctx iris.Context) {
			var client Client
			if err := ctx.ReadJSON(&client); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client data"})
				return
			}

			// Validate required fields
			if client.Username == "" || client.Password == "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Username and Password are required"})
				return
			}

			// Legacy clients require an address (IP or hostname) for SMPP ACL and MM4 delivery
			if (client.Type == "" || client.Type == "legacy") && client.Address == "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Address (IP or hostname) is required for legacy clients"})
				return
			}

			if err := gateway.addClient(&client); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}

			// Return the client without exposing encrypted fields
			responseClient := Client{
				ID:         client.ID,
				Username:   client.Username,
				Name:       client.Name,
				Type:       client.Type,
				Address:    client.Address,
				LogPrivacy: client.LogPrivacy,
			}

			ctx.StatusCode(iris.StatusCreated)
			ctx.JSON(responseClient)
		})

		// Reload clients and numbers from the database
		clients.Post("/reload", func(ctx iris.Context) {
			if err := gateway.reloadClientsAndNumbers(); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}

			ctx.JSON(iris.Map{"status": "Clients and Numbers reloaded"})
		})

		// Update client password
		clients.Patch("/{id}/password", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID format"})
				return
			}

			var passwordUpdate PasswordUpdateRequest
			if err := ctx.ReadJSON(&passwordUpdate); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request data"})
				return
			}

			// Validate the new password
			if passwordUpdate.NewPassword == "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "New password is required"})
				return
			}

			// Update the password
			if err := gateway.updateClientPassword(uint(clientID), passwordUpdate.NewPassword); err != nil {
				if err.Error() == "client not found in memory" {
					ctx.StatusCode(iris.StatusNotFound)
					ctx.JSON(iris.Map{"error": "Client not found"})
					return
				}
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}

			ctx.JSON(iris.Map{"status": "Password updated successfully"})
		})

		// Update client core fields (name, type, address)
		clients.Patch("/{id}", func(ctx iris.Context) {
			clientID, err := strconv.ParseUint(ctx.Params().Get("id"), 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID format"})
				return
			}

			var updateReq struct {
				Name    *string `json:"name,omitempty"`
				Type    *string `json:"type,omitempty"`
				Address *string `json:"address,omitempty"`
			}
			if err := ctx.ReadJSON(&updateReq); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request data"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			newName := client.Name
			if updateReq.Name != nil {
				newName = strings.TrimSpace(*updateReq.Name)
			}
			newType := client.Type
			if updateReq.Type != nil {
				t := strings.ToLower(strings.TrimSpace(*updateReq.Type))
				if t != "legacy" && t != "web" {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"error": "Type must be 'legacy' or 'web'"})
					return
				}
				newType = t
			}
			if newType == "" {
				newType = "legacy"
			}
			newAddress := client.Address
			if updateReq.Address != nil {
				newAddress = strings.TrimSpace(*updateReq.Address)
			}

			// Legacy clients require an address (IP or hostname) for SMPP ACL and MM4 delivery
			if newType == "legacy" && newAddress == "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Address (IP or hostname) is required for legacy clients"})
				return
			}

			if err := gateway.DB.Model(&Client{}).Where("id = ?", client.ID).Updates(map[string]interface{}{
				"name":    newName,
				"type":    newType,
				"address": newAddress,
			}).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to update client"})
				return
			}

			gateway.mu.Lock()
			client.Name = newName
			client.Type = newType
			client.Address = newAddress
			gateway.mu.Unlock()

			gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
				"WebServer.Client",
				"Updated",
				logrus.InfoLevel,
				map[string]interface{}{
					"client_id": client.ID,
					"username":  client.Username,
					"type":      newType,
					"address":   newAddress,
				},
			))

			ctx.JSON(iris.Map{
				"message": "Client updated",
				"client": iris.Map{
					"id":       client.ID,
					"username": client.Username,
					"name":     newName,
					"type":     newType,
					"address":  newAddress,
				},
			})
		})

		// Add a new number to a client
		clients.Post("/{id}/numbers", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			var newNumber ClientNumber
			if err := ctx.ReadJSON(&newNumber); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number data"})
				return
			}

			// Validate required fields
			if newNumber.Number == "" || newNumber.Carrier == "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Number and Carrier are required"})
				return
			}

			// Add the number to the client
			if err := gateway.addNumber(uint(clientID), &newNumber); err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": err.Error()})
				return
			}

			// Return the newly added number
			responseNumber := ClientNumber{
				ID:       newNumber.ID,
				ClientID: newNumber.ClientID,
				Number:   newNumber.Number,
				Carrier:  newNumber.Carrier,
			}

			ctx.StatusCode(iris.StatusCreated)
			ctx.JSON(responseNumber)
		})

		// Get all numbers for a specific client
		clients.Get("/{id}/numbers", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			ctx.JSON(client.Numbers)
		})

		// Get ClientSettings for a client
		clients.Get("/{id}/settings", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			if client.Settings == nil {
				ctx.JSON(iris.Map{"message": "No web settings configured for this client"})
				return
			}

			ctx.JSON(client.Settings)
		})

		// Update ClientSettings for a client
		clients.Put("/{id}/settings", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			var updateReq struct {
				// Auth & Format
				AuthMethod *string `json:"auth_method,omitempty"`
				APIFormat  *string `json:"api_format,omitempty"`
				// Web-specific
				DisableMessageSplitting *bool   `json:"disable_message_splitting,omitempty"`
				WebhookRetries          *int    `json:"webhook_retries,omitempty"`
				WebhookTimeoutSecs      *int    `json:"webhook_timeout_secs,omitempty"`
				IncludeRawSegments      *bool   `json:"include_raw_segments,omitempty"`
				DefaultWebhook          *string `json:"default_webhook,omitempty"`
				// SMS Limits
				SMSBurstLimit   *int64 `json:"sms_burst_limit,omitempty"`
				SMSDailyLimit   *int64 `json:"sms_daily_limit,omitempty"`
				SMSMonthlyLimit *int64 `json:"sms_monthly_limit,omitempty"`
				// MMS Limits
				MMSBurstLimit   *int64 `json:"mms_burst_limit,omitempty"`
				MMSDailyLimit   *int64 `json:"mms_daily_limit,omitempty"`
				MMSMonthlyLimit *int64 `json:"mms_monthly_limit,omitempty"`
				// Limit Behavior
				LimitBoth *bool `json:"limit_both,omitempty"`
			}

			if err := ctx.ReadJSON(&updateReq); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			// Create settings if they don't exist
			if client.Settings == nil {
				client.Settings = &ClientSettings{ClientID: client.ID}
			}

			// Apply updates - Auth & Format
			if updateReq.AuthMethod != nil {
				client.Settings.AuthMethod = *updateReq.AuthMethod
			}
			if updateReq.APIFormat != nil {
				client.Settings.APIFormat = *updateReq.APIFormat
			}
			// Web-specific
			if updateReq.DisableMessageSplitting != nil {
				client.Settings.DisableMessageSplitting = *updateReq.DisableMessageSplitting
			}
			if updateReq.WebhookRetries != nil {
				client.Settings.WebhookRetries = *updateReq.WebhookRetries
			}
			if updateReq.WebhookTimeoutSecs != nil {
				client.Settings.WebhookTimeoutSecs = *updateReq.WebhookTimeoutSecs
			}
			if updateReq.IncludeRawSegments != nil {
				client.Settings.IncludeRawSegments = *updateReq.IncludeRawSegments
			}
			if updateReq.DefaultWebhook != nil {
				client.Settings.DefaultWebhook = *updateReq.DefaultWebhook
			}
			// SMS Limits
			if updateReq.SMSBurstLimit != nil {
				client.Settings.SMSBurstLimit = *updateReq.SMSBurstLimit
			}
			if updateReq.SMSDailyLimit != nil {
				client.Settings.SMSDailyLimit = *updateReq.SMSDailyLimit
			}
			if updateReq.SMSMonthlyLimit != nil {
				client.Settings.SMSMonthlyLimit = *updateReq.SMSMonthlyLimit
			}
			// MMS Limits
			if updateReq.MMSBurstLimit != nil {
				client.Settings.MMSBurstLimit = *updateReq.MMSBurstLimit
			}
			if updateReq.MMSDailyLimit != nil {
				client.Settings.MMSDailyLimit = *updateReq.MMSDailyLimit
			}
			if updateReq.MMSMonthlyLimit != nil {
				client.Settings.MMSMonthlyLimit = *updateReq.MMSMonthlyLimit
			}
			// Limit Behavior
			if updateReq.LimitBoth != nil {
				client.Settings.LimitBoth = *updateReq.LimitBoth
			}

			// Save to database
			if err := gateway.DB.Save(client.Settings).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to save settings"})
				return
			}

			ctx.JSON(iris.Map{
				"message":  "Settings updated",
				"settings": client.Settings,
			})
		})

		// Get all clients
		clients.Get("/", func(ctx iris.Context) {
			gateway.mu.RLock()
			defer gateway.mu.RUnlock()

			var clientList []Client
			for _, client := range gateway.Clients {
				// Return clients without exposing sensitive information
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
				clientList = append(clientList, c)
			}

			ctx.JSON(clientList)
		})

		// Update a number's properties
		clients.Put("/{id}/numbers/{number_id}", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			numberIDStr := ctx.Params().Get("number_id")
			numberID, err := strconv.ParseUint(numberIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			// Find the number in the client's numbers
			var targetNumber *ClientNumber
			for i := range client.Numbers {
				if client.Numbers[i].ID == uint(numberID) {
					targetNumber = &client.Numbers[i]
					break
				}
			}
			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found for this client"})
				return
			}

			var updateReq struct {
				Carrier                *string `json:"carrier,omitempty"`
				Tag                    *string `json:"tag,omitempty"`
				Group                  *string `json:"group,omitempty"`
				Webhook                *string `json:"webhook,omitempty"`
				IgnoreStopCmdSending   *bool   `json:"ignore_stop_cmd_sending,omitempty"`
				AutoReplyEnabled       *bool   `json:"auto_reply_enabled,omitempty"`
				AutoReplyMessage       *string `json:"auto_reply_message,omitempty"`
				AutoReplyCooldownSec   *int    `json:"auto_reply_cooldown_secs,omitempty"`
				EmailDeliveryEnabled   *bool   `json:"email_delivery_enabled,omitempty"`
				EmailDeliveryAddresses *string `json:"email_delivery_addresses,omitempty"`
				EmailDeliveryMode      *string `json:"email_delivery_mode,omitempty"`
			}

			if err := ctx.ReadJSON(&updateReq); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			// Apply updates
			if updateReq.Carrier != nil {
				targetNumber.Carrier = *updateReq.Carrier
			}
			if updateReq.Tag != nil {
				targetNumber.Tag = *updateReq.Tag
			}
			if updateReq.Group != nil {
				targetNumber.Group = *updateReq.Group
			}
			if updateReq.Webhook != nil {
				targetNumber.WebHook = *updateReq.Webhook
			}
			if updateReq.IgnoreStopCmdSending != nil {
				targetNumber.IgnoreStopCmdSending = *updateReq.IgnoreStopCmdSending
			}
			if updateReq.AutoReplyEnabled != nil || updateReq.AutoReplyMessage != nil || updateReq.AutoReplyCooldownSec != nil ||
				updateReq.EmailDeliveryEnabled != nil || updateReq.EmailDeliveryAddresses != nil || updateReq.EmailDeliveryMode != nil {
				if targetNumber.Settings == nil {
					targetNumber.Settings = &NumberSettings{NumberID: targetNumber.ID}
				}
				if updateReq.AutoReplyEnabled != nil {
					targetNumber.Settings.AutoReplyEnabled = *updateReq.AutoReplyEnabled
				}
				if updateReq.AutoReplyMessage != nil {
					targetNumber.Settings.AutoReplyMessage = *updateReq.AutoReplyMessage
				}
				if updateReq.AutoReplyCooldownSec != nil {
					targetNumber.Settings.AutoReplyCooldownSec = *updateReq.AutoReplyCooldownSec
				}
				if updateReq.EmailDeliveryEnabled != nil {
					targetNumber.Settings.EmailDeliveryEnabled = *updateReq.EmailDeliveryEnabled
				}
				if updateReq.EmailDeliveryAddresses != nil {
					targetNumber.Settings.EmailDeliveryAddresses = strings.TrimSpace(*updateReq.EmailDeliveryAddresses)
				}
				if updateReq.EmailDeliveryMode != nil {
					if *updateReq.EmailDeliveryMode != EmailDeliveryModeBoth && *updateReq.EmailDeliveryMode != EmailDeliveryModeEmailOnly {
						ctx.StatusCode(iris.StatusBadRequest)
						ctx.JSON(iris.Map{"error": "Invalid email_delivery_mode — must be 'both' or 'email_only'"})
						return
					}
					targetNumber.Settings.EmailDeliveryMode = *updateReq.EmailDeliveryMode
				}
				if err := gateway.DB.Save(targetNumber.Settings).Error; err != nil {
					ctx.StatusCode(iris.StatusInternalServerError)
					ctx.JSON(iris.Map{"error": "Failed to save number settings"})
					return
				}
			}

			// Save to database
			if err := gateway.DB.Save(targetNumber).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to update number"})
				return
			}

			// gateway.Numbers holds a separate copy, read by STOP handling and
			// the /numbers endpoints; keep it in step with the client's copy.
			gateway.mu.Lock()
			if idx, ok := gateway.Numbers[targetNumber.Number]; ok && idx != nil {
				idx.Carrier = targetNumber.Carrier
				idx.Tag = targetNumber.Tag
				idx.Group = targetNumber.Group
				idx.WebHook = targetNumber.WebHook
				idx.IgnoreStopCmdSending = targetNumber.IgnoreStopCmdSending
				if targetNumber.Settings != nil {
					idx.Settings = targetNumber.Settings
				}
			}
			gateway.mu.Unlock()

			ctx.JSON(iris.Map{
				"message": "Number updated",
				"number":  targetNumber,
			})
		})

		// Delete a number from a client
		clients.Delete("/{id}/numbers/{number_id}", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			numberIDStr := ctx.Params().Get("number_id")
			numberID, err := strconv.ParseUint(numberIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			// Find the number in the client's numbers
			var targetNumber *ClientNumber
			var targetIndex int
			for i := range client.Numbers {
				if client.Numbers[i].ID == uint(numberID) {
					targetNumber = &client.Numbers[i]
					targetIndex = i
					break
				}
			}
			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found for this client"})
				return
			}

			// Delete NumberSettings if exists
			if targetNumber.Settings != nil {
				gateway.DB.Delete(targetNumber.Settings)
			}

			// Delete from database
			if err := gateway.DB.Delete(targetNumber).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to delete number"})
				return
			}

			// Remove from in-memory map
			gateway.mu.Lock()
			delete(gateway.Numbers, targetNumber.Number)
			// Remove from client's Numbers slice
			client.Numbers = append(client.Numbers[:targetIndex], client.Numbers[targetIndex+1:]...)
			gateway.mu.Unlock()

			ctx.JSON(iris.Map{"message": "Number deleted", "number_id": numberID})
		})

		// Delete a client
		clients.Delete("/{id}", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			// Delete all NumberSettings for this client's numbers
			for _, num := range client.Numbers {
				if num.Settings != nil {
					gateway.DB.Delete(num.Settings)
				}
				gateway.DB.Delete(&num)
				gateway.mu.Lock()
				delete(gateway.Numbers, num.Number)
				gateway.mu.Unlock()
			}

			// Delete ClientSettings
			if client.Settings != nil {
				gateway.DB.Delete(client.Settings)
			}

			// Delete the client from database
			if err := gateway.DB.Delete(&Client{}, clientID).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to delete client"})
				return
			}

			// Remove from in-memory map
			gateway.mu.Lock()
			delete(gateway.Clients, client.Username)
			gateway.mu.Unlock()

			ctx.JSON(iris.Map{"message": "Client deleted", "client_id": clientID})
		})

		// === Failover Management ===

		// List failovers for a client
		clients.Get("/{id}/failovers", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			// Load all failovers (including disabled) from DB for management view
			var failovers []ClientFailover
			gateway.DB.Where("primary_client_id = ?", clientID).Order("priority ASC").Find(&failovers)

			// Enrich with fallback client names
			type FailoverResponse struct {
				ClientFailover
				FallbackClientName     string `json:"fallback_client_name"`
				FallbackClientUsername string `json:"fallback_client_username"`
				FallbackOnline         bool   `json:"fallback_online"`
			}

			var response []FailoverResponse
			for _, fo := range failovers {
				fr := FailoverResponse{ClientFailover: fo}
				fbClient := gateway.getClientByID(fo.FallbackClientID)
				if fbClient != nil {
					fr.FallbackClientName = fbClient.Name
					fr.FallbackClientUsername = fbClient.Username
					if gateway.SMPPServer != nil {
						fr.FallbackOnline = gateway.SMPPServer.isSessionActive(fbClient.Username)
					}
				}
				response = append(response, fr)
			}

			ctx.JSON(response)
		})

		// Add a failover entry
		clients.Post("/{id}/failovers", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Primary client not found"})
				return
			}

			var req struct {
				FallbackClientID uint `json:"fallback_client_id"`
				Priority         int  `json:"priority"`
			}

			if err := ctx.ReadJSON(&req); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			if req.FallbackClientID == 0 {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "fallback_client_id is required"})
				return
			}

			if req.FallbackClientID == uint(clientID) {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "A client cannot be its own failover"})
				return
			}

			// Verify fallback client exists
			fbClient := gateway.getClientByID(req.FallbackClientID)
			if fbClient == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Fallback client not found"})
				return
			}

			failover := ClientFailover{
				PrimaryClientID:  uint(clientID),
				FallbackClientID: req.FallbackClientID,
				Priority:         req.Priority,
				Enabled:          true,
			}

			if err := gateway.DB.Create(&failover).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to create failover: " + err.Error()})
				return
			}

			// Reload clients to pick up the new failover
			gateway.reloadClientsAndNumbers()

			ctx.StatusCode(iris.StatusCreated)
			ctx.JSON(failover)
		})

		// Update a failover entry (priority, enabled)
		clients.Put("/{id}/failovers/{failover_id}", func(ctx iris.Context) {
			failoverIDStr := ctx.Params().Get("failover_id")
			failoverID, err := strconv.ParseUint(failoverIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid failover ID"})
				return
			}

			var failover ClientFailover
			if err := gateway.DB.First(&failover, failoverID).Error; err != nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Failover not found"})
				return
			}

			var req struct {
				Priority *int  `json:"priority,omitempty"`
				Enabled  *bool `json:"enabled,omitempty"`
			}

			if err := ctx.ReadJSON(&req); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			if req.Priority != nil {
				failover.Priority = *req.Priority
			}
			if req.Enabled != nil {
				failover.Enabled = *req.Enabled
			}

			if err := gateway.DB.Save(&failover).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to update failover"})
				return
			}

			// Reload to update in-memory failover lists
			gateway.reloadClientsAndNumbers()

			ctx.JSON(iris.Map{
				"message":  "Failover updated",
				"failover": failover,
			})
		})

		// Delete a failover entry
		clients.Delete("/{id}/failovers/{failover_id}", func(ctx iris.Context) {
			failoverIDStr := ctx.Params().Get("failover_id")
			failoverID, err := strconv.ParseUint(failoverIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid failover ID"})
				return
			}

			if err := gateway.DB.Delete(&ClientFailover{}, failoverID).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to delete failover"})
				return
			}

			// Reload to update in-memory failover lists
			gateway.reloadClientsAndNumbers()

			ctx.JSON(iris.Map{"message": "Failover deleted", "failover_id": failoverID})
		})

		// Legacy (SMPP + MM4) session status for a client
		clients.Get("/{id}/legacy-status", func(ctx iris.Context) {
			clientIDStr := ctx.Params().Get("id")
			clientID, err := strconv.ParseUint(clientIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid client ID"})
				return
			}

			client := gateway.getClientByID(uint(clientID))
			if client == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Client not found"})
				return
			}

			online := false
			ip := ""
			if gateway.SMPPServer != nil {
				online = gateway.SMPPServer.isSessionActive(client.Username)
				if online {
					session, _ := gateway.SMPPServer.getSessionByUsername(client.Username)
					if session != nil {
						ipAddr, err := gateway.SMPPServer.GetClientIP(session)
						if err == nil {
							ip = ipAddr
						}
					}
				}
			}

			// MM4 session status — clientStates are keyed by hashed source IP,
			// so a client may have more than one entry; aggregate by username.
			mm4Online := false
			mm4Sessions := 0
			var mm4FirstConnect, mm4LastActivity time.Time
			if gateway.MM4Server != nil {
				gateway.MM4Server.mu.RLock()
				for _, state := range gateway.MM4Server.clientStates {
					if state.Username != client.Username {
						continue
					}
					n := state.SessionCount()
					mm4Sessions += n
					if n > 0 {
						mm4Online = true
					}
					if state.LastActivityAt.After(mm4LastActivity) {
						mm4LastActivity = state.LastActivityAt
					}
					if mm4FirstConnect.IsZero() || state.FirstConnectAt.Before(mm4FirstConnect) {
						mm4FirstConnect = state.FirstConnectAt
					}
				}
				gateway.MM4Server.mu.RUnlock()
			}

			// Also check failover status
			type FailoverStatus struct {
				ClientID uint   `json:"client_id"`
				Username string `json:"username"`
				Name     string `json:"name"`
				Priority int    `json:"priority"`
				Online   bool   `json:"online"`
			}

			var failoverStatuses []FailoverStatus
			for _, fo := range client.Failovers {
				fbClient := gateway.getClientByID(fo.FallbackClientID)
				if fbClient != nil {
					fbOnline := false
					if gateway.SMPPServer != nil {
						fbOnline = gateway.SMPPServer.isSessionActive(fbClient.Username)
					}
					failoverStatuses = append(failoverStatuses, FailoverStatus{
						ClientID: fbClient.ID,
						Username: fbClient.Username,
						Name:     fbClient.Name,
						Priority: fo.Priority,
						Online:   fbOnline,
					})
				}
			}

			ctx.JSON(iris.Map{
				"client_id": client.ID,
				"username":  client.Username,
				"online":    online,
				"ip":        ip,
				"failovers": failoverStatuses,
				"mm4": iris.Map{
					"online":           mm4Online,
					"active_sessions":  mm4Sessions,
					"first_connect_at": mm4FirstConnect,
					"last_activity_at": mm4LastActivity,
				},
			})
		})
	}
}

// SetupNumberRoutes sets up the HTTP routes for number management (standalone).
func SetupNumberRoutes(app *iris.Application, gateway *Gateway) {
	numbers := app.Party("/numbers", gateway.basicAuthMiddleware)
	{
		// Update NumberSettings for a number
		numbers.Put("/{id}/settings", func(ctx iris.Context) {
			numberIDStr := ctx.Params().Get("id")
			numberID, err := strconv.ParseUint(numberIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			// Find the number in the gateway's numbers map
			var targetNumber *ClientNumber
			gateway.mu.RLock()
			for _, num := range gateway.Numbers {
				if num.ID == uint(numberID) {
					targetNumber = num
					break
				}
			}
			gateway.mu.RUnlock()

			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found"})
				return
			}

			var updateReq struct {
				// SMS Limits
				SMSBurstLimit   *int64 `json:"sms_burst_limit,omitempty"`
				SMSDailyLimit   *int64 `json:"sms_daily_limit,omitempty"`
				SMSMonthlyLimit *int64 `json:"sms_monthly_limit,omitempty"`
				// MMS Limits
				MMSBurstLimit   *int64 `json:"mms_burst_limit,omitempty"`
				MMSDailyLimit   *int64 `json:"mms_daily_limit,omitempty"`
				MMSMonthlyLimit *int64 `json:"mms_monthly_limit,omitempty"`
				// Limit Behavior
				LimitBoth *bool `json:"limit_both,omitempty"`
				// Auto-Reply
				AutoReplyEnabled     *bool   `json:"auto_reply_enabled,omitempty"`
				AutoReplyMessage     *string `json:"auto_reply_message,omitempty"`
				AutoReplyCooldownSec *int    `json:"auto_reply_cooldown_secs,omitempty"`
				// Email Delivery
				EmailDeliveryEnabled   *bool   `json:"email_delivery_enabled,omitempty"`
				EmailDeliveryAddresses *string `json:"email_delivery_addresses,omitempty"`
				EmailDeliveryMode      *string `json:"email_delivery_mode,omitempty"`
			}

			if err := ctx.ReadJSON(&updateReq); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			// Create settings if they don't exist
			if targetNumber.Settings == nil {
				targetNumber.Settings = &NumberSettings{NumberID: targetNumber.ID}
			}

			// Apply updates
			if updateReq.SMSBurstLimit != nil {
				targetNumber.Settings.SMSBurstLimit = *updateReq.SMSBurstLimit
			}
			if updateReq.SMSDailyLimit != nil {
				targetNumber.Settings.SMSDailyLimit = *updateReq.SMSDailyLimit
			}
			if updateReq.SMSMonthlyLimit != nil {
				targetNumber.Settings.SMSMonthlyLimit = *updateReq.SMSMonthlyLimit
			}
			if updateReq.MMSBurstLimit != nil {
				targetNumber.Settings.MMSBurstLimit = *updateReq.MMSBurstLimit
			}
			if updateReq.MMSDailyLimit != nil {
				targetNumber.Settings.MMSDailyLimit = *updateReq.MMSDailyLimit
			}
			if updateReq.MMSMonthlyLimit != nil {
				targetNumber.Settings.MMSMonthlyLimit = *updateReq.MMSMonthlyLimit
			}
			if updateReq.LimitBoth != nil {
				targetNumber.Settings.LimitBoth = *updateReq.LimitBoth
			}
			if updateReq.AutoReplyEnabled != nil {
				targetNumber.Settings.AutoReplyEnabled = *updateReq.AutoReplyEnabled
			}
			if updateReq.AutoReplyMessage != nil {
				targetNumber.Settings.AutoReplyMessage = *updateReq.AutoReplyMessage
			}
			if updateReq.AutoReplyCooldownSec != nil {
				targetNumber.Settings.AutoReplyCooldownSec = *updateReq.AutoReplyCooldownSec
			}
			if updateReq.EmailDeliveryEnabled != nil {
				targetNumber.Settings.EmailDeliveryEnabled = *updateReq.EmailDeliveryEnabled
			}
			if updateReq.EmailDeliveryAddresses != nil {
				targetNumber.Settings.EmailDeliveryAddresses = strings.TrimSpace(*updateReq.EmailDeliveryAddresses)
			}
			if updateReq.EmailDeliveryMode != nil {
				if *updateReq.EmailDeliveryMode != EmailDeliveryModeBoth && *updateReq.EmailDeliveryMode != EmailDeliveryModeEmailOnly {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"error": "Invalid email_delivery_mode — must be 'both' or 'email_only'"})
					return
				}
				targetNumber.Settings.EmailDeliveryMode = *updateReq.EmailDeliveryMode
			}

			// Save to database
			if err := gateway.DB.Save(targetNumber.Settings).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to save settings"})
				return
			}

			// Also update the client's in-memory reference
			client := gateway.getClientByID(targetNumber.ClientID)
			if client != nil {
				for i := range client.Numbers {
					if client.Numbers[i].ID == targetNumber.ID {
						client.Numbers[i].Settings = targetNumber.Settings
						break
					}
				}
			}

			ctx.JSON(iris.Map{
				"message":  "Number settings updated",
				"settings": targetNumber.Settings,
			})
		})

		// Get NumberSettings for a number
		numbers.Get("/{id}/settings", func(ctx iris.Context) {
			numberIDStr := ctx.Params().Get("id")
			numberID, err := strconv.ParseUint(numberIDStr, 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			// Find the number
			var targetNumber *ClientNumber
			gateway.mu.RLock()
			for _, num := range gateway.Numbers {
				if num.ID == uint(numberID) {
					targetNumber = num
					break
				}
			}
			gateway.mu.RUnlock()

			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found"})
				return
			}

			if targetNumber.Settings == nil {
				ctx.JSON(iris.Map{"message": "No settings configured for this number"})
				return
			}

			ctx.JSON(targetNumber.Settings)
		})

		// Get auto-reply config for a number (resolved against master switch)
		numbers.Get("/{id}/auto-reply", func(ctx iris.Context) {
			numberID, err := strconv.ParseUint(ctx.Params().Get("id"), 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			var targetNumber *ClientNumber
			gateway.mu.RLock()
			for _, num := range gateway.Numbers {
				if num.ID == uint(numberID) {
					targetNumber = num
					break
				}
			}
			gateway.mu.RUnlock()

			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found"})
				return
			}

			ns := targetNumber.Settings
			effective, message := gateway.ResolveAutoReply(ns)

			destNum := gateway.getNumber(targetNumber.Number)
			suppressedByStop := destNum != nil && destNum.IgnoreStopCmdSending

			cooldown := 60
			if ns != nil && ns.AutoReplyCooldownSec > 0 {
				cooldown = ns.AutoReplyCooldownSec
			}

			ctx.JSON(iris.Map{
				"number_id":            targetNumber.ID,
				"number":               targetNumber.Number,
				"master_enabled":       gateway.AutoReplyEnabled,
				"enabled":              ns != nil && ns.AutoReplyEnabled,
				"effective_enabled":    effective && !suppressedByStop,
				"message":              nsOrEmpty(ns, func(s *NumberSettings) string { return s.AutoReplyMessage }),
				"effective_message":    message,
				"cooldown_secs":        cooldown,
				"suppressed_by_stop":   suppressedByStop,
				"env_default_fallback": gateway.AutoReplyDefaultMsg,
			})
		})

		// Update auto-reply config for a number (creates NumberSettings lazily)
		numbers.Put("/{id}/auto-reply", func(ctx iris.Context) {
			numberID, err := strconv.ParseUint(ctx.Params().Get("id"), 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			var targetNumber *ClientNumber
			gateway.mu.RLock()
			for _, num := range gateway.Numbers {
				if num.ID == uint(numberID) {
					targetNumber = num
					break
				}
			}
			gateway.mu.RUnlock()

			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found"})
				return
			}

			var updateReq struct {
				Enabled     *bool   `json:"enabled,omitempty"`
				Message     *string `json:"message,omitempty"`
				CooldownSec *int    `json:"cooldown_secs,omitempty"`
			}

			if err := ctx.ReadJSON(&updateReq); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			if targetNumber.Settings == nil {
				targetNumber.Settings = &NumberSettings{NumberID: targetNumber.ID}
			}

			if updateReq.Enabled != nil {
				targetNumber.Settings.AutoReplyEnabled = *updateReq.Enabled
			}
			if updateReq.Message != nil {
				targetNumber.Settings.AutoReplyMessage = *updateReq.Message
			}
			if updateReq.CooldownSec != nil {
				targetNumber.Settings.AutoReplyCooldownSec = *updateReq.CooldownSec
			}

			if err := gateway.DB.Save(targetNumber.Settings).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to save auto-reply settings"})
				return
			}

			// Sync into the owning client's in-memory Numbers slice.
			if client := gateway.getClientByID(targetNumber.ClientID); client != nil {
				for i := range client.Numbers {
					if client.Numbers[i].ID == targetNumber.ID {
						client.Numbers[i].Settings = targetNumber.Settings
						break
					}
				}
			}

			gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
				"WebServer.AutoReply",
				"Updated",
				logrus.InfoLevel,
				map[string]interface{}{
					"number_id":   targetNumber.ID,
					"number":      targetNumber.Number,
					"enabled":     targetNumber.Settings.AutoReplyEnabled,
					"cooldownSec": targetNumber.Settings.AutoReplyCooldownSec,
				},
			))

			ctx.JSON(iris.Map{
				"message": "Auto-reply settings updated",
				"settings": iris.Map{
					"enabled":       targetNumber.Settings.AutoReplyEnabled,
					"message":       targetNumber.Settings.AutoReplyMessage,
					"cooldown_secs": targetNumber.Settings.AutoReplyCooldownSec,
				},
			})
		})

		// Get email-delivery config for a number (resolved against master switch)
		numbers.Get("/{id}/email-delivery", func(ctx iris.Context) {
			numberID, err := strconv.ParseUint(ctx.Params().Get("id"), 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			var targetNumber *ClientNumber
			gateway.mu.RLock()
			for _, num := range gateway.Numbers {
				if num.ID == uint(numberID) {
					targetNumber = num
					break
				}
			}
			gateway.mu.RUnlock()

			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found"})
				return
			}

			ns := targetNumber.Settings
			effective, addrs, _ := gateway.ResolveEmailDelivery(ns)

			ctx.JSON(iris.Map{
				"number_id":           targetNumber.ID,
				"number":              targetNumber.Number,
				"master_enabled":      gateway.EmailDeliveryEnabled,
				"smtp_configured":     gateway.SMTPConfigured(),
				"enabled":             ns != nil && ns.EmailDeliveryEnabled,
				"effective_enabled":   effective,
				"addresses":           nsOrEmpty(ns, func(s *NumberSettings) string { return s.EmailDeliveryAddresses }),
				"effective_addresses": addrs,
				"mode":                effectiveEmailMode(ns),
			})
		})

		// Update email-delivery config for a number (creates NumberSettings lazily)
		numbers.Put("/{id}/email-delivery", func(ctx iris.Context) {
			numberID, err := strconv.ParseUint(ctx.Params().Get("id"), 10, 32)
			if err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid number ID"})
				return
			}

			var targetNumber *ClientNumber
			gateway.mu.RLock()
			for _, num := range gateway.Numbers {
				if num.ID == uint(numberID) {
					targetNumber = num
					break
				}
			}
			gateway.mu.RUnlock()

			if targetNumber == nil {
				ctx.StatusCode(iris.StatusNotFound)
				ctx.JSON(iris.Map{"error": "Number not found"})
				return
			}

			var updateReq struct {
				Enabled   *bool   `json:"enabled,omitempty"`
				Addresses *string `json:"addresses,omitempty"`
				Mode      *string `json:"mode,omitempty"`
			}

			if err := ctx.ReadJSON(&updateReq); err != nil {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid request body"})
				return
			}

			if updateReq.Mode != nil && *updateReq.Mode != EmailDeliveryModeBoth && *updateReq.Mode != EmailDeliveryModeEmailOnly {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "Invalid mode — must be 'both' or 'email_only'"})
				return
			}

			if updateReq.Addresses != nil && len(ParseEmailAddresses(*updateReq.Addresses)) == 0 && strings.TrimSpace(*updateReq.Addresses) != "" {
				ctx.StatusCode(iris.StatusBadRequest)
				ctx.JSON(iris.Map{"error": "No valid email addresses found"})
				return
			}

			if targetNumber.Settings == nil {
				targetNumber.Settings = &NumberSettings{NumberID: targetNumber.ID}
			}

			if updateReq.Enabled != nil {
				targetNumber.Settings.EmailDeliveryEnabled = *updateReq.Enabled
			}
			if updateReq.Addresses != nil {
				targetNumber.Settings.EmailDeliveryAddresses = strings.TrimSpace(*updateReq.Addresses)
			}
			if updateReq.Mode != nil {
				targetNumber.Settings.EmailDeliveryMode = *updateReq.Mode
			}

			if err := gateway.DB.Save(targetNumber.Settings).Error; err != nil {
				ctx.StatusCode(iris.StatusInternalServerError)
				ctx.JSON(iris.Map{"error": "Failed to save email-delivery settings"})
				return
			}

			// Sync into the owning client's in-memory Numbers slice.
			if client := gateway.getClientByID(targetNumber.ClientID); client != nil {
				for i := range client.Numbers {
					if client.Numbers[i].ID == targetNumber.ID {
						client.Numbers[i].Settings = targetNumber.Settings
						break
					}
				}
			}

			gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
				"WebServer.EmailDelivery",
				"Updated",
				logrus.InfoLevel,
				map[string]interface{}{
					"number_id": targetNumber.ID,
					"number":    targetNumber.Number,
					"enabled":   targetNumber.Settings.EmailDeliveryEnabled,
					"mode":      targetNumber.Settings.EmailDeliveryMode,
				},
			))

			ctx.JSON(iris.Map{
				"message": "Email-delivery settings updated",
				"settings": iris.Map{
					"enabled":   targetNumber.Settings.EmailDeliveryEnabled,
					"addresses": targetNumber.Settings.EmailDeliveryAddresses,
					"mode":      targetNumber.Settings.EmailDeliveryMode,
				},
			})
		})
	}
}
func (gateway *Gateway) webInboundCarrier(ctx iris.Context) {
	// Extract the 'carrier' parameter from the URL
	carrier := ctx.Params().Get("carrier") // the carrier is the uuid of the carrier
	if carrier == "" {
		// Respond with 400 Bad Request
		ctx.StatusCode(http.StatusBadRequest)
		ctx.WriteString("carrier parameter is required")
		return
	}

	// Retrieve the corresponding inbound route handler
	carrierObj, exists := gateway.CarrierUUIDs[carrier]
	if exists {
		inboundRoute, exists := gateway.Carriers[carrierObj.Name]
		if exists {
			gateway.Ops.CarrierInbound(carrierObj.Name)

			// Call the Inbound method of the carrier handler
			err := inboundRoute.Inbound(ctx)
			if err != nil {
				// Respond with 500 Internal Server Error
				ctx.StatusCode(http.StatusInternalServerError)
				ctx.WriteString("failed to process inbound message")
				return
			}
			return
		}
		// Successfully processed the inbound message
		return
	}

	// Log the error for unknown carrier
	gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
		"WebServer.Carrier",
		"Unknown carrier UUID",
		logrus.WarnLevel,
		map[string]interface{}{
			"carrier_uuid": carrier,
		},
	))
	// Respond with 404 Not Found
	ctx.StatusCode(http.StatusNotFound)
	ctx.WriteString("carrier not found")
}

func (gateway *Gateway) webMediaFile(ctx iris.Context) {
	pathToken := ctx.Params().Get("token")
	if pathToken == "" {
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"WebServer.Media.Access",
			"Missing access token",
			logrus.WarnLevel,
			map[string]interface{}{
				"client_ip":  ctx.RemoteAddr(),
				"user_agent": ctx.GetHeader("User-Agent"),
				"success":    false,
			},
		))
		ctx.StatusCode(http.StatusBadRequest)
		ctx.WriteString("access token is required")
		return
	}

	accessToken := pathToken
	if idx := strings.Index(pathToken, "."); idx != -1 {
		accessToken = pathToken[:idx]
	}

	clientIP := ctx.Values().GetString("client_ip")
	if clientIP == "" {
		clientIP = ctx.RemoteAddr()
	}
	userAgent := ctx.GetHeader("User-Agent")

	if accessToken == "" {
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"WebServer.Media.Access",
			"Missing access token",
			logrus.WarnLevel,
			map[string]interface{}{
				"client_ip":  clientIP,
				"user_agent": userAgent,
				"success":    false,
			},
		))
		ctx.StatusCode(http.StatusBadRequest)
		ctx.WriteString("access token is required")
		return
	}

	// Retrieve the media file from the database using UUID token
	mediaFile, err := gateway.getMediaFileByToken(accessToken)
	if err != nil {
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"WebServer.Media.Access",
			"Failed to retrieve media file",
			logrus.WarnLevel,
			map[string]interface{}{
				"access_token": accessToken,
				"client_ip":    clientIP,
				"user_agent":   userAgent,
				"success":      false,
				"error_reason": err.Error(),
			},
		))
		ctx.StatusCode(http.StatusNotFound)
		ctx.WriteString("media file not found")
		return
	}

	if strings.Contains(mediaFile.ContentType, "application/smil") {
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"WebServer.Media.Access",
			"SMIL content type not supported",
			logrus.WarnLevel,
			map[string]interface{}{
				"access_token": accessToken,
				"client_ip":    clientIP,
				"user_agent":   userAgent,
				"success":      false,
				"error_reason": "smil_not_supported",
			},
		))
		ctx.StatusCode(500)
		return
	}

	// Decode the Base64-encoded data
	fileBytes, err := base64.StdEncoding.DecodeString(mediaFile.Base64Data)
	if err != nil {
		gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
			"WebServer.Media.Access",
			"Failed to decode Base64 media data",
			logrus.ErrorLevel,
			map[string]interface{}{
				"access_token": accessToken,
				"client_ip":    clientIP,
				"user_agent":   userAgent,
				"success":      false,
				"error_reason": "base64_decode_failed",
			},
		))
		ctx.StatusCode(http.StatusInternalServerError)
		ctx.WriteString("failed to decode file data")
		return
	}

	// Log successful access
	gateway.LogManager.SendLog(gateway.LogManager.BuildLog(
		"WebServer.Media.Access",
		"Media file accessed",
		logrus.InfoLevel,
		map[string]interface{}{
			"access_token": accessToken,
			"file_name":    mediaFile.FileName,
			"content_type": mediaFile.ContentType,
			"client_ip":    clientIP,
			"user_agent":   userAgent,
			"success":      true,
		},
	))

	// Set the appropriate Content-Type header
	ctx.ContentType(mediaFile.ContentType)

	// Optionally, set Content-Disposition to suggest a filename for download
	// Uncomment the following line if you want the browser to prompt a download
	// ctx.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", mediaFile.FileName))

	// Send the file bytes as the response
	ctx.Write(fileBytes)
}

func (gateway *Gateway) webReloadData(ctx iris.Context) {
	if err := gateway.reloadClientsAndNumbers(); err != nil {
		ctx.StatusCode(500)
		ctx.JSON(iris.Map{"error": err.Error()})
		return
	}
	ctx.JSON(iris.Map{"status": "Data reloaded successfully"})
}

func isPrivateIP(ip net.IP) bool {
	for _, cidr := range trustedProxies {
		_, network, err := net.ParseCIDR(cidr)
		if err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

func ProxyIPMiddleware(ctx iris.Context) {
	remoteIP := net.ParseIP(ctx.RemoteAddr())
	if remoteIP == nil {
		ctx.Values().Set("client_ip", ctx.RemoteAddr())
		ctx.Next()
		return
	}

	if !isPrivateIP(remoteIP) {
		ctx.Values().Set("client_ip", remoteIP.String())
		ctx.Next()
		return
	}

	if forwardedFor := ctx.GetHeader("X-Forwarded-For"); forwardedFor != "" {
		ips := strings.Split(forwardedFor, ",")
		for _, ip := range ips {
			parsedIP := net.ParseIP(strings.TrimSpace(ip))
			if parsedIP != nil && !isPrivateIP(parsedIP) {
				ctx.Values().Set("client_ip", parsedIP.String())
				ctx.Next()
				return
			}
		}
	}

	if realIP := ctx.GetHeader("X-Real-IP"); realIP != "" {
		parsedIP := net.ParseIP(realIP)
		if parsedIP != nil && !isPrivateIP(parsedIP) {
			ctx.Values().Set("client_ip", parsedIP.String())
			ctx.Next()
			return
		}
	}

	// If we couldn't determine a public IP, fall back to the remote address
	ctx.Values().Set("client_ip", ctx.RemoteAddr())
	ctx.Next()
}

// clientAuthMiddleware authenticates using Basic Auth (username:password) or Bearer token.
// Bearer token should be the base64-encoded username:password (for Bicom compatibility).
// Also supports API key tokens: Bearer gw_live_<key> for external app authentication.
// Only 'web' type clients can use this API - legacy clients must use SMPP.
// Auth method is validated against client's api_format setting:
// - bicom: expects Bearer token
// - generic/telnyx/other: expects Basic Auth
func (gateway *Gateway) clientAuthMiddleware(ctx iris.Context) {
	var username, password string
	var authMethod string // "basic", "bearer", or "api_key"
	var apiKey *TenantAPIKey

	// Try Basic Auth first
	username, password, ok := ctx.Request().BasicAuth()
	if ok {
		authMethod = "basic"
	}

	// If no Basic Auth, try Bearer token
	if !ok {
		authHeader := ctx.GetHeader("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token := strings.TrimPrefix(authHeader, "Bearer ")

			// Check if this is a gw_live_ API key
			if strings.HasPrefix(token, "gw_live_") {
				apiKey = gateway.lookupAPIKey(token)
				if apiKey != nil {
					authMethod = "api_key"
					ok = true
				} else {
					logWebAuthFailure(ctx, gateway, "Invalid or expired API key", "", "api_key", nil)
					unauthorized(ctx, gateway, "Invalid or expired API key")
					return
				}
			} else {
				// Traditional Bearer: base64(username:password)
				decoded, err := base64.StdEncoding.DecodeString(token)
				if err == nil {
					parts := strings.SplitN(string(decoded), ":", 2)
					if len(parts) == 2 {
						username = parts[0]
						password = parts[1]
						authMethod = "bearer"
						ok = true
					}
				}
			}
		}
	}

	if !ok {
		logWebAuthFailure(ctx, gateway, "Missing or malformed Authorization header", username, authMethod, nil)
		unauthorized(ctx, gateway, "Authentication required")
		return
	}

	var client *Client

	if authMethod == "api_key" {
		// API key auth: resolve client from key's ClientID
		client = gateway.getClientByID(apiKey.ClientID)
		if client == nil {
			logWebAuthFailure(ctx, gateway, "API key's associated client not found", "", "api_key", nil)
			unauthorized(ctx, gateway, "API key's associated client not found")
			return
		}
		// Enforce per-key rate limit
		if apiKey.RateLimit > 0 {
			if !globalAPIKeyRateLimiter.checkRateLimit(apiKey.ID, apiKey.RateLimit) {
				ctx.StatusCode(iris.StatusTooManyRequests)
				ctx.JSON(iris.Map{
					"error":      "rate_limit_exceeded",
					"message":    fmt.Sprintf("API key rate limit exceeded (%d requests/minute)", apiKey.RateLimit),
					"rate_limit": apiKey.RateLimit,
				})
				return
			}
		}
		// Touch last used timestamp (async)
		apiKey.TouchLastUsed(gateway.DB)
	} else {
		// Traditional auth: look up client by username
		if username == "" {
			logWebAuthFailure(ctx, gateway, "Empty username in credentials", "", authMethod, nil)
			unauthorized(ctx, gateway, "Authentication required")
			return
		}

		gateway.mu.RLock()
		var exists bool
		client, exists = gateway.Clients[username]
		gateway.mu.RUnlock()

		if !exists {
			logWebAuthFailure(ctx, gateway, "Unknown username", username, authMethod, nil)
			unauthorized(ctx, gateway, "Invalid credentials")
			return
		}

		// Password check
		if client.Password != password {
			logWebAuthFailure(ctx, gateway, "Password mismatch", username, authMethod, client)
			unauthorized(ctx, gateway, "Invalid credentials")
			return
		}
	}

	// Only web clients can use REST API - legacy clients must use SMPP
	if client.Type != "" && client.Type != "web" {
		logWebAuthFailure(ctx, gateway, "Legacy client attempted REST API access", username, authMethod, client)
		ctx.StatusCode(iris.StatusForbidden)
		ctx.JSON(iris.Map{
			"status":  "error",
			"message": "Legacy clients must use SMPP protocol, not REST API",
		})
		return
	}

	// Validate auth method matches client's auth_method setting (skip for API key auth)
	if authMethod != "api_key" {
		expectedAuth := "basic" // default
		if client.Settings != nil && client.Settings.AuthMethod != "" {
			expectedAuth = client.Settings.AuthMethod
		}

		if expectedAuth != authMethod {
			logWebAuthFailure(ctx, gateway, fmt.Sprintf("Auth method mismatch: client requires %s", expectedAuth), username, authMethod, client)
			ctx.StatusCode(iris.StatusUnauthorized)
			ctx.JSON(iris.Map{
				"status":  "error",
				"message": fmt.Sprintf("Client requires %s authentication", expectedAuth),
			})
			return
		}
	}

	// Set client in context
	ctx.Values().Set("client", client)
	ctx.Values().Set("auth_method", authMethod)
	if apiKey != nil {
		ctx.Values().Set("api_key", apiKey)
	}
	ctx.Next()
}

// WebMediaItem represents a media file in the JSON payload.
type WebMediaItem struct {
	Filename    string `json:"filename"`     // e.g. "photo.jpg"
	Content     string `json:"content"`      // Base64 encoded content
	ContentType string `json:"content_type"` // e.g. "image/jpeg"
	URL         string `json:"url"`          // Alternative: URL to media (for Bicom/Telnyx)
}

// WebMessageRequest represents the incoming JSON payload for sending a message (generic format).
type WebMessageRequest struct {
	ClientID uint           `json:"client_id"` // Explicit client ID (validated against auth)
	From     string         `json:"from"`      // Sender number (must belong to client)
	To       string         `json:"to"`
	Text     string         `json:"text"`
	Media    []WebMediaItem `json:"media,omitempty"`
}

// BicomMessageRequest represents Bicom's inbound message format.
type BicomMessageRequest struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	Text      string   `json:"text"`
	MediaURLs []string `json:"media_urls,omitempty"`
}

// TelnyxMessageRequest represents Telnyx's webhook-like inbound format.
type TelnyxMessageRequest struct {
	Data struct {
		EventType string `json:"event_type"`
		Payload   struct {
			From struct {
				PhoneNumber string `json:"phone_number"`
			} `json:"from"`
			To []struct {
				PhoneNumber string `json:"phone_number"`
			} `json:"to"`
			Text  string `json:"text"`
			Media []struct {
				URL         string `json:"url"`
				ContentType string `json:"content_type"`
			} `json:"media,omitempty"`
		} `json:"payload"`
	} `json:"data"`
}

// ParsedMessage is the normalized internal format after parsing any API format.
type ParsedMessage struct {
	From  string
	To    string
	Text  string
	Media []WebMediaItem
}

// fetchMediaFromURL downloads media content from a URL and returns the content bytes, content type, and filename.
// This is used when web clients (Bicom/Telnyx) send media_urls instead of base64 content.
func fetchMediaFromURL(mediaURL string, timeout time.Duration) (content []byte, contentType string, filename string, err error) {
	client := &http.Client{
		Timeout: timeout,
	}

	req, err := http.NewRequest("GET", mediaURL, nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Include a short body preview — error pages usually explain why
		// (auth failure, expired media, etc.)
		preview, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return nil, "", "", fmt.Errorf("non-OK HTTP status: %s (content-type: %q, body preview: %q)",
			resp.Status, resp.Header.Get("Content-Type"), string(preview))
	}

	content, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", "", fmt.Errorf("error reading media content: %w", err)
	}

	// Get content type from response header
	contentType = resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	// Derive filename from URL path
	filename = path.Base(mediaURL)
	if filename == "" || filename == "." || filename == "/" {
		filename = uuid.New().String()
	}

	return content, contentType, filename, nil
}

// SetupMessageRoutes sets up the HTTP routes for message sending (Web Clients).
func SetupMessageRoutes(app *iris.Application, gateway *Gateway) {
	messages := app.Party("/messages", gateway.clientAuthMiddleware)
	{
		// Handler for sending messages - shared between /messages/send and POST /messages
		sendMessageHandler := func(ctx iris.Context) {
			lm := gateway.LogManager

			// Log incoming request immediately (before any processing)
			clientIP := ctx.RemoteAddr()
			authHeader := ctx.GetHeader("Authorization")
			authType := "none"
			if strings.HasPrefix(authHeader, "Bearer ") {
				authType = "bearer"
			} else if strings.HasPrefix(authHeader, "Basic ") {
				authType = "basic"
			}
			lm.SendLog(lm.BuildLog(
				"WebServer.Messages.Send",
				"IncomingRequest",
				logrus.InfoLevel,
				map[string]interface{}{
					"clientIP":    clientIP,
					"method":      ctx.Method(),
					"path":        ctx.Path(),
					"authType":    authType,
					"userAgent":   ctx.GetHeader("User-Agent"),
					"contentType": ctx.GetHeader("Content-Type"),
				},
			))

			// Get authenticated client
			client := ctx.Values().Get("client").(*Client)

			// Check API key scope if authenticated via API key
			apiKeyVal := ctx.Values().Get("api_key")
			var apiKey *TenantAPIKey
			if apiKeyVal != nil {
				apiKey = apiKeyVal.(*TenantAPIKey)
				if !apiKey.HasScope("send") {
					ctx.StatusCode(iris.StatusForbidden)
					ctx.JSON(iris.Map{"error": "API key does not have 'send' scope"})
					return
				}
			}

			// Determine API format from client settings
			apiFormat := "generic"
			if client.Settings != nil && client.Settings.APIFormat != "" {
				apiFormat = client.Settings.APIFormat
			}

			lm.SendLog(lm.BuildLog(
				"WebServer.Messages.Send",
				"ClientAuthenticated",
				logrus.InfoLevel,
				map[string]interface{}{
					"clientID":   client.ID,
					"clientName": client.Username,
					"apiFormat":  apiFormat,
					"clientType": client.Type,
				},
			))

			// Parse request based on format
			var parsed ParsedMessage
			switch apiFormat {
			case "bicom":
				var req BicomMessageRequest
				if err := ctx.ReadJSON(&req); err != nil {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"status": "error", "message": "Invalid Bicom format request body"})
					return
				}
				parsed.From = req.From
				parsed.To = req.To
				parsed.Text = req.Text
				// Convert media URLs to WebMediaItems
				for _, url := range req.MediaURLs {
					parsed.Media = append(parsed.Media, WebMediaItem{URL: url})
				}

			case "telnyx":
				var req TelnyxMessageRequest
				if err := ctx.ReadJSON(&req); err != nil {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"error": "Invalid Telnyx format request body"})
					return
				}
				parsed.From = req.Data.Payload.From.PhoneNumber
				if len(req.Data.Payload.To) > 0 {
					parsed.To = req.Data.Payload.To[0].PhoneNumber
				}
				parsed.Text = req.Data.Payload.Text
				for _, m := range req.Data.Payload.Media {
					parsed.Media = append(parsed.Media, WebMediaItem{URL: m.URL, ContentType: m.ContentType})
				}

			default: // "generic"
				var req WebMessageRequest
				if err := ctx.ReadJSON(&req); err != nil {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"error": "Invalid request body"})
					return
				}
				// Validate client_id matches authenticated client
				if req.ClientID != 0 && req.ClientID != client.ID {
					ctx.StatusCode(iris.StatusForbidden)
					ctx.JSON(iris.Map{"error": "Authenticated client does not match specified client_id"})
					return
				}
				parsed.From = req.From
				parsed.To = req.To
				parsed.Text = req.Text
				parsed.Media = req.Media
			}

			// Log parsed message details (including media URLs for debugging)
			mediaURLs := make([]string, 0, len(parsed.Media))
			for _, m := range parsed.Media {
				if m.URL != "" {
					mediaURLs = append(mediaURLs, m.URL)
				}
			}
			textPreview := parsed.Text
			if len(textPreview) > 50 {
				textPreview = textPreview[:50] + "..."
			}
			lm.SendLog(lm.BuildLog(
				"WebServer.Messages.Send",
				"MessageParsed",
				logrus.InfoLevel,
				map[string]interface{}{
					"clientID":    client.ID,
					"clientName":  client.Username,
					"apiFormat":   apiFormat,
					"from":        parsed.From,
					"to":          parsed.To,
					"textPreview": textPreview,
					"textLength":  len(parsed.Text),
					"mediaCount":  len(parsed.Media),
					"mediaURLs":   mediaURLs,
				},
			))

			if parsed.To == "" {
				if apiFormat == "bicom" {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"status": "error", "message": "'to' field is required"})
				} else {
					ctx.StatusCode(iris.StatusBadRequest)
					ctx.JSON(iris.Map{"error": "'to' field is required"})
				}
				return
			}

			// Validate From
			fromNumber := parsed.From
			if fromNumber == "" {
				if len(client.Numbers) == 1 {
					fromNumber = client.Numbers[0].Number
				} else {
					if apiFormat == "bicom" {
						ctx.StatusCode(iris.StatusBadRequest)
						ctx.JSON(iris.Map{"status": "error", "message": "'from' field is required when multiple numbers exist"})
					} else {
						ctx.StatusCode(iris.StatusBadRequest)
						ctx.JSON(iris.Map{"error": "'from' field is required when multiple numbers exist"})
					}
					return
				}
			} else {
				// verify ownership
				owned := false
				for _, n := range client.Numbers {
					if n.Number == fromNumber { // loose match? or exact?
						owned = true
						break
					}
					// Check e164 match if stored with +
					if strings.TrimPrefix(n.Number, "+") == strings.TrimPrefix(fromNumber, "+") {
						fromNumber = n.Number // Use stored format
						owned = true
						break
					}
				}
				if !owned {
					if apiFormat == "bicom" {
						ctx.StatusCode(iris.StatusForbidden)
						ctx.JSON(iris.Map{"status": "error", "message": "You do not own the 'from' number"})
					} else {
						ctx.StatusCode(iris.StatusForbidden)
						ctx.JSON(iris.Map{"error": "You do not own the 'from' number"})
					}
					return
				}
			}

			// API key number scoping check
			if apiKey != nil && !apiKey.IsNumberAllowed(fromNumber) {
				ctx.StatusCode(iris.StatusForbidden)
				ctx.JSON(iris.Map{"error": "API key is not authorized to send from this number"})
				return
			}

			// Construct Queue Item
			msgType := MsgQueueItemType.SMS
			if len(parsed.Media) > 0 {
				msgType = MsgQueueItemType.MMS
			}

			// --- COMPREHENSIVE LIMIT CHECK (Synchronous for API) ---
			// Use the same limit checking logic as the router for consistency
			limitResult := gateway.CheckMessageLimits(client, fromNumber, string(msgType), "outbound")
			if limitResult != nil && !limitResult.Allowed {
				if apiFormat == "bicom" {
					ctx.StatusCode(iris.StatusTooManyRequests)
					ctx.JSON(iris.Map{"status": "error", "message": limitResult.Message})
				} else {
					ctx.StatusCode(iris.StatusTooManyRequests)
					ctx.JSON(iris.Map{
						"error":         "rate_limit_exceeded",
						"message":       limitResult.Message,
						"limit_type":    limitResult.LimitType,
						"period":        limitResult.Period,
						"number":        limitResult.Number,
						"current_usage": limitResult.CurrentUsage,
						"limit":         limitResult.Limit,
					})
				}
				return
			}
			// --- END LIMIT CHECK ---

			// Parse Media - fetch from URLs if needed and prepare for transcoding
			var files []MsgFile
			var originalSizeBytes int
			if msgType == MsgQueueItemType.MMS {
				for _, media := range parsed.Media {
					var content []byte
					var contentType string
					var filename string

					if media.URL != "" {
						// Fetch media from URL (for Bicom/Telnyx clients)
						lm.SendLog(lm.BuildLog(
							"WebServer.Messages.Send",
							"FetchingMediaFromURL",
							logrus.InfoLevel,
							map[string]interface{}{
								"clientID":   client.ID,
								"clientName": client.Username,
								"url":        media.URL,
							},
						))

						fetchedContent, fetchedContentType, fetchedFilename, err := fetchMediaFromURL(media.URL, 30*time.Second)
						if err != nil {
							lm.SendLog(lm.BuildLog(
								"WebServer.Messages.Send",
								"MediaFetchError",
								logrus.ErrorLevel,
								map[string]interface{}{
									"clientID":   client.ID,
									"clientName": client.Username,
									"url":        media.URL,
									"error":      err.Error(),
								},
							))
							// Return error to client for Bicom format
							if apiFormat == "bicom" {
								ctx.StatusCode(iris.StatusBadRequest)
								ctx.JSON(iris.Map{"status": "error", "message": fmt.Sprintf("Failed to fetch media from URL: %s", media.URL)})
							} else {
								ctx.StatusCode(iris.StatusBadRequest)
								ctx.JSON(iris.Map{"error": fmt.Sprintf("Failed to fetch media from URL: %s", media.URL)})
							}
							return
						}

						content = fetchedContent
						contentType = fetchedContentType
						filename = fetchedFilename

						// Use provided content type if available
						if media.ContentType != "" {
							contentType = media.ContentType
						}
						// Use provided filename if available
						if media.Filename != "" {
							filename = media.Filename
						}

						lm.SendLog(lm.BuildLog(
							"WebServer.Messages.Send",
							"MediaFetchSuccess",
							logrus.InfoLevel,
							map[string]interface{}{
								"clientID":    client.ID,
								"clientName":  client.Username,
								"url":         media.URL,
								"contentType": contentType,
								"filename":    filename,
								"sizeBytes":   len(content),
							},
						))
					} else if media.Content != "" {
						// Decode base64 content (for generic format with inline content)
						decodedContent, err := base64.StdEncoding.DecodeString(media.Content)
						if err != nil {
							lm.SendLog(lm.BuildLog(
								"WebServer.Messages.Send",
								"Base64DecodeError",
								logrus.ErrorLevel,
								map[string]interface{}{
									"clientID":   client.ID,
									"clientName": client.Username,
									"filename":   media.Filename,
									"error":      err.Error(),
								},
							))
							ctx.StatusCode(iris.StatusBadRequest)
							ctx.JSON(iris.Map{"error": "Invalid base64 content in media"})
							return
						}
						content = decodedContent
						contentType = media.ContentType
						filename = media.Filename
					} else {
						// No content or URL provided
						lm.SendLog(lm.BuildLog(
							"WebServer.Messages.Send",
							"MediaNoContentOrURL",
							logrus.WarnLevel,
							map[string]interface{}{
								"clientID":   client.ID,
								"clientName": client.Username,
							},
						))
						continue
					}

					originalSizeBytes += len(content)
					// Base64-encode content for transcoder compatibility
					// The transcoder expects Content to be base64-encoded (as from MM4 MIME parsing)
					base64Content := base64.StdEncoding.EncodeToString(content)
					files = append(files, MsgFile{
						Filename:    filename,
						ContentType: contentType,
						Content:     []byte(base64Content), // Base64-encoded for transcoder
					})
				}
			}

			logID := uuid.New().String()

			// Get client IP for tracking
			clientIP = ctx.Values().GetString("client_ip")
			if clientIP == "" {
				clientIP = ctx.RemoteAddr()
			}

			// For MMS with files, route through transcoding pipeline (like MM4)
			if msgType == MsgQueueItemType.MMS && len(files) > 0 {
				// Shallow-copy the client so transcode pipeline code can never
				// mutate the shared in-memory cache entry (gateway.Clients).
				clientSnapshot := *client
				// Create MM4Message for transcoding (similar to MM4 inbound flow)
				mm4Message := &MM4Message{
					From:          fromNumber,
					To:            parsed.To,
					Files:         files,
					TransactionID: logID,
					MessageID:     logID,
					Client:        &clientSnapshot,
				}

				lm.SendLog(lm.BuildLog(
					"WebServer.Messages.Send",
					"RoutingToTranscoder",
					logrus.InfoLevel,
					map[string]interface{}{
						"logID":             logID,
						"clientID":          client.ID,
						"clientName":        client.Username,
						"from":              fromNumber,
						"to":                parsed.To,
						"fileCount":         len(files),
						"originalSizeBytes": originalSizeBytes,
					},
				))

				// Send to transcoding channel (async processing)
				gateway.MM4Server.MediaTranscodeChan <- mm4Message
			} else {
				// SMS or MMS without media - route directly
				item := MsgQueueItem{
					LogID:             logID,
					To:                parsed.To,
					From:              fromNumber,
					Type:              msgType,
					message:           parsed.Text,
					files:             files,
					ReceivedTimestamp: time.Now(),
					SourceIP:          clientIP,
					OriginalSizeBytes: originalSizeBytes,
				}

				// Inject into Router
				gateway.Router.ClientMsgChan <- item
			}

			// Return success immediately (Async)
			// Bicom expects HTTP 200 with {"status": "success", "message": ""}
			if apiFormat == "bicom" {
				ctx.StatusCode(iris.StatusOK)
				ctx.JSON(iris.Map{"status": "success", "message": ""})
			} else {
				ctx.StatusCode(iris.StatusAccepted)
				ctx.JSON(iris.Map{
					"status": "queued",
					"id":     logID,
				})
			}
		}

		// Register both routes - /messages/send (original) and /messages (Bicom compatibility)
		messages.Post("/send", sendMessageHandler)
		messages.Post("/", sendMessageHandler) // Bicom sends to /messages instead of /messages/send

		// GET /messages/usage - Check current usage against limits
		messages.Get("/usage", func(ctx iris.Context) {
			client := ctx.Values().Get("client").(*Client)

			// Check API key scope if authenticated via API key
			apiKeyVal := ctx.Values().Get("api_key")
			if apiKeyVal != nil {
				apiKey := apiKeyVal.(*TenantAPIKey)
				if !apiKey.HasScope("usage") {
					ctx.StatusCode(iris.StatusForbidden)
					ctx.JSON(iris.Map{"error": "API key does not have 'usage' scope"})
					return
				}
			}

			ctx.JSON(gateway.buildClientUsage(client))
		})

		// GET /messages/history - Retrieve message history for the authenticated client
		messages.Get("/history", func(ctx iris.Context) {
			client := ctx.Values().Get("client").(*Client)

			// Check API key scope if authenticated via API key
			apiKeyVal := ctx.Values().Get("api_key")
			if apiKeyVal != nil {
				apiKey := apiKeyVal.(*TenantAPIKey)
				if !apiKey.HasScope("usage") {
					ctx.StatusCode(iris.StatusForbidden)
					ctx.JSON(iris.Map{"error": "API key does not have 'usage' scope"})
					return
				}
			}

			// Pagination
			page, _ := strconv.Atoi(ctx.URLParamDefault("page", "1"))
			perPage, _ := strconv.Atoi(ctx.URLParamDefault("per_page", "50"))
			if page < 1 {
				page = 1
			}
			if perPage < 1 {
				perPage = 50
			}
			if perPage > 200 {
				perPage = 200
			}
			offset := (page - 1) * perPage

			// Build query
			query := gateway.DB.Where("client_id = ?", client.ID)

			// Filter: from number
			if from := ctx.URLParam("from"); from != "" {
				query = query.Where(`"from" IN ?`, numberVariants(from))
			}

			// Filter: to number
			if to := ctx.URLParam("to"); to != "" {
				query = query.Where(`"to" IN ?`, numberVariants(to))
			}

			// Filter: message type (sms/mms)
			if msgType := ctx.URLParam("type"); msgType != "" {
				query = query.Where("type = ?", msgType)
			}

			// Filter: delivery status (sent/delivered/failed/rejected), comma-separated
			if status := ctx.URLParam("status"); status != "" {
				query = query.Where("status IN ?", strings.Split(status, ","))
			}

			// Filter: direction (inbound/outbound)
			if direction := ctx.URLParam("direction"); direction != "" {
				query = query.Where("direction = ?", direction)
			}

			// Filter: since (date or RFC3339)
			if since := ctx.URLParam("since"); since != "" {
				if t, err := time.Parse("2006-01-02", since); err == nil {
					query = query.Where("received_timestamp >= ?", t)
				} else if t, err := time.Parse(time.RFC3339, since); err == nil {
					query = query.Where("received_timestamp >= ?", t)
				}
			}

			// Filter: until (date or RFC3339)
			if until := ctx.URLParam("until"); until != "" {
				if t, err := time.Parse("2006-01-02", until); err == nil {
					query = query.Where("received_timestamp <= ?", t.Add(24*time.Hour))
				} else if t, err := time.Parse(time.RFC3339, until); err == nil {
					query = query.Where("received_timestamp <= ?", t)
				}
			}

			// Total count
			var totalCount int64
			query.Model(&MsgRecordDBItem{}).Count(&totalCount)

			// Fetch page
			var records []MsgRecordDBItem
			query.Order("received_timestamp DESC").
				Offset(offset).
				Limit(perPage).
				Find(&records)

			ctx.Header("X-Total-Count", strconv.FormatInt(totalCount, 10))
			ctx.Header("X-Page", strconv.Itoa(page))
			ctx.Header("X-Per-Page", strconv.Itoa(perPage))

			ctx.JSON(iris.Map{
				"messages":    records,
				"total_count": totalCount,
				"page":        page,
				"per_page":    perPage,
			})
		})
	}
}

// buildClientUsage reports a client's usage against its limits for each
// period, plus daily outbound usage per number. Shared by the client-facing
// /messages/usage and the admin /clients/{id}/usage endpoints.
func (gateway *Gateway) buildClientUsage(client *Client) iris.Map {
	// Helper to build period usage
	buildPeriodUsage := func(msgType string, period string) iris.Map {
		periodStart := GetPeriodStart(client, period)
		used, _ := gateway.GetUsageCountByType(client.ID, "", msgType, periodStart)

		var limit int64
		if client.Settings != nil {
			limit, _, _ = getEffectiveLimit(client.Settings, nil, msgType, period)
		}

		var remaining interface{} = nil
		if limit > 0 {
			rem := limit - used
			if rem < 0 {
				rem = 0
			}
			remaining = rem
		}

		return iris.Map{
			"current_usage": used,
			"limit":         limit,
			"remaining":     remaining,
		}
	}

	// Build comprehensive client usage
	clientUsage := iris.Map{
		"username": client.Username,
		"type":     client.Type,
		"sms": iris.Map{
			"burst":   buildPeriodUsage("sms", "burst"),
			"daily":   buildPeriodUsage("sms", "daily"),
			"monthly": buildPeriodUsage("sms", "monthly"),
		},
		"mms": iris.Map{
			"burst":   buildPeriodUsage("mms", "burst"),
			"daily":   buildPeriodUsage("mms", "daily"),
			"monthly": buildPeriodUsage("mms", "monthly"),
		},
	}

	// Build per-number usage (focusing on daily for numbers)
	numberUsage := make([]iris.Map, 0, len(client.Numbers))
	dailyStart := GetPeriodStart(client, "daily")

	for _, num := range client.Numbers {
		// Use direction-aware counting to match limit enforcement behavior (outbound only by default)
		smsUsedOut, _ := gateway.GetUsageCountWithDirection(client.ID, num.Number, "sms", "outbound", dailyStart)
		mmsUsedOut, _ := gateway.GetUsageCountWithDirection(client.ID, num.Number, "mms", "outbound", dailyStart)

		// Get number limits and limit_both setting
		var smsDailyLimit, mmsDailyLimit int64
		limitBoth := false
		if num.Settings != nil {
			if num.Settings.SMSDailyLimit > 0 {
				smsDailyLimit = num.Settings.SMSDailyLimit
			}
			if num.Settings.MMSDailyLimit > 0 {
				mmsDailyLimit = num.Settings.MMSDailyLimit
			}
			limitBoth = num.Settings.LimitBoth
		}

		entry := iris.Map{
			"number":    num.Number,
			"direction": "outbound",
			"sms": iris.Map{
				"current_usage": smsUsedOut,
				"limit":         smsDailyLimit,
			},
			"mms": iris.Map{
				"current_usage": mmsUsedOut,
				"limit":         mmsDailyLimit,
			},
			"limit_both": limitBoth,
		}
		if num.Tag != "" {
			entry["tag"] = num.Tag
		}
		if num.Group != "" {
			entry["group"] = num.Group
		}
		numberUsage = append(numberUsage, entry)
	}

	// Calculate reset times using client's timezone
	burstReset := time.Now().Add(time.Minute)
	dailyReset := GetPeriodStart(client, "daily").Add(24 * time.Hour)
	monthlyReset := GetPeriodStart(client, "monthly").AddDate(0, 1, 0)

	return iris.Map{
		"client":   clientUsage,
		"numbers":  numberUsage,
		"timezone": client.Timezone,
		"reset_times": iris.Map{
			"burst":   burstReset.Format(time.RFC3339),
			"daily":   dailyReset.Format(time.RFC3339),
			"monthly": monthlyReset.Format(time.RFC3339),
		},
		"timestamp": time.Now().Format(time.RFC3339),
	}
}

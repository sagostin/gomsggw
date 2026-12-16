# GOMSGGW Documentation

Complete documentation for the GOMSGGW messaging gateway.

---

## Quick Links

| Document | Description |
|----------|-------------|
| [API Reference](api_reference.md) | All REST API endpoints |
| [Admin Onboarding](admin_onboarding.md) | Portal-first client, carrier, number, and credential provisioning |
| [Direct Integration](direct_integration.md) | Web-client REST, webhook, verification, and troubleshooting |
| [Setup Guide](setup_guide.md) | Setup procedure & interaction examples |
| [Web Clients](web_clients.md) | REST API & webhook integration |
| [API Keys](api_keys.md) | Tenant API keys for external apps |
| [Batch Sending](batch_sending.md) | Bulk message delivery (JSON/CSV) |
| [Legacy Clients](legacy_clients.md) | SMPP/MM4 integration (Zultys, Bicom) |
| [Data Models](data_models.md) | Database entities and schemas |
| [Usage Limits](usage_limits.md) | Quota management |
| [Number Management](number_management.md) | Phone number configuration |
| [Transcoding](transcoding.md) | MMS media processing |
| [Backup & Restore](backup.md) | Local-first backups, cron/systemd scheduling, borg, recovery |
| [Migration](migration.md) | Database migration from encrypted usernames |
| [Configuration](configuration.md) | Environment variables |
| [Deployment](deployment.md) | Docker and production setup |
| [Architecture](architecture.md) | System design |
| [Grafana Queries](grafana_queries.md) | Analytics SQL for dashboards |

---

## Getting Started

### For Web Applications
→ [Direct Integration Guide](direct_integration.md)
→ [Web Clients Reference](web_clients.md)

### For Zultys / Legacy PBX
→ [Legacy Clients Guide](legacy_clients.md)

### For Administrators
→ [Admin Onboarding](admin_onboarding.md)
→ [Admin Control Panel](../admin-ui/README.md) — web UI for carriers, clients, numbers, API keys, failovers
→ [API Reference](api_reference.md)
→ [Configuration](configuration.md)
→ [Deployment](deployment.md)

---

## Integration Examples

### Zultys MX PBX (SMPP)
```bash
# Create legacy client
curl -X POST http://gateway:3000/clients \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"username":"zultys","password":"smpp_pass","type":"legacy","address":"192.168.1.100"}'
# Response: {"id": 1, ...}

# Add number (use ID from response)
curl -X POST http://gateway:3000/clients/1/numbers \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"number":"+12505551234","carrier":"telnyx"}'
```

### Bicom PBXware (REST API)
```bash
# Create web client
curl -X POST http://gateway:3000/clients \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"username":"bicom","password":"api_key","type":"web"}'
# Response: {"id": 2, ...}

# Configure webhook and Bearer client auth (use ID from response)
curl -X PUT http://gateway:3000/clients/2/settings \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"api_format":"bicom","auth_method":"bearer","default_webhook":"https://bicom/smsservice/connector"}'

# Assign a different number to this client
curl -X POST http://gateway:3000/clients/2/numbers \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"number":"+12025550101","carrier":"telnyx"}'
```

### Send SMS (Web Client)
```bash
curl -X POST http://gateway:3000/messages/send \
  -H "Authorization: Bearer $(echo -n 'bicom:api_key' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"from":"+12025550101","to":"+12025550199","text":"Hello!"}'
```

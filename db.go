package main

import "fmt"

func (gateway *Gateway) createIndexes() error {
	// Create index on expires_at column
	err := gateway.DB.Migrator().CreateIndex(&MediaFile{}, "ExpiresAt")
	if err != nil {
		return fmt.Errorf("failed to create index on expires_at: %v", err)
	}
	return nil
}

func (gateway *Gateway) migrateSchema() error {
	if err := gateway.DB.AutoMigrate(&Client{}, &ClientNumber{}, &ClientSettings{}, &NumberSettings{}, &ClientFailover{}, &Carrier{}, &MediaFile{}, &MsgRecordDBItem{}, &TenantAPIKey{}, &APIKeyNumber{}, &BatchJob{}, &BatchMessageItem{}, &SessionEvent{}, &AdminAuditLog{}); err != nil {
		return err
	}
	err := gateway.createIndexes()
	if err != nil {
		return err
	}
	return nil
}

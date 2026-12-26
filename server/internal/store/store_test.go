package store_test

import (
	"path/filepath"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func TestSQLiteAutoMigrateSeedAndBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")

	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    dbPath,
	})
	if err != nil {
		t.Fatalf("Open sqlite failed: %v", err)
	}
	defer st.Close()

	// Verify WAL journal mode is active
	var journalMode string
	if err := st.DB.Raw("PRAGMA journal_mode;").Scan(&journalMode).Error; err != nil {
		t.Fatalf("check journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", journalMode)
	}

	// Seed twice to verify full idempotency
	if err := st.Seed(); err != nil {
		t.Fatalf("first Seed failed: %v", err)
	}
	if err := st.Seed(); err != nil {
		t.Fatalf("second Seed failed: %v", err)
	}

	// Default admin user exists with admin123 password
	var admin model.SysUser
	if err := st.DB.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("admin user not seeded: %v", err)
	}
	if !admin.IsSuperAdmin || !auth.VerifyPassword("admin123", admin.PasswordHash) {
		t.Fatalf("admin user credentials or superadmin flag invalid")
	}

	// Permissions catalog seeded
	var permCount int64
	st.DB.Model(&model.SysPermission{}).Count(&permCount)
	if permCount < 20 {
		t.Fatalf("expected >= 20 seeded permissions, got %d", permCount)
	}

	// Built-in market names copied from Android System
	var mn model.DeviceMarketName
	if err := st.DB.Where("model_key = ?", "SM-S928B").First(&mn).Error; err != nil {
		t.Fatalf("built-in market name SM-S928B not found: %v", err)
	}
	if mn.MarketName != "Samsung Galaxy S24 Ultra" {
		t.Fatalf("unexpected market name: %+v", mn)
	}

	// Default enrollment token and global remote configs
	var tokCount, cfgCount int64
	st.DB.Model(&model.EnrollmentToken{}).Count(&tokCount)
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = 0").Count(&cfgCount)
	if tokCount == 0 || cfgCount < 8 {
		t.Fatalf("expected enrollment token (%d) and global remote configs (%d)", tokCount, cfgCount)
	}

	// Online SQLite VACUUM INTO backup
	backupDir := filepath.Join(dir, "backups")
	info, err := st.CreateBackup(backupDir)
	if err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}
	if info.Format != "sqlite" || info.Size == 0 {
		t.Fatalf("unexpected backup info: %+v", info)
	}
	list, err := store.ListBackups(backupDir)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListBackups failed: len=%d err=%v", len(list), err)
	}
}

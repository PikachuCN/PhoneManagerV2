package store_test

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func TestBuildDSNAndMaskDSN(t *testing.T) {
	specialPwd := `p@ss:w/rd?&#%+=! `

	// Postgres structured DSN safely escapes special password chars
	drv, dsn, err := store.BuildDSN(store.DBConnectionInput{
		Driver:   "postgres",
		Host:     "pg.internal",
		Port:     5432,
		Database: "phonemanager",
		Username: "pm_user",
		Password: specialPwd,
		SSLMode:  "require",
	}, "")
	if err != nil {
		t.Fatalf("BuildDSN postgres failed: %v", err)
	}
	if drv != "postgres" {
		t.Fatalf("expected driver postgres, got %q", drv)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse postgres url: %v", err)
	}
	gotPwd, ok := parsed.User.Password()
	if !ok || gotPwd != specialPwd {
		t.Fatalf("postgres password round-trip mismatch: got %q want %q", gotPwd, specialPwd)
	}
	if parsed.Query().Get("sslmode") != "require" {
		t.Fatalf("expected sslmode=require, got %q", parsed.RawQuery)
	}
	maskedPG, hasPwd := store.MaskDSN("postgres", dsn)
	if !hasPwd || strings.Contains(maskedPG, "p@ss") || !strings.Contains(maskedPG, "***") {
		t.Fatalf("expected masked postgres url, got (%q, %v)", maskedPG, hasPwd)
	}

	// Postgres key-value DSN masking
	maskedKV, hasPwd := store.MaskDSN("postgres", "host=pg user=pm password=supersecret dbname=pm port=5432")
	if !hasPwd || strings.Contains(maskedKV, "supersecret") || !strings.Contains(maskedKV, "password=***") {
		t.Fatalf("expected masked postgres kv DSN, got (%q, %v)", maskedKV, hasPwd)
	}

	// MySQL structured DSN round-trips special password chars via FormatDSN
	mysqlPwd := `My@Pass:Word/2026?&#%`
	drv, dsn, err = store.BuildDSN(store.DBConnectionInput{
		Driver:   "mysql",
		Host:     "mysql.internal",
		Port:     3306,
		Database: "phonemanager",
		Username: "pm_user",
		Password: mysqlPwd,
	}, "")
	if err != nil {
		t.Fatalf("BuildDSN mysql failed: %v", err)
	}
	if drv != "mysql" {
		t.Fatalf("expected driver mysql, got %q", drv)
	}
	mc, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("ParseDSN mysql failed: %v (dsn=%q)", err, dsn)
	}
	if mc.Passwd != mysqlPwd || !mc.ParseTime || mc.Loc != time.Local || mc.Params["charset"] != "utf8mb4" {
		t.Fatalf("unexpected parsed mysql config: %+v", mc)
	}
	maskedMy, hasPwd := store.MaskDSN("mysql", dsn)
	if !hasPwd || strings.Contains(maskedMy, "My@Pass") || !strings.Contains(maskedMy, "***") {
		t.Fatalf("expected masked mysql DSN, got (%q, %v)", maskedMy, hasPwd)
	}

	// SQLite default fallback & directory rejection
	drv, dsn, err = store.BuildDSN(store.DBConnectionInput{Driver: "sqlite"}, "/tmp/default.db")
	if err != nil || drv != "sqlite" || dsn != "/tmp/default.db" {
		t.Fatalf("unexpected sqlite fallback: drv=%q dsn=%q err=%v", drv, dsn, err)
	}
	if _, _, err := store.BuildDSN(store.DBConnectionInput{Driver: "sqlite", SQLitePath: "/tmp/dir/"}, ""); err == nil {
		t.Fatalf("expected error for sqlite directory path")
	}
}

func TestProbeDatabaseSQLiteZeroResidueAndExistingSchema(t *testing.T) {
	dir := t.TempDir()
	missingPath := filepath.Join(dir, "sub", "fresh.db")

	// 1. Startup probe (AllowCreateSQLiteDir=false) MUST NOT create dir or .db file
	res := store.ProbeDatabase(context.Background(), config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    missingPath,
	}, store.ProbeOptions{AllowCreateSQLiteDir: false})
	if res.Connected || res.HasExistingSchema {
		t.Fatalf("expected disconnected probe for missing sqlite with AllowCreateSQLiteDir=false, got %+v", res)
	}
	if _, err := os.Stat(filepath.Dir(missingPath)); !os.IsNotExist(err) {
		t.Fatalf("startup probe unexpectedly created parent dir")
	}
	if _, err := os.Stat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("startup probe unexpectedly created sqlite file")
	}

	// 2. Setup test-db probe (AllowCreateSQLiteDir=true) checks writability via temp file and leaves NO .db file behind
	res = store.ProbeDatabase(context.Background(), config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    missingPath,
	}, store.ProbeOptions{AllowCreateSQLiteDir: true})
	if !res.Connected || !res.Writable || res.HasExistingSchema || res.ServerVersion == "" {
		t.Fatalf("expected writable fresh sqlite probe success, got %+v", res)
	}
	if _, err := os.Stat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("setup test-db probe left stray .db file behind: %s", missingPath)
	}
	entries, _ := os.ReadDir(filepath.Dir(missingPath))
	if len(entries) != 0 {
		t.Fatalf("setup test-db probe left temporary files behind: %+v", entries)
	}

	// 3. Existing SQLite DB with users & devices is detected accurately
	existingPath := filepath.Join(dir, "existing.db")
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: existingPath})
	if err != nil {
		t.Fatalf("open existing sqlite: %v", err)
	}
	if err := st.Seed(); err != nil {
		t.Fatalf("seed existing sqlite: %v", err)
	}
	st.DB.Create(&model.Device{DeviceUUID: "probe-dev-1", Name: "Probe Phone", GroupID: 1, Status: 1})
	st.DB.Create(&model.Device{DeviceUUID: "probe-dev-2", Name: "Probe Phone 2", GroupID: 1, Status: 1})
	_ = st.Close()

	res = store.ProbeDatabase(context.Background(), config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    existingPath,
	}, store.ProbeOptions{AllowCreateSQLiteDir: false})
	if !res.Connected || !res.Writable || !res.HasExistingSchema || res.ExistingUsersCount != 1 || res.ExistingDevices != 2 {
		t.Fatalf("unexpected existing sqlite probe result: %+v", res)
	}
}

func TestSeedBaseAndSeedInitialSetup(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(dir, "seed_base.db"),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	// SeedBase must NOT create any user or enrollment token
	if err := st.SeedBase(); err != nil {
		t.Fatalf("SeedBase failed: %v", err)
	}
	var userCnt, tokCnt, permCnt int64
	st.DB.Model(&model.SysUser{}).Count(&userCnt)
	st.DB.Model(&model.EnrollmentToken{}).Count(&tokCnt)
	st.DB.Model(&model.SysPermission{}).Count(&permCnt)
	if userCnt != 0 || tokCnt != 0 || permCnt < 20 {
		t.Fatalf("unexpected SeedBase counts: users=%d tokens=%d perms=%d", userCnt, tokCnt, permCnt)
	}

	// AdoptExistingUsers on empty DB must fail
	if _, err := st.SeedInitialSetup(store.SetupSeedOptions{AdoptExistingUsers: true}); err == nil {
		t.Fatalf("expected error adopting empty DB")
	}

	// Create custom superadmin with auto-generated enrollment token
	created, err := st.SeedInitialSetup(store.SetupSeedOptions{
		AdminUsername:    "founder_01",
		AdminPassword:    "StrongPass#2026",
		AdminDisplayName: "主管理员",
		AdminEmail:       "founder@example.com",
	})
	if err != nil {
		t.Fatalf("SeedInitialSetup failed: %v", err)
	}
	if created == nil || created.Username != "founder_01" || !created.IsSuperAdmin {
		t.Fatalf("unexpected created user: %+v", created)
	}
	if !auth.VerifyPassword("StrongPass#2026", created.PasswordHash) {
		t.Fatalf("password hash mismatch")
	}

	// Verify superadmin role binding
	var roleLinks int64
	st.DB.Model(&model.SysUserRole{}).Where("user_id = ?", created.ID).Count(&roleLinks)
	if roleLinks != 1 {
		t.Fatalf("expected 1 superadmin role binding, got %d", roleLinks)
	}

	// Verify random enrollment token generated
	var tok model.EnrollmentToken
	if err := st.DB.First(&tok).Error; err != nil {
		t.Fatalf("expected auto-generated enrollment token: %v", err)
	}
	if !strings.HasPrefix(tok.Token, "PM-") || tok.Token == "PM-DEFAULT-ENROLL-2026" {
		t.Fatalf("expected random PM-XXXX-XXXX-XXXX token, got %q", tok.Token)
	}

	// Calling SeedBase again MUST NEVER resurrect admin/admin123
	if err := st.SeedBase(); err != nil {
		t.Fatalf("second SeedBase failed: %v", err)
	}
	var legacyAdminCnt int64
	st.DB.Model(&model.SysUser{}).Where("username = ?", "admin").Count(&legacyAdminCnt)
	if legacyAdminCnt != 0 {
		t.Fatalf("SeedBase resurrected legacy admin user!")
	}

	// AdoptExistingUsers now succeeds because an active superadmin exists
	adoptedUser, err := st.SeedInitialSetup(store.SetupSeedOptions{AdoptExistingUsers: true})
	if err != nil || adoptedUser != nil {
		t.Fatalf("expected AdoptExistingUsers success with nil createdUser, got (%+v, %v)", adoptedUser, err)
	}
}

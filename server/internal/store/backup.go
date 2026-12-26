package store

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
)

// BackupInfo describes a backup file stored on disk.
type BackupInfo struct {
	FileName  string    `json:"fileName"`
	Size      int64     `json:"size"`
	Driver    string    `json:"driver"`
	Format    string    `json:"format"`
	CreatedAt time.Time `json:"createdAt"`
}

// CreateBackup creates a hot online backup.
// SQLite uses VACUUM INTO for consistent WAL-safe snapshots; Postgres/MySQL export a compressed JSON snapshot.
func (s *Store) CreateBackup(backupDir string) (*BackupInfo, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return nil, err
	}
	stamp := time.Now().Format("20060102-150405")

	if s.Driver == "sqlite" && s.DSN != ":memory:" && !strings.HasPrefix(s.DSN, "file::memory:") {
		fileName := fmt.Sprintf("phonemanager-sqlite-%s.db", stamp)
		fullPath := filepath.Join(backupDir, fileName)
		escaped := strings.ReplaceAll(fullPath, "'", "''")
		if err := s.DB.Exec(fmt.Sprintf("VACUUM INTO '%s'", escaped)).Error; err != nil {
			return nil, fmt.Errorf("sqlite vacuum into backup: %w", err)
		}
		fi, err := os.Stat(fullPath)
		if err != nil {
			return nil, err
		}
		return &BackupInfo{
			FileName:  fileName,
			Size:      fi.Size(),
			Driver:    s.Driver,
			Format:    "sqlite",
			CreatedAt: fi.ModTime(),
		}, nil
	}

	// Generic portable JSON.gz snapshot (works for PostgreSQL, MySQL, and in-memory SQLite)
	fileName := fmt.Sprintf("phonemanager-snapshot-%s-%s.json.gz", s.Driver, stamp)
	fullPath := filepath.Join(backupDir, fileName)

	snapshot := map[string]any{
		"exportedAt": time.Now().UTC(),
		"driver":     s.Driver,
	}

	var users []model.SysUser
	s.DB.Find(&users)
	snapshot["sysUsers"] = users

	var roles []model.SysRole
	s.DB.Find(&roles)
	snapshot["sysRoles"] = roles

	var groups []model.DeviceGroup
	s.DB.Find(&groups)
	snapshot["deviceGroups"] = groups

	var tokens []model.EnrollmentToken
	s.DB.Find(&tokens)
	snapshot["enrollmentTokens"] = tokens

	var devices []model.Device
	s.DB.Find(&devices)
	snapshot["devices"] = devices

	var marketNames []model.DeviceMarketName
	s.DB.Find(&marketNames)
	snapshot["deviceMarketNames"] = marketNames

	var remoteConfigs []model.AgentRemoteConfig
	s.DB.Find(&remoteConfigs)
	snapshot["agentRemoteConfigs"] = remoteConfigs

	var proxyAccounts []model.ProxyAccount
	s.DB.Find(&proxyAccounts)
	snapshot["proxyAccounts"] = proxyAccounts

	var proxyPorts []model.DeviceProxyPort
	s.DB.Find(&proxyPorts)
	snapshot["deviceProxyPorts"] = proxyPorts

	var alertRules []model.AlertRule
	s.DB.Find(&alertRules)
	snapshot["alertRules"] = alertRules

	var releases []model.ApkRelease
	s.DB.Find(&releases)
	snapshot["apkReleases"] = releases

	var settings []model.SystemSetting
	s.DB.Find(&settings)
	snapshot["systemSettings"] = settings

	f, err := os.Create(fullPath)
	if err != nil {
		return nil, err
	}
	gw := gzip.NewWriter(f)
	enc := json.NewEncoder(gw)
	enc.SetIndent("", "  ")
	if err := enc.Encode(snapshot); err != nil {
		_ = gw.Close()
		_ = f.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	fi, err := os.Stat(fullPath)
	if err != nil {
		return nil, err
	}
	return &BackupInfo{
		FileName:  fileName,
		Size:      fi.Size(),
		Driver:    s.Driver,
		Format:    "json.gz",
		CreatedAt: fi.ModTime(),
	}, nil
}

// ListBackups lists backup files sorted newest first.
func ListBackups(backupDir string) ([]BackupInfo, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return nil, err
	}
	result := make([]BackupInfo, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".db") && !strings.HasSuffix(name, ".json.gz") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		format := "sqlite"
		if strings.HasSuffix(name, ".json.gz") {
			format = "json.gz"
		}
		result = append(result, BackupInfo{
			FileName:  name,
			Size:      fi.Size(),
			Format:    format,
			CreatedAt: fi.ModTime(),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].CreatedAt.After(result[j].CreatedAt)
	})
	return result, nil
}

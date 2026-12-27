package store

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DBConnectionInput matches the setup wizard database configuration payload.
type DBConnectionInput struct {
	Driver           string `json:"driver"` // "sqlite" | "postgres" | "mysql"
	UseRawDSN        bool   `json:"useRawDsn"`
	RawDSN           string `json:"rawDsn"`
	SQLitePath       string `json:"sqlitePath"`
	Host             string `json:"host"`
	Port             int    `json:"port"`
	Database         string `json:"database"`
	Username         string `json:"username"`
	Password         string `json:"password"`
	SSLMode          string `json:"sslMode"`
	Charset          string `json:"charset"`
	UsePreconfigured bool   `json:"usePreconfigured"`
}

// ProbeOptions controls database connectivity probing behavior.
type ProbeOptions struct {
	// AllowCreateSQLiteDir permits verifying a not-yet-existing SQLite target by
	// creating its parent directory and writing+deleting a temporary probe file
	// (without creating the SQLite .db file itself).
	// Startup detection must keep this false so no files or directories are created.
	AllowCreateSQLiteDir bool
	Timeout              time.Duration
}

// DatabaseProbeResult reports database reachability, version, and existing schema metrics.
type DatabaseProbeResult struct {
	Connected          bool   `json:"connected"`
	Driver             string `json:"driver"`
	ServerVersion      string `json:"serverVersion,omitempty"`
	LatencyMs          int64  `json:"latencyMs"`
	HasExistingSchema  bool   `json:"hasExistingSchema"`
	ExistingUsersCount int64  `json:"existingUsersCount"`
	ExistingDevices    int64  `json:"existingDevices"`
	Writable           bool   `json:"writable"`
	Error              string `json:"error,omitempty"`
}

var pgKeywordPasswordRe = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)(?:'(?:\\'|[^'])*'|[^\s]+)`)

// NormalizeDriver normalizes aliases into canonical driver names ("sqlite", "postgres", "mysql").
func NormalizeDriver(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	switch d {
	case "", "sqlite", "sqlite3":
		return "sqlite", nil
	case "postgres", "postgresql", "pg":
		return "postgres", nil
	case "mysql", "mariadb":
		return "mysql", nil
	default:
		return d, fmt.Errorf("不支持的数据库类型: %s", raw)
	}
}

// BuildDSN converts structured or raw setup database input into a normalized (driver, dsn) pair.
func BuildDSN(input DBConnectionInput, defaultSQLitePath string) (string, string, error) {
	driver, err := NormalizeDriver(input.Driver)
	if err != nil {
		return "", "", err
	}

	switch driver {
	case "sqlite":
		dsn := ""
		if input.UseRawDSN && strings.TrimSpace(input.RawDSN) != "" {
			dsn = strings.TrimSpace(input.RawDSN)
		} else if strings.TrimSpace(input.SQLitePath) != "" {
			dsn = strings.TrimSpace(input.SQLitePath)
		} else if strings.TrimSpace(input.RawDSN) != "" {
			dsn = strings.TrimSpace(input.RawDSN)
		} else if strings.TrimSpace(defaultSQLitePath) != "" {
			dsn = strings.TrimSpace(defaultSQLitePath)
		} else {
			dsn = "./data/phonemanager.db"
		}
		if dsn == "" {
			return "", "", errors.New("请填写 SQLite 数据库文件路径")
		}
		if strings.HasSuffix(dsn, "/") || strings.HasSuffix(dsn, "\\") {
			return "", "", errors.New("SQLite 路径必须指向数据库文件而非目录")
		}
		return driver, dsn, nil

	case "postgres":
		if input.UseRawDSN {
			dsn := strings.TrimSpace(input.RawDSN)
			if dsn == "" {
				return "", "", errors.New("请填写 PostgreSQL 连接串（DSN）")
			}
			return driver, dsn, nil
		}
		host := strings.TrimSpace(input.Host)
		if host == "" {
			return "", "", errors.New("请填写 PostgreSQL 主机地址")
		}
		port := input.Port
		if port == 0 {
			port = 5432
		}
		if port < 1 || port > 65535 {
			return "", "", fmt.Errorf("PostgreSQL 端口号无效: %d", port)
		}
		dbName := strings.TrimSpace(input.Database)
		if dbName == "" {
			return "", "", errors.New("请填写 PostgreSQL 数据库名")
		}
		user := strings.TrimSpace(input.Username)
		if user == "" {
			return "", "", errors.New("请填写 PostgreSQL 用户名")
		}
		sslMode := strings.TrimSpace(input.SSLMode)
		if sslMode == "" {
			sslMode = "disable"
		}

		u := &url.URL{
			Scheme: "postgres",
			Host:   net.JoinHostPort(host, strconv.Itoa(port)),
			Path:   "/" + dbName,
		}
		if input.Password != "" {
			u.User = url.UserPassword(user, input.Password)
		} else {
			u.User = url.User(user)
		}
		q := u.Query()
		q.Set("sslmode", sslMode)
		q.Set("TimeZone", "Asia/Shanghai")
		u.RawQuery = q.Encode()
		return driver, u.String(), nil

	case "mysql":
		if input.UseRawDSN {
			dsn := strings.TrimSpace(input.RawDSN)
			if dsn == "" {
				return "", "", errors.New("请填写 MySQL 连接串（DSN）")
			}
			return driver, dsn, nil
		}
		host := strings.TrimSpace(input.Host)
		if host == "" {
			return "", "", errors.New("请填写 MySQL 主机地址")
		}
		port := input.Port
		if port == 0 {
			port = 3306
		}
		if port < 1 || port > 65535 {
			return "", "", fmt.Errorf("MySQL 端口号无效: %d", port)
		}
		dbName := strings.TrimSpace(input.Database)
		if dbName == "" {
			return "", "", errors.New("请填写 MySQL 数据库名")
		}
		user := strings.TrimSpace(input.Username)
		if user == "" {
			return "", "", errors.New("请填写 MySQL 用户名")
		}
		charset := strings.TrimSpace(input.Charset)
		if charset == "" {
			charset = "utf8mb4"
		}

		mc := mysqldriver.NewConfig()
		mc.User = user
		mc.Passwd = input.Password
		mc.Net = "tcp"
		mc.Addr = net.JoinHostPort(host, strconv.Itoa(port))
		mc.DBName = dbName
		mc.ParseTime = true
		mc.Loc = time.Local
		mc.Params = map[string]string{
			"charset": charset,
		}
		return driver, mc.FormatDSN(), nil

	default:
		return "", "", fmt.Errorf("不支持的数据库类型: %s", driver)
	}
}

// MaskDSN obscures passwords in postgres/mysql DSN strings for safe display in UI.
func MaskDSN(driver, dsn string) (string, bool) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return "", false
	}
	norm, err := NormalizeDriver(driver)
	if err != nil {
		return dsn, false
	}

	switch norm {
	case "sqlite":
		return dsn, false
	case "postgres":
		if strings.HasPrefix(strings.ToLower(dsn), "postgres://") || strings.HasPrefix(strings.ToLower(dsn), "postgresql://") {
			if u, err := url.Parse(dsn); err == nil && u.User != nil {
				if pwd, ok := u.User.Password(); ok && pwd != "" {
					userPart := url.User(u.User.Username()).String()
					rebuilt := fmt.Sprintf("%s://%s:***@%s%s", u.Scheme, userPart, u.Host, u.RequestURI())
					return rebuilt, true
				}
				return dsn, false
			}
		}
		if pgKeywordPasswordRe.MatchString(dsn) {
			return pgKeywordPasswordRe.ReplaceAllString(dsn, "${1}***"), true
		}
		return dsn, false
	case "mysql":
		if mc, err := mysqldriver.ParseDSN(dsn); err == nil {
			if mc.Passwd != "" {
				mc.Passwd = "***"
				return mc.FormatDSN(), true
			}
			return dsn, false
		}
		if strings.HasPrefix(strings.ToLower(dsn), "mysql://") {
			if u, err := url.Parse(dsn); err == nil && u.User != nil {
				if pwd, ok := u.User.Password(); ok && pwd != "" {
					userPart := url.User(u.User.Username()).String()
					rebuilt := fmt.Sprintf("%s://%s:***@%s%s", u.Scheme, userPart, u.Host, u.RequestURI())
					return rebuilt, true
				}
			}
		}
		return dsn, false
	default:
		return dsn, false
	}
}

// ProbeDatabase safely checks connectivity, version, writability, and existing schema
// without running AutoMigrate or mutating user data.
func ProbeDatabase(ctx context.Context, cfg config.DatabaseConfig, opts ProbeOptions) DatabaseProbeResult {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	driver, err := NormalizeDriver(cfg.Driver)
	if err != nil {
		return DatabaseProbeResult{
			Connected: false,
			Driver:    cfg.Driver,
			LatencyMs: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}
	}

	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return DatabaseProbeResult{
			Connected: false,
			Driver:    driver,
			LatencyMs: time.Since(start).Milliseconds(),
			Error:     "数据库连接串或路径不能为空",
		}
	}

	switch driver {
	case "sqlite":
		return probeSQLite(probeCtx, dsn, opts, start)
	case "postgres":
		return probeNetworkDB(probeCtx, "postgres", withPostgresTimeout(dsn, timeout), start)
	case "mysql":
		return probeNetworkDB(probeCtx, "mysql", withMySQLTimeout(dsn, timeout), start)
	default:
		return DatabaseProbeResult{
			Connected: false,
			Driver:    driver,
			LatencyMs: time.Since(start).Milliseconds(),
			Error:     fmt.Sprintf("不支持的数据库类型: %s", driver),
		}
	}
}

func probeSQLite(ctx context.Context, dsn string, opts ProbeOptions, start time.Time) DatabaseProbeResult {
	res := DatabaseProbeResult{Driver: "sqlite"}

	// In-memory SQLite (used mainly in unit tests)
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		ver := queryInMemorySQLiteVersion(ctx)
		res.Connected = true
		res.Writable = true
		res.ServerVersion = ver
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	filePath := extractSQLiteFilePath(dsn)
	if filePath == "" {
		res.Error = "无效的 SQLite 文件路径"
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	info, statErr := os.Stat(filePath)
	if statErr == nil && info.IsDir() {
		res.Error = "指定路径是目录而非 SQLite 数据库文件"
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	if errors.Is(statErr, os.ErrNotExist) {
		if !opts.AllowCreateSQLiteDir {
			// Startup probe: do NOT create directory or empty .db file!
			res.Connected = false
			res.Writable = false
			res.HasExistingSchema = false
			res.LatencyMs = time.Since(start).Milliseconds()
			return res
		}

		// Setup wizard probe: validate parent directory writability with a temporary probe file
		// and remove it immediately so no stray .db file is left behind.
		parentDir := filepath.Dir(filePath)
		if parentDir == "" {
			parentDir = "."
		}
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			res.Error = fmt.Sprintf("无法创建 SQLite 目录 %s: %v", parentDir, err)
			res.LatencyMs = time.Since(start).Milliseconds()
			return res
		}
		probeFile, err := os.CreateTemp(parentDir, ".pm-sqlite-probe-*")
		if err != nil {
			res.Error = fmt.Sprintf("SQLite 目录 %s 不可写: %v", parentDir, err)
			res.LatencyMs = time.Since(start).Milliseconds()
			return res
		}
		probePath := probeFile.Name()
		_, writeErr := probeFile.WriteString("probe")
		closeErr := probeFile.Close()
		_ = os.Remove(probePath)
		if writeErr != nil || closeErr != nil {
			errMsg := writeErr
			if errMsg == nil {
				errMsg = closeErr
			}
			res.Error = fmt.Sprintf("SQLite 目录写入测试失败: %v", errMsg)
			res.LatencyMs = time.Since(start).Milliseconds()
			return res
		}

		res.Connected = true
		res.Writable = true
		res.ServerVersion = queryInMemorySQLiteVersion(ctx)
		res.HasExistingSchema = false
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	if statErr != nil {
		res.Error = fmt.Sprintf("检查 SQLite 文件失败: %v", statErr)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	// Existing SQLite file
	writable := false
	if f, err := os.OpenFile(filePath, os.O_RDWR, 0); err == nil {
		writable = true
		_ = f.Close()
	}

	// 0-byte file has no schema yet
	if info.Size() == 0 {
		res.Connected = true
		res.Writable = writable
		res.ServerVersion = queryInMemorySQLiteVersion(ctx)
		res.HasExistingSchema = false
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		res.Error = fmt.Sprintf("打开 SQLite 数据库失败: %v", err)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	sqlDB, err := db.DB()
	if err != nil {
		res.Error = fmt.Sprintf("获取 SQLite 连接句柄失败: %v", err)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	defer sqlDB.Close()

	if err := sqlDB.PingContext(ctx); err != nil {
		res.Error = fmt.Sprintf("SQLite 连接测试失败: %v", err)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	var ver string
	if err := db.WithContext(ctx).Raw("SELECT sqlite_version()").Scan(&ver).Error; err == nil && ver != "" {
		res.ServerVersion = "SQLite " + ver
	}
	inspectExistingTables(ctx, db, &res)

	res.Connected = true
	res.Writable = writable
	res.LatencyMs = time.Since(start).Milliseconds()
	return res
}

func probeNetworkDB(ctx context.Context, driver, dsn string, start time.Time) DatabaseProbeResult {
	res := DatabaseProbeResult{Driver: driver}

	var dialector gorm.Dialector
	switch driver {
	case "postgres":
		dialector = postgres.Open(dsn)
	case "mysql":
		dialector = mysql.Open(dsn)
	default:
		res.Error = fmt.Sprintf("不支持的数据库类型: %s", driver)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		res.Error = fmt.Sprintf("连接 %s 失败: %v", driver, err)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	sqlDB, err := db.DB()
	if err != nil {
		res.Error = fmt.Sprintf("获取 %s 连接池失败: %v", driver, err)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	defer sqlDB.Close()

	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(0)

	if err := sqlDB.PingContext(ctx); err != nil {
		res.Error = fmt.Sprintf("%s 连通性检测失败: %v", driver, err)
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	writable := true
	switch driver {
	case "postgres":
		var ver string
		if err := db.WithContext(ctx).Raw("SELECT version()").Scan(&ver).Error; err == nil && ver != "" {
			if idx := strings.IndexByte(ver, ','); idx > 0 {
				ver = strings.TrimSpace(ver[:idx])
			}
			res.ServerVersion = ver
		}
		var ro string
		if err := db.WithContext(ctx).Raw("SHOW transaction_read_only").Scan(&ro).Error; err == nil && strings.EqualFold(strings.TrimSpace(ro), "on") {
			writable = false
		}
	case "mysql":
		var ver string
		if err := db.WithContext(ctx).Raw("SELECT VERSION()").Scan(&ver).Error; err == nil && ver != "" {
			res.ServerVersion = "MySQL " + strings.TrimSpace(ver)
		}
		var ro int
		if err := db.WithContext(ctx).Raw("SELECT @@read_only").Scan(&ro).Error; err == nil && ro != 0 {
			writable = false
		}
	}

	inspectExistingTables(ctx, db, &res)

	res.Connected = true
	res.Writable = writable
	res.LatencyMs = time.Since(start).Milliseconds()
	return res
}

func inspectExistingTables(ctx context.Context, db *gorm.DB, res *DatabaseProbeResult) {
	ctxDB := db.WithContext(ctx)
	if ctxDB.Migrator().HasTable("sys_users") {
		res.HasExistingSchema = true
		var userCnt int64
		if err := ctxDB.Raw("SELECT COUNT(*) FROM sys_users").Scan(&userCnt).Error; err == nil {
			res.ExistingUsersCount = userCnt
		}
	}
	if ctxDB.Migrator().HasTable("devices") {
		var devCnt int64
		if err := ctxDB.Raw("SELECT COUNT(*) FROM devices").Scan(&devCnt).Error; err == nil {
			res.ExistingDevices = devCnt
		}
	}
}

func queryInMemorySQLiteVersion(ctx context.Context) string {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return "SQLite"
	}
	if sqlDB, err := db.DB(); err == nil {
		defer sqlDB.Close()
	}
	var ver string
	if err := db.WithContext(ctx).Raw("SELECT sqlite_version()").Scan(&ver).Error; err == nil && ver != "" {
		return "SQLite " + ver
	}
	return "SQLite"
}

func extractSQLiteFilePath(dsn string) string {
	s := strings.TrimSpace(dsn)
	if strings.HasPrefix(strings.ToLower(s), "file:") {
		s = s[5:]
		if idx := strings.IndexByte(s, '?'); idx >= 0 {
			s = s[:idx]
		}
	}
	return strings.TrimSpace(s)
}

func withPostgresTimeout(dsn string, timeout time.Duration) string {
	secs := int(timeout.Seconds())
	if secs < 1 {
		secs = 5
	}
	lower := strings.ToLower(dsn)
	if strings.Contains(lower, "connect_timeout") {
		return dsn
	}
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		if u, err := url.Parse(dsn); err == nil {
			q := u.Query()
			q.Set("connect_timeout", strconv.Itoa(secs))
			u.RawQuery = q.Encode()
			return u.String()
		}
	}
	return fmt.Sprintf("%s connect_timeout=%d", dsn, secs)
}

func withMySQLTimeout(dsn string, timeout time.Duration) string {
	mc, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		return dsn
	}
	if mc.Timeout == 0 {
		mc.Timeout = timeout
	}
	if mc.ReadTimeout == 0 {
		mc.ReadTimeout = timeout
	}
	if mc.WriteTimeout == 0 {
		mc.WriteTimeout = timeout
	}
	return mc.FormatDSN()
}

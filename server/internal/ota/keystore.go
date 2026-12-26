package ota

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	keystoreFileName = "agent-release.keystore"
	keystoreMetaName = "keystore.json"
	maxKeystoreBytes = 10 << 20 // 10 MiB
)

// KeystoreInfo is the public-safe representation of the managed Android signing keystore (NEVER contains passwords).
type KeystoreInfo struct {
	Configured        bool       `json:"configured"`
	Alias             string     `json:"alias"`
	Subject           string     `json:"subject"`
	CertSha256Hex     string     `json:"certSha256Hex"`
	SignatureChecksum string     `json:"signatureChecksum"`
	FileSize          int64      `json:"fileSize"`
	UpdatedAt         *time.Time `json:"updatedAt,omitempty"`
}

// keystoreRecord is persisted strictly on disk under <DataDir>/keystore/keystore.json (mode 0600).
type keystoreRecord struct {
	Alias             string    `json:"alias"`
	StorePassword     string    `json:"storePassword"`
	KeyPassword       string    `json:"keyPassword"`
	Subject           string    `json:"subject"`
	CertSha256Hex     string    `json:"certSha256Hex"`
	SignatureChecksum string    `json:"signatureChecksum"`
	FileSize          int64     `json:"fileSize"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

// GenerateKeystoreRequest configures one-click generation of a persistent enterprise RSA-2048 signing keystore.
type GenerateKeystoreRequest struct {
	Alias         string `json:"alias"`
	StorePassword string `json:"storePassword"`
	KeyPassword   string `json:"keyPassword"`
	CommonName    string `json:"commonName"`
	Organization  string `json:"organization"`
	OrgUnit       string `json:"orgUnit"`
	Locality      string `json:"locality"`
	State         string `json:"state"`
	Country       string `json:"country"`
	ValidityDays  int    `json:"validityDays"`
	Force         bool   `json:"force"`
}

func (s *Service) keystoreDir() string {
	return filepath.Join(s.dataDir, "keystore")
}

func (s *Service) keystoreFilePath() string {
	return filepath.Join(s.keystoreDir(), keystoreFileName)
}

func (s *Service) keystoreMetaPath() string {
	return filepath.Join(s.keystoreDir(), keystoreMetaName)
}

func (s *Service) loadKeystoreRecord() (*keystoreRecord, string, bool) {
	ksPath := s.keystoreFilePath()
	metaPath := s.keystoreMetaPath()
	fi, err := os.Stat(ksPath)
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		return nil, "", false
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, "", false
	}
	var rec keystoreRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, "", false
	}
	if rec.Alias == "" || rec.StorePassword == "" {
		return nil, "", false
	}
	rec.FileSize = fi.Size()
	return &rec, ksPath, true
}

// GetKeystoreInfo returns public-safe metadata about the managed enterprise signing keystore.
func (s *Service) GetKeystoreInfo() KeystoreInfo {
	rec, _, ok := s.loadKeystoreRecord()
	if !ok {
		return KeystoreInfo{Configured: false}
	}
	t := rec.UpdatedAt
	return KeystoreInfo{
		Configured:        true,
		Alias:             rec.Alias,
		Subject:           rec.Subject,
		CertSha256Hex:     rec.CertSha256Hex,
		SignatureChecksum: rec.SignatureChecksum,
		FileSize:          rec.FileSize,
		UpdatedAt:         &t,
	}
}

// UploadKeystore validates and atomically persists an uploaded .keystore / .jks / .p12 signing file.
func (s *Service) UploadKeystore(r io.Reader, storePass, alias, keyPass, fallbackChecksum string) (KeystoreInfo, error) {
	storePass = strings.TrimSpace(storePass)
	alias = strings.TrimSpace(alias)
	keyPass = strings.TrimSpace(keyPass)
	if storePass == "" {
		return s.GetKeystoreInfo(), errors.New("请填写密钥库密码 (storePassword)")
	}
	if alias == "" {
		return s.GetKeystoreInfo(), errors.New("请填写密钥别名 (alias)")
	}
	if keyPass == "" {
		keyPass = storePass
	}

	dir := s.keystoreDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("创建 keystore 目录失败: %w", err)
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxKeystoreBytes+1))
	if err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("读取 keystore 文件失败: %w", err)
	}
	if len(raw) < 32 || len(raw) > maxKeystoreBytes {
		return s.GetKeystoreInfo(), errors.New("keystore 文件大小无效")
	}
	// Pure-Go magic validation for JKS (0xFEEDFEED) or PKCS12 ASN.1 DER sequence (0x30)
	isJKS := len(raw) >= 4 && raw[0] == 0xFE && raw[1] == 0xED && raw[2] == 0xFE && raw[3] == 0xED
	isPKCS12 := raw[0] == 0x30
	if !isJKS && !isPKCS12 {
		return s.GetKeystoreInfo(), errors.New("上传的文件不是有效的 JKS 或 PKCS12 Keystore 格式")
	}

	tmpPath := filepath.Join(dir, fmt.Sprintf("upload-%d.keystore.tmp", time.Now().UnixNano()))
	if err := os.WriteFile(tmpPath, raw, 0o600); err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("暂存 keystore 失败: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	var subject, shaHex, sigChecksum string
	if keytoolPath := findKeytoolPath(); keytoolPath != "" {
		sub, hx, chk, vErr := extractKeystoreCertInfo(keytoolPath, tmpPath, alias, storePass)
		if vErr != nil {
			return s.GetKeystoreInfo(), fmt.Errorf("密钥库密码或别名校验失败: %w", vErr)
		}
		subject, shaHex, sigChecksum = sub, hx, chk
	} else {
		sigChecksum = strings.TrimSpace(fallbackChecksum)
	}

	destPath := s.keystoreFilePath()
	if err := atomicReplaceFile(tmpPath, destPath); err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("保存 keystore 失败: %w", err)
	}
	cleanup = false

	now := time.Now().UTC()
	rec := keystoreRecord{
		Alias:             alias,
		StorePassword:     storePass,
		KeyPassword:       keyPass,
		Subject:           subject,
		CertSha256Hex:     shaHex,
		SignatureChecksum: sigChecksum,
		FileSize:          int64(len(raw)),
		UpdatedAt:         now,
	}
	if err := writeKeystoreRecord(s.keystoreMetaPath(), &rec); err != nil {
		return s.GetKeystoreInfo(), err
	}
	return s.GetKeystoreInfo(), nil
}

// GenerateKeystore invokes auto-detected keytool to create a 100-year RSA-2048 enterprise keystore
// and extracts its SHA-256 fingerprint + Android Enterprise QR SIGNATURE_CHECKSUM.
func (s *Service) GenerateKeystore(req GenerateKeystoreRequest) (KeystoreInfo, error) {
	if _, _, exists := s.loadKeystoreRecord(); exists && !req.Force {
		return s.GetKeystoreInfo(), errors.New("已存在企业签名密钥。更换签名会导致已安装设备无法直接覆盖升级；如确需重新生成，请勾选强制覆盖 (force=true)")
	}

	keytoolPath := findKeytoolPath()
	if keytoolPath == "" {
		return s.GetKeystoreInfo(), errors.New("当前运行环境未找到 keytool (JDK 17+)，请部署 Builder 镜像、安装 JDK 或通过上传已有 Keystore 配置")
	}

	alias := strings.TrimSpace(req.Alias)
	if alias == "" {
		alias = "phonemanager_v2"
	}
	storePass := strings.TrimSpace(req.StorePassword)
	if storePass == "" {
		storePass = generateStrongPass(24)
	}
	keyPass := strings.TrimSpace(req.KeyPassword)
	if keyPass == "" {
		keyPass = storePass
	}
	if len(storePass) < 6 || len(keyPass) < 6 {
		return s.GetKeystoreInfo(), errors.New("密钥库密码与私钥密码长度至少 6 位")
	}

	validity := req.ValidityDays
	if validity <= 0 {
		validity = 36500 // 100 years
	}

	cn := defaultIfEmpty(req.CommonName, "PhoneManager Enterprise")
	ou := defaultIfEmpty(req.OrgUnit, "IT Operations")
	org := defaultIfEmpty(req.Organization, "MCMS")
	loc := defaultIfEmpty(req.Locality, "Shenzhen")
	st := defaultIfEmpty(req.State, "Guangdong")
	cc := defaultIfEmpty(req.Country, "CN")
	dname := fmt.Sprintf("CN=%s, OU=%s, O=%s, L=%s, ST=%s, C=%s",
		sanitizeDNamePart(cn), sanitizeDNamePart(ou), sanitizeDNamePart(org),
		sanitizeDNamePart(loc), sanitizeDNamePart(st), sanitizeDNamePart(cc))

	dir := s.keystoreDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("创建 keystore 目录失败: %w", err)
	}

	tmpPath := filepath.Join(dir, fmt.Sprintf("gen-%d.keystore.tmp", time.Now().UnixNano()))
	defer os.Remove(tmpPath)

	cmd := exec.Command(keytoolPath,
		"-genkeypair",
		"-v",
		"-storetype", "PKCS12",
		"-keystore", tmpPath,
		"-alias", alias,
		"-keyalg", "RSA",
		"-keysize", "2048",
		"-validity", fmt.Sprintf("%d", validity),
		"-storepass", storePass,
		"-keypass", keyPass,
		"-dname", dname,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("keytool 生成密钥失败: %v (%s)", err, strings.TrimSpace(out.String()))
	}

	subject, shaHex, sigChecksum, err := extractKeystoreCertInfo(keytoolPath, tmpPath, alias, storePass)
	if err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("提取新生成密钥证书指纹失败: %w", err)
	}
	if subject == "" {
		subject = dname
	}

	fi, err := os.Stat(tmpPath)
	if err != nil {
		return s.GetKeystoreInfo(), err
	}
	size := fi.Size()

	destPath := s.keystoreFilePath()
	if err := atomicReplaceFile(tmpPath, destPath); err != nil {
		return s.GetKeystoreInfo(), fmt.Errorf("保存新生成 keystore 失败: %w", err)
	}

	rec := keystoreRecord{
		Alias:             alias,
		StorePassword:     storePass,
		KeyPassword:       keyPass,
		Subject:           subject,
		CertSha256Hex:     shaHex,
		SignatureChecksum: sigChecksum,
		FileSize:          size,
		UpdatedAt:         time.Now().UTC(),
	}
	if err := writeKeystoreRecord(s.keystoreMetaPath(), &rec); err != nil {
		return s.GetKeystoreInfo(), err
	}
	return s.GetKeystoreInfo(), nil
}

func extractKeystoreCertInfo(keytoolPath, keystorePath, alias, storePass string) (subject, sha256Hex, sigChecksum string, err error) {
	tmpCer := filepath.Join(os.TempDir(), fmt.Sprintf("pm-cert-%d.cer", time.Now().UnixNano()))
	defer os.Remove(tmpCer)

	cmd := exec.Command(keytoolPath,
		"-exportcert",
		"-keystore", keystorePath,
		"-alias", alias,
		"-storepass", storePass,
		"-file", tmpCer,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if runErr := cmd.Run(); runErr != nil {
		return "", "", "", fmt.Errorf("%v: %s", runErr, strings.TrimSpace(out.String()))
	}

	certBytes, readErr := os.ReadFile(tmpCer)
	if readErr != nil || len(certBytes) == 0 {
		return "", "", "", fmt.Errorf("读取导出证书失败: %v", readErr)
	}

	digest := sha256.Sum256(certBytes)
	sigChecksum = base64.RawURLEncoding.EncodeToString(digest[:])
	sha256Hex = formatColonHex(digest[:])

	if cert, parseErr := x509.ParseCertificate(certBytes); parseErr == nil {
		subject = cert.Subject.String()
	}
	return subject, sha256Hex, sigChecksum, nil
}

func formatColonHex(b []byte) string {
	parts := make([]string, len(b))
	for i, v := range b {
		parts[i] = strings.ToUpper(hex.EncodeToString([]byte{v}))
	}
	return strings.Join(parts, ":")
}

func writeKeystoreRecord(path string, rec *keystoreRecord) error {
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return atomicReplaceFile(tmp, path)
}

func atomicReplaceFile(tmpPath, destPath string) error {
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(destPath)
		if err2 := os.Rename(tmpPath, destPath); err2 != nil {
			return err2
		}
	}
	return nil
}

func findKeytoolPath() string {
	exeName := "keytool"
	if runtime.GOOS == "windows" {
		exeName = "keytool.exe"
	}
	javaHome, _ := detectJavaHomeAndBin()
	if javaHome != "" {
		cand := filepath.Join(javaHome, "bin", exeName)
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	return ""
}

func generateStrongPass(n int) string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	out := make([]byte, n)
	max := big.NewInt(int64(len(chars)))
	for i := 0; i < n; i++ {
		num, err := rand.Int(rand.Reader, max)
		if err != nil {
			out[i] = chars[i%len(chars)]
			continue
		}
		out[i] = chars[num.Int64()]
	}
	return string(out)
}

func defaultIfEmpty(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func sanitizeDNamePart(s string) string {
	return strings.NewReplacer(",", " ", "=", " ", "\"", "", "\n", " ", "\r", " ").Replace(strings.TrimSpace(s))
}

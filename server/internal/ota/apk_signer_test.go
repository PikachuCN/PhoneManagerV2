package ota_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func buildRichUnsignedAPK(t *testing.T, pkg, verName string, verCode int, includeSO bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// 1. Compressed AndroidManifest.xml (intentionally odd size before stored entries to test alignment)
	w, err := zw.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatalf("create manifest: %v", err)
	}
	_, _ = w.Write(buildSyntheticAXML(pkg, verName, verCode, 26, true))

	// 2. Odd-length compressed file to make next stored entry misaligned without zipalign
	wOdd, _ := zw.Create("assets/odd.txt")
	_, _ = wOdd.Write([]byte("abc"))

	// 3. Uncompressed resources.arsc (Android 11+/15 targetSdk=35 mandates 4-byte alignment)
	hdrRes := &zip.FileHeader{
		Name:   "resources.arsc",
		Method: zip.Store,
	}
	wRes, err := zw.CreateHeader(hdrRes)
	if err != nil {
		t.Fatalf("create resources.arsc: %v", err)
	}
	_, _ = wRes.Write(bytes.Repeat([]byte{0x02, 0x00, 0x0C, 0x00}, 256))

	// 4. Uncompressed raw asset
	hdrRaw := &zip.FileHeader{
		Name:   "res/raw/config.bin",
		Method: zip.Store,
	}
	wRaw, _ := zw.CreateHeader(hdrRaw)
	_, _ = wRaw.Write([]byte("uncompressed-raw-asset-payload-1234567"))

	// 5. Optional uncompressed .so (must be 4096-byte aligned when stored)
	if includeSO {
		hdrSO := &zip.FileHeader{
			Name:   "lib/arm64-v8a/libthirdparty.so",
			Method: zip.Store,
		}
		wSO, _ := zw.CreateHeader(hdrSO)
		_, _ = wSO.Write(bytes.Repeat([]byte{0x7f, 'E', 'L', 'F'}, 64))
	}

	// 6. Compressed classes.dex
	wDex, _ := zw.Create("classes.dex")
	_, _ = wDex.Write(bytes.Repeat([]byte("dex\n035\x00"), 128))

	// 7. Non-signature META-INF entries (must be preserved!)
	wKeep1, _ := zw.Create("META-INF/app.version")
	_, _ = wKeep1.Write([]byte("2.2.0\n"))
	wKeep2, _ := zw.Create("META-INF/services/com.example.Plugin")
	_, _ = wKeep2.Write([]byte("com.example.PluginImpl\n"))

	// 8. Old v1 signature files (must be stripped!)
	for _, oldName := range []string{"META-INF/MANIFEST.MF", "META-INF/OLDKEY.SF", "META-INF/OLDKEY.RSA", "META-INF/OLD.EC"} {
		wo, _ := zw.Create(oldName)
		_, _ = wo.Write([]byte("stale-signature-content"))
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func verifyStoredEntriesAligned(t *testing.T, apkBytes []byte) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(apkBytes), int64(len(apkBytes)))
	if err != nil {
		t.Fatalf("open resigned zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Method != zip.Store || strings.HasSuffix(f.Name, "/") {
			continue
		}
		dataOff, err := f.DataOffset()
		if err != nil {
			t.Fatalf("DataOffset(%s): %v", f.Name, err)
		}
		align := int64(4)
		if strings.HasSuffix(strings.ToLower(f.Name), ".so") {
			align = 4096
		}
		if dataOff%align != 0 {
			t.Fatalf("stored entry %s data offset %d is NOT aligned to %d bytes", f.Name, dataOff, align)
		}
	}
}

func isJVMRuntimeWarningLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	for _, marker := range []string{
		"A restricted method in java.lang.",
		"java.lang.System::load",
		"java.lang.Runtime::load",
		"Use --enable-native-access=",
		"Restricted methods will be blocked in a future release",
		"A terminally deprecated method in sun.misc.Unsafe",
		"sun.misc.Unsafe::",
		"will be removed in a future release",
		"Please consider reporting this to the maintainers of",
	} {
		if strings.Contains(trimmed, marker) {
			return true
		}
	}
	return false
}

func unexpectedApksignerWarnings(outStr string, allowUnprotectedMetaInf bool) []string {
	var unexpected []string
	for _, line := range strings.Split(outStr, "\n") {
		if !strings.Contains(line, "WARNING:") {
			continue
		}
		if isJVMRuntimeWarningLine(line) {
			continue
		}
		if allowUnprotectedMetaInf && strings.Contains(line, "not protected by signature") {
			continue
		}
		unexpected = append(unexpected, strings.TrimSpace(line))
	}
	return unexpected
}

func runApksignerVerifyIfAvailable(t *testing.T, svc *ota.Service, apkPath, expectedChecksum string) {
	t.Helper()
	env := svc.DetectBuildEnvironment()
	if env.ApksignerPath == "" {
		t.Log("apksigner not installed on host, skipping external apksigner cross-check")
		return
	}
	cmdEnv := ota.ApksignerCommandEnv(env.JavaHome, env.JavaVersion)

	// Check 1: --min-sdk-version 18 forces apksigner to verify ALL THREE schemes (v1 + v2 + v3)
	cmd := exec.Command(env.ApksignerPath, "verify", "--verbose", "--print-certs", "--min-sdk-version", "18", apkPath)
	cmd.Env = cmdEnv
	out, err := cmd.CombinedOutput()
	outStr := string(out)
	if err != nil {
		t.Fatalf("apksigner verify (minSdk=18) FAILED for %s: %v\n%s", apkPath, err, outStr)
	}
	if warns := unexpectedApksignerWarnings(outStr, true); len(warns) > 0 {
		t.Fatalf("apksigner reported unexpected warning (%v):\n%s", warns, outStr)
	}
	for _, want := range []string{
		"Verified using v1 scheme (JAR signing): true",
		"Verified using v2 scheme (APK Signature Scheme v2): true",
		"Verified using v3 scheme (APK Signature Scheme v3): true",
	} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("apksigner output missing %q:\n%s", want, outStr)
		}
	}
	re := regexp.MustCompile(`(?i)certificate\s+SHA-256\s+digest:\s*([0-9a-fA-F]{64})`)
	m := re.FindStringSubmatch(outStr)
	if len(m) < 2 {
		t.Fatalf("failed to extract SHA-256 digest from apksigner output:\n%s", outStr)
	}
	digestBytes, _ := hex.DecodeString(m[1])
	gotChk := base64.RawURLEncoding.EncodeToString(digestBytes)
	if gotChk != expectedChecksum {
		t.Fatalf("apksigner checksum %q != expected %q", gotChk, expectedChecksum)
	}

	// Check 2: --min-sdk-version 26 (Agent's real minSdk) must verify v2 + v3 with ZERO APK warnings of any kind
	cmd26 := exec.Command(env.ApksignerPath, "verify", "--verbose", "--print-certs", "--min-sdk-version", "26", apkPath)
	cmd26.Env = cmdEnv
	out26, err := cmd26.CombinedOutput()
	if err != nil {
		t.Fatalf("apksigner verify (minSdk=26) FAILED for %s: %v\n%s", apkPath, err, string(out26))
	}
	if warns := unexpectedApksignerWarnings(string(out26), false); len(warns) > 0 {
		t.Fatalf("apksigner (minSdk=26) reported unexpected warning (%v):\n%s", warns, string(out26))
	}
	t.Logf("apksigner verify PASSED (v1+v2+v3 + zero warnings at minSdk=26) checksum=%s", gotChk)
}

func TestPureGoKeystoreInitExportReimportAndKeytoolInterop(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "ks_pure.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// 1. EnsureEnterpriseKeystore auto-generates 100-year RSA-2048 PKCS#12 without JDK
	info1, err := svc.EnsureEnterpriseKeystore()
	if err != nil {
		t.Fatalf("EnsureEnterpriseKeystore failed: %v", err)
	}
	if !info1.Configured || !info1.AutoGenerated || info1.Alias != "phonemanager_v2" || len(info1.SignatureChecksum) != 43 || info1.BackupExportedAt != nil {
		t.Fatalf("unexpected auto-generated keystore info: %+v", info1)
	}

	// Second EnsureEnterpriseKeystore is idempotent (same checksum)
	info2, err := svc.EnsureEnterpriseKeystore()
	if err != nil || info2.SignatureChecksum != info1.SignatureChecksum {
		t.Fatalf("EnsureEnterpriseKeystore not idempotent: %+v err=%v", info2, err)
	}

	// 2. ExportKeystoreBackupZip contains keystore + certificate.pem + recovery txt and stamps BackupExportedAt
	zipBytes, infoAfterExport, err := svc.ExportKeystoreBackupZip("superadmin")
	if err != nil {
		t.Fatalf("ExportKeystoreBackupZip failed: %v", err)
	}
	if infoAfterExport.BackupExportedAt == nil {
		t.Fatalf("expected BackupExportedAt to be stamped after export")
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open backup zip: %v", err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = b
	}
	for _, reqName := range []string{"agent-release.keystore", "certificate.pem", "keystore-recovery-info.txt"} {
		if len(files[reqName]) == 0 {
			t.Fatalf("backup zip missing %s", reqName)
		}
	}
	if !strings.Contains(string(files["certificate.pem"]), "BEGIN CERTIFICATE") {
		t.Fatalf("certificate.pem is not valid PEM")
	}
	if !strings.Contains(string(files["keystore-recovery-info.txt"]), info1.SignatureChecksum) {
		t.Fatalf("recovery txt missing SignatureChecksum")
	}

	// 3. Re-import exported PKCS#12 into a fresh service directory
	metaRaw, _ := os.ReadFile(filepath.Join(dir, "keystore", "keystore.json"))
	var privMeta struct {
		Alias         string `json:"alias"`
		StorePassword string `json:"storePassword"`
		KeyPassword   string `json:"keyPassword"`
	}
	_ = json.Unmarshal(metaRaw, &privMeta)

	dir2 := t.TempDir()
	svc2 := ota.NewService(st.DB, nil, filepath.Join(dir2, "apks"))
	svc2.SetDataDir(dir2)

	// Wrong password must fail cleanly
	if _, err := svc2.UploadKeystore(bytes.NewReader(files["agent-release.keystore"]), "wrong-password", privMeta.Alias, "", ""); err == nil {
		t.Fatalf("expected wrong storePassword to fail UploadKeystore")
	}
	// Wrong alias must fail cleanly
	if _, err := svc2.UploadKeystore(bytes.NewReader(files["agent-release.keystore"]), privMeta.StorePassword, "nonexistent_alias", "", ""); err == nil {
		t.Fatalf("expected wrong alias to fail UploadKeystore")
	}
	// Valid password + alias succeeds
	reimported, err := svc2.UploadKeystore(bytes.NewReader(files["agent-release.keystore"]), privMeta.StorePassword, privMeta.Alias, privMeta.KeyPassword, "")
	if err != nil {
		t.Fatalf("reimport pure-Go PKCS#12 failed: %v", err)
	}
	if reimported.SignatureChecksum != info1.SignatureChecksum || reimported.AutoGenerated {
		t.Fatalf("reimported keystore mismatch: got %+v want checksum %s", reimported, info1.SignatureChecksum)
	}

	// 4. Cross-check against Java keytool if installed (both reading our PKCS#12 AND our pure-Go parser reading keytool's JKS & PKCS#12!)
	env := svc.DetectBuildEnvironment()
	if env.JavaHome == "" {
		return
	}
	keytoolExe := filepath.Join(env.JavaHome, "bin", "keytool")
	if runtime.GOOS == "windows" {
		keytoolExe += ".exe"
	}
	if _, err := os.Stat(keytoolExe); err != nil {
		return
	}

	// 4a. Java keytool reads our pure-Go PKCS#12!
	ksFile := filepath.Join(dir, "keystore", "agent-release.keystore")
	out, err := exec.Command(keytoolExe, "-list", "-v", "-keystore", ksFile, "-alias", privMeta.Alias, "-storepass", privMeta.StorePassword).CombinedOutput()
	if err != nil {
		t.Fatalf("Java keytool failed to read pure-Go PKCS#12: %v\n%s", err, string(out))
	}
	if !strings.Contains(strings.ToUpper(string(out)), strings.ToUpper(info1.CertSha256Hex)) {
		t.Fatalf("keytool SHA-256 fingerprint mismatch:\n%s\nwant %s", string(out), info1.CertSha256Hex)
	}

	// 4b. Java keytool generates JKS (0xFEEDFEED) -> our pure-Go parser reads it!
	jksPath := filepath.Join(dir, "legacy-test.jks")
	genOut, err := exec.Command(keytoolExe,
		"-genkeypair", "-storetype", "JKS",
		"-keystore", jksPath,
		"-alias", "legacy_jks_alias",
		"-keyalg", "RSA", "-keysize", "2048", "-validity", "365",
		"-storepass", "storePass123", "-keypass", "keyPass456",
		"-dname", "CN=Legacy JKS Test, O=MCMS, C=CN",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("keytool gen JKS failed: %v\n%s", err, string(genOut))
	}
	jksBytes, _ := os.ReadFile(jksPath)
	if len(jksBytes) < 4 || jksBytes[0] != 0xFE || jksBytes[1] != 0xED || jksBytes[2] != 0xFE || jksBytes[3] != 0xED {
		t.Fatalf("expected JKS 0xFEEDFEED magic")
	}
	dirJKS := t.TempDir()
	svcJKS := ota.NewService(st.DB, nil, filepath.Join(dirJKS, "apks"))
	svcJKS.SetDataDir(dirJKS)
	jksInfo, err := svcJKS.UploadKeystore(bytes.NewReader(jksBytes), "storePass123", "legacy_jks_alias", "keyPass456", "")
	if err != nil {
		t.Fatalf("pure-Go JKS UploadKeystore failed: %v", err)
	}
	if !jksInfo.Configured || len(jksInfo.SignatureChecksum) != 43 || !strings.Contains(jksInfo.Subject, "Legacy JKS Test") {
		t.Fatalf("unexpected JKS parsed info: %+v", jksInfo)
	}

	// 4c. Java keytool generates PKCS#12 -> our pure-Go parser reads it!
	p12Path := filepath.Join(dir, "keytool-test.p12")
	genP12Out, err := exec.Command(keytoolExe,
		"-genkeypair", "-storetype", "PKCS12",
		"-keystore", p12Path,
		"-alias", "kt_p12_alias",
		"-keyalg", "RSA", "-keysize", "2048", "-validity", "365",
		"-storepass", "p12Pass789", "-keypass", "p12Pass789",
		"-dname", "CN=Keytool P12 Test, O=MCMS, C=CN",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("keytool gen PKCS12 failed: %v\n%s", err, string(genP12Out))
	}
	p12Bytes, _ := os.ReadFile(p12Path)
	dirP12 := t.TempDir()
	svcP12 := ota.NewService(st.DB, nil, filepath.Join(dirP12, "apks"))
	svcP12.SetDataDir(dirP12)
	p12Info, err := svcP12.UploadKeystore(bytes.NewReader(p12Bytes), "p12Pass789", "kt_p12_alias", "", "")
	if err != nil {
		t.Fatalf("pure-Go keytool PKCS#12 UploadKeystore failed: %v", err)
	}
	if !p12Info.Configured || len(p12Info.SignatureChecksum) != 43 || !strings.Contains(p12Info.Subject, "Keytool P12 Test") {
		t.Fatalf("unexpected keytool PKCS#12 parsed info: %+v", p12Info)
	}
}

func TestPureGoAPKResignV1V2V3AlignmentRSAAndECDSA(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "sign.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// 1. RSA-2048 enterprise keystore signing (with resources.arsc 4B + .so 4096B alignment check)
	mat, ksInfo, err := svc.LoadEnterpriseSigningMaterial()
	if err != nil {
		t.Fatalf("LoadEnterpriseSigningMaterial failed: %v", err)
	}

	rawAPK := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.2.0", 20200, true)
	srcPath := filepath.Join(dir, "input.apk")
	dstPath := filepath.Join(dir, "resigned-rsa.apk")
	_ = os.WriteFile(srcPath, rawAPK, 0o644)

	newSha, newSize, sigChk, err := ota.ResignAPKFile(srcPath, dstPath, mat)
	if err != nil {
		t.Fatalf("ResignAPKFile (RSA) failed: %v", err)
	}
	if len(newSha) != 64 || newSize <= 0 || sigChk != ksInfo.SignatureChecksum {
		t.Fatalf("unexpected ResignAPKFile result: sha=%s size=%d chk=%s want=%s", newSha, newSize, sigChk, ksInfo.SignatureChecksum)
	}

	resignedBytes, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("read resigned apk: %v", err)
	}

	// Verify 4-byte alignment (resources.arsc, res/raw/config.bin) & 4096-byte alignment (.so)
	verifyStoredEntriesAligned(t, resignedBytes)

	// Verify old signatures stripped, non-signature META-INF kept, and X-Android-APK-Signed: 2, 3 present
	zr, err := zip.NewReader(bytes.NewReader(resignedBytes), int64(len(resignedBytes)))
	if err != nil {
		t.Fatalf("open resigned zip: %v", err)
	}
	entryMap := map[string]*zip.File{}
	for _, f := range zr.File {
		entryMap[f.Name] = f
	}
	for _, gone := range []string{"META-INF/OLDKEY.SF", "META-INF/OLDKEY.RSA", "META-INF/OLD.EC"} {
		if _, exists := entryMap[gone]; exists {
			t.Fatalf("old signature file %s was not stripped", gone)
		}
	}
	for _, kept := range []string{"META-INF/app.version", "META-INF/services/com.example.Plugin", "META-INF/MANIFEST.MF", "META-INF/CERT.SF", "META-INF/CERT.RSA"} {
		if _, exists := entryMap[kept]; !exists {
			t.Fatalf("expected entry %s missing in resigned APK", kept)
		}
	}
	sfRC, _ := entryMap["META-INF/CERT.SF"].Open()
	sfContent, _ := io.ReadAll(sfRC)
	_ = sfRC.Close()
	if !strings.Contains(string(sfContent), "X-Android-APK-Signed: 2, 3") {
		t.Fatalf("CERT.SF missing X-Android-APK-Signed: 2, 3:\n%s", string(sfContent))
	}

	// Verify APK Signing Block exists and total block size is a multiple of 4096
	eocdPos := bytes.LastIndex(resignedBytes, []byte{0x50, 0x4b, 0x05, 0x06})
	if eocdPos < 0 {
		t.Fatalf("EOCD missing")
	}
	cdOff := int(binary.LittleEndian.Uint32(resignedBytes[eocdPos+16 : eocdPos+20]))
	if string(resignedBytes[cdOff-16:cdOff]) != "APK Sig Block 42" {
		t.Fatalf("APK Sig Block 42 magic missing before CD")
	}
	blockSizeField := binary.LittleEndian.Uint64(resignedBytes[cdOff-24 : cdOff-16])
	if (blockSizeField+8)%4096 != 0 {
		t.Fatalf("APK Signing Block total size %d not aligned to 4096", blockSizeField+8)
	}

	// Verify binary AndroidManifest.xml parsing still works
	parsed, err := ota.ParseAPKFile(dstPath)
	if err != nil {
		t.Fatalf("ParseAPKFile on resigned APK failed: %v", err)
	}
	if parsed.PackageName != ota.AgentPackageName || parsed.VersionCode != 20200 || parsed.VersionName != "2.2.0" {
		t.Fatalf("parsed manifest mismatch: %+v", parsed)
	}

	// Verify pure-Go ExtractAPKSigningInfo detects v1+v2+v3 and matches keystore checksum
	sigInfo, err := ota.ExtractAPKSigningInfo(dstPath)
	if err != nil {
		t.Fatalf("ExtractAPKSigningInfo failed: %v", err)
	}
	if sigInfo.SignatureChecksum != ksInfo.SignatureChecksum || len(sigInfo.Schemes) != 3 {
		t.Fatalf("unexpected ExtractAPKSigningInfo: %+v", sigInfo)
	}

	// Cross-verify with Google's official apksigner (if installed on host)
	runApksignerVerifyIfAvailable(t, svc, dstPath, ksInfo.SignatureChecksum)

	// 2. ECDSA P-256 signing (0x0201 + META-INF/CERT.EC)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen ec key: %v", err)
	}
	ecTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(42),
		Subject:               pkix.Name{CommonName: "PM ECDSA Test", Organization: []string{"MCMS"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	ecDER, err := x509.CreateCertificate(rand.Reader, ecTmpl, ecTmpl, &ecKey.PublicKey, ecKey)
	if err != nil {
		t.Fatalf("create ec cert: %v", err)
	}
	ecCert, _ := x509.ParseCertificate(ecDER)
	ecDigest := sha256.Sum256(ecCert.Raw)
	ecExpectedChk := base64.RawURLEncoding.EncodeToString(ecDigest[:])

	ecMat := &ota.SigningMaterial{Signer: ecKey, Cert: ecCert, Alias: "ec_test"}
	ecDstPath := filepath.Join(dir, "resigned-ecdsa.apk")
	if _, _, gotChk, err := ota.ResignAPKFile(srcPath, ecDstPath, ecMat); err != nil {
		t.Fatalf("ResignAPKFile (ECDSA) failed: %v", err)
	} else if gotChk != ecExpectedChk {
		t.Fatalf("ECDSA checksum mismatch: got %q want %q", gotChk, ecExpectedChk)
	}
	ecInfo, err := ota.ExtractAPKSigningInfo(ecDstPath)
	if err != nil || ecInfo.SignatureChecksum != ecExpectedChk || len(ecInfo.Schemes) != 3 {
		t.Fatalf("ExtractAPKSigningInfo (ECDSA) failed: info=%+v err=%v", ecInfo, err)
	}
	runApksignerVerifyIfAvailable(t, svc, ecDstPath, ecExpectedChk)
}

func TestReleaseLifecycleResignBatchUpdateCleanupAndGitHubPicker(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "life.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	ksInfo, err := svc.EnsureEnterpriseKeystore()
	if err != nil {
		t.Fatalf("EnsureEnterpriseKeystore: %v", err)
	}

	// 1. Upload Agent APK (autoResign defaults to true)
	rawAgent := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.3.0", 20300, false)
	relAgent, err := svc.SaveUploadedAPKWithOptions(context.Background(), "agent-2.3.0.apk", bytes.NewReader(rawAgent), ota.UploadAPKOptions{
		Channel:  "stable",
		Operator: "admin",
		BaseURL:  "https://pm.example.com",
	})
	if err != nil {
		t.Fatalf("upload agent failed: %v", err)
	}
	if !relAgent.SignedByServer || !relAgent.SignatureMatched || relAgent.SignatureChecksum != ksInfo.SignatureChecksum || relAgent.UpstreamSha256 == "" {
		t.Fatalf("expected auto-resigned agent release: %+v", relAgent)
	}

	// 2. Upload third-party APK (autoResign defaults to false, preserves externalDownloadUrl)
	rawThird := buildRichUnsignedAPK(t, "com.example.bizapp", "1.0.0", 100, false)
	relThird, err := svc.SaveUploadedAPKWithOptions(context.Background(), "bizapp-1.0.0.apk", bytes.NewReader(rawThird), ota.UploadAPKOptions{
		Channel:             "stable",
		Operator:            "admin",
		ExternalDownloadURL: "https://cdn.example.com/bizapp.apk",
		BaseURL:             "https://pm.example.com",
	})
	if err != nil {
		t.Fatalf("upload third party failed: %v", err)
	}
	if relThird.SignedByServer || relThird.IsAgentPackage || relThird.CloudSyncStatus != "custom_url" || relThird.EffectiveDownloadURL != "https://cdn.example.com/bizapp.apk" {
		t.Fatalf("unexpected third-party release: %+v", relThird)
	}

	// 3. Upload an un-resigned legacy Agent APK (autoResign=false) -> MismatchedReleaseCount=1 -> BatchResign fixes it
	fFalse := false
	rawLegacy := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.2.5", 20250, false)
	relLegacy, err := svc.SaveUploadedAPKWithOptions(context.Background(), "agent-legacy.apk", bytes.NewReader(rawLegacy), ota.UploadAPKOptions{
		Channel:    "stable",
		AutoResign: &fFalse,
		Operator:   "admin",
	})
	if err != nil {
		t.Fatalf("upload legacy agent failed: %v", err)
	}
	if relLegacy.SignedByServer || relLegacy.SignatureMatched {
		t.Fatalf("expected legacy agent to be mismatched before batch resign")
	}
	if ksNow := svc.GetKeystoreInfo(); ksNow.MismatchedReleaseCount != 1 {
		t.Fatalf("expected MismatchedReleaseCount=1, got %d", ksNow.MismatchedReleaseCount)
	}

	batchRes, err := svc.BatchResignMismatchedReleases(context.Background(), false, "admin", "https://pm.example.com")
	if err != nil {
		t.Fatalf("BatchResignMismatchedReleases failed: %v", err)
	}
	if batchRes.Resigned != 1 || batchRes.Failed != 0 {
		t.Fatalf("expected 1 resigned, got %+v", batchRes)
	}
	if ksNow := svc.GetKeystoreInfo(); ksNow.MismatchedReleaseCount != 0 {
		t.Fatalf("expected MismatchedReleaseCount=0 after batch resign, got %d", ksNow.MismatchedReleaseCount)
	}

	// 4. UpdateReleaseMeta
	newCh := "beta"
	newNotes := "updated notes"
	newExt := "https://cdn.example.com/agent-legacy.apk"
	updated, err := svc.UpdateReleaseMeta(relLegacy.ID, ota.UpdateReleaseMetaRequest{
		Channel:             &newCh,
		ReleaseNotes:        &newNotes,
		ExternalDownloadURL: &newExt,
	}, "https://pm.example.com")
	if err != nil {
		t.Fatalf("UpdateReleaseMeta failed: %v", err)
	}
	if updated.Channel != "beta" || updated.ReleaseNotes != newNotes || updated.EffectiveDownloadURL != newExt || updated.CloudSyncStatus != "custom_url" {
		t.Fatalf("unexpected updated release meta: %+v", updated)
	}

	// Moving an active release to another channel MUST deactivate it to preserve single-active-per-channel invariant
	if _, err := svc.ActivateRelease(relLegacy.ID); err != nil {
		t.Fatalf("activate relLegacy on beta: %v", err)
	}
	stableCh := "stable"
	moved, err := svc.UpdateReleaseMeta(relLegacy.ID, ota.UpdateReleaseMetaRequest{Channel: &stableCh}, "https://pm.example.com")
	if err != nil {
		t.Fatalf("move active relLegacy to stable: %v", err)
	}
	if moved.Channel != "stable" || moved.IsActive {
		t.Fatalf("expected moving active release across channels to deactivate it, got channel=%q isActive=%v", moved.Channel, moved.IsActive)
	}
	// Restore back to beta for subsequent cleanup count expectations
	betaCh := "beta"
	_, _ = svc.UpdateReleaseMeta(relLegacy.ID, ota.UpdateReleaseMetaRequest{Channel: &betaCh}, "https://pm.example.com")

	// 5. CleanupOldReleases must NEVER delete active release
	// Create 3 more stable Agent versions; activate the OLDEST one (v20201) and cleanup with keepCount=1
	var oldestID uint
	for i, vc := range []int{20201, 20202, 20203} {
		raw := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.2."+string(rune('1'+i)), vc, false)
		r, err := svc.SaveUploadedAPKWithOptions(context.Background(), "agent-old.apk", bytes.NewReader(raw), ota.UploadAPKOptions{
			Channel:  "stable",
			Operator: "admin",
		})
		if err != nil {
			t.Fatalf("create version %d: %v", vc, err)
		}
		if i == 0 {
			oldestID = r.ID
		}
	}
	if _, err := svc.ActivateRelease(oldestID); err != nil {
		t.Fatalf("activate oldest: %v", err)
	}

	cleanRes, err := svc.CleanupOldReleases(context.Background(), ota.CleanupReleasesRequest{
		KeepCount:    1,
		PackageScope: "agent",
	})
	if err != nil {
		t.Fatalf("CleanupOldReleases failed: %v", err)
	}
	if cleanRes.DeletedCount < 2 {
		t.Fatalf("expected at least 2 old inactive releases deleted, got %+v", cleanRes)
	}
	// Active oldestID MUST survive!
	var activeCheck model.ApkRelease
	if err := st.DB.First(&activeCheck, oldestID).Error; err != nil || !activeCheck.IsActive {
		t.Fatalf("active release #%d was deleted by cleanup!", oldestID)
	}

	// 6. ListGitHubReleases & ImportGitHubReleaseByTag
	var ghURL string
	ghAPK := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.4.0-rc1", 20400, false)
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/PikachuCN/PhoneManagerV2/releases":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name":     "v2.4.0-rc1",
					"name":         "Release v2.4.0-rc1",
					"body":         "Historical release notes",
					"prerelease":   true,
					"published_at": "2026-12-27T10:00:00Z",
					"html_url":     "https://github.com/PikachuCN/PhoneManagerV2/releases/tag/v2.4.0-rc1",
					"assets": []map[string]any{
						{
							"name":                 "PhoneManager-Agent-v2.4.0-rc1.apk",
							"size":                 len(ghAPK),
							"browser_download_url": ghURL + "/dl/v2.4.0-rc1.apk",
						},
					},
				},
			})
		case "/repos/PikachuCN/PhoneManagerV2/releases/tags/v2.4.0-rc1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":   "v2.4.0-rc1",
				"name":       "Release v2.4.0-rc1",
				"body":       "Historical release notes",
				"prerelease": true,
				"html_url":   "https://github.com/PikachuCN/PhoneManagerV2/releases/tag/v2.4.0-rc1",
				"assets": []map[string]any{
					{
						"name":                 "PhoneManager-Agent-v2.4.0-rc1.apk",
						"size":                 len(ghAPK),
						"browser_download_url": ghURL + "/dl/v2.4.0-rc1.apk",
					},
				},
			})
		case "/dl/v2.4.0-rc1.apk":
			_, _ = w.Write(ghAPK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghSrv.Close()
	ghURL = ghSrv.URL

	cands, err := svc.ListGitHubReleases(context.Background(), "PikachuCN/PhoneManagerV2", "", ghSrv.URL, 10)
	if err != nil || len(cands) != 1 || cands[0].AnyImported || cands[0].ApkCount != 1 {
		t.Fatalf("ListGitHubReleases unexpected: cands=%+v err=%v", cands, err)
	}

	impRes, err := svc.ImportGitHubReleaseByTag(context.Background(), ota.GitHubImportTagOptions{
		Repo:         "PikachuCN/PhoneManagerV2",
		APIBase:      ghSrv.URL,
		TagName:      "v2.4.0-rc1",
		Channel:      "beta",
		AutoActivate: true,
		Operator:     "admin",
		BaseURL:      "https://pm.example.com",
	})
	if err != nil || len(impRes.Imported) != 1 || !impRes.Imported[0].SignedByServer || impRes.Imported[0].SignatureChecksum != ksInfo.SignatureChecksum {
		t.Fatalf("ImportGitHubReleaseByTag failed: res=%+v err=%v", impRes, err)
	}

	// Re-listing should now show AnyImported=true and Asset.Imported=true
	cands2, err := svc.ListGitHubReleases(context.Background(), "PikachuCN/PhoneManagerV2", "", ghSrv.URL, 10)
	if err != nil || len(cands2) != 1 || !cands2[0].AnyImported || !cands2[0].Assets[0].Imported {
		t.Fatalf("expected imported annotation after tag import, got %+v err=%v", cands2, err)
	}

	// Re-importing same tag must skip idempotently via upstream_sha256!
	impRes2, err := svc.ImportGitHubReleaseByTag(context.Background(), ota.GitHubImportTagOptions{
		Repo:     "PikachuCN/PhoneManagerV2",
		APIBase:  ghSrv.URL,
		TagName:  "v2.4.0-rc1",
		Channel:  "beta",
		Operator: "admin",
	})
	if err != nil || len(impRes2.Imported) != 0 || len(impRes2.Skipped) != 1 {
		t.Fatalf("expected idempotent skip via upstream_sha256, got res=%+v err=%v", impRes2, err)
	}
}

func TestResignRealAndroidAgentReleaseAPK(t *testing.T) {
	realAPK := filepath.Join("..", "..", "..", "android", "app", "build", "outputs", "apk", "release", "app-release.apk")
	if _, err := os.Stat(realAPK); err != nil {
		t.Skipf("real Android release APK not found at %s, skipping cross-resign check", realAPK)
	}

	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "real_apk.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// Extract original signing checksum from Gradle-built APK
	origInfo, err := ota.ExtractAPKSigningInfo(realAPK)
	if err != nil {
		t.Fatalf("ExtractAPKSigningInfo on real Gradle APK failed: %v", err)
	}
	t.Logf("original real APK checksum=%s schemes=%v", origInfo.SignatureChecksum, origInfo.Schemes)

	mat, ksInfo, err := svc.LoadEnterpriseSigningMaterial()
	if err != nil {
		t.Fatalf("LoadEnterpriseSigningMaterial: %v", err)
	}

	resignedPath := filepath.Join(dir, "real-agent-resigned.apk")
	newSha, newSize, newChk, err := ota.ResignAPKFile(realAPK, resignedPath, mat)
	if err != nil {
		t.Fatalf("ResignAPKFile on real Android APK failed: %v", err)
	}
	if newChk != ksInfo.SignatureChecksum || len(newSha) != 64 || newSize <= 0 {
		t.Fatalf("unexpected real APK resign result: sha=%s size=%d chk=%s", newSha, newSize, newChk)
	}

	// Verify 0 .so, binary AndroidManifest.xml integrity, 4-byte alignment of resources.arsc, and v1+v2+v3 apksigner verification!
	if err := ota.VerifyAPKNoNativeLibs(resignedPath); err != nil {
		t.Fatalf("VerifyAPKNoNativeLibs failed on resigned real APK: %v", err)
	}
	parsed, err := ota.ParseAPKFile(resignedPath)
	if err != nil || parsed.PackageName != ota.AgentPackageName {
		t.Fatalf("ParseAPKFile on resigned real APK failed: parsed=%+v err=%v", parsed, err)
	}
	resignedBytes, _ := os.ReadFile(resignedPath)
	verifyStoredEntriesAligned(t, resignedBytes)

	resignedSigInfo, err := ota.ExtractAPKSigningInfo(resignedPath)
	if err != nil || resignedSigInfo.SignatureChecksum != ksInfo.SignatureChecksum || len(resignedSigInfo.Schemes) != 3 {
		t.Fatalf("ExtractAPKSigningInfo on resigned real APK failed: info=%+v err=%v", resignedSigInfo, err)
	}

	// Cross-verify resigned REAL Android Release APK with Google's official apksigner (WITHOUT forcing --min-sdk-version override!)
	env := svc.DetectBuildEnvironment()
	if env.ApksignerPath != "" {
		cmd := exec.Command(env.ApksignerPath, "verify", "--verbose", "--print-certs", resignedPath)
		cmd.Env = ota.ApksignerCommandEnv(env.JavaHome, env.JavaVersion)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("apksigner verify on resigned REAL APK failed: %v\n%s", err, string(out))
		}
		if warns := unexpectedApksignerWarnings(string(out), false); len(warns) > 0 {
			t.Fatalf("apksigner verify on resigned REAL APK reported warning (%v):\n%s", warns, string(out))
		}
		t.Logf("REAL Android Agent Release APK resigned & verified cleanly with official apksigner:\n%s", string(out))
	}
	runApksignerVerifyIfAvailable(t, svc, resignedPath, ksInfo.SignatureChecksum)
}

func TestJavaMajorVersionApksignerEnvAndJVMWarningFilter(t *testing.T) {
	cases := []struct {
		ver  string
		want int
	}{
		{`openjdk version "1.8.0_412"`, 8},
		{`java version "1.8.0_202"`, 8},
		{`openjdk version "17.0.14" 2025-01-21`, 17},
		{`openjdk version "21.0.10" 2026-01-20`, 21},
		{`openjdk version "24.0.1" 2025-04-15`, 24},
		{`openjdk version "25" 2025-09-16`, 25},
		{`openjdk 25.0.2 2026-01-20`, 25},
		{`invalid output`, 0},
	}
	for _, tc := range cases {
		if got := ota.ParseJavaMajorVersion(tc.ver); got != tc.want {
			t.Fatalf("ParseJavaMajorVersion(%q) = %d, want %d", tc.ver, got, tc.want)
		}
	}

	env21 := strings.Join(ota.ApksignerCommandEnv("/opt/jdk-21", `openjdk version "21.0.10"`), "\n")
	if !strings.Contains(env21, "JAVA_HOME=/opt/jdk-21") || !strings.Contains(env21, "ANDROID_JAVA_HOME=/opt/jdk-21") {
		t.Fatalf("expected JAVA_HOME and ANDROID_JAVA_HOME pinned in env21:\n%s", env21)
	}
	if strings.Contains(env21, "--enable-native-access=ALL-UNNAMED") {
		t.Fatalf("did not expect --enable-native-access=ALL-UNNAMED for JDK 21:\n%s", env21)
	}

	env25 := strings.Join(ota.ApksignerCommandEnv("/opt/jdk-25", `openjdk version "25.0.1"`), "\n")
	if !strings.Contains(env25, "JDK_JAVA_OPTIONS=") || !strings.Contains(env25, "--enable-native-access=ALL-UNNAMED") {
		t.Fatalf("expected JDK_JAVA_OPTIONS with --enable-native-access=ALL-UNNAMED for JDK 25:\n%s", env25)
	}

	// Exact reproduction of GitHub Actions ubuntu-latest build-tools 37.0.0 + JDK 24/25 stderr/stdout output
	ghActionsSample := `WARNING: A restricted method in java.lang.System has been called
WARNING: java.lang.System::loadLibrary has been called by org.conscrypt.NativeLibraryUtil in an unnamed module (file:/usr/local/lib/android/sdk/build-tools/37.0.0/lib/apksigner.jar)
WARNING: Use --enable-native-access=ALL-UNNAMED to avoid a warning for callers in this module
WARNING: Restricted methods will be blocked in a future release unless native access is enabled

Verifies
Verified using v1 scheme (JAR signing): true
Verified using v2 scheme (APK Signature Scheme v2): true
Verified using v3 scheme (APK Signature Scheme v3): true
Number of signers: 1
V3.0 Signer: certificate SHA-256 digest: dfaabc4b2b492b5ccb14c2e7896b348ed99fcd37aeb4d47749e5ff34f0d29403
V3.0 Signer: public key SHA-256 digest: 1ff3cef08f279214666b263e55fbf1b15e27a498330d2973d7e3cda102583f50
WARNING: META-INF/app.version not protected by signature. Unauthorized modifications to this JAR entry will not be detected. Delete or move the entry outside of META-INF/.
WARNING: META-INF/services/com.example.Plugin not protected by signature. Unauthorized modifications to this JAR entry will not be detected. Delete or move the entry outside of META-INF/.`

	if warns := unexpectedApksignerWarnings(ghActionsSample, true); len(warns) != 0 {
		t.Fatalf("expected 0 unexpected warnings at minSdk=18 for JEP-472 sample, got %v", warns)
	}
	if warns := unexpectedApksignerWarnings(ghActionsSample, false); len(warns) != 2 {
		t.Fatalf("expected 2 META-INF warnings when allowUnprotectedMetaInf=false, got %v", warns)
	}
}

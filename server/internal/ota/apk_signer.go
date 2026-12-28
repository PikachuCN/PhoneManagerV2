package ota

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Pure-Go Android APK Resigner & Signature Inspector.
// Implements:
//   - Stripping existing META-INF/MANIFEST.MF, *.SF, *.RSA, *.DSA, *.EC and old APK Signing Block
//   - Deterministic ZIP rewriting preserving raw deflate streams and enforcing 4-byte alignment
//     for uncompressed (zip.Store) entries (including resources.arsc for Android 11+ / targetSdk=35)
//     and 4096-byte alignment for stored .so files
//   - APK Signature Scheme v1 (JAR): MANIFEST.MF + CERT.SF (with X-Android-APK-Signed: 2, 3) + DER PKCS#7 CERT.RSA/CERT.EC
//   - APK Signature Scheme v2 (0x7109871a, with v3 stripping protection 0x3ba06f8c)
//   - APK Signature Scheme v3 (0xF05368C0, minSdk=28..maxSdk=Int32Max)
//   - 4096-byte aligned APK Sig Block 42 (with Verity Padding Block 0x42726577) inserted before Central Directory
//   - RSA PKCS#1 v1.5 SHA-256 (0x0103) and ECDSA SHA-256 (0x0201)
//   - Pure-Go ExtractAPKSigningCertChecksum(apkPath) supporting v3, v2, and v1 signed APKs

const (
	apkSigBlockMagic            = "APK Sig Block 42"
	apkSigBlockV2ID      uint32 = 0x7109871a
	apkSigBlockV3ID      uint32 = 0xF05368C0
	apkSigBlockPaddingID uint32 = 0x42726577

	apkSigAlgRSAPKCS1V15SHA256 uint32 = 0x0103
	apkSigAlgECDSASHA256       uint32 = 0x0201

	v2StrippingProtectionAttrID uint32 = 0xbeeff00d
	apkSigChunkSize                    = 1 << 20 // 1 MiB
	apkSigBlockAlignment               = 4096

	zipLocalFileHeaderSig uint32 = 0x04034b50
	zipCentralDirSig      uint32 = 0x02014b50
	zipEOCDSig            uint32 = 0x06054b50
)

var (
	oidSignedData    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidRSAEncryption = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidECPublicKey   = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}
)

// APKSigningInfo summarizes certificates and signature schemes detected inside an APK file.
type APKSigningInfo struct {
	Cert              *x509.Certificate
	Subject           string
	CertSha256Hex     string
	SignatureChecksum string
	Schemes           []int // e.g. [1, 2, 3]
}

// ResignAPKFile strips any old signatures, aligns uncompressed entries (4B; .so 4096B),
// re-signs with APK Signature Scheme v1 + v2 + v3 using mat, and atomically writes dstPath
// (safe when srcPath == dstPath).
func ResignAPKFile(srcPath, dstPath string, mat *SigningMaterial) (sha256Hex string, fileSize int64, sigChecksum string, err error) {
	return ResignAPKFileWithEntries(srcPath, dstPath, mat, nil)
}

// ResignAPKFileWithEntries strips old signatures, injects or replaces extraEntries (stored + 4B aligned),
// re-signs with APK Signature Scheme v1 + v2 + v3 using mat, and atomically writes dstPath
// (safe when srcPath == dstPath).
func ResignAPKFileWithEntries(srcPath, dstPath string, mat *SigningMaterial, extraEntries map[string][]byte) (sha256Hex string, fileSize int64, sigChecksum string, err error) {
	if mat == nil || mat.Signer == nil || mat.Cert == nil {
		return "", 0, "", errors.New("企业签名密钥未就绪")
	}
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return "", 0, "", fmt.Errorf("读取源 APK 文件失败: %w", err)
	}
	signed, err := ResignAPKBytesWithEntries(raw, mat, extraEntries)
	if err != nil {
		return "", 0, "", err
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return "", 0, "", fmt.Errorf("创建目标目录失败: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.resign-%d.tmp", dstPath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, signed, 0o644); err != nil {
		return "", 0, "", fmt.Errorf("写入重签名 APK 失败: %w", err)
	}
	if err := atomicReplaceFile(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, "", fmt.Errorf("保存重签名 APK 失败: %w", err)
	}

	sum := sha256.Sum256(signed)
	_, _, sigChk := certFingerprintInfo(mat.Cert)
	return hex.EncodeToString(sum[:]), int64(len(signed)), sigChk, nil
}

// ResignAPKBytes strips old signatures and produces a 4-byte aligned, v1+v2+v3 signed APK byte slice.
func ResignAPKBytes(inputAPK []byte, mat *SigningMaterial) ([]byte, error) {
	return ResignAPKBytesWithEntries(inputAPK, mat, nil)
}

func validateExtraAPKEntryName(name string) error {
	if name == "" {
		return errors.New("APK 注入条目路径不能为空")
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return fmt.Errorf("APK 注入条目路径不能以斜杠开头: %q", name)
	}
	if strings.HasSuffix(name, "/") {
		return fmt.Errorf("APK 注入条目路径不能为目录: %q", name)
	}
	if strings.Contains(name, "\\") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("APK 注入条目路径包含非法字符: %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("APK 注入条目路径包含非法路径段: %q", name)
		}
	}
	if strings.EqualFold(name, "META-INF") || isV1SignatureEntry(name) {
		return fmt.Errorf("禁止覆盖 APK v1 签名文件: %q", name)
	}
	return nil
}

// ResignAPKBytesWithEntries strips old signatures, injects or replaces extraEntries (stored + 4-byte aligned,
// sorted deterministically, protected by v1 MANIFEST/CERT.SF and v2/v3 APK Sig Block 42), and returns the signed APK.
func ResignAPKBytesWithEntries(inputAPK []byte, mat *SigningMaterial, extraEntries map[string][]byte) ([]byte, error) {
	if mat == nil || mat.Signer == nil || mat.Cert == nil {
		return nil, errors.New("签名材料无效")
	}
	sigAlgID, certFileName, err := resolveSigningAlgorithm(mat.Signer)
	if err != nil {
		return nil, err
	}

	extraKeys := make([]string, 0, len(extraEntries))
	for name := range extraEntries {
		if err := validateExtraAPKEntryName(name); err != nil {
			return nil, err
		}
		extraKeys = append(extraKeys, name)
	}
	sort.Strings(extraKeys)

	zr, err := zip.NewReader(bytes.NewReader(inputAPK), int64(len(inputAPK)))
	if err != nil {
		return nil, fmt.Errorf("无效的 APK ZIP 格式: %w", err)
	}

	// Step 1: Rewrite ZIP preserving raw deflate streams, stripping old v1 signatures,
	// skipping entries replaced by extraEntries, aligning stored entries (resources.arsc -> 4B, .so -> 4096B),
	// and computing v1 SHA-256 digests.
	zw := &alignedZipWriter{}
	manifestDigests := make([]manifestEntryDigest, 0, len(zr.File)+len(extraKeys))

	for _, f := range zr.File {
		if isV1SignatureEntry(f.Name) {
			continue
		}
		if _, replaced := extraEntries[f.Name]; replaced {
			continue
		}

		isDir := strings.HasSuffix(f.Name, "/")

		// Always compute decompressed bytes for non-directory entries so MANIFEST.MF digest and CRC32 are exact.
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("解压 APK 条目 %s 失败: %w", f.Name, err)
		}
		plainBytes, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("读取 APK 条目 %s 内容失败: %w", f.Name, err)
		}

		if !isDir {
			d := sha256.Sum256(plainBytes)
			manifestDigests = append(manifestDigests, manifestEntryDigest{
				name:      f.Name,
				sha256B64: base64.StdEncoding.EncodeToString(d[:]),
			})
		}

		crc := crc32.ChecksumIEEE(plainBytes)
		uncompSize := uint32(len(plainBytes))
		method := f.Method
		var payload []byte

		if method == zip.Store {
			payload = plainBytes
		} else if method == zip.Deflate {
			rawReader, rErr := f.OpenRaw()
			if rErr == nil {
				rawCompressed, readErr := io.ReadAll(rawReader)
				if readErr == nil {
					payload = rawCompressed
				}
			}
			if payload == nil {
				compressed, cErr := deflateBytes(plainBytes)
				if cErr != nil {
					return nil, fmt.Errorf("压缩条目 %s 失败: %w", f.Name, cErr)
				}
				payload = compressed
			}
		} else {
			// Re-encode any exotic method as standard Deflate for Android compatibility
			method = zip.Deflate
			compressed, cErr := deflateBytes(plainBytes)
			if cErr != nil {
				return nil, fmt.Errorf("重压缩条目 %s 失败: %w", f.Name, cErr)
			}
			payload = compressed
		}

		align := 1
		if method == zip.Store && !isDir {
			if strings.HasSuffix(strings.ToLower(f.Name), ".so") {
				align = 4096
			} else {
				align = 4
			}
		}

		modTime := f.Modified
		if modTime.IsZero() {
			modTime = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		if err := zw.addEntry(f.Name, method, crc, uncompSize, payload, modTime, align); err != nil {
			return nil, err
		}
	}

	// Step 1b: Write extra injected entries deterministically with zip.Store + 4-byte alignment
	// so Android AssetManager reads them cleanly and v1/v2/v3 signatures cover them completely.
	extraModTime := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range extraKeys {
		plainBytes := extraEntries[name]
		d := sha256.Sum256(plainBytes)
		manifestDigests = append(manifestDigests, manifestEntryDigest{
			name:      name,
			sha256B64: base64.StdEncoding.EncodeToString(d[:]),
		})

		crc := crc32.ChecksumIEEE(plainBytes)
		align := 4
		if strings.HasSuffix(strings.ToLower(name), ".so") {
			align = 4096
		}
		if err := zw.addEntry(name, zip.Store, crc, uint32(len(plainBytes)), plainBytes, extraModTime, align); err != nil {
			return nil, err
		}
	}

	// Step 2: Build APK Signature Scheme v1 (META-INF/MANIFEST.MF, CERT.SF, CERT.RSA/CERT.EC)
	manifestBytes, mainSectionBytes, entrySections := buildJarManifest(manifestDigests)
	certSFBytes := buildJarSignatureFile(manifestBytes, mainSectionBytes, entrySections)
	certBlockDER, err := buildPKCS7SignedData(certSFBytes, mat)
	if err != nil {
		return nil, fmt.Errorf("生成 PKCS#7 v1 签名块失败: %w", err)
	}

	sigModTime := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, item := range []struct {
		name string
		data []byte
	}{
		{name: "META-INF/MANIFEST.MF", data: manifestBytes},
		{name: "META-INF/CERT.SF", data: certSFBytes},
		{name: certFileName, data: certBlockDER},
	} {
		compressed, err := deflateBytes(item.data)
		if err != nil {
			return nil, fmt.Errorf("压缩签名文件 %s 失败: %w", item.name, err)
		}
		crc := crc32.ChecksumIEEE(item.data)
		if err := zw.addEntry(item.name, zip.Deflate, crc, uint32(len(item.data)), compressed, sigModTime, 1); err != nil {
			return nil, err
		}
	}

	v1ZipBytes, cdOffset, eocdOffset := zw.finalize()

	// Step 3: Build APK Signature Scheme v2 + v3 inside 4096-byte aligned APK Sig Block 42
	sec1 := v1ZipBytes[:cdOffset]
	sec3 := v1ZipBytes[cdOffset:eocdOffset]
	sec4 := v1ZipBytes[eocdOffset:]

	rootDigest := computeAPKChunkedSHA256(sec1, sec3, sec4)
	v2Val, err := buildV2SchemeBlock(rootDigest, sigAlgID, mat)
	if err != nil {
		return nil, fmt.Errorf("生成 APK v2 签名块失败: %w", err)
	}
	v3Val, err := buildV3SchemeBlock(rootDigest, sigAlgID, mat)
	if err != nil {
		return nil, fmt.Errorf("生成 APK v3 签名块失败: %w", err)
	}

	sigBlock := assembleAPKSigningBlock([]apkSigPair{
		{id: apkSigBlockV2ID, value: v2Val},
		{id: apkSigBlockV3ID, value: v3Val},
	})

	// Patch EOCD Central Directory offset by +len(sigBlock)
	patchedSec4 := make([]byte, len(sec4))
	copy(patchedSec4, sec4)
	newCDOffset := uint64(cdOffset) + uint64(len(sigBlock))
	if newCDOffset > math.MaxUint32 {
		return nil, errors.New("APK 文件超过 4GiB ZIP32 限制")
	}
	binary.LittleEndian.PutUint32(patchedSec4[16:20], uint32(newCDOffset))

	finalAPK := make([]byte, 0, len(v1ZipBytes)+len(sigBlock))
	finalAPK = append(finalAPK, sec1...)
	finalAPK = append(finalAPK, sigBlock...)
	finalAPK = append(finalAPK, sec3...)
	finalAPK = append(finalAPK, patchedSec4...)
	return finalAPK, nil
}

// ======================== Aligned ZIP Writer ========================

type zipCentralEntry struct {
	name            string
	flags           uint16
	method          uint16
	modTime         uint16
	modDate         uint16
	crc32           uint32
	compressedSize  uint32
	uncompressedSz  uint32
	localHeaderOff  uint32
}

type alignedZipWriter struct {
	buf     bytes.Buffer
	entries []zipCentralEntry
}

func (w *alignedZipWriter) addEntry(name string, method uint16, crc, uncompSize uint32, payload []byte, mod time.Time, align int) error {
	if uint64(w.buf.Len()) > math.MaxUint32 {
		return errors.New("APK ZIP 偏移超出 4GiB 限制")
	}
	localOff := uint32(w.buf.Len())
	nameBytes := []byte(name)

	var flags uint16
	if !isPureASCII(name) {
		flags |= 0x0800 // UTF-8 filename flag
	}

	padLen := 0
	if align > 1 {
		dataStart := w.buf.Len() + 30 + len(nameBytes)
		padLen = (align - (dataStart % align)) % align
	}
	if padLen > math.MaxUint16 {
		return errors.New("ZIP 对齐填充长度溢出")
	}

	dosTime, dosDate := timeToDOS(mod)

	// Local File Header (30 bytes)
	var lfh [30]byte
	binary.LittleEndian.PutUint32(lfh[0:4], zipLocalFileHeaderSig)
	binary.LittleEndian.PutUint16(lfh[4:6], 20) // version needed 2.0
	binary.LittleEndian.PutUint16(lfh[6:8], flags)
	binary.LittleEndian.PutUint16(lfh[8:10], method)
	binary.LittleEndian.PutUint16(lfh[10:12], dosTime)
	binary.LittleEndian.PutUint16(lfh[12:14], dosDate)
	binary.LittleEndian.PutUint32(lfh[14:18], crc)
	binary.LittleEndian.PutUint32(lfh[18:22], uint32(len(payload)))
	binary.LittleEndian.PutUint32(lfh[22:26], uncompSize)
	binary.LittleEndian.PutUint16(lfh[26:28], uint16(len(nameBytes)))
	binary.LittleEndian.PutUint16(lfh[28:30], uint16(padLen))

	w.buf.Write(lfh[:])
	w.buf.Write(nameBytes)
	if padLen > 0 {
		w.buf.Write(make([]byte, padLen))
	}
	w.buf.Write(payload)

	w.entries = append(w.entries, zipCentralEntry{
		name:           name,
		flags:          flags,
		method:         method,
		modTime:        dosTime,
		modDate:        dosDate,
		crc32:          crc,
		compressedSize: uint32(len(payload)),
		uncompressedSz: uncompSize,
		localHeaderOff: localOff,
	})
	return nil
}

func (w *alignedZipWriter) finalize() (data []byte, cdOffset int, eocdOffset int) {
	cdOffset = w.buf.Len()
	for _, e := range w.entries {
		nameBytes := []byte(e.name)
		var cdh [46]byte
		binary.LittleEndian.PutUint32(cdh[0:4], zipCentralDirSig)
		binary.LittleEndian.PutUint16(cdh[4:6], 20) // version made by
		binary.LittleEndian.PutUint16(cdh[6:8], 20) // version needed
		binary.LittleEndian.PutUint16(cdh[8:10], e.flags)
		binary.LittleEndian.PutUint16(cdh[10:12], e.method)
		binary.LittleEndian.PutUint16(cdh[12:14], e.modTime)
		binary.LittleEndian.PutUint16(cdh[14:16], e.modDate)
		binary.LittleEndian.PutUint32(cdh[16:20], e.crc32)
		binary.LittleEndian.PutUint32(cdh[20:24], e.compressedSize)
		binary.LittleEndian.PutUint32(cdh[24:28], e.uncompressedSz)
		binary.LittleEndian.PutUint16(cdh[28:30], uint16(len(nameBytes)))
		binary.LittleEndian.PutUint16(cdh[30:32], 0) // extra length
		binary.LittleEndian.PutUint16(cdh[32:34], 0) // comment length
		binary.LittleEndian.PutUint16(cdh[34:36], 0) // disk number start
		binary.LittleEndian.PutUint16(cdh[36:38], 0) // internal attrs
		binary.LittleEndian.PutUint32(cdh[38:42], 0) // external attrs
		binary.LittleEndian.PutUint32(cdh[42:46], e.localHeaderOff)
		w.buf.Write(cdh[:])
		w.buf.Write(nameBytes)
	}
	eocdOffset = w.buf.Len()
	cdSize := eocdOffset - cdOffset

	var eocd [22]byte
	binary.LittleEndian.PutUint32(eocd[0:4], zipEOCDSig)
	binary.LittleEndian.PutUint16(eocd[4:6], 0)
	binary.LittleEndian.PutUint16(eocd[6:8], 0)
	binary.LittleEndian.PutUint16(eocd[8:10], uint16(len(w.entries)))
	binary.LittleEndian.PutUint16(eocd[10:12], uint16(len(w.entries)))
	binary.LittleEndian.PutUint32(eocd[12:16], uint32(cdSize))
	binary.LittleEndian.PutUint32(eocd[16:20], uint32(cdOffset))
	binary.LittleEndian.PutUint16(eocd[20:22], 0)
	w.buf.Write(eocd[:])

	return w.buf.Bytes(), cdOffset, eocdOffset
}

func deflateBytes(plain []byte) ([]byte, error) {
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(plain); err != nil {
		_ = fw.Close()
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func timeToDOS(t time.Time) (dosTime, dosDate uint16) {
	t = t.UTC()
	year := t.Year()
	if year < 1980 {
		year = 1980
	}
	dosTime = uint16((t.Hour() << 11) | (t.Minute() << 5) | (t.Second() / 2))
	dosDate = uint16(((year - 1980) << 9) | (int(t.Month()) << 5) | t.Day())
	return dosTime, dosDate
}

func isV1SignatureEntry(name string) bool {
	upper := strings.ToUpper(name)
	if !strings.HasPrefix(upper, "META-INF/") {
		return false
	}
	rest := upper[len("META-INF/"):]
	if strings.Contains(rest, "/") {
		return false
	}
	return rest == "MANIFEST.MF" ||
		strings.HasSuffix(rest, ".SF") ||
		strings.HasSuffix(rest, ".RSA") ||
		strings.HasSuffix(rest, ".DSA") ||
		strings.HasSuffix(rest, ".EC") ||
		strings.HasPrefix(rest, "SIG-")
}

// ======================== APK Signature Scheme v1 (JAR + PKCS#7) ========================

type manifestEntryDigest struct {
	name      string
	sha256B64 string
}

type manifestEntrySection struct {
	name    string
	section []byte
}

func buildJarManifest(entries []manifestEntryDigest) (full []byte, mainSection []byte, sections []manifestEntrySection) {
	sorted := make([]manifestEntryDigest, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].name < sorted[j].name })

	var mainBuf bytes.Buffer
	writeJarHeaderLine(&mainBuf, "Manifest-Version", "1.0")
	writeJarHeaderLine(&mainBuf, "Created-By", "PhoneManager APK Signer")
	mainBuf.WriteString("\r\n")
	mainSection = append([]byte(nil), mainBuf.Bytes()...)

	var fullBuf bytes.Buffer
	fullBuf.Write(mainSection)

	sections = make([]manifestEntrySection, 0, len(sorted))
	for _, e := range sorted {
		var secBuf bytes.Buffer
		writeJarHeaderLine(&secBuf, "Name", e.name)
		writeJarHeaderLine(&secBuf, "SHA-256-Digest", e.sha256B64)
		secBuf.WriteString("\r\n")
		secBytes := append([]byte(nil), secBuf.Bytes()...)
		sections = append(sections, manifestEntrySection{
			name:    e.name,
			section: secBytes,
		})
		fullBuf.Write(secBytes)
	}
	return fullBuf.Bytes(), mainSection, sections
}

func buildJarSignatureFile(manifestBytes, mainSection []byte, sections []manifestEntrySection) []byte {
	manDigest := sha256.Sum256(manifestBytes)
	mainDigest := sha256.Sum256(mainSection)

	var buf bytes.Buffer
	writeJarHeaderLine(&buf, "Signature-Version", "1.0")
	writeJarHeaderLine(&buf, "Created-By", "PhoneManager APK Signer")
	writeJarHeaderLine(&buf, "SHA-256-Digest-Manifest", base64.StdEncoding.EncodeToString(manDigest[:]))
	writeJarHeaderLine(&buf, "SHA-256-Digest-Manifest-Main-Attributes", base64.StdEncoding.EncodeToString(mainDigest[:]))
	writeJarHeaderLine(&buf, "X-Android-APK-Signed", "2, 3")
	buf.WriteString("\r\n")

	for _, sec := range sections {
		d := sha256.Sum256(sec.section)
		writeJarHeaderLine(&buf, "Name", sec.name)
		writeJarHeaderLine(&buf, "SHA-256-Digest", base64.StdEncoding.EncodeToString(d[:]))
		buf.WriteString("\r\n")
	}
	return buf.Bytes()
}

// writeJarHeaderLine writes a JAR manifest attribute wrapped at <= 72 UTF-8 bytes per line.
func writeJarHeaderLine(buf *bytes.Buffer, key, value string) {
	line := key + ": " + value
	const maxLineBytes = 70 // safe margin <= 72 excluding CRLF
	if len(line) <= maxLineBytes {
		buf.WriteString(line)
		buf.WriteString("\r\n")
		return
	}
	first := true
	rem := line
	for len(rem) > 0 {
		limit := maxLineBytes
		if !first {
			buf.WriteByte(' ')
			limit = maxLineBytes - 1
		}
		if len(rem) <= limit {
			buf.WriteString(rem)
			buf.WriteString("\r\n")
			break
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(rem[cut]) {
			cut--
		}
		if cut == 0 {
			_, size := utf8.DecodeRuneInString(rem)
			cut = size
		}
		buf.WriteString(rem[:cut])
		buf.WriteString("\r\n")
		rem = rem[cut:]
		first = false
	}
}

type pkcs7ContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"explicit,tag:0"`
}

type pkcs7SignedData struct {
	Version          int
	DigestAlgorithms []pkix.AlgorithmIdentifier `asn1:"set"`
	ContentInfo      pkcs7EncapContentInfo
	Certificates     asn1.RawValue     `asn1:"implicit,optional,tag:0"`
	SignerInfos      []pkcs7SignerInfo `asn1:"set"`
}

type pkcs7EncapContentInfo struct {
	ContentType asn1.ObjectIdentifier
}

type pkcs7IssuerAndSerial struct {
	Issuer       asn1.RawValue
	SerialNumber *big.Int
}

type pkcs7SignerInfo struct {
	Version                   int
	IssuerAndSerialNumber     pkcs7IssuerAndSerial
	DigestAlgorithm           pkix.AlgorithmIdentifier
	DigestEncryptionAlgorithm pkix.AlgorithmIdentifier
	EncryptedDigest           []byte
}

func buildPKCS7SignedData(certSFBytes []byte, mat *SigningMaterial) ([]byte, error) {
	sfHash := sha256.Sum256(certSFBytes)

	var sigBytes []byte
	var sigAlg pkix.AlgorithmIdentifier
	var err error

	switch key := mat.Signer.(type) {
	case *rsa.PrivateKey:
		sigBytes, err = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sfHash[:])
		if err != nil {
			return nil, err
		}
		sigAlg = pkix.AlgorithmIdentifier{
			Algorithm:  oidRSAEncryption,
			Parameters: asn1.NullRawValue,
		}
	case *ecdsa.PrivateKey:
		sigBytes, err = ecdsa.SignASN1(rand.Reader, key, sfHash[:])
		if err != nil {
			return nil, err
		}
		sigAlg = pkix.AlgorithmIdentifier{
			Algorithm: oidECPublicKey,
		}
	default:
		return nil, fmt.Errorf("不支持的签名私钥类型: %T", mat.Signer)
	}

	var certConcat bytes.Buffer
	certConcat.Write(mat.Cert.Raw)
	for _, c := range mat.Chain {
		if c != nil {
			certConcat.Write(c.Raw)
		}
	}

	digestAlg := pkix.AlgorithmIdentifier{
		Algorithm:  oidDigestSHA256,
		Parameters: asn1.NullRawValue,
	}

	sd := pkcs7SignedData{
		Version:          1,
		DigestAlgorithms: []pkix.AlgorithmIdentifier{digestAlg},
		ContentInfo:      pkcs7EncapContentInfo{ContentType: oidData},
		Certificates: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      certConcat.Bytes(),
		},
		SignerInfos: []pkcs7SignerInfo{
			{
				Version: 1,
				IssuerAndSerialNumber: pkcs7IssuerAndSerial{
					Issuer:       asn1.RawValue{FullBytes: mat.Cert.RawIssuer},
					SerialNumber: mat.Cert.SerialNumber,
				},
				DigestAlgorithm:           digestAlg,
				DigestEncryptionAlgorithm: sigAlg,
				EncryptedDigest:           sigBytes,
			},
		},
	}

	sdDER, err := asn1.Marshal(sd)
	if err != nil {
		return nil, err
	}
	ci := pkcs7ContentInfo{
		ContentType: oidSignedData,
		Content: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      sdDER,
		},
	}
	return asn1.Marshal(ci)
}

// ======================== APK Signature Scheme v2 & v3 ========================

func resolveSigningAlgorithm(signer crypto.Signer) (sigAlgID uint32, certFileName string, err error) {
	switch signer.(type) {
	case *rsa.PrivateKey:
		return apkSigAlgRSAPKCS1V15SHA256, "META-INF/CERT.RSA", nil
	case *ecdsa.PrivateKey:
		return apkSigAlgECDSASHA256, "META-INF/CERT.EC", nil
	default:
		return 0, "", fmt.Errorf("不支持的 APK 签名算法类型: %T（仅支持 RSA 与 ECDSA）", signer)
	}
}

func computeAPKChunkedSHA256(sections ...[]byte) []byte {
	var chunkDigests [][]byte
	var hdr [5]byte
	hdr[0] = 0xa5

	for _, sec := range sections {
		for off := 0; off < len(sec); off += apkSigChunkSize {
			end := off + apkSigChunkSize
			if end > len(sec) {
				end = len(sec)
			}
			chunk := sec[off:end]
			binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(chunk)))
			h := sha256.New()
			h.Write(hdr[:])
			h.Write(chunk)
			chunkDigests = append(chunkDigests, h.Sum(nil))
		}
	}

	var topHdr [5]byte
	topHdr[0] = 0x5a
	binary.LittleEndian.PutUint32(topHdr[1:5], uint32(len(chunkDigests)))
	top := sha256.New()
	top.Write(topHdr[:])
	for _, d := range chunkDigests {
		top.Write(d)
	}
	return top.Sum(nil)
}

func signSchemeData(signer crypto.Signer, data []byte) ([]byte, error) {
	digest := sha256.Sum256(data)
	switch key := signer.(type) {
	case *rsa.PrivateKey:
		return rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	case *ecdsa.PrivateKey:
		return ecdsa.SignASN1(rand.Reader, key, digest[:])
	default:
		return nil, fmt.Errorf("不支持的签名私钥类型: %T", signer)
	}
}

func buildV2SchemeBlock(rootDigest []byte, sigAlgID uint32, mat *SigningMaterial) ([]byte, error) {
	// digests: lp( lp( algID || lp(rootDigest) ) )
	var oneDigest bytes.Buffer
	_ = binary.Write(&oneDigest, binary.LittleEndian, sigAlgID)
	writeLP(&oneDigest, rootDigest)
	digestsSeq := wrapLP(wrapLP(oneDigest.Bytes()))

	// certificates: lp( lp(cert.Raw) || ... )
	certsSeq := encodeCertificatesLP(mat)

	// additional attributes: v3 stripping protection (0x3ba06f8c -> uint32(3))
	var stripAttr bytes.Buffer
	_ = binary.Write(&stripAttr, binary.LittleEndian, v2StrippingProtectionAttrID)
	_ = binary.Write(&stripAttr, binary.LittleEndian, uint32(3))
	attrsSeq := wrapLP(wrapLP(stripAttr.Bytes()))

	var signedData bytes.Buffer
	signedData.Write(digestsSeq)
	signedData.Write(certsSeq)
	signedData.Write(attrsSeq)
	signedDataBytes := signedData.Bytes()

	sigBytes, err := signSchemeData(mat.Signer, signedDataBytes)
	if err != nil {
		return nil, err
	}

	var oneSig bytes.Buffer
	_ = binary.Write(&oneSig, binary.LittleEndian, sigAlgID)
	writeLP(&oneSig, sigBytes)
	sigsSeq := wrapLP(wrapLP(oneSig.Bytes()))

	pubKeyDER, err := x509.MarshalPKIXPublicKey(mat.Signer.Public())
	if err != nil {
		return nil, fmt.Errorf("编码公钥 SPKI 失败: %w", err)
	}

	var signerBuf bytes.Buffer
	writeLP(&signerBuf, signedDataBytes)
	signerBuf.Write(sigsSeq)
	writeLP(&signerBuf, pubKeyDER)

	// v2 block value: lp( lp(signer) )
	return wrapLP(wrapLP(signerBuf.Bytes())), nil
}

func buildV3SchemeBlock(rootDigest []byte, sigAlgID uint32, mat *SigningMaterial) ([]byte, error) {
	const (
		minSDK uint32 = 28 // Android 9 Pie introduced APK Signature Scheme v3
		maxSDK uint32 = math.MaxInt32
	)

	var oneDigest bytes.Buffer
	_ = binary.Write(&oneDigest, binary.LittleEndian, sigAlgID)
	writeLP(&oneDigest, rootDigest)
	digestsSeq := wrapLP(wrapLP(oneDigest.Bytes()))

	certsSeq := encodeCertificatesLP(mat)
	attrsSeq := wrapLP(nil)

	var signedData bytes.Buffer
	signedData.Write(digestsSeq)
	signedData.Write(certsSeq)
	_ = binary.Write(&signedData, binary.LittleEndian, minSDK)
	_ = binary.Write(&signedData, binary.LittleEndian, maxSDK)
	signedData.Write(attrsSeq)
	signedDataBytes := signedData.Bytes()

	sigBytes, err := signSchemeData(mat.Signer, signedDataBytes)
	if err != nil {
		return nil, err
	}

	var oneSig bytes.Buffer
	_ = binary.Write(&oneSig, binary.LittleEndian, sigAlgID)
	writeLP(&oneSig, sigBytes)
	sigsSeq := wrapLP(wrapLP(oneSig.Bytes()))

	pubKeyDER, err := x509.MarshalPKIXPublicKey(mat.Signer.Public())
	if err != nil {
		return nil, fmt.Errorf("编码公钥 SPKI 失败: %w", err)
	}

	var signerBuf bytes.Buffer
	writeLP(&signerBuf, signedDataBytes)
	_ = binary.Write(&signerBuf, binary.LittleEndian, minSDK)
	_ = binary.Write(&signerBuf, binary.LittleEndian, maxSDK)
	signerBuf.Write(sigsSeq)
	writeLP(&signerBuf, pubKeyDER)

	return wrapLP(wrapLP(signerBuf.Bytes())), nil
}

func encodeCertificatesLP(mat *SigningMaterial) []byte {
	var certsBuf bytes.Buffer
	writeLP(&certsBuf, mat.Cert.Raw)
	for _, c := range mat.Chain {
		if c != nil {
			writeLP(&certsBuf, c.Raw)
		}
	}
	return wrapLP(certsBuf.Bytes())
}

type apkSigPair struct {
	id    uint32
	value []byte
}

func assembleAPKSigningBlock(pairs []apkSigPair) []byte {
	var pairsBuf bytes.Buffer
	for _, p := range pairs {
		pairLen := uint64(4 + len(p.value))
		_ = binary.Write(&pairsBuf, binary.LittleEndian, pairLen)
		_ = binary.Write(&pairsBuf, binary.LittleEndian, p.id)
		pairsBuf.Write(p.value)
	}

	// Pad total block size (8 + pairs + 8 + 16) to a multiple of 4096 bytes using Verity Padding Block (0x42726577)
	rawTotal := 8 + pairsBuf.Len() + 8 + 16
	if rem := rawTotal % apkSigBlockAlignment; rem != 0 {
		padTotal := apkSigBlockAlignment - rem
		if padTotal < 12 {
			padTotal += apkSigBlockAlignment
		}
		padValLen := padTotal - 12
		_ = binary.Write(&pairsBuf, binary.LittleEndian, uint64(4+padValLen))
		_ = binary.Write(&pairsBuf, binary.LittleEndian, apkSigBlockPaddingID)
		if padValLen > 0 {
			pairsBuf.Write(make([]byte, padValLen))
		}
	}

	sizeField := uint64(pairsBuf.Len() + 8 + 16)
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, sizeField)
	out.Write(pairsBuf.Bytes())
	_ = binary.Write(&out, binary.LittleEndian, sizeField)
	out.WriteString(apkSigBlockMagic)
	return out.Bytes()
}

func writeLP(buf *bytes.Buffer, b []byte) {
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(b)))
	buf.Write(b)
}

func wrapLP(b []byte) []byte {
	var buf bytes.Buffer
	writeLP(&buf, b)
	return buf.Bytes()
}

// ======================== Pure-Go APK Signature Certificate Extractor ========================

// ExtractAPKSigningCertChecksum extracts the real Android Enterprise SIGNATURE_CHECKSUM
// (URL-safe Base64 without padding of SHA-256 over leaf signing cert DER) from any APK
// signed with APK Signature Scheme v3, v2, or v1.
func ExtractAPKSigningCertChecksum(apkPath string) (string, error) {
	info, err := ExtractAPKSigningInfo(apkPath)
	if err != nil {
		return "", err
	}
	return info.SignatureChecksum, nil
}

// ExtractAPKSigningInfo inspects an APK file on disk and returns its signing certificate,
// SHA-256 fingerprint, Enterprise QR SIGNATURE_CHECKSUM, and detected signature scheme versions.
func ExtractAPKSigningInfo(apkPath string) (*APKSigningInfo, error) {
	raw, err := os.ReadFile(apkPath)
	if err != nil {
		return nil, err
	}
	return ExtractAPKSigningInfoBytes(raw)
}

// ExtractAPKSigningInfoBytes inspects APK bytes in memory and extracts signing certificate & schemes.
func ExtractAPKSigningInfoBytes(raw []byte) (*APKSigningInfo, error) {
	var leafCert *x509.Certificate
	schemeSet := make(map[int]bool)

	// 1. Inspect APK Signing Block (v2 / v3)
	if cdOff, err := findZipCDOffset(raw); err == nil && cdOff >= 32 {
		if pairs, ok := parseAPKSigningBlockPairs(raw, cdOff); ok {
			if v3Data, hasV3 := pairs[apkSigBlockV3ID]; hasV3 {
				if c, cErr := extractCertFromV2OrV3Block(v3Data, true); cErr == nil && c != nil {
					schemeSet[3] = true
					if leafCert == nil {
						leafCert = c
					}
				}
			}
			if v2Data, hasV2 := pairs[apkSigBlockV2ID]; hasV2 {
				if c, cErr := extractCertFromV2OrV3Block(v2Data, false); cErr == nil && c != nil {
					schemeSet[2] = true
					if leafCert == nil {
						leafCert = c
					}
				}
			}
		}
	}

	// 2. Inspect v1 JAR signature (META-INF/*.RSA | *.DSA | *.EC)
	if zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err == nil {
		for _, f := range zr.File {
			upper := strings.ToUpper(f.Name)
			if !strings.HasPrefix(upper, "META-INF/") {
				continue
			}
			rest := upper[len("META-INF/"):]
			if strings.Contains(rest, "/") {
				continue
			}
			if strings.HasSuffix(rest, ".RSA") || strings.HasSuffix(rest, ".DSA") || strings.HasSuffix(rest, ".EC") {
				rc, oErr := f.Open()
				if oErr != nil {
					continue
				}
				p7Bytes, rErr := io.ReadAll(io.LimitReader(rc, 4<<20))
				_ = rc.Close()
				if rErr != nil {
					continue
				}
				if c, cErr := extractCertFromPKCS7(p7Bytes); cErr == nil && c != nil {
					schemeSet[1] = true
					if leafCert == nil {
						leafCert = c
					}
				}
			}
		}
	}

	if leafCert == nil {
		return nil, errors.New("APK 中未检测到有效的 v1/v2/v3 签名证书")
	}
	schemes := make([]int, 0, len(schemeSet))
	for k := range schemeSet {
		schemes = append(schemes, k)
	}
	sort.Ints(schemes)

	subject, shaHex, sigChk := certFingerprintInfo(leafCert)
	return &APKSigningInfo{
		Cert:              leafCert,
		Subject:           subject,
		CertSha256Hex:     shaHex,
		SignatureChecksum: sigChk,
		Schemes:           schemes,
	}, nil
}

func findZipCDOffset(raw []byte) (int, error) {
	if len(raw) < 22 {
		return 0, errors.New("zip too small")
	}
	minStart := len(raw) - 22 - 65535
	if minStart < 0 {
		minStart = 0
	}
	for i := len(raw) - 22; i >= minStart; i-- {
		if binary.LittleEndian.Uint32(raw[i:i+4]) == zipEOCDSig {
			commentLen := int(binary.LittleEndian.Uint16(raw[i+20 : i+22]))
			if i+22+commentLen == len(raw) {
				cdOff := int(binary.LittleEndian.Uint32(raw[i+16 : i+20]))
				if cdOff >= 0 && cdOff <= i {
					return cdOff, nil
				}
			}
		}
	}
	return 0, errors.New("EOCD not found")
}

func parseAPKSigningBlockPairs(raw []byte, cdOff int) (map[uint32][]byte, bool) {
	if cdOff < 32 || cdOff > len(raw) {
		return nil, false
	}
	if string(raw[cdOff-16:cdOff]) != apkSigBlockMagic {
		return nil, false
	}
	sizeInFooter := binary.LittleEndian.Uint64(raw[cdOff-24 : cdOff-16])
	if sizeInFooter < 24 || sizeInFooter > uint64(cdOff-8) {
		return nil, false
	}
	totalBlockSize := int(sizeInFooter) + 8
	blockStart := cdOff - totalBlockSize
	if blockStart < 0 {
		return nil, false
	}
	sizeInHeader := binary.LittleEndian.Uint64(raw[blockStart : blockStart+8])
	if sizeInHeader != sizeInFooter {
		return nil, false
	}

	pairs := make(map[uint32][]byte)
	pos := blockStart + 8
	limit := cdOff - 24
	for pos+12 <= limit {
		pairLen := binary.LittleEndian.Uint64(raw[pos : pos+8])
		pos += 8
		if pairLen < 4 || pairLen > uint64(limit-pos) {
			break
		}
		id := binary.LittleEndian.Uint32(raw[pos : pos+4])
		valLen := int(pairLen - 4)
		val := raw[pos+4 : pos+4+valLen]
		pairs[id] = val
		pos += int(pairLen)
	}
	return pairs, len(pairs) > 0
}

func extractCertFromV2OrV3Block(blockVal []byte, isV3 bool) (*x509.Certificate, error) {
	_ = isV3
	// blockVal = lp( lp(signer) ... )
	signersBytes, err := readLP(blockVal)
	if err != nil {
		return nil, err
	}
	firstSigner, err := readLP(signersBytes)
	if err != nil {
		return nil, err
	}
	// firstSigner starts with lp(signedData)
	signedData, err := readLP(firstSigner)
	if err != nil {
		return nil, err
	}
	// signedData starts with lp(digests) then lp(certificates)
	digestsLen, restAfterDigests, err := consumeLP(signedData)
	if err != nil || digestsLen < 0 {
		return nil, err
	}
	certsSeq, err := readLP(restAfterDigests)
	if err != nil {
		return nil, err
	}
	firstCertDER, err := readLP(certsSeq)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(firstCertDER)
}

func readLP(b []byte) ([]byte, error) {
	if len(b) < 4 {
		return nil, errors.New("truncated length-prefixed field")
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	if n < 0 || 4+n > len(b) {
		return nil, errors.New("length-prefixed field out of bounds")
	}
	return b[4 : 4+n], nil
}

func consumeLP(b []byte) (int, []byte, error) {
	if len(b) < 4 {
		return 0, nil, errors.New("truncated length-prefixed field")
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	if n < 0 || 4+n > len(b) {
		return 0, nil, errors.New("length-prefixed field out of bounds")
	}
	return n, b[4+n:], nil
}

func extractCertFromPKCS7(p7DER []byte) (*x509.Certificate, error) {
	var ci pkcs7ContentInfo
	if _, err := asn1.Unmarshal(p7DER, &ci); err != nil {
		return nil, err
	}
	if !ci.ContentType.Equal(oidSignedData) {
		return nil, errors.New("not PKCS#7 SignedData")
	}
	// Parse SignedData generically to tolerate BER optional fields
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &seq); err != nil {
		return nil, err
	}
	rest := seq.Bytes
	var certs []*x509.Certificate
	var signerSerial *big.Int

	for len(rest) > 0 {
		var elem asn1.RawValue
		var err error
		rest, err = asn1.Unmarshal(rest, &elem)
		if err != nil {
			break
		}
		if elem.Class == asn1.ClassContextSpecific && elem.Tag == 0 {
			// certificates [0] IMPLICIT
			cRest := elem.Bytes
			for len(cRest) > 0 {
				var cRaw asn1.RawValue
				cRest, err = asn1.Unmarshal(cRest, &cRaw)
				if err != nil {
					break
				}
				if cert, pErr := x509.ParseCertificate(cRaw.FullBytes); pErr == nil {
					certs = append(certs, cert)
				}
			}
		} else if elem.Class == asn1.ClassUniversal && elem.Tag == asn1.TagSet && len(certs) > 0 {
			// signerInfos SET OF SignerInfo (appears after certificates)
			var si pkcs7SignerInfo
			if _, sErr := asn1.Unmarshal(elem.Bytes, &si); sErr == nil && si.IssuerAndSerialNumber.SerialNumber != nil {
				signerSerial = si.IssuerAndSerialNumber.SerialNumber
			}
		}
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificates in PKCS#7 SignedData")
	}
	if signerSerial != nil {
		for _, c := range certs {
			if c.SerialNumber != nil && c.SerialNumber.Cmp(signerSerial) == 0 {
				return c, nil
			}
		}
	}
	return certs[0], nil
}

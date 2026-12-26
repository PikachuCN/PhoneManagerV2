package ota_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

// buildSyntheticAXML builds a real binary AndroidManifest.xml (AXML) with UTF-8 or UTF-16 string pool.
func buildSyntheticAXML(pkg, verName string, verCode, minSdk int, useUTF8 bool) []byte {
	stringsPool := []string{
		"manifest",
		"package",
		pkg,
		"versionCode",
		"versionName",
		verName,
		"uses-sdk",
		"minSdkVersion",
	}

	var strData bytes.Buffer
	offsets := make([]uint32, len(stringsPool))
	for i, s := range stringsPool {
		offsets[i] = uint32(strData.Len())
		if useUTF8 {
			strData.WriteByte(byte(len(s)))
			strData.WriteByte(byte(len(s)))
			strData.WriteString(s)
			strData.WriteByte(0)
		} else {
			u16 := utf16.Encode([]rune(s))
			_ = binary.Write(&strData, binary.LittleEndian, uint16(len(u16)))
			for _, ch := range u16 {
				_ = binary.Write(&strData, binary.LittleEndian, ch)
			}
			_ = binary.Write(&strData, binary.LittleEndian, uint16(0))
		}
	}
	// 4-byte align string data
	for strData.Len()%4 != 0 {
		strData.WriteByte(0)
	}

	// String pool chunk: header=28B + offsets(4*N) + strData
	spHeaderSize := uint16(28)
	stringsStart := uint32(int(spHeaderSize) + len(offsets)*4)
	spChunkSize := stringsStart + uint32(strData.Len())
	var spBuf bytes.Buffer
	_ = binary.Write(&spBuf, binary.LittleEndian, uint16(0x0001)) // RES_STRING_POOL_TYPE
	_ = binary.Write(&spBuf, binary.LittleEndian, spHeaderSize)
	_ = binary.Write(&spBuf, binary.LittleEndian, spChunkSize)
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(len(stringsPool)))
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(0)) // styleCount
	var flags uint32
	if useUTF8 {
		flags = 1 << 8
	}
	_ = binary.Write(&spBuf, binary.LittleEndian, flags)
	_ = binary.Write(&spBuf, binary.LittleEndian, stringsStart)
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(0)) // stylesStart
	for _, off := range offsets {
		_ = binary.Write(&spBuf, binary.LittleEndian, off)
	}
	spBuf.Write(strData.Bytes())

	writeAttr := func(b *bytes.Buffer, nameIdx, rawValIdx int32, dataType byte, data int32) {
		_ = binary.Write(b, binary.LittleEndian, int32(-1)) // ns
		_ = binary.Write(b, binary.LittleEndian, nameIdx)
		_ = binary.Write(b, binary.LittleEndian, rawValIdx)
		_ = binary.Write(b, binary.LittleEndian, uint16(8)) // Res_value.size
		b.WriteByte(0)                                       // res0
		b.WriteByte(dataType)
		_ = binary.Write(b, binary.LittleEndian, data)
	}

	// <manifest> START_ELEMENT chunk: header(16B) + attrExt(20B) + 3 attrs(60B) = 96B
	var manChunk bytes.Buffer
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(0x0102)) // RES_XML_START_ELEMENT_TYPE
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(16))     // headerSize
	_ = binary.Write(&manChunk, binary.LittleEndian, uint32(16+20+3*20))
	_ = binary.Write(&manChunk, binary.LittleEndian, uint32(1))      // lineNumber
	_ = binary.Write(&manChunk, binary.LittleEndian, int32(-1))      // comment
	_ = binary.Write(&manChunk, binary.LittleEndian, int32(-1))      // ns
	_ = binary.Write(&manChunk, binary.LittleEndian, int32(0))       // name = "manifest"
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(20))     // attributeStart
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(20))     // attributeSize
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(3))      // attributeCount
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(0))      // idIndex
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(0))      // classIndex
	_ = binary.Write(&manChunk, binary.LittleEndian, uint16(0))      // styleIndex
	writeAttr(&manChunk, 1, 2, 0x03, 2)                              // package
	writeAttr(&manChunk, 3, -1, 0x10, int32(verCode))                // versionCode
	writeAttr(&manChunk, 4, 5, 0x03, 5)                              // versionName

	// <uses-sdk> START_ELEMENT chunk: 16 + 20 + 20 = 56B
	var sdkChunk bytes.Buffer
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(0x0102))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(16))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint32(16+20+20))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint32(2))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, int32(-1))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, int32(-1))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, int32(6)) // "uses-sdk"
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(20))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(20))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(1))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(0))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(0))
	_ = binary.Write(&sdkChunk, binary.LittleEndian, uint16(0))
	writeAttr(&sdkChunk, 7, -1, 0x10, int32(minSdk)) // minSdkVersion

	// Wrap in RES_XML_TYPE header (8B)
	totalLen := uint32(8 + spBuf.Len() + manChunk.Len() + sdkChunk.Len())
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x0003))
	_ = binary.Write(&out, binary.LittleEndian, uint16(8))
	_ = binary.Write(&out, binary.LittleEndian, totalLen)
	out.Write(spBuf.Bytes())
	out.Write(manChunk.Bytes())
	out.Write(sdkChunk.Bytes())
	return out.Bytes()
}

func buildSyntheticAPK(t *testing.T, pkg, verName string, verCode, minSdk int, useUTF8 bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatalf("create manifest entry: %v", err)
	}
	_, _ = w.Write(buildSyntheticAXML(pkg, verName, verCode, minSdk, useUTF8))
	_ = zw.Close()
	return buf.Bytes()
}

func TestApkManifestParserUTF8AndUTF16(t *testing.T) {
	for _, utf8Mode := range []bool{true, false} {
		rawAPK := buildSyntheticAPK(t, "com.mcms.phonemanager.agent", "2.0.5", 20005, 26, utf8Mode)
		info, err := ota.ParseAPKBytes(rawAPK)
		if err != nil {
			t.Fatalf("ParseAPKBytes (utf8=%v) failed: %v", utf8Mode, err)
		}
		if info.PackageName != "com.mcms.phonemanager.agent" || info.VersionCode != 20005 || info.VersionName != "2.0.5" || info.MinSdk != 26 || info.Abi != "universal" {
			t.Fatalf("unexpected parsed manifest (utf8=%v): %+v", utf8Mode, info)
		}
		if len(info.Sha256) != 64 {
			t.Fatalf("expected 64-char sha256, got %q", info.Sha256)
		}
	}
}

func TestSyncFromGitHubMock(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "ota.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	apkBytes := buildSyntheticAPK(t, "com.mcms.phonemanager.agent", "2.1.0", 20100, 26, true)

	var srvURL string
	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/PhoneManager/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":   "v2.1.0",
				"body":       "Release 2.1.0",
				"prerelease": false,
				"html_url":   "https://github.com/org/PhoneManager/releases/tag/v2.1.0",
				"assets": []map[string]any{
					{
						"name":                 "PhoneManager-Agent-v2.1.0-release.apk",
						"browser_download_url": srvURL + "/download/agent.apk",
						"size":                 len(apkBytes),
					},
				},
			})
		case "/download/agent.apk":
			_, _ = w.Write(apkBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghMock.Close()
	srvURL = ghMock.URL

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	res, err := svc.SyncFromGitHub(context.Background(), "org/PhoneManager", "", ghMock.URL, "stable", "admin")
	if err != nil {
		t.Fatalf("SyncFromGitHub failed: %v", err)
	}
	if len(res.Imported) != 1 || res.Imported[0].VersionCode != 20100 || !res.Imported[0].IsAgentPackage {
		t.Fatalf("unexpected github sync result: %+v", res)
	}

	// Second sync should be idempotent (skipped by SHA256)
	res2, err := svc.SyncFromGitHub(context.Background(), "org/PhoneManager", "", ghMock.URL, "stable", "admin")
	if err != nil || len(res2.Imported) != 0 || len(res2.Skipped) != 1 {
		t.Fatalf("expected idempotent skip on second sync, got %+v err=%v", res2, err)
	}
}

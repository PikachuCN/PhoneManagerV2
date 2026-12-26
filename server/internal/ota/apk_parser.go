package ota

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf16"
)

// ApkManifestInfo holds authoritative metadata extracted from binary AndroidManifest.xml inside an APK.
type ApkManifestInfo struct {
	PackageName string `json:"packageName"`
	VersionCode int    `json:"versionCode"`
	VersionName string `json:"versionName"`
	MinSdk      int    `json:"minSdk"`
	Abi         string `json:"abi"`
	Sha256      string `json:"sha256"`
	FileSize    int64  `json:"fileSize"`
}

const (
	resStringPoolType      uint16 = 0x0001
	resXMLType             uint16 = 0x0003
	resXMLResourceMapType  uint16 = 0x0180
	resXMLStartElementType uint16 = 0x0102

	utf8Flag   uint32 = 1 << 8
	typeString byte   = 0x03
	typeIntDec byte   = 0x10
	typeIntHex byte   = 0x11
)

// ParseAPKFile inspects an APK file on disk, computing SHA-256, ABI, and binary AndroidManifest.xml metadata.
func ParseAPKFile(path string) (*ApkManifestInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		return nil, fmt.Errorf("invalid apk zip: %w", err)
	}

	info, err := parseZipReader(zr)
	if err != nil {
		return nil, err
	}
	info.Sha256 = sum
	info.FileSize = fi.Size()
	return info, nil
}

// ParseAPKBytes parses an APK directly from an in-memory byte slice.
func ParseAPKBytes(raw []byte) (*ApkManifestInfo, error) {
	sumArr := sha256.Sum256(raw)
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("invalid apk zip: %w", err)
	}
	info, err := parseZipReader(zr)
	if err != nil {
		return nil, err
	}
	info.Sha256 = hex.EncodeToString(sumArr[:])
	info.FileSize = int64(len(raw))
	return info, nil
}

func parseZipReader(zr *zip.Reader) (*ApkManifestInfo, error) {
	var manifestBytes []byte
	abiSet := make(map[string]struct{})

	for _, f := range zr.File {
		if f.Name == "AndroidManifest.xml" {
			rc, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("open AndroidManifest.xml: %w", err)
			}
			manifestBytes, err = io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				return nil, fmt.Errorf("read AndroidManifest.xml: %w", err)
			}
		} else if strings.HasPrefix(f.Name, "lib/") {
			parts := strings.Split(f.Name, "/")
			if len(parts) >= 3 && parts[1] != "" && strings.HasSuffix(f.Name, ".so") {
				abiSet[parts[1]] = struct{}{}
			}
		}
	}

	if len(manifestBytes) == 0 {
		return nil, errors.New("AndroidManifest.xml not found in apk")
	}

	info, err := ParseAXML(manifestBytes)
	if err != nil {
		return nil, err
	}

	if len(abiSet) == 1 {
		for k := range abiSet {
			info.Abi = k
		}
	} else {
		info.Abi = "universal"
	}
	return info, nil
}

// ParseAXML decodes Android Binary XML (AXML) to extract manifest package, versionCode, versionName, and minSdkVersion.
func ParseAXML(data []byte) (*ApkManifestInfo, error) {
	if len(data) < 8 {
		return nil, errors.New("axml too short")
	}
	if binary.LittleEndian.Uint16(data[0:2]) != resXMLType {
		return nil, errors.New("not a valid binary AndroidManifest.xml")
	}
	pos := int(binary.LittleEndian.Uint16(data[2:4]))

	// String pool chunk must follow XML header
	if pos+28 > len(data) {
		return nil, errors.New("axml missing string pool")
	}
	if binary.LittleEndian.Uint16(data[pos:pos+2]) != resStringPoolType {
		return nil, errors.New("axml first chunk is not string pool")
	}
	spHeaderSize := int(binary.LittleEndian.Uint16(data[pos+2 : pos+4]))
	spChunkSize := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
	stringCount := int(binary.LittleEndian.Uint32(data[pos+8 : pos+12]))
	flags := binary.LittleEndian.Uint32(data[pos+16 : pos+20])
	stringsStart := int(binary.LittleEndian.Uint32(data[pos+20 : pos+24]))
	isUTF8 := (flags & utf8Flag) != 0

	if spChunkSize <= 0 || pos+spChunkSize > len(data) || stringCount < 0 {
		return nil, errors.New("invalid axml string pool size")
	}

	offsetsStart := pos + spHeaderSize
	stringDataStart := pos + stringsStart
	stringsPool := make([]string, stringCount)
	for i := 0; i < stringCount; i++ {
		offPos := offsetsStart + i*4
		if offPos+4 > len(data) {
			break
		}
		off := int(binary.LittleEndian.Uint32(data[offPos : offPos+4]))
		stringsPool[i] = readPooledString(data, stringDataStart+off, isUTF8)
	}

	pos += spChunkSize

	// Optional ResourceMap chunk
	if pos+8 <= len(data) && binary.LittleEndian.Uint16(data[pos:pos+2]) == resXMLResourceMapType {
		rmSize := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		if rmSize <= 0 || pos+rmSize > len(data) {
			return nil, errors.New("invalid resource map chunk")
		}
		pos += rmSize
	}

	info := &ApkManifestInfo{Abi: "universal"}
	foundManifest := false
	hasVersionCode := false

	for pos+8 <= len(data) {
		chType := binary.LittleEndian.Uint16(data[pos : pos+2])
		chSize := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		if chSize <= 0 || pos+chSize > len(data) {
			break
		}

		if chType == resXMLStartElementType && pos+30 <= len(data) {
			nameIdx := int(int32(binary.LittleEndian.Uint32(data[pos+20 : pos+24])))
			if nameIdx >= 0 && nameIdx < len(stringsPool) {
				tagName := stringsPool[nameIdx]
				attrStart := int(binary.LittleEndian.Uint16(data[pos+24 : pos+26]))
				attrSize := int(binary.LittleEndian.Uint16(data[pos+26 : pos+28]))
				attrCount := int(binary.LittleEndian.Uint16(data[pos+28 : pos+30]))
				attrBase := pos + 16 + attrStart

				if tagName == "manifest" {
					foundManifest = true
					for a := 0; a < attrCount; a++ {
						ap := attrBase + a*attrSize
						if ap+20 > len(data) {
							break
						}
						attrNameIdx := int(int32(binary.LittleEndian.Uint32(data[ap+4 : ap+8])))
						rawValIdx := int(int32(binary.LittleEndian.Uint32(data[ap+8 : ap+12])))
						dataType := data[ap+15]
						attrData := int32(binary.LittleEndian.Uint32(data[ap+16 : ap+20]))
						if attrNameIdx < 0 || attrNameIdx >= len(stringsPool) {
							continue
						}
						switch stringsPool[attrNameIdx] {
						case "package":
							info.PackageName = resolveAttrString(rawValIdx, dataType, int(attrData), stringsPool)
						case "versionCode":
							if dataType == typeIntDec || dataType == typeIntHex {
								info.VersionCode = int(attrData)
								hasVersionCode = true
							}
						case "versionName":
							info.VersionName = resolveAttrString(rawValIdx, dataType, int(attrData), stringsPool)
						}
					}
				} else if tagName == "uses-sdk" {
					for a := 0; a < attrCount; a++ {
						ap := attrBase + a*attrSize
						if ap+20 > len(data) {
							break
						}
						attrNameIdx := int(int32(binary.LittleEndian.Uint32(data[ap+4 : ap+8])))
						dataType := data[ap+15]
						attrData := int32(binary.LittleEndian.Uint32(data[ap+16 : ap+20]))
						if attrNameIdx >= 0 && attrNameIdx < len(stringsPool) && stringsPool[attrNameIdx] == "minSdkVersion" {
							if dataType == typeIntDec || dataType == typeIntHex {
								info.MinSdk = int(attrData)
							}
						}
					}
				}
			}
		}

		pos += chSize
	}

	if !foundManifest || info.PackageName == "" || !hasVersionCode || info.VersionName == "" {
		return nil, errors.New("incomplete manifest metadata in axml")
	}
	return info, nil
}

func resolveAttrString(rawValIdx int, dataType byte, attrData int, pool []string) string {
	if rawValIdx >= 0 && rawValIdx < len(pool) {
		return pool[rawValIdx]
	}
	if dataType == typeString && attrData >= 0 && attrData < len(pool) {
		return pool[attrData]
	}
	return ""
}

func readPooledString(data []byte, pos int, isUTF8 bool) string {
	if pos < 0 || pos >= len(data) {
		return ""
	}
	if isUTF8 {
		headOff := 1
		if data[pos]&0x80 != 0 {
			headOff++
		}
		if pos+headOff >= len(data) {
			return ""
		}
		byteLen := int(data[pos+headOff])
		headOff++
		if byteLen&0x80 != 0 {
			if pos+headOff >= len(data) {
				return ""
			}
			byteLen = ((byteLen & 0x7F) << 8) | int(data[pos+headOff])
			headOff++
		}
		start := pos + headOff
		if start+byteLen > len(data) {
			return ""
		}
		return string(data[start : start+byteLen])
	}

	if pos+2 > len(data) {
		return ""
	}
	charLen := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
	headOff := 2
	if charLen&0x8000 != 0 {
		if pos+4 > len(data) {
			return ""
		}
		charLen = ((charLen & 0x7FFF) << 16) | int(binary.LittleEndian.Uint16(data[pos+2:pos+4]))
		headOff = 4
	}
	start := pos + headOff
	byteLen := charLen * 2
	if start+byteLen > len(data) {
		return ""
	}
	u16 := make([]uint16, charLen)
	for i := 0; i < charLen; i++ {
		u16[i] = binary.LittleEndian.Uint16(data[start+i*2 : start+i*2+2])
	}
	return string(utf16.Decode(u16))
}

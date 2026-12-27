package ota

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"strings"
	"unicode/utf16"

	"golang.org/x/crypto/pbkdf2"
)

// Pure-Go zero-CGO PKCS#12 (RFC 7292) and Java KeyStore (JKS 0xFEEDFEED) codec.
// Supports reading arbitrary JDK 8-21 / OpenSSL / Android Studio .p12/.pfx/.jks/.keystore files
// and generating JDK-17+ / Gradle-compatible PKCS#12 keystores with exact friendlyName (alias)
// and localKeyId bag attributes.

var (
	oidData                 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidEncryptedData        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 6}
	oidKeyBag               = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 1}
	oidPKCS8ShroudedKeyBag  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 2}
	oidCertBag              = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 3}
	oidSafeContentsBag      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 6}
	oidX509Certificate      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 22, 1}
	oidFriendlyName         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 20}
	oidLocalKeyID           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 21}

	oidPBES2                = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2               = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidHMACWithSHA1         = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 7}
	oidHMACWithSHA256       = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidHMACWithSHA384       = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 10}
	oidHMACWithSHA512       = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 11}
	oidAES128CBC            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 2}
	oidAES192CBC            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22}
	oidAES256CBC            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidDESEDE3CBC           = asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 7}

	oidPBEWithSHAAnd128BitRC4   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 1}
	oidPBEWithSHAAnd40BitRC4    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 2}
	oidPBEWithSHAAnd3Key3DESCBC = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 3}
	oidPBEWithSHAAnd2Key3DESCBC = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 4}
	oidPBEWithSHAAnd128BitRC2   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 5}
	oidPBEWithSHAAnd40BitRC2    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 6}

	oidDigestSHA1   = asn1.ObjectIdentifier{1, 3, 14, 3, 2, 26}
	oidDigestSHA256 = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidDigestSHA384 = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 2}
	oidDigestSHA512 = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 3}

	oidJKSKeyProtector = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 42, 2, 17, 1, 1}
)

// SigningMaterial holds the decrypted signing private key and X.509 certificate chain.
type SigningMaterial struct {
	Signer crypto.Signer
	Cert   *x509.Certificate
	Chain  []*x509.Certificate
	Alias  string
}

// ParseKeystoreBytes auto-detects JKS (0xFEEDFEED) or PKCS#12 (0x30) and extracts signing material.
func ParseKeystoreBytes(raw []byte, storePass, alias, keyPass string) (*SigningMaterial, error) {
	if len(raw) < 32 {
		return nil, errors.New("keystore 文件内容过短或已损坏")
	}
	if keyPass == "" {
		keyPass = storePass
	}
	if raw[0] == 0xFE && raw[1] == 0xED && raw[2] == 0xFE && raw[3] == 0xED {
		return decodeJKS(raw, storePass, alias, keyPass)
	}
	if raw[0] == 0x30 {
		return decodePKCS12(raw, storePass, alias, keyPass)
	}
	return nil, errors.New("不支持的密钥库格式（仅支持 PKCS#12 与 JKS）")
}

// ======================== Pure-Go PKCS#12 Encoder ========================

type asn1PFX struct {
	Version  int
	AuthSafe asn1ContentInfo
	MacData  asn1MacData `asn1:"optional"`
}

type asn1ContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"explicit,optional,tag:0"`
}

type asn1MacData struct {
	Mac        asn1DigestInfo
	MacSalt    []byte
	Iterations int `asn1:"optional,default:1"`
}

type asn1DigestInfo struct {
	DigestAlgorithm pkix.AlgorithmIdentifier
	Digest          []byte
}

type asn1EncryptedData struct {
	Version              int
	EncryptedContentInfo asn1EncryptedContentInfo
}

type asn1EncryptedContentInfo struct {
	ContentType                asn1.ObjectIdentifier
	ContentEncryptionAlgorithm pkix.AlgorithmIdentifier
	EncryptedContent           asn1.RawValue `asn1:"implicit,optional,tag:0"`
}

type asn1EncryptedPrivateKeyInfo struct {
	EncryptionAlgorithm pkix.AlgorithmIdentifier
	EncryptedData       []byte
}

type asn1SafeBag struct {
	ID         asn1.ObjectIdentifier
	Value      asn1.RawValue   `asn1:"explicit,tag:0"`
	Attributes []asn1Attribute `asn1:"set,optional"`
}

type asn1Attribute struct {
	ID     asn1.ObjectIdentifier
	Values asn1.RawValue `asn1:"set"`
}

type asn1CertBag struct {
	ID   asn1.ObjectIdentifier
	Data []byte `asn1:"explicit,tag:0"`
}

type asn1PBES2Params struct {
	KDF        pkix.AlgorithmIdentifier
	Encryption pkix.AlgorithmIdentifier
}

type asn1PBKDF2Params struct {
	Salt           []byte
	IterationCount int
	KeyLength      int                      `asn1:"optional"`
	PRF            pkix.AlgorithmIdentifier `asn1:"optional"`
}

type asn1PKCS12PBEParams struct {
	Salt       []byte
	Iterations int
}

// EncodePKCS12 encodes a private key and certificate chain into a modern, Java keytool & Gradle
// compatible PKCS#12 keystore (PBES2 PBKDF2-HMAC-SHA256 + AES-256-CBC + HMAC-SHA256 MAC)
// preserving friendlyName (alias) and localKeyId attributes.
func EncodePKCS12(priv crypto.Signer, cert *x509.Certificate, chain []*x509.Certificate, alias, storePass, keyPass string) ([]byte, error) {
	if priv == nil || cert == nil {
		return nil, errors.New("私钥和证书不能为空")
	}
	if keyPass == "" {
		keyPass = storePass
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		alias = "phonemanager_v2"
	}

	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("编码 PKCS#8 私钥失败: %w", err)
	}

	localKeyID := sha1.Sum(cert.Raw)
	attrs, err := buildPKCS12BagAttrs(alias, localKeyID[:])
	if err != nil {
		return nil, err
	}

	// 1. Key SafeContents (pkcs8ShroudedKeyBag encrypted with PBES2-AES256-CBC using keyPass)
	encKeyAlg, encKeyData, err := pbes2EncryptAES256CBC(pkcs8Bytes, keyPass, 10000)
	if err != nil {
		return nil, fmt.Errorf("加密私钥失败: %w", err)
	}
	epkiDER, err := asn1.Marshal(asn1EncryptedPrivateKeyInfo{
		EncryptionAlgorithm: encKeyAlg,
		EncryptedData:       encKeyData,
	})
	if err != nil {
		return nil, err
	}
	keyBag := asn1SafeBag{
		ID: oidPKCS8ShroudedKeyBag,
		Value: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      epkiDER,
		},
		Attributes: attrs,
	}
	keySafeContentsDER, err := asn1.Marshal([]asn1SafeBag{keyBag})
	if err != nil {
		return nil, err
	}
	keyOctetDER, err := asn1.Marshal(keySafeContentsDER)
	if err != nil {
		return nil, err
	}
	keyContentInfo := asn1ContentInfo{
		ContentType: oidData,
		Content: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      keyOctetDER,
		},
	}

	// 2. Cert SafeContents (encryptedData with PBES2-AES256-CBC using storePass)
	var certBags []asn1SafeBag
	allCerts := make([]*x509.Certificate, 0, 1+len(chain))
	allCerts = append(allCerts, cert)
	allCerts = append(allCerts, chain...)
	for i, c := range allCerts {
		cbDER, mErr := asn1.Marshal(asn1CertBag{
			ID:   oidX509Certificate,
			Data: c.Raw,
		})
		if mErr != nil {
			return nil, mErr
		}
		var bagAttrs []asn1Attribute
		if i == 0 {
			bagAttrs = attrs
		}
		certBags = append(certBags, asn1SafeBag{
			ID: oidCertBag,
			Value: asn1.RawValue{
				Class:      asn1.ClassContextSpecific,
				Tag:        0,
				IsCompound: true,
				Bytes:      cbDER,
			},
			Attributes: bagAttrs,
		})
	}
	certSafeContentsDER, err := asn1.Marshal(certBags)
	if err != nil {
		return nil, err
	}
	encCertAlg, encCertData, err := pbes2EncryptAES256CBC(certSafeContentsDER, storePass, 10000)
	if err != nil {
		return nil, fmt.Errorf("加密证书袋失败: %w", err)
	}
	encDataDER, err := asn1.Marshal(asn1EncryptedData{
		Version: 0,
		EncryptedContentInfo: asn1EncryptedContentInfo{
			ContentType:                oidData,
			ContentEncryptionAlgorithm: encCertAlg,
			EncryptedContent: asn1.RawValue{
				Class:      asn1.ClassContextSpecific,
				Tag:        0,
				IsCompound: false,
				Bytes:      encCertData,
			},
		},
	})
	if err != nil {
		return nil, err
	}
	certContentInfo := asn1ContentInfo{
		ContentType: oidEncryptedData,
		Content: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      encDataDER,
		},
	}

	// 3. AuthenticatedSafe
	authSafeBytes, err := asn1.Marshal([]asn1ContentInfo{certContentInfo, keyContentInfo})
	if err != nil {
		return nil, err
	}
	authSafeOctetDER, err := asn1.Marshal(authSafeBytes)
	if err != nil {
		return nil, err
	}

	// 4. MacData (HMAC-SHA256 with RFC 7292 Appendix B KDF)
	macSalt := make([]byte, 20)
	if _, err := rand.Read(macSalt); err != nil {
		return nil, err
	}
	const macIters = 10000
	macKey := pkcs12DeriveKey(sha256.New, sha256.BlockSize, sha256.Size, macSalt, storePass, macIters, 3, sha256.Size)
	mac := hmac.New(sha256.New, macKey)
	mac.Write(authSafeBytes)
	macDigest := mac.Sum(nil)

	pfx := asn1PFX{
		Version: 3,
		AuthSafe: asn1ContentInfo{
			ContentType: oidData,
			Content: asn1.RawValue{
				Class:      asn1.ClassContextSpecific,
				Tag:        0,
				IsCompound: true,
				Bytes:      authSafeOctetDER,
			},
		},
		MacData: asn1MacData{
			Mac: asn1DigestInfo{
				DigestAlgorithm: pkix.AlgorithmIdentifier{
					Algorithm:  oidDigestSHA256,
					Parameters: asn1.NullRawValue,
				},
				Digest: macDigest,
			},
			MacSalt:    macSalt,
			Iterations: macIters,
		},
	}
	return asn1.Marshal(pfx)
}

func buildPKCS12BagAttrs(alias string, localKeyID []byte) ([]asn1Attribute, error) {
	// friendlyName as BMPString (tag 30 = 0x1E, big-endian UTF-16 without null terminator)
	u16 := utf16.Encode([]rune(alias))
	bmpBytes := make([]byte, len(u16)*2)
	for i, c := range u16 {
		binary.BigEndian.PutUint16(bmpBytes[i*2:], c)
	}
	bmpVal, err := asn1.Marshal(asn1.RawValue{
		Class: asn1.ClassUniversal,
		Tag:   30, // BMPString
		Bytes: bmpBytes,
	})
	if err != nil {
		return nil, err
	}
	keyIDVal, err := asn1.Marshal(localKeyID)
	if err != nil {
		return nil, err
	}
	return []asn1Attribute{
		{
			ID: oidFriendlyName,
			Values: asn1.RawValue{
				Class:      asn1.ClassUniversal,
				Tag:        asn1.TagSet,
				IsCompound: true,
				Bytes:      bmpVal,
			},
		},
		{
			ID: oidLocalKeyID,
			Values: asn1.RawValue{
				Class:      asn1.ClassUniversal,
				Tag:        asn1.TagSet,
				IsCompound: true,
				Bytes:      keyIDVal,
			},
		},
	}, nil
}

func pbes2EncryptAES256CBC(plaintext []byte, password string, iterations int) (pkix.AlgorithmIdentifier, []byte, error) {
	salt := make([]byte, 20)
	if _, err := rand.Read(salt); err != nil {
		return pkix.AlgorithmIdentifier{}, nil, err
	}
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return pkix.AlgorithmIdentifier{}, nil, err
	}
	key := pbkdf2.Key([]byte(password), salt, iterations, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return pkix.AlgorithmIdentifier{}, nil, err
	}
	padded := pkcs7Pad(plaintext, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	kdfParamsDER, err := asn1.Marshal(asn1PBKDF2Params{
		Salt:           salt,
		IterationCount: iterations,
		PRF: pkix.AlgorithmIdentifier{
			Algorithm:  oidHMACWithSHA256,
			Parameters: asn1.NullRawValue,
		},
	})
	if err != nil {
		return pkix.AlgorithmIdentifier{}, nil, err
	}
	ivDER, err := asn1.Marshal(iv)
	if err != nil {
		return pkix.AlgorithmIdentifier{}, nil, err
	}
	pbes2ParamsDER, err := asn1.Marshal(asn1PBES2Params{
		KDF: pkix.AlgorithmIdentifier{
			Algorithm:  oidPBKDF2,
			Parameters: asn1.RawValue{FullBytes: kdfParamsDER},
		},
		Encryption: pkix.AlgorithmIdentifier{
			Algorithm:  oidAES256CBC,
			Parameters: asn1.RawValue{FullBytes: ivDER},
		},
	})
	if err != nil {
		return pkix.AlgorithmIdentifier{}, nil, err
	}
	return pkix.AlgorithmIdentifier{
		Algorithm:  oidPBES2,
		Parameters: asn1.RawValue{FullBytes: pbes2ParamsDER},
	}, ciphertext, nil
}

// ======================== Pure-Go PKCS#12 Decoder ========================

type parsedKeyBag struct {
	signer       crypto.Signer
	friendlyName string
	localKeyID   []byte
}

type parsedCertBag struct {
	cert         *x509.Certificate
	friendlyName string
	localKeyID   []byte
}

func decodePKCS12(raw []byte, storePass, alias, keyPass string) (*SigningMaterial, error) {
	var pfx asn1PFX
	if _, err := asn1.Unmarshal(raw, &pfx); err != nil {
		return nil, fmt.Errorf("解析 PKCS#12 结构失败: %w", err)
	}
	if pfx.Version != 3 {
		return nil, fmt.Errorf("不支持的 PKCS#12 版本: %d", pfx.Version)
	}
	if !pfx.AuthSafe.ContentType.Equal(oidData) {
		return nil, errors.New("不支持非 data 类型的 PKCS#12 AuthSafe")
	}

	authSafeBytes, err := unwrapOctetString(pfx.AuthSafe.Content.Bytes)
	if err != nil {
		return nil, fmt.Errorf("提取 PKCS#12 AuthSafe 失败: %w", err)
	}

	// Verify MAC if present
	if len(pfx.MacData.Mac.Digest) > 0 {
		if err := verifyPKCS12Mac(pfx.MacData, authSafeBytes, storePass); err != nil {
			return nil, err
		}
	}

	var contentInfos []asn1ContentInfo
	if _, err := asn1.Unmarshal(authSafeBytes, &contentInfos); err != nil {
		return nil, fmt.Errorf("解析 PKCS#12 AuthenticatedSafe 失败: %w", err)
	}

	var keyBags []parsedKeyBag
	var certBags []parsedCertBag

	for _, ci := range contentInfos {
		var scBytes []byte
		switch {
		case ci.ContentType.Equal(oidData):
			scBytes, err = unwrapOctetString(ci.Content.Bytes)
			if err != nil {
				return nil, fmt.Errorf("解包 PKCS#12 Data SafeContents 失败: %w", err)
			}
		case ci.ContentType.Equal(oidEncryptedData):
			var encData asn1EncryptedData
			if _, err := asn1.Unmarshal(ci.Content.Bytes, &encData); err != nil {
				return nil, fmt.Errorf("解析 PKCS#12 EncryptedData 失败: %w", err)
			}
			cipherBytes, err := extractImplicitOctetString(encData.EncryptedContentInfo.EncryptedContent)
			if err != nil {
				return nil, fmt.Errorf("提取 EncryptedData 密文失败: %w", err)
			}
			scBytes, err = pbeDecrypt(encData.EncryptedContentInfo.ContentEncryptionAlgorithm, cipherBytes, storePass)
			if err != nil {
				return nil, fmt.Errorf("解密 PKCS#12 EncryptedData 失败（请检查密钥库密码）: %w", err)
			}
		default:
			continue
		}

		if err := collectSafeBags(scBytes, storePass, keyPass, &keyBags, &certBags); err != nil {
			return nil, err
		}
	}

	if len(keyBags) == 0 {
		return nil, errors.New("PKCS#12 密钥库中未找到有效私钥")
	}
	if len(certBags) == 0 {
		return nil, errors.New("PKCS#12 密钥库中未找到有效 X.509 证书")
	}

	selectedKey, err := selectKeyBag(keyBags, alias)
	if err != nil {
		return nil, err
	}

	leafCert, chain := matchCertChainForKey(selectedKey.signer.Public(), selectedKey.localKeyID, certBags)
	if leafCert == nil {
		return nil, errors.New("未找到与所选私钥公钥匹配的 X.509 证书")
	}

	resolvedAlias := strings.TrimSpace(selectedKey.friendlyName)
	if resolvedAlias == "" {
		resolvedAlias = strings.TrimSpace(alias)
	}
	return &SigningMaterial{
		Signer: selectedKey.signer,
		Cert:   leafCert,
		Chain:  chain,
		Alias:  resolvedAlias,
	}, nil
}

func collectSafeBags(scBytes []byte, storePass, keyPass string, keyBags *[]parsedKeyBag, certBags *[]parsedCertBag) error {
	var bags []asn1SafeBag
	if _, err := asn1.Unmarshal(scBytes, &bags); err != nil {
		return fmt.Errorf("解析 PKCS#12 SafeContents 失败: %w", err)
	}
	for _, bag := range bags {
		fname, kid := parsePKCS12BagAttrs(bag.Attributes)
		switch {
		case bag.ID.Equal(oidPKCS8ShroudedKeyBag):
			var epki asn1EncryptedPrivateKeyInfo
			if _, err := asn1.Unmarshal(bag.Value.Bytes, &epki); err != nil {
				return fmt.Errorf("解析 pkcs8ShroudedKeyBag 失败: %w", err)
			}
			plainKey, err := pbeDecrypt(epki.EncryptionAlgorithm, epki.EncryptedData, keyPass)
			if err != nil && keyPass != storePass {
				plainKey, err = pbeDecrypt(epki.EncryptionAlgorithm, epki.EncryptedData, storePass)
			}
			if err != nil {
				return fmt.Errorf("解密私钥失败（请检查私钥密码 keyPassword）: %w", err)
			}
			signer, err := parsePrivateKeySigner(plainKey)
			if err != nil {
				return fmt.Errorf("解析 PKCS#8 私钥失败: %w", err)
			}
			*keyBags = append(*keyBags, parsedKeyBag{
				signer:       signer,
				friendlyName: fname,
				localKeyID:   kid,
			})
		case bag.ID.Equal(oidKeyBag):
			signer, err := parsePrivateKeySigner(bag.Value.Bytes)
			if err != nil {
				return fmt.Errorf("解析明文 KeyBag 私钥失败: %w", err)
			}
			*keyBags = append(*keyBags, parsedKeyBag{
				signer:       signer,
				friendlyName: fname,
				localKeyID:   kid,
			})
		case bag.ID.Equal(oidCertBag):
			var cb asn1CertBag
			if _, err := asn1.Unmarshal(bag.Value.Bytes, &cb); err != nil {
				continue
			}
			if !cb.ID.Equal(oidX509Certificate) {
				continue
			}
			cert, err := x509.ParseCertificate(cb.Data)
			if err != nil {
				continue
			}
			*certBags = append(*certBags, parsedCertBag{
				cert:         cert,
				friendlyName: fname,
				localKeyID:   kid,
			})
		case bag.ID.Equal(oidSafeContentsBag):
			if err := collectSafeBags(bag.Value.Bytes, storePass, keyPass, keyBags, certBags); err != nil {
				return err
			}
		}
	}
	return nil
}

func parsePKCS12BagAttrs(attrs []asn1Attribute) (friendlyName string, localKeyID []byte) {
	for _, a := range attrs {
		switch {
		case a.ID.Equal(oidFriendlyName):
			var rawVal asn1.RawValue
			if _, err := asn1.Unmarshal(a.Values.Bytes, &rawVal); err == nil {
				if rawVal.Tag == 30 { // BMPString (UTF-16BE)
					friendlyName = decodeBMPString(rawVal.Bytes)
				} else {
					friendlyName = strings.TrimSpace(string(rawVal.Bytes))
				}
			}
		case a.ID.Equal(oidLocalKeyID):
			var idBytes []byte
			if _, err := asn1.Unmarshal(a.Values.Bytes, &idBytes); err == nil {
				localKeyID = idBytes
			}
		}
	}
	return friendlyName, localKeyID
}

func decodeBMPString(b []byte) string {
	if len(b)%2 != 0 {
		return ""
	}
	u16 := make([]uint16, len(b)/2)
	for i := range u16 {
		u16[i] = binary.BigEndian.Uint16(b[i*2:])
	}
	for len(u16) > 0 && u16[len(u16)-1] == 0 {
		u16 = u16[:len(u16)-1]
	}
	return string(utf16.Decode(u16))
}

func selectKeyBag(bags []parsedKeyBag, alias string) (*parsedKeyBag, error) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return &bags[0], nil
	}
	for i := range bags {
		if strings.EqualFold(strings.TrimSpace(bags[i].friendlyName), alias) {
			return &bags[i], nil
		}
	}
	// If single key without friendlyName (common in OpenSSL exports), accept it
	if len(bags) == 1 && strings.TrimSpace(bags[0].friendlyName) == "" {
		return &bags[0], nil
	}
	var avail []string
	for _, b := range bags {
		if b.friendlyName != "" {
			avail = append(avail, b.friendlyName)
		}
	}
	if len(avail) > 0 {
		return nil, fmt.Errorf("未找到别名为 %q 的签名密钥（密钥库中包含的别名: %s）", alias, strings.Join(avail, ", "))
	}
	return nil, fmt.Errorf("未找到别名为 %q 的签名密钥", alias)
}

func matchCertChainForKey(pub crypto.PublicKey, localKeyID []byte, certBags []parsedCertBag) (*x509.Certificate, []*x509.Certificate) {
	var leaf *x509.Certificate
	leafIdx := -1
	for i, cb := range certBags {
		if publicKeysEqual(pub, cb.cert.PublicKey) {
			leaf = cb.cert
			leafIdx = i
			if len(localKeyID) > 0 && bytes.Equal(cb.localKeyID, localKeyID) {
				break
			}
		}
	}
	if leaf == nil {
		return nil, nil
	}
	// Build chain from remaining certs by Issuer->Subject linkage
	var chain []*x509.Certificate
	used := map[int]bool{leafIdx: true}
	cur := leaf
	for {
		if bytes.Equal(cur.RawIssuer, cur.RawSubject) {
			break
		}
		found := false
		for i, cb := range certBags {
			if used[i] {
				continue
			}
			if bytes.Equal(cur.RawIssuer, cb.cert.RawSubject) {
				chain = append(chain, cb.cert)
				used[i] = true
				cur = cb.cert
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return leaf, chain
}

func publicKeysEqual(a, b crypto.PublicKey) bool {
	if eq, ok := a.(interface{ Equal(crypto.PublicKey) bool }); ok {
		return eq.Equal(b)
	}
	return false
}

func parsePrivateKeySigner(der []byte) (crypto.Signer, error) {
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		if rsaKey, rErr := x509.ParsePKCS1PrivateKey(der); rErr == nil {
			key = rsaKey
		} else if ecKey, eErr := x509.ParseECPrivateKey(der); eErr == nil {
			key = ecKey
		} else {
			return nil, err
		}
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("密钥类型不支持签名")
	}
	switch signer.(type) {
	case *rsa.PrivateKey, *ecdsa.PrivateKey:
		return signer, nil
	default:
		return nil, fmt.Errorf("暂不支持的签名密钥算法: %T（仅支持 RSA 与 ECDSA）", signer)
	}
}

func verifyPKCS12Mac(macData asn1MacData, authSafeBytes []byte, password string) error {
	var newHash func() hash.Hash
	var blockSize, hashSize int
	algOID := macData.Mac.DigestAlgorithm.Algorithm
	switch {
	case algOID.Equal(oidDigestSHA1):
		newHash, blockSize, hashSize = sha1.New, sha1.BlockSize, sha1.Size
	case algOID.Equal(oidDigestSHA256):
		newHash, blockSize, hashSize = sha256.New, sha256.BlockSize, sha256.Size
	case algOID.Equal(oidDigestSHA384):
		newHash, blockSize, hashSize = sha512.New384, sha512.BlockSize, sha512.Size384
	case algOID.Equal(oidDigestSHA512):
		newHash, blockSize, hashSize = sha512.New, sha512.BlockSize, sha512.Size
	default:
		return fmt.Errorf("不支持的 PKCS#12 MAC 摘要算法: %s", algOID.String())
	}
	iters := macData.Iterations
	if iters <= 0 {
		iters = 1
	}
	key := pkcs12DeriveKey(newHash, blockSize, hashSize, macData.MacSalt, password, iters, 3, hashSize)
	h := hmac.New(newHash, key)
	h.Write(authSafeBytes)
	expected := h.Sum(nil)
	if !hmac.Equal(expected, macData.Mac.Digest) {
		return errors.New("密钥库密码错误（PKCS#12 完整性校验失败）")
	}
	return nil
}

// ======================== Universal PBE Decryptor (PBES2 + PKCS#12 PBE v1) ========================

func pbeDecrypt(alg pkix.AlgorithmIdentifier, ciphertext []byte, password string) ([]byte, error) {
	if alg.Algorithm.Equal(oidPBES2) {
		return pbes2Decrypt(alg.Parameters.FullBytes, ciphertext, password)
	}
	return pkcs12PBEv1Decrypt(alg.Algorithm, alg.Parameters.FullBytes, ciphertext, password)
}

func pbes2Decrypt(paramsDER, ciphertext []byte, password string) ([]byte, error) {
	var pbes2 asn1PBES2Params
	if _, err := asn1.Unmarshal(paramsDER, &pbes2); err != nil {
		return nil, fmt.Errorf("解析 PBES2 参数失败: %w", err)
	}
	if !pbes2.KDF.Algorithm.Equal(oidPBKDF2) {
		return nil, fmt.Errorf("不支持的 PBES2 KDF 算法: %s", pbes2.KDF.Algorithm.String())
	}
	var kdfParams asn1PBKDF2Params
	if _, err := asn1.Unmarshal(pbes2.KDF.Parameters.FullBytes, &kdfParams); err != nil {
		return nil, fmt.Errorf("解析 PBKDF2 参数失败: %w", err)
	}
	prfHash := sha1.New
	if len(kdfParams.PRF.Algorithm) > 0 {
		switch {
		case kdfParams.PRF.Algorithm.Equal(oidHMACWithSHA1):
			prfHash = sha1.New
		case kdfParams.PRF.Algorithm.Equal(oidHMACWithSHA256):
			prfHash = sha256.New
		case kdfParams.PRF.Algorithm.Equal(oidHMACWithSHA384):
			prfHash = sha512.New384
		case kdfParams.PRF.Algorithm.Equal(oidHMACWithSHA512):
			prfHash = sha512.New
		default:
			return nil, fmt.Errorf("不支持的 PBKDF2 PRF 算法: %s", kdfParams.PRF.Algorithm.String())
		}
	}

	var iv []byte
	if _, err := asn1.Unmarshal(pbes2.Encryption.Parameters.FullBytes, &iv); err != nil {
		return nil, fmt.Errorf("解析 PBES2 加密 IV 失败: %w", err)
	}

	encOID := pbes2.Encryption.Algorithm
	var keyLen int
	var newBlock func([]byte) (cipher.Block, error)
	switch {
	case encOID.Equal(oidAES128CBC):
		keyLen, newBlock = 16, aes.NewCipher
	case encOID.Equal(oidAES192CBC):
		keyLen, newBlock = 24, aes.NewCipher
	case encOID.Equal(oidAES256CBC):
		keyLen, newBlock = 32, aes.NewCipher
	case encOID.Equal(oidDESEDE3CBC):
		keyLen, newBlock = 24, des.NewTripleDESCipher
	default:
		return nil, fmt.Errorf("不支持的 PBES2 加密算法: %s", encOID.String())
	}
	if kdfParams.KeyLength > 0 {
		keyLen = kdfParams.KeyLength
	}
	key := pbkdf2.Key([]byte(password), kdfParams.Salt, kdfParams.IterationCount, keyLen, prfHash)
	block, err := newBlock(key)
	if err != nil {
		return nil, err
	}
	if len(iv) != block.BlockSize() || len(ciphertext) == 0 || len(ciphertext)%block.BlockSize() != 0 {
		return nil, errors.New("PBES2 密文或 IV 长度无效")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	return pkcs7Unpad(plain, block.BlockSize())
}

func pkcs12PBEv1Decrypt(algOID asn1.ObjectIdentifier, paramsDER, ciphertext []byte, password string) ([]byte, error) {
	var p asn1PKCS12PBEParams
	if _, err := asn1.Unmarshal(paramsDER, &p); err != nil {
		return nil, fmt.Errorf("解析 PKCS#12 PBE 参数失败: %w", err)
	}
	iters := p.Iterations
	if iters <= 0 {
		iters = 1
	}

	switch {
	case algOID.Equal(oidPBEWithSHAAnd3Key3DESCBC):
		key := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 1, 24)
		iv := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 2, 8)
		block, err := des.NewTripleDESCipher(key)
		if err != nil {
			return nil, err
		}
		return cbcDecryptUnpad(block, iv, ciphertext)

	case algOID.Equal(oidPBEWithSHAAnd2Key3DESCBC):
		k16 := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 1, 16)
		key := append(append([]byte(nil), k16...), k16[:8]...)
		iv := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 2, 8)
		block, err := des.NewTripleDESCipher(key)
		if err != nil {
			return nil, err
		}
		return cbcDecryptUnpad(block, iv, ciphertext)

	case algOID.Equal(oidPBEWithSHAAnd128BitRC2):
		key := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 1, 16)
		iv := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 2, 8)
		block := newRC2Cipher(key, 128)
		return cbcDecryptUnpad(block, iv, ciphertext)

	case algOID.Equal(oidPBEWithSHAAnd40BitRC2):
		key := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 1, 5)
		iv := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 2, 8)
		block := newRC2Cipher(key, 40)
		return cbcDecryptUnpad(block, iv, ciphertext)

	case algOID.Equal(oidPBEWithSHAAnd128BitRC4):
		key := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 1, 16)
		c, err := rc4.NewCipher(key)
		if err != nil {
			return nil, err
		}
		plain := make([]byte, len(ciphertext))
		c.XORKeyStream(plain, ciphertext)
		return plain, nil

	case algOID.Equal(oidPBEWithSHAAnd40BitRC4):
		key := pkcs12DeriveKey(sha1.New, sha1.BlockSize, sha1.Size, p.Salt, password, iters, 1, 5)
		c, err := rc4.NewCipher(key)
		if err != nil {
			return nil, err
		}
		plain := make([]byte, len(ciphertext))
		c.XORKeyStream(plain, ciphertext)
		return plain, nil

	default:
		return nil, fmt.Errorf("不支持的 PKCS#12 加密算法: %s", algOID.String())
	}
}

func cbcDecryptUnpad(block cipher.Block, iv, ciphertext []byte) ([]byte, error) {
	bs := block.BlockSize()
	if len(iv) != bs || len(ciphertext) == 0 || len(ciphertext)%bs != 0 {
		return nil, errors.New("密文块长度无效")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	return pkcs7Unpad(plain, bs)
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(padLen)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("PKCS#7 填充长度无效")
	}
	padLen := int(data[len(data)-1])
	if padLen == 0 || padLen > blockSize || padLen > len(data) {
		return nil, errors.New("解密失败（填充校验不通过，可能是密码错误）")
	}
	for i := len(data) - padLen; i < len(data); i++ {
		if int(data[i]) != padLen {
			return nil, errors.New("解密失败（填充字节不匹配，可能是密码错误）")
		}
	}
	return data[:len(data)-padLen], nil
}

// pkcs12DeriveKey implements RFC 7292 Appendix B.2 key/IV/MAC derivation.
func pkcs12DeriveKey(newHash func() hash.Hash, v, u int, salt []byte, password string, iterations int, id byte, outLen int) []byte {
	// Encode password as BMPString with 2-byte null terminator (empty -> 0 bytes per RFC 7292)
	var passBytes []byte
	if len(password) > 0 {
		u16 := utf16.Encode([]rune(password))
		passBytes = make([]byte, (len(u16)+1)*2)
		for i, c := range u16 {
			binary.BigEndian.PutUint16(passBytes[i*2:], c)
		}
	}

	D := bytes.Repeat([]byte{id}, v)
	S := makePKCS12Block(salt, v)
	P := makePKCS12Block(passBytes, v)
	I := append(S, P...)

	c := (outLen + u - 1) / u
	A := make([]byte, 0, c*u)

	one := big.NewInt(1)
	mod := new(big.Int).Lsh(one, uint(v*8))

	for i := 0; i < c; i++ {
		h := newHash()
		h.Write(D)
		h.Write(I)
		Ai := h.Sum(nil)
		for r := 1; r < iterations; r++ {
			h.Reset()
			h.Write(Ai)
			Ai = h.Sum(nil)
		}
		A = append(A, Ai...)

		if i+1 < c {
			B := make([]byte, v)
			for j := 0; j < v; j++ {
				B[j] = Ai[j%len(Ai)]
			}
			bInt := new(big.Int).SetBytes(B)
			bInt.Add(bInt, one)

			for off := 0; off < len(I); off += v {
				ij := new(big.Int).SetBytes(I[off : off+v])
				ij.Add(ij, bInt)
				ij.Mod(ij, mod)
				ijBytes := ij.Bytes()
				for k := 0; k < v; k++ {
					I[off+k] = 0
				}
				copy(I[off+v-len(ijBytes):off+v], ijBytes)
			}
		}
	}
	return A[:outLen]
}

func makePKCS12Block(in []byte, v int) []byte {
	if len(in) == 0 {
		return nil
	}
	n := v * ((len(in) + v - 1) / v)
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[i] = in[i%len(in)]
	}
	return out
}

func unwrapOctetString(b []byte) ([]byte, error) {
	var raw asn1.RawValue
	if _, err := asn1.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if raw.Class != asn1.ClassUniversal || raw.Tag != asn1.TagOctetString {
		return nil, errors.New("expected OCTET STRING")
	}
	if !raw.IsCompound {
		return raw.Bytes, nil
	}
	// Handle BER constructed octet string (common in OpenSSL / Java exports)
	return concatConstructedOctets(raw.Bytes)
}

func extractImplicitOctetString(rv asn1.RawValue) ([]byte, error) {
	if !rv.IsCompound {
		return rv.Bytes, nil
	}
	return concatConstructedOctets(rv.Bytes)
}

func concatConstructedOctets(b []byte) ([]byte, error) {
	var out bytes.Buffer
	rest := b
	for len(rest) > 0 {
		var part asn1.RawValue
		var err error
		rest, err = asn1.Unmarshal(rest, &part)
		if err != nil {
			return nil, err
		}
		if part.IsCompound {
			sub, err := concatConstructedOctets(part.Bytes)
			if err != nil {
				return nil, err
			}
			out.Write(sub)
		} else {
			out.Write(part.Bytes)
		}
	}
	return out.Bytes(), nil
}

// ======================== Pure-Go RC2 Block Cipher (RFC 2268, for legacy PKCS#12) ========================

var rc2Pitable = [256]byte{
	0xd9, 0x78, 0xf9, 0xc4, 0x19, 0xdd, 0xb5, 0xed, 0x28, 0xe9, 0xfd, 0x79, 0x4a, 0xa0, 0xd8, 0x9d,
	0xc6, 0x7e, 0x37, 0x83, 0x2b, 0x76, 0x53, 0x8e, 0x62, 0x4c, 0x64, 0x88, 0x44, 0x8b, 0xfb, 0xa2,
	0x17, 0x9a, 0x59, 0xf5, 0x87, 0xb3, 0x4f, 0x13, 0x61, 0x45, 0x6d, 0x8d, 0x09, 0x81, 0x7d, 0x32,
	0xbd, 0x8f, 0x40, 0xeb, 0x86, 0xb7, 0x7b, 0x0b, 0xf0, 0x95, 0x21, 0x22, 0x5c, 0x6b, 0x4e, 0x82,
	0x54, 0xd6, 0x65, 0x93, 0xce, 0x60, 0xb2, 0x1c, 0x73, 0x56, 0xc0, 0x14, 0xa7, 0x8c, 0xf1, 0xdc,
	0x12, 0x75, 0xca, 0x1f, 0x3b, 0xbe, 0xe4, 0xd1, 0x42, 0x3d, 0xd4, 0x30, 0xa3, 0x3c, 0xb6, 0x26,
	0x6f, 0xbf, 0x0e, 0xda, 0x46, 0x69, 0x07, 0x57, 0x27, 0xf2, 0x1d, 0x9b, 0xbc, 0x94, 0x43, 0x03,
	0xf8, 0x11, 0xc7, 0xf6, 0x90, 0xef, 0x3e, 0xe7, 0x06, 0xc3, 0xd5, 0x2f, 0xc8, 0x66, 0x1e, 0xd7,
	0x08, 0xe8, 0xea, 0xde, 0x80, 0x52, 0xee, 0xf7, 0x84, 0xaa, 0x72, 0xac, 0x35, 0x4d, 0x6a, 0x2a,
	0x96, 0x1a, 0xd2, 0x71, 0x5a, 0x15, 0x49, 0x74, 0x4b, 0x9f, 0xd0, 0x5e, 0x04, 0x18, 0xa4, 0xec,
	0xc2, 0xe0, 0x41, 0x6e, 0x0f, 0x51, 0xcb, 0xcc, 0x24, 0x91, 0xaf, 0x50, 0xa1, 0xf4, 0x70, 0x39,
	0x99, 0x7c, 0x3a, 0x85, 0x23, 0xb8, 0xb4, 0x7a, 0xfc, 0x02, 0x36, 0x5b, 0x25, 0x55, 0x97, 0x31,
	0x2d, 0x5d, 0xfa, 0x98, 0xe3, 0x8a, 0x92, 0xae, 0x05, 0xdf, 0x29, 0x10, 0x67, 0x6c, 0xba, 0xc9,
	0xd3, 0x00, 0xe6, 0xcf, 0xe1, 0x9e, 0xa8, 0x2c, 0x63, 0x16, 0x01, 0x3f, 0x58, 0xe2, 0x89, 0xa9,
	0x0d, 0x38, 0x34, 0x1b, 0xab, 0x33, 0xff, 0xb0, 0xbb, 0x48, 0x0c, 0x5f, 0xb9, 0xb1, 0xcd, 0x2e,
	0xc5, 0xf3, 0xdb, 0x47, 0xe5, 0xa5, 0x9c, 0x77, 0x0a, 0xa6, 0x20, 0x68, 0xfe, 0x7f, 0xc1, 0xad,
}

type rc2Cipher struct {
	k [64]uint16
}

func newRC2Cipher(key []byte, effectiveBits int) cipher.Block {
	var L [128]byte
	copy(L[:], key)
	t := len(key)
	for i := t; i < 128; i++ {
		L[i] = rc2Pitable[(L[i-1]+L[i-t])&0xff]
	}
	t8 := (effectiveBits + 7) / 8
	tm := byte(0xff >> uint(8*t8-effectiveBits))
	L[128-t8] = rc2Pitable[L[128-t8]&tm]
	for i := 127 - t8; i >= 0; i-- {
		L[i] = rc2Pitable[L[i+1]^L[i+t8]]
	}
	c := &rc2Cipher{}
	for i := 0; i < 64; i++ {
		c.k[i] = uint16(L[2*i]) | uint16(L[2*i+1])<<8
	}
	return c
}

func (c *rc2Cipher) BlockSize() int { return 8 }

func (c *rc2Cipher) Encrypt(dst, src []byte) {
	r0 := binary.LittleEndian.Uint16(src[0:2])
	r1 := binary.LittleEndian.Uint16(src[2:4])
	r2 := binary.LittleEndian.Uint16(src[4:6])
	r3 := binary.LittleEndian.Uint16(src[6:8])
	j := 0
	mix := func() {
		r0 = rol16(r0+c.k[j]+(r3&r2)+(^r3&r1), 1)
		j++
		r1 = rol16(r1+c.k[j]+(r0&r3)+(^r0&r2), 2)
		j++
		r2 = rol16(r2+c.k[j]+(r1&r0)+(^r1&r3), 3)
		j++
		r3 = rol16(r3+c.k[j]+(r2&r1)+(^r2&r0), 5)
		j++
	}
	mash := func() {
		r0 += c.k[r3&63]
		r1 += c.k[r0&63]
		r2 += c.k[r1&63]
		r3 += c.k[r2&63]
	}
	for i := 0; i < 5; i++ {
		mix()
	}
	mash()
	for i := 0; i < 6; i++ {
		mix()
	}
	mash()
	for i := 0; i < 5; i++ {
		mix()
	}
	binary.LittleEndian.PutUint16(dst[0:2], r0)
	binary.LittleEndian.PutUint16(dst[2:4], r1)
	binary.LittleEndian.PutUint16(dst[4:6], r2)
	binary.LittleEndian.PutUint16(dst[6:8], r3)
}

func (c *rc2Cipher) Decrypt(dst, src []byte) {
	r0 := binary.LittleEndian.Uint16(src[0:2])
	r1 := binary.LittleEndian.Uint16(src[2:4])
	r2 := binary.LittleEndian.Uint16(src[4:6])
	r3 := binary.LittleEndian.Uint16(src[6:8])
	j := 63
	rmix := func() {
		r3 = ror16(r3, 5) - c.k[j] - (r2 & r1) - (^r2 & r0)
		j--
		r2 = ror16(r2, 3) - c.k[j] - (r1 & r0) - (^r1 & r3)
		j--
		r1 = ror16(r1, 2) - c.k[j] - (r0 & r3) - (^r0 & r2)
		j--
		r0 = ror16(r0, 1) - c.k[j] - (r3 & r2) - (^r3 & r1)
		j--
	}
	rmash := func() {
		r3 -= c.k[r2&63]
		r2 -= c.k[r1&63]
		r1 -= c.k[r0&63]
		r0 -= c.k[r3&63]
	}
	for i := 0; i < 5; i++ {
		rmix()
	}
	rmash()
	for i := 0; i < 6; i++ {
		rmix()
	}
	rmash()
	for i := 0; i < 5; i++ {
		rmix()
	}
	binary.LittleEndian.PutUint16(dst[0:2], r0)
	binary.LittleEndian.PutUint16(dst[2:4], r1)
	binary.LittleEndian.PutUint16(dst[4:6], r2)
	binary.LittleEndian.PutUint16(dst[6:8], r3)
}

func rol16(v uint16, s uint) uint16 { return (v << s) | (v >> (16 - s)) }
func ror16(v uint16, s uint) uint16 { return (v >> s) | (v << (16 - s)) }

// ======================== Pure-Go JKS (0xFEEDFEED) Decoder ========================

type jksPrivateKeyEntry struct {
	alias      string
	encKeyInfo []byte
	certs      []*x509.Certificate
}

func decodeJKS(raw []byte, storePass, alias, keyPass string) (*SigningMaterial, error) {
	if len(raw) < 32 {
		return nil, errors.New("JKS 文件过短")
	}
	magic := binary.BigEndian.Uint32(raw[0:4])
	if magic != 0xFEEDFEED {
		return nil, errors.New("无效的 JKS 文件头")
	}
	version := binary.BigEndian.Uint32(raw[4:8])
	if version != 1 && version != 2 {
		return nil, fmt.Errorf("不支持的 JKS 版本: %d", version)
	}

	// Verify trailing 20-byte integrity SHA-1 digest
	payload := raw[:len(raw)-20]
	expectedDigest := raw[len(raw)-20:]
	h := sha1.New()
	h.Write(utf16BEBytes(storePass))
	h.Write([]byte("Mighty Aphrodite"))
	h.Write(payload)
	if !hmac.Equal(h.Sum(nil), expectedDigest) {
		return nil, errors.New("JKS 密钥库密码错误（完整性校验失败）")
	}

	r := bytes.NewReader(payload[8:])
	var entryCount uint32
	if err := binary.Read(r, binary.BigEndian, &entryCount); err != nil {
		return nil, fmt.Errorf("读取 JKS 条目数量失败: %w", err)
	}
	if entryCount > 10000 {
		return nil, errors.New("JKS 条目数量异常")
	}

	var privEntries []jksPrivateKeyEntry
	for i := uint32(0); i < entryCount; i++ {
		var tag uint32
		if err := binary.Read(r, binary.BigEndian, &tag); err != nil {
			return nil, fmt.Errorf("读取 JKS 条目标签失败: %w", err)
		}
		entryAlias, err := readJKSString(r)
		if err != nil {
			return nil, fmt.Errorf("读取 JKS 别名失败: %w", err)
		}
		var ts int64
		if err := binary.Read(r, binary.BigEndian, &ts); err != nil {
			return nil, fmt.Errorf("读取 JKS 时间戳失败: %w", err)
		}

		switch tag {
		case 1: // PrivateKey entry
			encKey, err := readJKSBytes(r)
			if err != nil {
				return nil, fmt.Errorf("读取 JKS 私钥密文失败: %w", err)
			}
			var certCount uint32
			if err := binary.Read(r, binary.BigEndian, &certCount); err != nil {
				return nil, fmt.Errorf("读取 JKS 证书链长度失败: %w", err)
			}
			if certCount > 100 {
				return nil, errors.New("JKS 证书链过长")
			}
			var certs []*x509.Certificate
			for c := uint32(0); c < certCount; c++ {
				if version == 2 {
					if _, err := readJKSString(r); err != nil {
						return nil, fmt.Errorf("读取 JKS 证书类型失败: %w", err)
					}
				}
				certDER, err := readJKSBytes(r)
				if err != nil {
					return nil, fmt.Errorf("读取 JKS 证书数据失败: %w", err)
				}
				cert, err := x509.ParseCertificate(certDER)
				if err != nil {
					return nil, fmt.Errorf("解析 JKS X.509 证书失败: %w", err)
				}
				certs = append(certs, cert)
			}
			privEntries = append(privEntries, jksPrivateKeyEntry{
				alias:      entryAlias,
				encKeyInfo: encKey,
				certs:      certs,
			})
		case 2: // TrustedCert entry
			if version == 2 {
				if _, err := readJKSString(r); err != nil {
					return nil, fmt.Errorf("读取 JKS 受信证书类型失败: %w", err)
				}
			}
			if _, err := readJKSBytes(r); err != nil {
				return nil, fmt.Errorf("跳过 JKS 受信证书失败: %w", err)
			}
		default:
			return nil, fmt.Errorf("未知的 JKS 条目类型: %d", tag)
		}
	}

	if len(privEntries) == 0 {
		return nil, errors.New("JKS 密钥库中不包含私钥条目")
	}

	var chosen *jksPrivateKeyEntry
	wantAlias := strings.TrimSpace(alias)
	if wantAlias == "" {
		chosen = &privEntries[0]
	} else {
		for i := range privEntries {
			if strings.EqualFold(privEntries[i].alias, wantAlias) {
				chosen = &privEntries[i]
				break
			}
		}
		if chosen == nil {
			var avail []string
			for _, e := range privEntries {
				avail = append(avail, e.alias)
			}
			return nil, fmt.Errorf("JKS 中未找到别名为 %q 的私钥（可用别名: %s）", wantAlias, strings.Join(avail, ", "))
		}
	}

	if len(chosen.certs) == 0 {
		return nil, errors.New("JKS 私钥条目缺少证书链")
	}

	plainKey, err := decryptJKSPrivateKey(chosen.encKeyInfo, keyPass)
	if err != nil && keyPass != storePass {
		plainKey, err = decryptJKSPrivateKey(chosen.encKeyInfo, storePass)
	}
	if err != nil {
		return nil, fmt.Errorf("解密 JKS 私钥失败（请检查私钥密码 keyPassword）: %w", err)
	}

	signer, err := parsePrivateKeySigner(plainKey)
	if err != nil {
		return nil, fmt.Errorf("解析 JKS 私钥失败: %w", err)
	}
	leaf := chosen.certs[0]
	if !publicKeysEqual(signer.Public(), leaf.PublicKey) {
		return nil, errors.New("JKS 私钥与证书公钥不匹配")
	}
	var chain []*x509.Certificate
	if len(chosen.certs) > 1 {
		chain = chosen.certs[1:]
	}
	return &SigningMaterial{
		Signer: signer,
		Cert:   leaf,
		Chain:  chain,
		Alias:  chosen.alias,
	}, nil
}

func decryptJKSPrivateKey(encKeyInfoDER []byte, password string) ([]byte, error) {
	var epki asn1EncryptedPrivateKeyInfo
	if _, err := asn1.Unmarshal(encKeyInfoDER, &epki); err != nil {
		return nil, fmt.Errorf("解析 JKS EncryptedPrivateKeyInfo 失败: %w", err)
	}
	if !epki.EncryptionAlgorithm.Algorithm.Equal(oidJKSKeyProtector) {
		return nil, fmt.Errorf("不支持的 JKS 私钥保护算法: %s", epki.EncryptionAlgorithm.Algorithm.String())
	}
	protected := epki.EncryptedData
	if len(protected) <= 40 {
		return nil, errors.New("JKS 加密私钥数据长度无效")
	}

	salt := protected[:20]
	encKey := protected[20 : len(protected)-20]
	checkDigest := protected[len(protected)-20:]
	passBytes := utf16BEBytes(password)

	plain := make([]byte, len(encKey))
	digest := salt
	h := sha1.New()
	for pos := 0; pos < len(encKey); pos += sha1.Size {
		h.Reset()
		h.Write(passBytes)
		h.Write(digest)
		digest = h.Sum(nil)
		end := pos + sha1.Size
		if end > len(encKey) {
			end = len(encKey)
		}
		for i := pos; i < end; i++ {
			plain[i] = encKey[i] ^ digest[i-pos]
		}
	}

	h.Reset()
	h.Write(passBytes)
	h.Write(plain)
	if !hmac.Equal(h.Sum(nil), checkDigest) {
		return nil, errors.New("JKS 私钥密码校验失败")
	}
	return plain, nil
}

func utf16BEBytes(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, len(u16)*2)
	for i, c := range u16 {
		binary.BigEndian.PutUint16(out[i*2:], c)
	}
	return out
}

func readJKSString(r *bytes.Reader) (string, error) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return "", err
	}
	buf := make([]byte, n)
	if _, err := r.Read(buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func readJKSBytes(r *bytes.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	if n > maxKeystoreBytes {
		return nil, errors.New("JKS 字段长度超出上限")
	}
	buf := make([]byte, n)
	if n > 0 {
		if _, err := r.Read(buf); err != nil {
			return nil, err
		}
	}
	return buf, nil
}

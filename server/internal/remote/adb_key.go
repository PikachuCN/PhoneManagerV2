package remote

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	adbKeyBits                = 2048
	androidPubKeyModulusBytes = 256
	androidPubKeyModulusWords = 64
	androidPubKeyStructSize   = 4 + 4 + androidPubKeyModulusBytes + androidPubKeyModulusBytes + 4 // 524 bytes
	adbKeyComment             = "phonemanager@server"
)

// AdbKeyManager manages the persistent server-side RSA-2048 ADB identity key and self-signed
// X.509 client certificate stored under <dataDir>/adb/. Because the keypair is persisted across
// restarts, phones paired once via wireless ADB can reconnect via TLS 1.3 without re-scanning QR.
type AdbKeyManager struct {
	dir string

	mu             sync.RWMutex
	loaded         bool
	privKey        *rsa.PrivateKey
	certDER        []byte
	tlsCert        tls.Certificate
	androidPubText []byte // "<base64(524B RSAPublicKey)> phonemanager@server\x00"
	fingerprint    string
}

// NewAdbKeyManager constructs a persistent ADB key manager rooted at <dataDir>/adb.
func NewAdbKeyManager(dataDir string) *AdbKeyManager {
	if dataDir == "" {
		dataDir = "./data"
	}
	return &AdbKeyManager{
		dir: filepath.Join(dataDir, "adb"),
	}
}

func (m *AdbKeyManager) keyPath() string  { return filepath.Join(m.dir, "adbkey") }
func (m *AdbKeyManager) certPath() string { return filepath.Join(m.dir, "adbkey.cert") }

// EnsureLoaded lazily loads the persisted ADB keypair & X.509 certificate, or generates and persists
// a fresh RSA-2048 identity on first use.
func (m *AdbKeyManager) EnsureLoaded() error {
	m.mu.RLock()
	if m.loaded {
		m.mu.RUnlock()
		return nil
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loaded {
		return nil
	}

	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return fmt.Errorf("create adb key dir %s: %w", m.dir, err)
	}

	priv, err := m.loadPrivateKey()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("load adb private key: %w", err)
		}
		priv, err = rsa.GenerateKey(rand.Reader, adbKeyBits)
		if err != nil {
			return fmt.Errorf("generate rsa-2048 adb key: %w", err)
		}
		if err := m.savePrivateKey(priv); err != nil {
			return fmt.Errorf("persist adb private key: %w", err)
		}
	}

	certDER, err := m.loadValidCert(priv)
	if err != nil {
		certDER, err = generateAdbClientCert(priv)
		if err != nil {
			return fmt.Errorf("generate adb x509 cert: %w", err)
		}
		if err := m.saveCert(certDER); err != nil {
			return fmt.Errorf("persist adb x509 cert: %w", err)
		}
	}

	parsedCert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return fmt.Errorf("parse adb x509 cert: %w", err)
	}

	pubText, err := FormatAndroidRSAPublicKey(&priv.PublicKey, adbKeyComment)
	if err != nil {
		return fmt.Errorf("encode android rsa public key: %w", err)
	}

	sum := sha256.Sum256(certDER)

	m.privKey = priv
	m.certDER = certDER
	m.tlsCert = tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  priv,
		Leaf:        parsedCert,
	}
	m.androidPubText = pubText
	m.fingerprint = hex.EncodeToString(sum[:])
	m.loaded = true
	return nil
}

func (m *AdbKeyManager) loadPrivateKey() (*rsa.PrivateKey, error) {
	raw, err := os.ReadFile(m.keyPath())
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid PEM in adbkey")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("adbkey is not RSA")
		}
		if rsaKey.N.BitLen() != adbKeyBits {
			return nil, fmt.Errorf("unexpected adbkey modulus bits: %d", rsaKey.N.BitLen())
		}
		return rsaKey, nil
	}
	rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	if rsaKey.N.BitLen() != adbKeyBits {
		return nil, fmt.Errorf("unexpected adbkey modulus bits: %d", rsaKey.N.BitLen())
	}
	return rsaKey, nil
}

func (m *AdbKeyManager) savePrivateKey(priv *rsa.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	})
	return atomicWriteFile(m.keyPath(), pemBytes, 0o600)
}

func (m *AdbKeyManager) loadValidCert(priv *rsa.PrivateKey) ([]byte, error) {
	raw, err := os.ReadFile(m.certPath())
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid PEM in adbkey.cert")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	certPub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || certPub.N.Cmp(priv.N) != 0 || certPub.E != priv.E {
		return nil, errors.New("adbkey.cert public key mismatch")
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.Add(30*24*time.Hour).After(cert.NotAfter) {
		return nil, errors.New("adbkey.cert expired or expiring soon")
	}
	return block.Bytes, nil
}

func (m *AdbKeyManager) saveCert(certDER []byte) error {
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certDER,
	})
	return atomicWriteFile(m.certPath(), pemBytes, 0o644)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows fallback when destination already exists
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

func generateAdbClientCert(priv *rsa.PrivateKey) ([]byte, error) {
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Country:            []string{"US"},
			Organization:       []string{"PhoneManager"},
			OrganizationalUnit: []string{"ADB"},
			CommonName:         "PhoneManager ADB Client",
		},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.AddDate(30, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}
	return x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
}

// TLSCertificate returns the loaded persistent TLS client certificate for ADB TLS 1.3 connections.
func (m *AdbKeyManager) TLSCertificate() (tls.Certificate, error) {
	if err := m.EnsureLoaded(); err != nil {
		return tls.Certificate{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tlsCert, nil
}

// ClientTLSConfig returns a TLS 1.3 client configuration that unconditionally presents the
// persisted server ADB X.509 certificate via GetClientCertificate.
//
// Real Android adbd (packages/modules/adb/tls/adb_ca_list.cpp) sends a non-empty
// CertificateRequest.certificate_authorities (AcceptableCAs = synthetic "O=AOSP, CN=<pubkey_sha256>").
// When tls.Config only populates Certificates without GetClientCertificate, Go's crypto/tls checks
// cert.Leaf.RawIssuer against cri.AcceptableCAs, finds no match ("O=PhoneManager" != "O=AOSP"), and
// silently sends an empty Certificate{}, causing adbd to abort with "remote error: tls: unknown certificate".
func (m *AdbKeyManager) ClientTLSConfig() (*tls.Config, error) {
	cert, err := m.TLSCertificate()
	if err != nil {
		return nil, err
	}
	certCopy := tls.Certificate{
		Certificate: cert.Certificate,
		PrivateKey:  cert.PrivateKey,
		Leaf:        cert.Leaf,
	}
	return &tls.Config{
		GetClientCertificate: func(_ *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			c := certCopy
			return &c, nil
		},
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
	}, nil
}

// AndroidPublicKeyBytes returns the null-terminated Android ADB RSA public key string:
// "<base64(524-byte RSAPublicKey)> phonemanager@server\x00".
func (m *AdbKeyManager) AndroidPublicKeyBytes() ([]byte, error) {
	if err := m.EnsureLoaded(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]byte, len(m.androidPubText))
	copy(out, m.androidPubText)
	return out, nil
}

// PrivateKey returns the loaded persistent RSA-2048 private key.
func (m *AdbKeyManager) PrivateKey() (*rsa.PrivateKey, error) {
	if err := m.EnsureLoaded(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.privKey, nil
}

// Fingerprint returns the SHA-256 hex digest of the X.509 client certificate.
func (m *AdbKeyManager) Fingerprint() string {
	if err := m.EnsureLoaded(); err != nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fingerprint
}

// SignAdbToken signs a 20-byte legacy ADB A_AUTH token using PKCS#1 v1.5 with SHA-1 DigestInfo,
// matching AOSP RSA_sign(NID_sha1, token, 20, ...).
func (m *AdbKeyManager) SignAdbToken(token []byte) ([]byte, error) {
	if err := m.EnsureLoaded(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	priv := m.privKey
	m.mu.RUnlock()
	return rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA1, token)
}

// EncodeAndroidRSAPublicKey encodes a 2048-bit RSA public key into the exact 524-byte Android
// libcrypto_utils RSAPublicKey binary format:
//   - uint32 LE modulus_size_words = 64
//   - uint32 LE n0inv = -n^(-1) mod 2^32
//   - uint8[256] modulus (little-endian)
//   - uint8[256] rr = (2^2048)^2 mod n (little-endian)
//   - uint32 LE exponent (typically 65537)
func EncodeAndroidRSAPublicKey(pub *rsa.PublicKey) ([]byte, error) {
	if pub == nil || pub.N == nil {
		return nil, errors.New("nil rsa public key")
	}
	if pub.N.BitLen() > adbKeyBits || len(pub.N.Bytes()) > androidPubKeyModulusBytes {
		return nil, fmt.Errorf("rsa key size %d bits exceeds Android 2048-bit RSAPublicKey format", pub.N.BitLen())
	}

	// r32 = 2^32
	r32 := new(big.Int).Lsh(big.NewInt(1), 32)
	n0 := new(big.Int).Mod(pub.N, r32)
	inv := new(big.Int).ModInverse(n0, r32)
	if inv == nil {
		return nil, errors.New("rsa modulus is not invertible mod 2^32")
	}
	// n0inv = -n^(-1) mod 2^32 = (2^32 - inv) mod 2^32
	n0invBig := new(big.Int).Sub(r32, inv)
	n0invBig.Mod(n0invBig, r32)
	n0inv := uint32(n0invBig.Uint64())

	// rr = (2^2048)^2 mod n = 2^4096 mod n
	rr := new(big.Int).Exp(big.NewInt(2), big.NewInt(adbKeyBits*2), pub.N)

	buf := make([]byte, androidPubKeyStructSize)
	binary.LittleEndian.PutUint32(buf[0:4], androidPubKeyModulusWords)
	binary.LittleEndian.PutUint32(buf[4:8], n0inv)

	writeLittleEndianFixed(buf[8:8+androidPubKeyModulusBytes], pub.N)
	writeLittleEndianFixed(buf[8+androidPubKeyModulusBytes:8+2*androidPubKeyModulusBytes], rr)
	binary.LittleEndian.PutUint32(buf[8+2*androidPubKeyModulusBytes:androidPubKeyStructSize], uint32(pub.E))
	return buf, nil
}

// FormatAndroidRSAPublicKey encodes pub to the null-terminated Android ADB public key string:
// "<base64(RSAPublicKey)> <comment>\x00".
func FormatAndroidRSAPublicKey(pub *rsa.PublicKey, comment string) ([]byte, error) {
	bin, err := EncodeAndroidRSAPublicKey(pub)
	if err != nil {
		return nil, err
	}
	if comment == "" {
		comment = adbKeyComment
	}
	encoded := base64.StdEncoding.EncodeToString(bin)
	out := make([]byte, 0, len(encoded)+1+len(comment)+1)
	out = append(out, encoded...)
	out = append(out, ' ')
	out = append(out, comment...)
	out = append(out, 0x00)
	return out, nil
}

func writeLittleEndianFixed(dst []byte, v *big.Int) {
	be := make([]byte, len(dst))
	v.FillBytes(be)
	for i := range dst {
		dst[i] = be[len(be)-1-i]
	}
}

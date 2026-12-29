package remote

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/edwards25519"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/xtaci/smux"
)

func TestAdbKeyManagerPersistenceAndAndroidPubKeyFormat(t *testing.T) {
	dir := t.TempDir()
	km1 := NewAdbKeyManager(dir)
	if err := km1.EnsureLoaded(); err != nil {
		t.Fatalf("EnsureLoaded first init: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "adb", "adbkey")); err != nil {
		t.Fatalf("expected persisted adbkey: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "adb", "adbkey.cert")); err != nil {
		t.Fatalf("expected persisted adbkey.cert: %v", err)
	}

	pub1, err := km1.AndroidPublicKeyBytes()
	if err != nil {
		t.Fatalf("AndroidPublicKeyBytes: %v", err)
	}
	fp1 := km1.Fingerprint()

	// Reload from disk with a brand new manager -> MUST reuse exact same RSA key & cert!
	km2 := NewAdbKeyManager(dir)
	pub2, err := km2.AndroidPublicKeyBytes()
	if err != nil {
		t.Fatalf("reload AndroidPublicKeyBytes: %v", err)
	}
	if !bytes.Equal(pub1, pub2) {
		t.Fatalf("persisted ADB public key changed across reload")
	}
	if km2.Fingerprint() != fp1 || fp1 == "" {
		t.Fatalf("persisted ADB cert fingerprint mismatch: %q vs %q", fp1, km2.Fingerprint())
	}

	// Verify exact Android RSAPublicKey 524-byte struct fields
	if len(pub1) == 0 || pub1[len(pub1)-1] != 0x00 {
		t.Fatalf("expected NUL-terminated Android public key text")
	}
	pubStr := string(pub1[:len(pub1)-1])
	parts := strings.SplitN(pubStr, " ", 2)
	if len(parts) != 2 || parts[1] != "phonemanager@server" {
		t.Fatalf("unexpected pubkey comment format: %q", pubStr)
	}
	rawStruct, err := base64.StdEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("base64 decode Android RSAPublicKey: %v", err)
	}
	if len(rawStruct) != 524 {
		t.Fatalf("expected 524-byte RSAPublicKey struct, got %d", len(rawStruct))
	}

	words := binary.LittleEndian.Uint32(rawStruct[0:4])
	n0inv := binary.LittleEndian.Uint32(rawStruct[4:8])
	exp := binary.LittleEndian.Uint32(rawStruct[520:524])
	if words != 64 {
		t.Fatalf("expected modulus_size_words=64, got %d", words)
	}
	if exp != 65537 {
		t.Fatalf("expected exponent=65537, got %d", exp)
	}

	priv, err := km2.PrivateKey()
	if err != nil {
		t.Fatalf("PrivateKey: %v", err)
	}

	// Verify little-endian modulus & Montgomery constants n0inv, rr
	modLE := rawStruct[8 : 8+256]
	modBE := make([]byte, 256)
	for i := range modBE {
		modBE[i] = modLE[255-i]
	}
	parsedN := new(big.Int).SetBytes(modBE)
	if parsedN.Cmp(priv.N) != 0 {
		t.Fatalf("decoded RSAPublicKey modulus mismatch")
	}
	n0 := uint32(new(big.Int).And(priv.N, big.NewInt(0xffffffff)).Uint64())
	if n0*n0inv != 0xffffffff {
		t.Fatalf("expected n0*n0inv == -1 mod 2^32 (0xffffffff), got 0x%08x", n0*n0inv)
	}

	rrLE := rawStruct[8+256 : 8+512]
	rrBE := make([]byte, 256)
	for i := range rrBE {
		rrBE[i] = rrLE[255-i]
	}
	parsedRR := new(big.Int).SetBytes(rrBE)
	wantRR := new(big.Int).Exp(big.NewInt(2), big.NewInt(4096), priv.N)
	if parsedRR.Cmp(wantRR) != 0 {
		t.Fatalf("decoded Montgomery rr mismatch")
	}

	// Verify legacy ADB A_AUTH SHA-1 token signing
	token := make([]byte, 20)
	_, _ = rand.Read(token)
	sig, err := km2.SignAdbToken(token)
	if err != nil {
		t.Fatalf("SignAdbToken: %v", err)
	}
	if err := rsa.VerifyPKCS1v15(&priv.PublicKey, crypto.SHA1, token, sig); err != nil {
		t.Fatalf("VerifyPKCS1v15 failed: %v", err)
	}
}

func TestBoringSSLSpake2RoundTripAndAES128GCM(t *testing.T) {
	password := []byte("482910-plus-64-bytes-tls-exported-keying-material-0123456789abcdef")

	alice, err := NewAdbPairingSpake2(Spake2RoleAlice)
	if err != nil {
		t.Fatalf("new alice: %v", err)
	}
	bob, err := NewAdbPairingSpake2(Spake2RoleBob)
	if err != nil {
		t.Fatalf("new bob: %v", err)
	}

	aliceMsg, err := alice.GenerateMsg(password)
	if err != nil {
		t.Fatalf("alice GenerateMsg: %v", err)
	}
	bobMsg, err := bob.GenerateMsg(password)
	if err != nil {
		t.Fatalf("bob GenerateMsg: %v", err)
	}
	if len(aliceMsg) != 32 || len(bobMsg) != 32 {
		t.Fatalf("unexpected SPAKE2 message lengths: alice=%d bob=%d", len(aliceMsg), len(bobMsg))
	}

	// Verify both Alice and Bob's outgoing messages are valid Ed25519 points in the prime-order subgroup
	// (zero torsion component, matching BoringSSL's password_scalar_hack mitigation for CVE-2017-15423).
	for name, raw := range map[string][]byte{"alice": aliceMsg, "bob": bobMsg} {
		pt, err := edwards25519.NewIdentityPoint().SetBytes(raw)
		if err != nil {
			t.Fatalf("%s message is not a valid Ed25519 point: %v", name, err)
		}
		// Multiply by 8 and 8^-1 mod L: must equal the original point iff torsion component is 0!
		roundTrip := edwards25519.NewIdentityPoint().ScalarMult(spake2Inv8,
			edwards25519.NewIdentityPoint().MultByCofactor(pt))
		if roundTrip.Equal(pt) != 1 {
			t.Fatalf("%s outgoing SPAKE2 message contains non-zero torsion component!", name)
		}
	}

	aliceKey, err := alice.ProcessMsg(bobMsg)
	if err != nil {
		t.Fatalf("alice ProcessMsg: %v", err)
	}
	bobKey, err := bob.ProcessMsg(aliceMsg)
	if err != nil {
		t.Fatalf("bob ProcessMsg: %v", err)
	}
	if len(aliceKey) != 64 || !bytes.Equal(aliceKey, bobKey) {
		t.Fatalf("SPAKE2 shared keys mismatch: len(alice)=%d len(bob)=%d", len(aliceKey), len(bobKey))
	}

	// Verify AES-128-GCM counter-nonce cipher across multiple sequential messages
	aliceCipher, err := NewAdbPairingCipher(aliceKey)
	if err != nil {
		t.Fatalf("alice cipher: %v", err)
	}
	bobCipher, err := NewAdbPairingCipher(bobKey)
	if err != nil {
		t.Fatalf("bob cipher: %v", err)
	}

	for i := 0; i < 3; i++ {
		plain := []byte("PeerInfo payload round " + string(rune('A'+i)))
		ct, err := aliceCipher.Encrypt(plain)
		if err != nil {
			t.Fatalf("encrypt round %d: %v", i, err)
		}
		got, err := bobCipher.Decrypt(ct)
		if err != nil {
			t.Fatalf("decrypt round %d: %v", i, err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("decrypted plaintext mismatch on round %d", i)
		}
	}

	// Wrong password MUST produce mismatching keys and fail AES-GCM decryption
	aliceWrong, _ := NewAdbPairingSpake2(Spake2RoleAlice)
	bobWrong, _ := NewAdbPairingSpake2(Spake2RoleBob)
	am, _ := aliceWrong.GenerateMsg([]byte("111111"))
	bm, _ := bobWrong.GenerateMsg([]byte("999999"))
	ak, _ := aliceWrong.ProcessMsg(bm)
	bk, _ := bobWrong.ProcessMsg(am)
	if bytes.Equal(ak, bk) {
		t.Fatalf("mismatched passwords unexpectedly produced identical SPAKE2 keys")
	}
	ac, _ := NewAdbPairingCipher(ak)
	bc, _ := NewAdbPairingCipher(bk)
	ct, _ := ac.Encrypt([]byte("secret"))
	if _, err := bc.Decrypt(ct); err == nil {
		t.Fatalf("expected AEAD decryption failure for wrong password")
	}
}

func TestFullPairingConnectionOverTLS13Pipe(t *testing.T) {
	clientKM := NewAdbKeyManager(t.TempDir())
	serverKM := NewAdbKeyManager(t.TempDir())
	serverCert, err := serverKM.TLSCertificate()
	if err != nil {
		t.Fatalf("server cert: %v", err)
	}
	wantPubBytes, err := clientKM.AndroidPublicKeyBytes()
	if err != nil {
		t.Fatalf("client pubkey: %v", err)
	}
	wantPub := strings.TrimRight(string(wantPubBytes), "\x00")
	const wantGUID = "adb-hyperos3-phone-guid-2026"
	const pairingCode = "654321"

	// 1. Successful pairing over TLS 1.3 net.Pipe
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		gotPubByServer string
		serverErr      error
		wg             sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer c2.Close()
		gotPubByServer, serverErr = HandlePairingServerOverConn(ctx, c2, pairingCode, serverCert, wantGUID)
	}()

	gotGUID, clientErr := PairOverConn(ctx, c1, pairingCode, clientKM)
	_ = c1.Close()
	wg.Wait()

	if clientErr != nil {
		t.Fatalf("PairOverConn client failed: %v", clientErr)
	}
	if serverErr != nil {
		t.Fatalf("HandlePairingServerOverConn server failed: %v", serverErr)
	}
	if gotGUID != wantGUID {
		t.Fatalf("expected peer GUID %q, got %q", wantGUID, gotGUID)
	}
	if gotPubByServer != wantPub {
		t.Fatalf("server received unexpected RSA pubkey: got %q, want %q", gotPubByServer, wantPub)
	}

	// 2. Mismatched password MUST fail cleanly
	c3, c4 := net.Pipe()
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer c4.Close()
		_, serverErr = HandlePairingServerOverConn(ctx, c4, "000000", serverCert, wantGUID)
	}()
	_, clientErr = PairOverConn(ctx, c3, "999999", clientKM)
	_ = c3.Close()
	wg.Wait()
	if clientErr == nil && serverErr == nil {
		t.Fatalf("expected pairing failure on wrong pairing code")
	}
}

var (
	syntheticAospCAOnce sync.Once
	syntheticAospCAPool *x509.CertPool
)

// buildSyntheticAospClientCAs constructs a non-empty x509.CertPool with "O=AOSP, CN=synthetic-adb-ca",
// reproducing Android adbd's packages/modules/adb/tls/adb_ca_list.cpp CertificateRequest.certificate_authorities
// that previously caused Go's default tls.Config.Certificates selector to send zero client certs.
func buildSyntheticAospClientCAs(t *testing.T) *x509.CertPool {
	t.Helper()
	syntheticAospCAOnce.Do(func() {
		caPriv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generate synthetic AOSP CA key: %v", err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject: pkix.Name{
				Organization: []string{"AOSP"},
				CommonName:   "synthetic-adb-ca-0123456789abcdef",
			},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caPriv.PublicKey, caPriv)
		if err != nil {
			t.Fatalf("create synthetic AOSP CA cert: %v", err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse synthetic AOSP CA cert: %v", err)
		}
		pool := x509.NewCertPool()
		pool.AddCert(cert)
		syntheticAospCAPool = pool
	})
	return syntheticAospCAPool
}

// mockAdbdSTLS simulates an Android 11+ adbd daemon speaking CNXN -> STLS -> TLS 1.3 (verifying client cert
// while advertising non-matching synthetic O=AOSP AcceptableCAs like real Android adbd!) -> CNXN,
// plus shell:<cmd> and tcpip:5555 streams.
func runMockAdbdSTLS(t *testing.T, conn net.Conn, serverCert tls.Certificate, expectedClientPub *rsa.PublicKey, shellHandler func(cmd string) string) {
	t.Helper()
	runMockAdbdSTLSWithVerify(t, conn, serverCert, func(cs tls.ConnectionState) error {
		if expectedClientPub == nil {
			return nil
		}
		if len(cs.PeerCertificates) == 0 {
			return errors.New("client sent empty certificate chain")
		}
		gotPub, ok := cs.PeerCertificates[0].PublicKey.(*rsa.PublicKey)
		if !ok || gotPub.N.Cmp(expectedClientPub.N) != 0 {
			return errors.New("unknown client certificate public key")
		}
		return nil
	}, shellHandler)
}

func runMockAdbdSTLSWithVerify(t *testing.T, conn net.Conn, serverCert tls.Certificate, verifyFn func(tls.ConnectionState) error, shellHandler func(cmd string) string) {
	t.Helper()
	defer conn.Close()

	// 1. Read client's initial CNXN
	pkt, _, err := readAdbPacket(conn)
	if err != nil {
		return
	}
	if pkt.Command != AdbCmdCNXN {
		return
	}

	// 2. Request STLS upgrade
	if err := writeAdbPacket(conn, AdbPacket{
		Command: AdbCmdSTLS,
		Arg0:    AdbSTLSVersion,
		Arg1:    0,
	}); err != nil {
		return
	}

	// 3. Wait for client's STLS ack
	ack, _, err := readAdbPacket(conn)
	if err != nil || ack.Command != AdbCmdSTLS {
		return
	}

	// 4. TLS 1.3 server handshake requiring client certificate AND advertising non-matching O=AOSP ClientCAs
	tlsConn := tls.Server(conn, &tls.Config{
		Certificates:     []tls.Certificate{serverCert},
		MinVersion:       tls.VersionTLS13,
		ClientAuth:       tls.RequireAnyClientCert,
		ClientCAs:        buildSyntheticAospClientCAs(t),
		VerifyConnection: verifyFn,
	})
	if err := tlsConn.Handshake(); err != nil {
		return
	}

	// 5. Immediately send device CNXN over encrypted TLS 1.3 stream (AOSP adbd behavior)
	if err := writeAdbPacket(tlsConn, AdbPacket{
		Command: AdbCmdCNXN,
		Arg0:    AdbProtocolVersion,
		Arg1:    AdbMaxPayload,
		Payload: []byte("device::ro.product.model=HyperOS3;\x00"),
	}); err != nil {
		return
	}

	serveMockAdbStreams(tlsConn, shellHandler)
}

func runMockAdbdPlaintext(conn net.Conn, shellHandler func(cmd string) string) {
	defer conn.Close()
	pkt, _, err := readAdbPacket(conn)
	if err != nil || pkt.Command != AdbCmdCNXN {
		return
	}
	if err := writeAdbPacket(conn, AdbPacket{
		Command: AdbCmdCNXN,
		Arg0:    AdbProtocolVersion,
		Arg1:    AdbMaxPayload,
		Payload: []byte("device::ro.product.model=Legacy5555;\x00"),
	}); err != nil {
		return
	}
	serveMockAdbStreams(conn, shellHandler)
}

func serveMockAdbStreams(conn net.Conn, shellHandler func(cmd string) string) {
	var nextRemoteID uint32 = 100
	for {
		pkt, _, err := readAdbPacket(conn)
		if err != nil {
			return
		}
		if pkt.Command != AdbCmdOPEN {
			continue
		}
		localID := pkt.Arg0
		nextRemoteID++
		remoteID := nextRemoteID
		service := strings.TrimRight(string(pkt.Payload), "\x00")

		if err := writeAdbPacket(conn, AdbPacket{
			Command: AdbCmdOKAY,
			Arg0:    remoteID,
			Arg1:    localID,
		}); err != nil {
			return
		}

		var reply string
		if strings.HasPrefix(service, "shell:") {
			cmd := strings.TrimPrefix(service, "shell:")
			if shellHandler != nil {
				reply = shellHandler(cmd)
			}
		} else if strings.HasPrefix(service, "tcpip:") {
			reply = "restarting in TCP mode port: " + strings.TrimPrefix(service, "tcpip:") + "\n"
		}

		if reply != "" {
			if err := writeAdbPacket(conn, AdbPacket{
				Command: AdbCmdWRTE,
				Arg0:    remoteID,
				Arg1:    localID,
				Payload: []byte(reply),
			}); err != nil {
				return
			}
			// Wait for client OKAY ack
			_, _, _ = readAdbPacket(conn)
		}
		_ = writeAdbPacket(conn, AdbPacket{
			Command: AdbCmdCLSE,
			Arg0:    remoteID,
			Arg1:    localID,
		})
	}
}

func TestAutoSetupHyperOSSecuritySettingsDetectionAndSwitchTcpip(t *testing.T) {
	prevWait := tcpipSwitchWaitDuration
	tcpipSwitchWaitDuration = 5 * time.Millisecond
	defer func() { tcpipSwitchWaitDuration = prevWait }()

	clientKM := NewAdbKeyManager(t.TempDir())
	serverKM := NewAdbKeyManager(t.TempDir())
	serverCert, _ := serverKM.TLSCertificate()
	clientPriv, _ := clientKM.PrivateKey()

	c1, c2 := net.Pipe()
	var executed []string
	var mu sync.Mutex
	go runMockAdbdSTLS(t, c2, serverCert, &clientPriv.PublicKey, func(cmd string) string {
		mu.Lock()
		executed = append(executed, cmd)
		mu.Unlock()
		switch {
		case strings.HasPrefix(cmd, "pm grant "):
			return "java.lang.SecurityException: Granting permission requires USB debugging (Security settings) to be enabled"
		case strings.HasPrefix(cmd, "dumpsys deviceidle whitelist"):
			return "Added: com.mcms.phonemanager.agent"
		case strings.HasPrefix(cmd, "appops set "):
			return ""
		case strings.HasPrefix(cmd, "ime enable "):
			return "Input method com.mcms.phonemanager.agent/.ime.AgentInputMethodService: now enabled"
		case strings.HasPrefix(cmd, "settings get secure enabled_accessibility_services"):
			return "com.existing/.Svc"
		case strings.HasPrefix(cmd, "settings put secure enabled_accessibility_services"):
			return "java.lang.SecurityException: Operation not allowed without USB debugging (Security settings)"
		default:
			return ""
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := ConnectAdb(ctx, c1, clientKM)
	if err != nil {
		t.Fatalf("ConnectAdb over STLS failed: %v", err)
	}
	defer client.Close()

	if client.Mode != "tls" {
		t.Fatalf("expected client.Mode=tls, got %q", client.Mode)
	}
	if !strings.Contains(client.DeviceBanner, "HyperOS3") {
		t.Fatalf("unexpected device banner: %q", client.DeviceBanner)
	}

	res := RunAutoSetup(ctx, client, true, true, 41235)
	if !res.OK {
		t.Fatalf("expected res.OK=true, got false")
	}
	if !res.SecuritySettingsBlocked {
		t.Fatalf("expected SecuritySettingsBlocked=true when HyperOS returns SecurityException")
	}
	if res.FinalAdbPort != 5555 || res.AdbdMode != "tcpip" {
		t.Fatalf("expected tcpip:5555 switch to still run and succeed, got port=%d mode=%q", res.FinalAdbPort, res.AdbdMode)
	}

	var sawWarning, sawDozeOK, sawTcpipOK bool
	for _, step := range res.PermissionSteps {
		if step.Warning && !step.OK && strings.Contains(step.Detail, "安全设置") {
			sawWarning = true
		}
		if strings.Contains(step.Name, "Doze") && step.OK {
			sawDozeOK = true
		}
		if strings.Contains(step.Name, "5555") && step.OK {
			sawTcpipOK = true
		}
	}
	if !sawWarning || !sawDozeOK || !sawTcpipOK {
		t.Fatalf("unexpected auto-setup steps: %+v", res.PermissionSteps)
	}

	// Verify existing accessibility service was preserved when building settings put command
	mu.Lock()
	foundMerged := false
	for _, cmd := range executed {
		if strings.Contains(cmd, "com.existing/.Svc:"+agentAccessibilityServiceName) {
			foundMerged = true
		}
	}
	mu.Unlock()
	if !foundMerged {
		t.Fatalf("expected settings put to append agent service to existing com.existing/.Svc, executed=%v", executed)
	}
}

func TestWebAdbGatewayAdaptiveSTLSAndPlaintext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "webadb_gw.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID: "gw-hyperos-001",
		Name:       "HyperOS-Test",
		Status:     1,
		AdbdPort:   5555,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()

	keyMgr := NewAdbKeyManager(t.TempDir())
	clientPriv, _ := keyMgr.PrivateKey()
	wirelessMgr := NewWirelessAdbManager(st.DB, hub, keyMgr)
	gw := NewWebAdbGateway(st.DB, hub)
	gw.SetWirelessManager(wirelessMgr)

	serverKM := NewAdbKeyManager(t.TempDir())
	phoneCert, _ := serverKM.TLSCertificate()

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	r.GET("/webadb/ws", func(c *gin.Context) {
		gw.ServeWS(c, &dev, 1, "admin")
	})

	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	// Connect mock Agent Smux v2 client serving LOCAL_ADB streams:
	//   - port 5556: plaintext mock adbd
	//   - port 5555: refused (tests fallback to cached TLS port 41235!)
	//   - port 41235: STLS (TLS 1.3 mutual cert) mock adbd
	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				if hdr[0] != tunnel.StreamLocalADB {
					_ = s.Close()
					return
				}
				port := binary.BigEndian.Uint16(hdr[1:3])
				switch port {
				case 5556:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					runMockAdbdPlaintext(s, nil)
				case 41235:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					runMockAdbdSTLS(t, s, phoneCert, &clientPriv.PublicKey, nil)
				default:
					_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
					_ = s.Close()
				}
			}(stream)
		}
	}()

	time.Sleep(100 * time.Millisecond)

	// Subtest 1: Plaintext ADB passthrough (also verify header/payload split across 2 WS frames!)
	t.Run("PlaintextPassthroughFragmentedCNXN", func(t *testing.T) {
		ws, _, err := websocket.DefaultDialer.Dial(wsBase+"/webadb/ws?port=5556", nil)
		if err != nil {
			t.Fatalf("dial plaintext webadb ws: %v", err)
		}
		defer ws.Close()

		cnxn := encodeAdbPacket(AdbPacket{
			Command: AdbCmdCNXN,
			Arg0:    AdbProtocolVersion,
			Arg1:    AdbMaxPayload,
			Payload: []byte("host::\x00"),
		})
		// Split header & payload into two separate WS frames like @yume-chan/adb does
		if err := ws.WriteMessage(websocket.BinaryMessage, cnxn[:24]); err != nil {
			t.Fatalf("write cnxn header: %v", err)
		}
		if err := ws.WriteMessage(websocket.BinaryMessage, cnxn[24:]); err != nil {
			t.Fatalf("write cnxn payload: %v", err)
		}

		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, msg, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read plaintext CNXN reply: %v", err)
		}
		if !strings.Contains(string(msg), "Legacy5555") {
			t.Fatalf("expected Legacy5555 CNXN reply, got %q", string(msg))
		}
	})

	// Subtest 2: STLS transparent TLS 1.3 decryption + automatic fallback from 5555 -> cached adbdTlsPort 41235!
	t.Run("STLSTransparentDecryptionWithCachedTlsPortFallback", func(t *testing.T) {
		wirelessMgr.UpdateHeartbeatEndpoint(dev.ID, 5555, 41235, "tls", true)

		ws, _, err := websocket.DefaultDialer.Dial(wsBase+"/webadb/ws?port=5555", nil)
		if err != nil {
			t.Fatalf("dial stls fallback webadb ws: %v", err)
		}
		defer ws.Close()

		cnxn := encodeAdbPacket(AdbPacket{
			Command: AdbCmdCNXN,
			Arg0:    AdbProtocolVersion,
			Arg1:    AdbMaxPayload,
			Payload: []byte("host::\x00"),
		})
		if err := ws.WriteMessage(websocket.BinaryMessage, cnxn); err != nil {
			t.Fatalf("write cnxn: %v", err)
		}

		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, msg, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read decrypted CNXN reply over STLS: %v", err)
		}
		if len(msg) < AdbHeaderSize {
			t.Fatalf("short reply from STLS gateway: %d bytes", len(msg))
		}
		cmd := binary.LittleEndian.Uint32(msg[0:4])
		if cmd != AdbCmdCNXN {
			t.Fatalf("browser expected decrypted A_CNXN (0x%08x), got 0x%08x", AdbCmdCNXN, cmd)
		}
		if !strings.Contains(string(msg[AdbHeaderSize:]), "HyperOS3") {
			t.Fatalf("expected HyperOS3 banner in decrypted CNXN, got %q", string(msg[AdbHeaderSize:]))
		}
	})
}

func TestQRPairSessionEndToEndFlow(t *testing.T) {
	prevWait := tcpipSwitchWaitDuration
	tcpipSwitchWaitDuration = 5 * time.Millisecond
	defer func() { tcpipSwitchWaitDuration = prevWait }()

	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "qr_pair_e2e.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID: "qr-e2e-dev-001",
		Name:       "Xiaomi-HyperOS3",
		Status:     1,
		AdbdPort:   0,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()

	keyMgr := NewAdbKeyManager(t.TempDir())
	clientPriv, _ := keyMgr.PrivateKey()
	wirelessMgr := NewWirelessAdbManager(st.DB, hub, keyMgr)
	hub.OnWirelessAdbDiscovered = wirelessMgr.HandleWirelessDiscovered

	phoneKM := NewAdbKeyManager(t.TempDir())
	phoneCert, _ := phoneKM.TLSCertificate()

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	ctrlStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open ctrl stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	var (
		pairPasswordMu sync.Mutex
		pairPassword   string
		gotStartCmd    = make(chan map[string]any, 4)
		gotStopCmd     = make(chan string, 4)
	)

	// Mock Agent control loop
	go func() {
		for {
			msg, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			if msg.Type == tunnel.MsgCommand {
				var body struct {
					CommandType string         `json:"commandType"`
					Payload     map[string]any `json:"payload"`
				}
				_ = json.Unmarshal(msg.Payload, &body)
				if body.CommandType == "start_wireless_adb_pair_watch" {
					gotStartCmd <- body.Payload
				} else if body.CommandType == "stop_wireless_adb_pair_watch" {
					if sid, ok := body.Payload["sessionId"].(string); ok {
						gotStopCmd <- sid
					}
				}
			}
		}
	}()

	// Mock Agent LOCAL_ADB acceptor: 37777=pairing server (Bob), 41235=STLS adbd
	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				port := binary.BigEndian.Uint16(hdr[1:3])
				switch port {
				case 37777:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					pairPasswordMu.Lock()
					pwd := pairPassword
					pairPasswordMu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					_, _ = HandlePairingServerOverConn(ctx, s, pwd, phoneCert, "mock-phone-guid")
					cancel()
					_ = s.Close()
				case 41235:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					runMockAdbdSTLS(t, s, phoneCert, &clientPriv.PublicKey, func(cmd string) string {
						return ""
					})
				default:
					_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
					_ = s.Close()
				}
			}(stream)
		}
	}()

	time.Sleep(100 * time.Millisecond)

	// 1. Create QR pair session
	sess, err := wirelessMgr.CreatePairSession(&dev, CreatePairSessionOptions{
		AutoGrantPermissions: true,
		AutoSwitchTcpip5555:  true,
		OpenSettings:         true,
	})
	if err != nil {
		t.Fatalf("CreatePairSession: %v", err)
	}
	if sess.Status != PairStatusWaitingScan {
		t.Fatalf("expected waiting_scan, got %q", sess.Status)
	}
	wantQR := "WIFI:T:ADB;S:" + sess.ServiceName + ";P:" + sess.Password + ";;"
	if sess.QRContent != wantQR {
		t.Fatalf("unexpected qrContent %q (want %q)", sess.QRContent, wantQR)
	}

	pairPasswordMu.Lock()
	pairPassword = sess.Password
	pairPasswordMu.Unlock()

	// 2. Verify Agent received start_wireless_adb_pair_watch
	select {
	case payload := <-gotStartCmd:
		if payload["sessionId"] != sess.SessionID || payload["serviceName"] != sess.ServiceName || payload["openSettings"] != true {
			t.Fatalf("unexpected start_wireless_adb_pair_watch payload: %+v", payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for start_wireless_adb_pair_watch")
	}

	// 3. Mock Agent reports adb_wireless_discovered over Smux 0x03
	discPayload, _ := json.Marshal(map[string]any{
		"sessionId":   sess.SessionID,
		"serviceType": "pairing",
		"serviceName": sess.ServiceName,
		"host":        "127.0.0.1",
		"port":        37777,
		"pairingPort": 37777,
		"connectPort": 41235,
	})
	if err := tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgAdbWirelessDiscovered,
		Ts:      time.Now().UnixMilli(),
		Payload: discPayload,
	}); err != nil {
		t.Fatalf("send adb_wireless_discovered: %v", err)
	}

	// 4. Poll GetSession until ready
	deadline := time.Now().Add(10 * time.Second)
	var finalSess *WirelessAdbPairSession
	for time.Now().Before(deadline) {
		cur, ok := wirelessMgr.GetSession(dev.ID, sess.SessionID)
		if !ok {
			t.Fatalf("session disappeared")
		}
		if cur.Status == PairStatusReady || cur.Status == PairStatusFailed {
			finalSess = cur
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalSess == nil {
		t.Fatalf("timed out waiting for QR pair session completion")
	}
	if finalSess.Status != PairStatusReady {
		t.Fatalf("expected status=ready, got %q (message=%q)", finalSess.Status, finalSess.Message)
	}
	if finalSess.FinalAdbPort != 5555 {
		t.Fatalf("expected finalAdbPort=5555, got %d", finalSess.FinalAdbPort)
	}
	if len(finalSess.PermissionSteps) < 6 {
		t.Fatalf("expected >= 6 auto-setup steps, got %d: %+v", len(finalSess.PermissionSteps), finalSess.PermissionSteps)
	}

	// 5. Verify DB device.adbd_port updated to 5555 & Agent received stop_wireless_adb_pair_watch
	var reloaded model.Device
	if err := st.DB.First(&reloaded, dev.ID).Error; err != nil {
		t.Fatalf("reload device: %v", err)
	}
	if reloaded.AdbdPort != 5555 || !reloaded.AdbdListening {
		t.Fatalf("expected DB adbd_port=5555 adbd_listening=true, got port=%d listening=%v", reloaded.AdbdPort, reloaded.AdbdListening)
	}
	select {
	case sid := <-gotStopCmd:
		if sid != sess.SessionID {
			t.Fatalf("unexpected stop_wireless_adb_pair_watch sessionId %q", sid)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected stop_wireless_adb_pair_watch after pairing finished")
	}

	// Sanity check: avoid unused import error if errors package wasn't hit directly
	_ = errors.New
}

func TestRunAutoSetupExplicitPort5555FallsBackToCachedTlsPort(t *testing.T) {
	prevWait := tcpipSwitchWaitDuration
	tcpipSwitchWaitDuration = 5 * time.Millisecond
	defer func() { tcpipSwitchWaitDuration = prevWait }()

	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "autosetup_fallback.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID: "autosetup-fallback-dev-001",
		Name:       "HyperOS-Fallback",
		Status:     1,
		AdbdPort:   5555,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()

	keyMgr := NewAdbKeyManager(t.TempDir())
	clientPriv, _ := keyMgr.PrivateKey()
	wirelessMgr := NewWirelessAdbManager(st.DB, hub, keyMgr)
	wirelessMgr.UpdateHeartbeatEndpoint(dev.ID, 5555, 41235, "tls", true)

	// Verify candidateConnectPorts preserves explicit 5555 first AND appends cached TLS fallback 41235
	cands := wirelessMgr.candidateConnectPorts(&dev, 5555)
	if len(cands) < 2 || cands[0] != 5555 || cands[1] != 41235 {
		t.Fatalf("expected candidateConnectPorts=[5555 41235 ...], got %v", cands)
	}

	phoneKM := NewAdbKeyManager(t.TempDir())
	phoneCert, _ := phoneKM.TLSCertificate()

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	// Mock Agent: reject 5555, accept cached dynamic TLS port 41235
	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				port := binary.BigEndian.Uint16(hdr[1:3])
				if port == 41235 {
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					runMockAdbdSTLS(t, s, phoneCert, &clientPriv.PublicKey, func(cmd string) string { return "" })
					return
				}
				_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
				_ = s.Close()
			}(stream)
		}
	}()

	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := wirelessMgr.RunAutoSetupOnDevice(ctx, &dev, AutoSetupOptions{
		Port:             5555, // Explicit default port from UI
		GrantPermissions: true,
		SwitchTcpip5555:  true,
	})
	if err != nil {
		t.Fatalf("RunAutoSetupOnDevice with explicit port=5555 fallback failed: %v", err)
	}
	if !res.OK || res.FinalAdbPort != 5555 || res.AdbdMode != "tcpip" {
		t.Fatalf("unexpected auto-setup result after fallback: %+v", res)
	}
}

func TestPairByCodeDiscoversFreshConnectPortEvenWithStaleCachedTlsPort(t *testing.T) {
	prevWait := tcpipSwitchWaitDuration
	tcpipSwitchWaitDuration = 5 * time.Millisecond
	defer func() { tcpipSwitchWaitDuration = prevWait }()

	prevDiscWait := connectPortDiscoverWait
	connectPortDiscoverWait = 2 * time.Second
	defer func() { connectPortDiscoverWait = prevDiscWait }()

	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "paircode_stale_cache.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID: "paircode-stale-dev-001",
		Name:       "HyperOS-StaleCache",
		Status:     1,
		AdbdPort:   39999,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()

	keyMgr := NewAdbKeyManager(t.TempDir())
	clientPriv, _ := keyMgr.PrivateKey()
	wirelessMgr := NewWirelessAdbManager(st.DB, hub, keyMgr)
	hub.OnWirelessAdbDiscovered = wirelessMgr.HandleWirelessDiscovered

	// Seed a STALE cached TLS port (39999) from before the phone toggled Wireless Debugging off/on!
	wirelessMgr.UpdateHeartbeatEndpoint(dev.ID, 39999, 39999, "tls", true)

	phoneKM := NewAdbKeyManager(t.TempDir())
	phoneCert, _ := phoneKM.TLSCertificate()

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	ctrlStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open ctrl stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	watchRequested := make(chan string, 2)
	go func() {
		for {
			msg, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			if msg.Type == tunnel.MsgCommand {
				var body struct {
					CommandType string         `json:"commandType"`
					Payload     map[string]any `json:"payload"`
				}
				_ = json.Unmarshal(msg.Payload, &body)
				if body.CommandType == "start_wireless_adb_pair_watch" {
					sid, _ := body.Payload["sessionId"].(string)
					watchRequested <- sid
					// Emit fresh _adb-tls-connect._tcp port 42889 (replacing stale 39999)
					discPayload, _ := json.Marshal(map[string]any{
						"sessionId":   sid,
						"serviceType": "connect",
						"serviceName": "adb-fresh-connect",
						"host":        "127.0.0.1",
						"port":        42889,
						"connectPort": 42889,
					})
					_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
						Type:    tunnel.MsgAdbWirelessDiscovered,
						Ts:      time.Now().UnixMilli(),
						Payload: discPayload,
					})
				}
			}
		}
	}()

	// Mock Agent LOCAL_ADB: 37889=pairing server, 42889=fresh STLS adbd, 39999(stale)=refused
	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				port := binary.BigEndian.Uint16(hdr[1:3])
				switch port {
				case 37889:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					_, _ = HandlePairingServerOverConn(ctx, s, "135790", phoneCert, "fresh-phone-guid")
					cancel()
					_ = s.Close()
				case 42889:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					runMockAdbdSTLS(t, s, phoneCert, &clientPriv.PublicKey, func(cmd string) string { return "" })
				default:
					_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
					_ = s.Close()
				}
			}(stream)
		}
	}()

	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := wirelessMgr.PairByCode(ctx, &dev, PairByCodeOptions{
		PairingPort:          37889,
		PairingCode:          "135790",
		ConnectPort:          0, // Not provided; stale 39999 is cached, fresh 42889 must be discovered!
		AutoGrantPermissions: true,
		AutoSwitchTcpip5555:  true,
	})
	if err != nil {
		t.Fatalf("PairByCode failed: %v", err)
	}
	select {
	case <-watchRequested:
	default:
		t.Fatalf("expected PairByCode to trigger start_wireless_adb_pair_watch even when stale tlsPort was cached")
	}
	if sess.Status != PairStatusReady || sess.ConnectPort != 42889 || sess.FinalAdbPort != 5555 {
		t.Fatalf("expected ready with fresh connectPort=42889 and finalAdbPort=5555, got %+v", sess)
	}
}

func TestSTLSWithNonMatchingAcceptableCAs(t *testing.T) {
	clientKM := NewAdbKeyManager(t.TempDir())
	serverKM := NewAdbKeyManager(t.TempDir())
	serverCert, _ := serverKM.TLSCertificate()
	clientPriv, _ := clientKM.PrivateKey()

	// 1. Prove the bug exists with plain Certificates (Go filters out O=PhoneManager against O=AOSP AcceptableCAs)
	rawCert, _ := clientKM.TLSCertificate()
	p1, p2 := net.Pipe()
	serverPeerCount := make(chan int, 1)
	go func() {
		defer p2.Close()
		srv := tls.Server(p2, &tls.Config{
			Certificates: []tls.Certificate{serverCert},
			MinVersion:   tls.VersionTLS13,
			ClientAuth:   tls.RequestClientCert,
			ClientCAs:    buildSyntheticAospClientCAs(t),
		})
		if err := srv.Handshake(); err == nil {
			serverPeerCount <- len(srv.ConnectionState().PeerCertificates)
		} else {
			serverPeerCount <- -1
		}
	}()
	legacyCli := tls.Client(p1, &tls.Config{
		Certificates:       []tls.Certificate{rawCert},
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
	})
	_ = legacyCli.Handshake()
	_ = p1.Close()
	if got := <-serverPeerCount; got != 0 {
		t.Fatalf("expected Go default Certificates selector to send 0 certs against non-matching AcceptableCAs, got %d", got)
	}

	// 2. Prove ClientTLSConfig() (GetClientCertificate) unconditionally presents our cert and ConnectAdb succeeds 100%!
	c1, c2 := net.Pipe()
	go runMockAdbdSTLS(t, c2, serverCert, &clientPriv.PublicKey, func(cmd string) string {
		return "uid=2000(shell)"
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	adbCli, err := ConnectAdb(ctx, c1, clientKM)
	if err != nil {
		t.Fatalf("ConnectAdb with ClientTLSConfig failed against non-matching O=AOSP AcceptableCAs: %v", err)
	}
	defer adbCli.Close()

	out, err := adbCli.Shell(ctx, "id")
	if err != nil || !strings.Contains(out, "uid=2000") {
		t.Fatalf("expected shell output over STLS, got out=%q err=%v", out, err)
	}
}

func TestPostPairingTransientUnknownCertificateRetrySucceedsOnAttempt3(t *testing.T) {
	prevWait := tcpipSwitchWaitDuration
	tcpipSwitchWaitDuration = 5 * time.Millisecond
	defer func() { tcpipSwitchWaitDuration = prevWait }()

	prevDelays := postPairingConnectRetryDelays
	postPairingConnectRetryDelays = []time.Duration{
		15 * time.Millisecond,
		20 * time.Millisecond,
		25 * time.Millisecond,
		30 * time.Millisecond,
	}
	defer func() { postPairingConnectRetryDelays = prevDelays }()

	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "post_pair_retry.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	dev := model.Device{
		DeviceUUID: "hyperos-reload-race-001",
		Name:       "Xiaomi-HyperOS3-Race",
		Status:     1,
		AdbdPort:   38179,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()

	keyMgr := NewAdbKeyManager(t.TempDir())
	clientPriv, _ := keyMgr.PrivateKey()
	wirelessMgr := NewWirelessAdbManager(st.DB, hub, keyMgr)

	phoneKM := NewAdbKeyManager(t.TempDir())
	phoneCert, _ := phoneKM.TLSCertificate()

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	var connectAttempts atomic.Int32

	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				port := binary.BigEndian.Uint16(hdr[1:3])
				switch port {
				case 37141:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					_, _ = HandlePairingServerOverConn(ctx, s, "889900", phoneCert, "hyperos-guid")
					cancel()
					_ = s.Close()
				case 38179:
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					attempt := connectAttempts.Add(1)
					runMockAdbdSTLSWithVerify(t, s, phoneCert, func(cs tls.ConnectionState) error {
						// Simulate system_server AdbDebuggingManager key-reload lag on attempts #1 and #2!
						if attempt < 3 {
							return errors.New("tls: unknown certificate (adb_temp_keys.xml reload pending)")
						}
						if len(cs.PeerCertificates) == 0 {
							return errors.New("empty client certificate")
						}
						pub, ok := cs.PeerCertificates[0].PublicKey.(*rsa.PublicKey)
						if !ok || pub.N.Cmp(clientPriv.PublicKey.N) != 0 {
							return errors.New("client pubkey mismatch")
						}
						return nil
					}, func(cmd string) string { return "" })
				default:
					_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
					_ = s.Close()
				}
			}(stream)
		}
	}()

	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := wirelessMgr.PairByCode(ctx, &dev, PairByCodeOptions{
		PairingPort:          37141,
		PairingCode:          "889900",
		ConnectPort:          38179,
		AutoGrantPermissions: true,
		AutoSwitchTcpip5555:  true,
	})
	if err != nil {
		t.Fatalf("PairByCode failed: %v", err)
	}
	if gotAttempts := connectAttempts.Load(); gotAttempts != 3 {
		t.Fatalf("expected post-pairing STLS connect to succeed on attempt #3, got %d attempts", gotAttempts)
	}
	if sess.Status != PairStatusReady || sess.FinalAdbPort != 5555 || len(sess.PermissionSteps) < 6 {
		t.Fatalf("expected ready session with completed auto-setup after transient retry, got %+v", sess)
	}
}

func TestOnDemandDiscoverLiveConnectPortForGatewayAndAutoSetup(t *testing.T) {
	prevWait := tcpipSwitchWaitDuration
	tcpipSwitchWaitDuration = 5 * time.Millisecond
	defer func() { tcpipSwitchWaitDuration = prevWait }()

	prevLiveWait := liveConnectDiscoverTimeout
	liveConnectDiscoverTimeout = 2 * time.Second
	defer func() { liveConnectDiscoverTimeout = prevLiveWait }()

	gin.SetMode(gin.TestMode)
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "ondemand_discover.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	// Device currently has stale DB & cached random port 38179, while phone actually rotated to 44921!
	dev := model.Device{
		DeviceUUID:    "xiaomi-random-port-001",
		Name:          "Xiaomi-RotatedPort",
		Status:        1,
		AdbdPort:      38179,
		AdbdListening: true,
	}
	st.DB.Create(&dev)

	hub := tunnel.NewHub()
	defer hub.CloseAll()

	keyMgr := NewAdbKeyManager(t.TempDir())
	clientPriv, _ := keyMgr.PrivateKey()
	wirelessMgr := NewWirelessAdbManager(st.DB, hub, keyMgr)
	hub.OnWirelessAdbDiscovered = wirelessMgr.HandleWirelessDiscovered
	gw := NewWebAdbGateway(st.DB, hub)
	gw.SetWirelessManager(wirelessMgr)

	phoneKM := NewAdbKeyManager(t.TempDir())
	phoneCert, _ := phoneKM.TLSCertificate()

	r := gin.New()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	r.GET("/agent/tunnel", func(c *gin.Context) {
		ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		_ = hub.ServeWebSocket(ws, dev.ID, dev.DeviceUUID)
	})
	r.GET("/webadb/ws", func(c *gin.Context) {
		var freshDev model.Device
		_ = st.DB.First(&freshDev, dev.ID)
		gw.ServeWS(c, &freshDev, 1, "admin")
	})
	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/agent/tunnel", nil)
	if err != nil {
		t.Fatalf("dial agent tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()

	ctrlStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open ctrl stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	var currentLivePort atomic.Int32
	currentLivePort.Store(44921)

	// Mock Agent responds to on-demand start_wireless_adb_pair_watch with Xiaomi's current live random port!
	go func() {
		for {
			msg, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			if msg.Type == tunnel.MsgCommand {
				var body struct {
					CommandType string         `json:"commandType"`
					Payload     map[string]any `json:"payload"`
				}
				_ = json.Unmarshal(msg.Payload, &body)
				if body.CommandType == "start_wireless_adb_pair_watch" {
					sid, _ := body.Payload["sessionId"].(string)
					p := int(currentLivePort.Load())
					discPayload, _ := json.Marshal(map[string]any{
						"sessionId":   sid,
						"serviceType": "connect",
						"serviceName": "adb-xiaomi-live",
						"host":        "192.168.1.58",
						"port":        p,
						"connectPort": p,
					})
					_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
						Type:    tunnel.MsgAdbWirelessDiscovered,
						Ts:      time.Now().UnixMilli(),
						Payload: discPayload,
					})
				}
			}
		}
	}()

	go func() {
		for {
			stream, err := smuxClient.AcceptStream()
			if err != nil {
				return
			}
			go func(s *smux.Stream) {
				var hdr [3]byte
				if _, err := io.ReadFull(s, hdr[:]); err != nil {
					_ = s.Close()
					return
				}
				port := int32(binary.BigEndian.Uint16(hdr[1:3]))
				if port == currentLivePort.Load() {
					_, _ = s.Write([]byte{tunnel.ReplyOK})
					runMockAdbdSTLS(t, s, phoneCert, &clientPriv.PublicKey, func(cmd string) string { return "" })
					return
				}
				_, _ = s.Write([]byte{tunnel.ReplyErrConnect})
				_ = s.Close()
			}(stream)
		}
	}()

	time.Sleep(100 * time.Millisecond)

	// Case A: WebAdbGateway.ServeWS requested with stale ?port=5555 while cached port is stale 38179 ->
	// automatically probes NsdManager, discovers 44921, updates DB adbd_port, and completes STLS!
	wirelessMgr.UpdateHeartbeatEndpoint(dev.ID, 38179, 38179, "tls", true)
	ws, _, err := websocket.DefaultDialer.Dial(wsBase+"/webadb/ws?port=5555", nil)
	if err != nil {
		t.Fatalf("WebAdbGateway failed to auto-discover rotated random port 44921: %v", err)
	}
	cnxn := encodeAdbPacket(AdbPacket{
		Command: AdbCmdCNXN,
		Arg0:    AdbProtocolVersion,
		Arg1:    AdbMaxPayload,
		Payload: []byte("host::\x00"),
	})
	if err := ws.WriteMessage(websocket.BinaryMessage, cnxn); err != nil {
		t.Fatalf("write cnxn: %v", err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, reply, err := ws.ReadMessage()
	_ = ws.Close()
	if err != nil || !strings.Contains(string(reply), "HyperOS3") {
		t.Fatalf("expected decrypted HyperOS3 CNXN over discovered port 44921, got err=%v reply=%q", err, string(reply))
	}

	var updatedDev model.Device
	_ = st.DB.First(&updatedDev, dev.ID)
	if updatedDev.AdbdPort != 44921 {
		t.Fatalf("expected DB adbd_port updated to 44921 after live discovery, got %d", updatedDev.AdbdPort)
	}

	// Case B: Phone rotates AGAIN to 45678 -> RunAutoSetupOnDevice with stale port 5555 discovers 45678 & runs setup!
	currentLivePort.Store(45678)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	setupRes, err := wirelessMgr.RunAutoSetupOnDevice(ctx, &updatedDev, AutoSetupOptions{
		Port:             5555,
		GrantPermissions: true,
		SwitchTcpip5555:  false,
	})
	if err != nil {
		t.Fatalf("RunAutoSetupOnDevice failed to auto-discover rotated random port 45678: %v", err)
	}
	if !setupRes.OK || setupRes.FinalAdbPort != 45678 || setupRes.AdbdMode != "tls" {
		t.Fatalf("unexpected RunAutoSetupOnDevice result on discovered port 45678: %+v", setupRes)
	}
}

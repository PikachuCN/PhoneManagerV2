package netiputil_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func encodeGBKForTest(t *testing.T, s string) []byte {
	t.Helper()
	b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode gbk %q: %v", s, err)
	}
	return append(b, 0)
}

// buildSyntheticQQWry builds a minimal valid pure-IP qqwry.dat binary database in memory.
func buildSyntheticQQWry(t *testing.T) []byte {
	t.Helper()
	type entry struct {
		start [4]byte
		end   [4]byte
		c     string
		a     string
	}
	entries := []entry{
		{
			start: [4]byte{114, 114, 114, 0},
			end:   [4]byte{114, 114, 114, 255},
			c:     "江苏省南京市",
			a:     "信风网络",
		},
		{
			start: [4]byte{120, 230, 0, 0},
			end:   [4]byte{120, 230, 255, 255},
			c:     "广东–深圳–南山区",
			a:     "中国移动",
		},
		{
			start: [4]byte{255, 255, 255, 0},
			end:   [4]byte{255, 255, 255, 255},
			c:     "纯真网络",
			a:     "2026年12月26日IP数据",
		},
	}

	var buf bytes.Buffer
	// Reserve 8-byte header [firstIndex:u32LE][lastIndex:u32LE]
	buf.Write(make([]byte, 8))

	recOffsets := make([]uint32, len(entries))
	for i, e := range entries {
		recOffsets[i] = uint32(buf.Len())
		// endIP in QQWry record is uint32 LE of big-endian IP integer
		endInt := binary.BigEndian.Uint32(e.end[:])
		_ = binary.Write(&buf, binary.LittleEndian, endInt)
		buf.Write(encodeGBKForTest(t, e.c))
		buf.Write(encodeGBKForTest(t, e.a))
	}

	firstIdx := uint32(buf.Len())
	for i, e := range entries {
		startInt := binary.BigEndian.Uint32(e.start[:])
		_ = binary.Write(&buf, binary.LittleEndian, startInt)
		off := recOffsets[i]
		buf.Write([]byte{byte(off), byte(off >> 8), byte(off >> 16)})
	}
	lastIdx := firstIdx + uint32((len(entries)-1)*7)

	out := buf.Bytes()
	binary.LittleEndian.PutUint32(out[0:4], firstIdx)
	binary.LittleEndian.PutUint32(out[4:8], lastIdx)
	return out
}

func TestParallelPublicIPRaceRejectsHTMLAndCGNAT(t *testing.T) {
	htmlPortal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>Captive Portal Login</body></html>"))
	}))
	defer htmlPortal.Close()

	cgnatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("100.64.42.19\n"))
	}))
	defer cgnatSrv.Close()

	slowV6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("2409:8a55:1234::1"))
	}))
	defer slowV6Srv.Close()

	fastV4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("120.230.18.99\n"))
	}))
	defer fastV4Srv.Close()

	ip, winEP, err := netiputil.DetectPublicIPWithEndpoints(context.Background(), nil, []string{
		htmlPortal.URL,
		cgnatSrv.URL,
		slowV6Srv.URL,
		fastV4Srv.URL,
	})
	if err != nil {
		t.Fatalf("DetectPublicIPWithEndpoints failed: %v", err)
	}
	if ip != "120.230.18.99" || winEP != fastV4Srv.URL {
		t.Fatalf("expected fast public IPv4 120.230.18.99 from %s, got %s from %s", fastV4Srv.URL, ip, winEP)
	}

	// Verify all invalid endpoints fail cleanly when no valid public IP is returned
	if _, _, err := netiputil.DetectPublicIPWithEndpoints(context.Background(), nil, []string{htmlPortal.URL, cgnatSrv.URL}); err == nil {
		t.Fatalf("expected error when only HTML and CGNAT endpoints respond")
	}
}

func TestPublicIPPreferenceNeverDowngradesToPrivateOrCGNAT(t *testing.T) {
	if netiputil.IsPublicIP("100.64.0.1") || netiputil.IsPublicIP("100.127.255.254") {
		t.Fatalf("100.64.0.0/10 CGNAT must not be treated as public IP")
	}
	if netiputil.IsPublicIP("192.168.1.10") || netiputil.IsPublicIP("10.8.0.1") || netiputil.IsPublicIP("127.0.0.1") {
		t.Fatalf("RFC1918/loopback must not be treated as public IP")
	}
	if !netiputil.IsPublicIP("221.183.55.12") {
		t.Fatalf("221.183.55.12 must be recognized as valid public IP")
	}

	chosen, changed := netiputil.SelectPreferredPublicIP("", "221.183.55.12")
	if chosen != "221.183.55.12" || !changed {
		t.Fatalf("initial public IP should be accepted: chosen=%s changed=%v", chosen, changed)
	}

	for _, bad := range []string{"", "192.168.3.8", "10.0.0.5", "100.64.88.7", "127.0.0.1", "<html>"} {
		keep, chg := netiputil.SelectPreferredPublicIP(chosen, bad)
		if keep != "221.183.55.12" || chg {
			t.Fatalf("bad candidate %q overwrote public IP: got keep=%q chg=%v", bad, keep, chg)
		}
	}

	rotated, chg := netiputil.SelectPreferredPublicIP(chosen, "120.230.18.99")
	if rotated != "120.230.18.99" || !chg {
		t.Fatalf("new valid public IP should rotate: got %q chg=%v", rotated, chg)
	}
}

func TestGeoResolverQQWryAndCarrierFallback(t *testing.T) {
	resolver := netiputil.NewGeoResolver(t.TempDir())
	defer resolver.Close()

	// Fallback backbone prefix lookup before any DB is imported
	fb := resolver.LookupIP("221.183.12.34")
	if fb.CountryCode != "CN" || fb.CarrierTag != "移动 CMNET" {
		t.Fatalf("unexpected fallback lookup for 221.183.12.34: %+v", fb)
	}

	// Import synthetic qqwry.dat and verify domestic province/city + carrier resolution
	qqwryRaw := buildSyntheticQQWry(t)
	st, err := resolver.ImportDatabaseReader("qqwry", bytes.NewReader(qqwryRaw))
	if err != nil {
		t.Fatalf("ImportDatabaseReader qqwry failed: %v", err)
	}
	if !st.QQWryLoaded || st.QQWryRecordCount != 3 {
		t.Fatalf("unexpected qqwry status: %+v", st)
	}

	info := resolver.LookupIP("120.230.18.99")
	if info.CountryCode != "CN" || info.LocationDisplay != "中国 广东 深圳 南山区" || info.ISPDisplay != "移动 CMNET" {
		t.Fatalf("unexpected QQWry lookup for 120.230.18.99: %+v", info)
	}
}

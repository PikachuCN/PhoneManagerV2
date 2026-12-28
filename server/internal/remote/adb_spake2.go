package remote

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"

	"filippo.io/edwards25519"
	"golang.org/x/crypto/hkdf"
)

// Spake2Role matches BoringSSL spake2_role_t.
type Spake2Role int

const (
	Spake2RoleAlice Spake2Role = 0
	Spake2RoleBob   Spake2Role = 1
)

// Exact AOSP packages/modules/adb/pairing_auth/pairing_auth.cpp identities.
// NOTE: AOSP passes sizeof(kClientName) / sizeof(kServerName) to SPAKE2_CTX_new,
// which INCLUDES the trailing NUL terminator (16 bytes each).
var (
	adbSpakeClientName = []byte("adb pair client\x00")
	adbSpakeServerName = []byte("adb pair server\x00")
)

// Exact AOSP packages/modules/adb/pairing_auth/aes_128_gcm.cpp HKDF info string.
// NOTE: AOSP passes sizeof(info) - 1 (32 bytes, NO trailing NUL).
var adbPairingAES128GCMInfo = []byte("adb pairing_auth aes-128-gcm key")

// Exact BoringSSL crypto/curve25519/spake25519.cc generator points kM and kN.
const (
	boringSSLSpake2KMHex = "5ada7e4bf6ddd9adb6626d32131c6b5c51a1e347a3478f53cfcf441b88eed12e"
	boringSSLSpake2KNHex = "10e3df0ae37d8e7a99b5fe74b44672103dbddcbd06af680d71329a11693bc778"
)

var (
	spake2InitOnce sync.Once
	spake2PointM   *edwards25519.Point
	spake2PointN   *edwards25519.Point
	spake2Point8M  *edwards25519.Point // [8] * kM (torsion cleared)
	spake2Point8N  *edwards25519.Point // [8] * kN (torsion cleared)
	spake2Scalar8  *edwards25519.Scalar
	spake2Inv8     *edwards25519.Scalar
	spake2InitErr  error
)

func ensureSpake2Constants() error {
	spake2InitOnce.Do(func() {
		mBytes, err := hex.DecodeString(boringSSLSpake2KMHex)
		if err != nil {
			spake2InitErr = err
			return
		}
		nBytes, err := hex.DecodeString(boringSSLSpake2KNHex)
		if err != nil {
			spake2InitErr = err
			return
		}
		mPt, err := edwards25519.NewIdentityPoint().SetBytes(mBytes)
		if err != nil {
			spake2InitErr = fmt.Errorf("decode BoringSSL kM: %w", err)
			return
		}
		nPt, err := edwards25519.NewIdentityPoint().SetBytes(nBytes)
		if err != nil {
			spake2InitErr = fmt.Errorf("decode BoringSSL kN: %w", err)
			return
		}
		var eightBytes [32]byte
		eightBytes[0] = 8
		s8, err := edwards25519.NewScalar().SetCanonicalBytes(eightBytes[:])
		if err != nil {
			spake2InitErr = fmt.Errorf("init scalar 8: %w", err)
			return
		}
		spake2PointM = mPt
		spake2PointN = nPt
		spake2Point8M = edwards25519.NewIdentityPoint().MultByCofactor(mPt)
		spake2Point8N = edwards25519.NewIdentityPoint().MultByCofactor(nPt)
		spake2Scalar8 = s8
		spake2Inv8 = edwards25519.NewScalar().Invert(s8)
	})
	return spake2InitErr
}

type spake2State int

const (
	spake2StateInit spake2State = iota
	spake2StateMsgGenerated
	spake2StateDone
)

// Spake2Context implements BoringSSL's spake25519 (draft-irtf-cfrg-spake2-02 over Ed25519)
// completely in pure Go without CGO.
type Spake2Context struct {
	role      Spake2Role
	myName    []byte
	theirName []byte
	state     spake2State

	// Ephemeral scalar r in [0, L); actual BoringSSL private_key is 8*r (a multiple of cofactor 8).
	ephemeralR *edwards25519.Scalar
	// Password hash (raw 64-byte SHA-512) and reduced password scalar w = SHA512(password) mod L.
	passwordHash   [sha512.Size]byte
	passwordScalar *edwards25519.Scalar
	// Outbound 32-byte blinded point message (X for Alice, Y for Bob).
	myMsg [32]byte
}

// NewSpake2Context creates a BoringSSL-compatible SPAKE2 context with explicit role and identity byte slices.
func NewSpake2Context(role Spake2Role, myName, theirName []byte) (*Spake2Context, error) {
	if err := ensureSpake2Constants(); err != nil {
		return nil, err
	}
	myCopy := append([]byte(nil), myName...)
	theirCopy := append([]byte(nil), theirName...)
	return &Spake2Context{
		role:      role,
		myName:    myCopy,
		theirName: theirCopy,
		state:     spake2StateInit,
	}, nil
}

// NewAdbPairingSpake2 creates a SPAKE2 context preconfigured with the exact AOSP ADB wireless pairing
// peer names ("adb pair client\x00" / "adb pair server\x00").
func NewAdbPairingSpake2(role Spake2Role) (*Spake2Context, error) {
	if role == Spake2RoleAlice {
		return NewSpake2Context(Spake2RoleAlice, adbSpakeClientName, adbSpakeServerName)
	}
	return NewSpake2Context(Spake2RoleBob, adbSpakeServerName, adbSpakeClientName)
}

// GenerateMsg corresponds to BoringSSL SPAKE2_generate_msg. It returns the 32-byte blinded Ed25519 point.
func (c *Spake2Context) GenerateMsg(password []byte) ([]byte, error) {
	if c.state != spake2StateInit {
		return nil, errors.New("spake2: GenerateMsg already called")
	}
	if err := ensureSpake2Constants(); err != nil {
		return nil, err
	}

	// 1. Sample 64 random bytes -> r = rand64 mod L; effective private key is 8*r (cofactor cleared).
	var randBuf [64]byte
	if _, err := io.ReadFull(rand.Reader, randBuf[:]); err != nil {
		return nil, fmt.Errorf("spake2 rand: %w", err)
	}
	r, err := edwards25519.NewScalar().SetUniformBytes(randBuf[:])
	if err != nil {
		return nil, fmt.Errorf("spake2 scalar reduce: %w", err)
	}
	c.ephemeralR = r

	// 2. Hash password with SHA-512 (kept in full 64-byte form for transcript) & reduce mod L.
	c.passwordHash = sha512.Sum512(password)
	w, err := edwards25519.NewScalar().SetUniformBytes(c.passwordHash[:])
	if err != nil {
		return nil, fmt.Errorf("spake2 password scalar: %w", err)
	}
	c.passwordScalar = w

	// 3. P = [8*r mod L] * B (matching BoringSSL left_shift_3(private_key) + scalarmult_base).
	privModL := edwards25519.NewScalar().Multiply(spake2Scalar8, r)
	P := edwards25519.NewIdentityPoint().ScalarBaseMult(privModL)

	// 4. Mask point using BoringSSL's password_scalar_hack (torsion-free multiple of M or N):
	//    [(w + k*L)] * M with (w + k*L) % 8 == 0  ===  [w * 8^-1 mod L] * ([8] * M).
	//    Preserves the prime-order component [w]*M_L identically while zeroing the 8-torsion component.
	wDiv8 := edwards25519.NewScalar().Multiply(w, spake2Inv8)
	var maskBase *edwards25519.Point
	if c.role == Spake2RoleAlice {
		maskBase = spake2Point8M
	} else {
		maskBase = spake2Point8N
	}
	mask := edwards25519.NewIdentityPoint().ScalarMult(wDiv8, maskBase)

	// 5. myMsg = P + mask
	msgPt := edwards25519.NewIdentityPoint().Add(P, mask)
	copy(c.myMsg[:], msgPt.Bytes())
	c.state = spake2StateMsgGenerated

	out := make([]byte, 32)
	copy(out, c.myMsg[:])
	return out, nil
}

// ProcessMsg corresponds to BoringSSL SPAKE2_process_msg. It validates the peer's 32-byte message,
// computes the cofactor-cleared DH shared point, and returns the 64-byte SHA-512 transcript key.
func (c *Spake2Context) ProcessMsg(theirMsg []byte) ([]byte, error) {
	if c.state != spake2StateMsgGenerated {
		return nil, errors.New("spake2: invalid state for ProcessMsg")
	}
	if len(theirMsg) != 32 {
		return nil, fmt.Errorf("spake2: invalid peer message length %d (want 32)", len(theirMsg))
	}
	if err := ensureSpake2Constants(); err != nil {
		return nil, err
	}

	theirPt, err := edwards25519.NewIdentityPoint().SetBytes(theirMsg)
	if err != nil {
		return nil, fmt.Errorf("spake2: invalid peer curve point: %w", err)
	}

	// Unmask: Q = theirPt - [w_hack] * (N if Alice else M).
	wDiv8 := edwards25519.NewScalar().Multiply(c.passwordScalar, spake2Inv8)
	var peerMaskBase *edwards25519.Point
	if c.role == Spake2RoleAlice {
		peerMaskBase = spake2Point8N
	} else {
		peerMaskBase = spake2Point8M
	}
	peerMask := edwards25519.NewIdentityPoint().ScalarMult(wDiv8, peerMaskBase)
	unmasked := edwards25519.NewIdentityPoint().Subtract(theirPt, peerMask)

	// dh_shared = [8*r] * unmasked = [r] * ([8] * unmasked).
	// Multiplying by cofactor 8 first clears any torsion point injected by the peer or raw M/N.
	cleared := edwards25519.NewIdentityPoint().MultByCofactor(unmasked)
	dhShared := edwards25519.NewIdentityPoint().ScalarMult(c.ephemeralR, cleared)
	dhSharedBytes := dhShared.Bytes()

	// BoringSSL SHA-512 transcript:
	//   len_le64(aliceName) || aliceName ||
	//   len_le64(bobName)   || bobName   ||
	//   len_le64(aliceMsg)  || aliceMsg  ||
	//   len_le64(bobMsg)    || bobMsg    ||
	//   len_le64(dhShared)  || dhShared  ||
	//   len_le64(pwdHash64) || pwdHash64
	h := sha512.New()
	if c.role == Spake2RoleAlice {
		updateWithLengthPrefix(h, c.myName)
		updateWithLengthPrefix(h, c.theirName)
		updateWithLengthPrefix(h, c.myMsg[:])
		updateWithLengthPrefix(h, theirMsg)
	} else {
		updateWithLengthPrefix(h, c.theirName)
		updateWithLengthPrefix(h, c.myName)
		updateWithLengthPrefix(h, theirMsg)
		updateWithLengthPrefix(h, c.myMsg[:])
	}
	updateWithLengthPrefix(h, dhSharedBytes)
	updateWithLengthPrefix(h, c.passwordHash[:])

	c.state = spake2StateDone
	return h.Sum(nil), nil
}

func updateWithLengthPrefix(w io.Writer, data []byte) {
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(data)))
	_, _ = w.Write(lenBuf[:])
	if len(data) > 0 {
		_, _ = w.Write(data)
	}
}

// AdbPairingCipher implements AOSP adb/pairing_auth/aes_128_gcm.cpp:
// 16-byte AES-128-GCM key derived via HKDF-SHA256(keyMaterial, salt=nil, info="adb pairing_auth aes-128-gcm key"),
// with monotonically incrementing 64-bit little-endian counter nonces (12 bytes total, bytes [8:12] zero).
type AdbPairingCipher struct {
	aead   cipher.AEAD
	encSeq uint64
	decSeq uint64
}

// NewAdbPairingCipher derives the AES-128-GCM cipher from the 64-byte SPAKE2 shared key.
func NewAdbPairingCipher(keyMaterial []byte) (*AdbPairingCipher, error) {
	if len(keyMaterial) == 0 {
		return nil, errors.New("empty key material")
	}
	r := hkdf.New(sha256.New, keyMaterial, nil, adbPairingAES128GCMInfo)
	key := make([]byte, 16)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, fmt.Errorf("hkdf derive aes-128 key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("aes new cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("aes new gcm: %w", err)
	}
	return &AdbPairingCipher{aead: aead}, nil
}

// Encrypt seals plaintext using the current little-endian encSeq counter nonce and increments encSeq.
func (c *AdbPairingCipher) Encrypt(plaintext []byte) ([]byte, error) {
	var nonce [12]byte
	binary.LittleEndian.PutUint64(nonce[:8], c.encSeq)
	c.encSeq++
	return c.aead.Seal(nil, nonce[:], plaintext, nil), nil
}

// Decrypt opens ciphertext using the current little-endian decSeq counter nonce and increments decSeq on success.
func (c *AdbPairingCipher) Decrypt(ciphertext []byte) ([]byte, error) {
	var nonce [12]byte
	binary.LittleEndian.PutUint64(nonce[:8], c.decSeq)
	pt, err := c.aead.Open(nil, nonce[:], ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("aes-128-gcm decrypt (seq=%d): %w", c.decSeq, err)
	}
	c.decSeq++
	return pt, nil
}

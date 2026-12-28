package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// Claims defines the JWT payload for authenticated management console sessions.
type Claims struct {
	UserID       uint   `json:"uid"`
	Username     string `json:"usr"`
	IsSuperAdmin bool   `json:"sa"`
	jwt.RegisteredClaims
}

// JWTManager signs and validates JWT Bearer tokens.
type JWTManager struct {
	secret      []byte
	expireHours atomic.Int64
}

func NewJWTManager(secret string, expireHours int) *JWTManager {
	if expireHours <= 0 {
		expireHours = 72
	}
	m := &JWTManager{
		secret: []byte(secret),
	}
	m.expireHours.Store(int64(expireHours))
	return m
}

// SetExpireHours atomically updates the token lifetime (in hours) for newly issued JWTs.
func (m *JWTManager) SetExpireHours(hours int) {
	if hours <= 0 {
		hours = 72
	}
	m.expireHours.Store(int64(hours))
}

// ExpireHours returns the current token lifetime in hours.
func (m *JWTManager) ExpireHours() int {
	h := int(m.expireHours.Load())
	if h <= 0 {
		return 72
	}
	return h
}

func (m *JWTManager) Generate(userID uint, username string, isSuperAdmin bool) (string, time.Time, error) {
	now := time.Now().UTC()
	exp := now.Add(time.Duration(m.ExpireHours()) * time.Hour)
	claims := Claims{
		UserID:       userID,
		Username:     username,
		IsSuperAdmin: isSuperAdmin,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "phonemanager-v2",
			Subject:   fmt.Sprintf("%d", userID),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(m.secret)
	return signed, exp, err
}

func (m *JWTManager) Parse(tokenStr string) (*Claims, error) {
	tok, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return m.secret, nil
	})
	if err != nil {
		return nil, err
	}
	claims, ok := tok.Claims.(*Claims)
	if !ok || !tok.Valid {
		return nil, errors.New("invalid token claims")
	}
	return claims, nil
}

// HashPassword hashes a plaintext password or device secret with bcrypt.
func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// VerifyPassword compares a plaintext password/secret against a bcrypt hash.
func VerifyPassword(plain, hash string) bool {
	if plain == "" || hash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// RandomHex returns n random bytes encoded as lowercase hex.
func RandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

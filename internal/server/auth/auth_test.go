package auth

import (
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/conf"
	"github.com/golang-jwt/jwt/v5"
)

func TestJWTSignVerifyAlgorithmIssuerAndSecretRotation(t *testing.T) {
	SetJWTSecret("initial-secret-32-bytes-minimum-test-key")
	t.Cleanup(func() { SetJWTSecret("") })

	tok, _, err := GenerateJWTToken(15)
	if err != nil {
		t.Fatalf("GenerateJWTToken failed: %v", err)
	}
	if !VerifyJWTToken(tok) {
		t.Fatalf("expected valid HS256 token to verify")
	}

	// Reject HS512 even when signed with the exact same secret.
	hs512Tok, err := jwt.NewWithClaims(jwt.SigningMethodHS512, &jwt.RegisteredClaims{
		Issuer:    conf.APP_NAME,
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
	}).SignedString([]byte("initial-secret-32-bytes-minimum-test-key"))
	if err != nil {
		t.Fatal(err)
	}
	if VerifyJWTToken(hs512Tok) {
		t.Fatalf("expected HS512 token to be rejected")
	}

	// Reject wrong issuer even when signed with HS256 and the same secret.
	wrongIssuerTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &jwt.RegisteredClaims{
		Issuer:    "other-service",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
	}).SignedString([]byte("initial-secret-32-bytes-minimum-test-key"))
	if err != nil {
		t.Fatal(err)
	}
	if VerifyJWTToken(wrongIssuerTok) {
		t.Fatalf("expected wrong-issuer token to be rejected")
	}

	// Rotating the secret must immediately invalidate previously issued tokens.
	SetJWTSecret("rotated-secret-32-bytes-minimum-test-key")
	if VerifyJWTToken(tok) {
		t.Fatalf("expected old token to become invalid after secret rotation")
	}
	newTok, _, err := GenerateJWTToken(15)
	if err != nil {
		t.Fatalf("GenerateJWTToken after rotation failed: %v", err)
	}
	if !VerifyJWTToken(newTok) {
		t.Fatalf("expected newly signed token to verify")
	}
}

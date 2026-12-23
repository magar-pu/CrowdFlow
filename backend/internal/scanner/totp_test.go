package scanner

import (
	"encoding/base64"
	"testing"
	"time"
)

func alignedStep30s() int64 {
	if time.Now().Unix()%30 >= 29 {
		time.Sleep(1100 * time.Millisecond)
	}
	return time.Now().Unix() / 30
}

func TestVerifyTOTP(t *testing.T) {
	const (
		secret      = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
		wrongSecret = "KRSXG5CTMVRXEZLUKRSXG5CTMVRXEZLU"
		interval    = int64(30)
		tolerance   = int64(2)
	)

	secretBytes, err := base32Decode(secret)
	if err != nil {
		t.Fatalf("base32Decode failed: %v", err)
	}

	step := alignedStep30s()

	// Valid current and ±1/±2 window codes must be accepted.
	for _, offset := range []int64{-2, -1, 0, 1, 2} {
		code := generateTOTPCode(secretBytes, step+offset)
		if !verifyTOTP(secret, code, interval, tolerance) {
			t.Fatalf("expected code for offset %d (%s) to be accepted", offset, code)
		}
	}

	// Expired / far-future codes outside tolerance must be rejected.
	for _, offset := range []int64{-4, -3, 3, 4} {
		code := generateTOTPCode(secretBytes, step+offset)
		if verifyTOTP(secret, code, interval, tolerance) {
			t.Fatalf("expected code for offset %d (%s) to be rejected", offset, code)
		}
	}

	// Wrong secret must be rejected.
	validCode := generateTOTPCode(secretBytes, step)
	if verifyTOTP(wrongSecret, validCode, interval, tolerance) {
		t.Fatalf("expected code %s to be rejected for wrong secret", validCode)
	}

	// Hardcoded test override "123456" must be rejected (unless it genuinely matches a valid window).
	isActualMatch := false
	for offset := -tolerance; offset <= tolerance; offset++ {
		if generateTOTPCode(secretBytes, step+offset) == "123456" {
			isActualMatch = true
		}
	}
	if !isActualMatch && verifyTOTP(secret, "123456", interval, tolerance) {
		t.Fatalf("expected hardcoded '123456' to be rejected")
	}

	// Empty secret and malformed codes must be rejected.
	if verifyTOTP("", validCode, interval, tolerance) {
		t.Fatalf("expected empty secret to be rejected")
	}
	if verifyTOTP(secret, "12345", interval, tolerance) {
		t.Fatalf("expected 5-digit code to be rejected")
	}
}

func TestCleanQRToken(t *testing.T) {
	plain := "a04bb786-f3b2-45a3-af5e-49ea4cef4570|654321"
	encoded := base64.StdEncoding.EncodeToString([]byte(plain))

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"plain pipe format", plain, plain},
		{"whitespace trimmed", "  " + plain + " \n", plain},
		{"base64 encoded", encoded, plain},
		{"cf scheme", "cf://ticket/" + plain, plain},
		{"https url", "https://crowdflow.my.id/ticket/" + plain, plain},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanQRToken(tc.raw); got != tc.want {
				t.Fatalf("cleanQRToken(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

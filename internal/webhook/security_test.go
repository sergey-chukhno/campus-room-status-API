package webhook

import (
	"errors"
	"net"
	"testing"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func TestValidateTargetURL_SSRFProtection(t *testing.T) {
	tests := []struct {
		name         string
		url          string
		allowHTTPDev bool
		wantErr      bool
	}{
		{"valid https public domain", "https://hooks.example.org/campus", false, false},
		{"http rejected in prod", "http://hooks.example.org/campus", false, true},
		{"http allowed in dev for public host", "http://hooks.example.org/campus", true, false},
		{"localhost blocked even in dev", "http://localhost:8080/hook", true, true},
		{"127.0.0.1 blocked", "https://127.0.0.1/hook", false, true},
		{"ipv6 loopback blocked", "https://[::1]/hook", false, true},
		{"aws/gcp cloud metadata blocked", "https://169.254.169.254/latest/meta-data/", false, true},
		{"gcp metadata hostname blocked", "https://metadata.google.internal/computeMetadata/v1/", false, true},
		{"rfc1918 10.x blocked", "https://10.0.0.5/hook", false, true},
		{"rfc1918 172.16.x blocked", "https://172.16.0.10/hook", false, true},
		{"rfc1918 192.168.x blocked", "https://192.168.1.20/hook", false, true},
		{"embedded credentials blocked", "https://admin:secret@hooks.example.org/hook", false, true},
		{"file scheme blocked", "file:///etc/passwd", true, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTargetURL(tc.url, tc.allowHTTPDev)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %q, got nil", tc.url)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.url, err)
			}
			if tc.wantErr && !errors.Is(err, domain.ErrInvalidWebhook) {
				t.Errorf("expected error wrapping ErrInvalidWebhook, got %v", err)
			}
		})
	}
}

func TestIsBlockedIP(t *testing.T) {
	if IsBlockedIP(net.ParseIP("93.184.216.34")) {
		t.Error("public IP 93.184.216.34 should not be blocked")
	}
	for _, blocked := range []string{"127.0.0.1", "10.1.2.3", "172.20.0.1", "192.168.0.1", "169.254.169.254", "::1", "fe80::1", "fc00::1"} {
		if !IsBlockedIP(net.ParseIP(blocked)) {
			t.Errorf("IP %s should be blocked", blocked)
		}
	}
}

func TestHMACSHA256_SignAndVerify(t *testing.T) {
	secret := "whsec_test_secret_123"
	payload := []byte(`{"id":"evt-1","type":"room.status_changed"}`)

	sig := SignPayload(secret, payload)
	if !VerifySignature(secret, payload, sig) {
		t.Fatalf("expected valid signature %q to verify", sig)
	}
	if VerifySignature(secret, []byte(`{"id":"evt-1","type":"tampered"}`), sig) {
		t.Fatal("tampered payload must fail signature verification")
	}
	if VerifySignature("wrong-secret", payload, sig) {
		t.Fatal("wrong secret must fail signature verification")
	}
}

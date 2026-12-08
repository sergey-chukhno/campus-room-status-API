package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const (
	HeaderEvent     = "X-RoomStatus-Event"
	HeaderDelivery  = "X-RoomStatus-Delivery"
	HeaderSignature = "X-RoomStatus-Signature"
)

var (
	// ErrSSRFBlocked indicates a webhook target URL or resolved IP was rejected by SSRF defenses.
	ErrSSRFBlocked = errors.New("webhook target blocked by SSRF policy")

	blockedCIDRs []*net.IPNet
)

func init() {
	cidrs := []string{
		"0.0.0.0/8",      // "This" network / unspecified
		"10.0.0.0/8",     // RFC 1918 private
		"100.64.0.0/10",  // Shared Address Space / CGNAT (RFC 6598)
		"127.0.0.0/8",    // IPv4 loopback
		"169.254.0.0/16", // Link-local & cloud metadata (AWS/GCP/Azure)
		"172.16.0.0/12",  // RFC 1918 private
		"192.168.0.0/16", // RFC 1918 private
		"224.0.0.0/4",    // IPv4 multicast
		"240.0.0.0/4",    // Reserved
		"::/128",         // IPv6 unspecified
		"::1/128",        // IPv6 loopback
		"fc00::/7",       // IPv6 unique local (ULA)
		"fe80::/10",      // IPv6 link-local
		"ff00::/8",       // IPv6 multicast
	}
	for _, raw := range cidrs {
		_, network, err := net.ParseCIDR(raw)
		if err == nil {
			blockedCIDRs = append(blockedCIDRs, network)
		}
	}
}

// ValidateTargetURL performs Stage-1 registration-time SSRF validation on a webhook URL.
func ValidateTargetURL(rawURL string, allowHTTPDev bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: url is required", domain.ErrInvalidWebhook)
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: malformed url", domain.ErrInvalidWebhook)
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !allowHTTPDev {
			return fmt.Errorf("%w: only https:// webhook URLs are permitted", domain.ErrInvalidWebhook)
		}
	default:
		return fmt.Errorf("%w: unsupported url scheme %q", domain.ErrInvalidWebhook, u.Scheme)
	}

	if u.User != nil {
		return fmt.Errorf("%w: embedded credentials in url are not permitted", domain.ErrInvalidWebhook)
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return fmt.Errorf("%w: url host is required", domain.ErrInvalidWebhook)
	}

	if isBlockedHostname(host) {
		return fmt.Errorf("%w: %w: hostname %q is not permitted", domain.ErrInvalidWebhook, ErrSSRFBlocked, host)
	}

	if ip := net.ParseIP(host); ip != nil && IsBlockedIP(ip) {
		return fmt.Errorf("%w: %w: ip %s is not permitted", domain.ErrInvalidWebhook, ErrSSRFBlocked, ip.String())
	}

	return nil
}

func isBlockedHostname(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") ||
		h == "metadata.google.internal" {
		return true
	}
	return false
}

// IsBlockedIP reports whether ip belongs to loopback, private, link-local, metadata, or multicast space.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, network := range blockedCIDRs {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// NewSafeHTTPClient returns an http.Client with Stage-2 dial-time DNS/IP SSRF protection
// (defeating DNS rebinding) and automatic redirects disabled (defeating redirect SSRF).
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	baseDialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid dial address", ErrSSRFBlocked)
			}
			if isBlockedHostname(host) {
				return nil, fmt.Errorf("%w: blocked hostname %q", ErrSSRFBlocked, host)
			}

			// Resolve all IPs and verify every single one BEFORE dialing (defeats DNS rebinding).
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve webhook host %q: %w", host, err)
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w: no IPs resolved for %q", ErrSSRFBlocked, host)
			}
			for _, ipAddr := range ips {
				if IsBlockedIP(ipAddr.IP) {
					return nil, fmt.Errorf("%w: resolved ip %s is blocked", ErrSSRFBlocked, ipAddr.IP.String())
				}
			}

			// Dial the first verified IP directly so DNS cannot flip between check and connect.
			verifiedAddr := net.JoinHostPort(ips[0].IP.String(), port)
			return baseDialer.DialContext(ctx, network, verifiedAddr)
		},
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never follow redirects automatically (defeats 302 -> 169.254.169.254 tricks).
			return http.ErrUseLastResponse
		},
	}
}

// SignPayload computes the canonical "sha256=<hex>" HMAC-SHA256 signature for payload.
func SignPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature verifies a received X-RoomStatus-Signature header in constant time.
func VerifySignature(secret string, payload []byte, signature string) bool {
	expected := SignPayload(secret, payload)
	return hmac.Equal([]byte(expected), []byte(signature))
}

// ResolveSigningSecret resolves "ENV:<VAR_NAME>" references from environment variables,
// or returns the literal secret string when not prefixed with "ENV:".
func ResolveSigningSecret(secretRef string) string {
	if strings.HasPrefix(secretRef, "ENV:") {
		envName := strings.TrimSpace(strings.TrimPrefix(secretRef, "ENV:"))
		return os.Getenv(envName)
	}
	return secretRef
}

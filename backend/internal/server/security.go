package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

var errBodyTooLarge = errors.New("request body exceeds maximum allowed size")

const (
	sessionCookieName = "afterglow_session"
	csrfHeaderName    = "X-CSRF-Token"

	maxJSONBodyBytes  = 1 * 1024 * 1024  // 1 MiB for standard API calls
	maxVaultBodyBytes = 38 * 1024 * 1024 // 38 MiB for signed encrypted vault bundles
	maxRateLimitKeys  = 4096
)

type apiEnvelope struct {
	OK    bool      `json:"ok"`
	Data  any       `json:"data,omitempty"`
	Error *apiError `json:"error,omitempty"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiEnvelope{OK: true, Data: data})
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiEnvelope{
		OK:    false,
		Error: &apiError{Code: code, Message: msg},
	})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errBodyTooLarge
		}
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errBodyTooLarge
		}
		return io.ErrUnexpectedEOF
	}
	return nil
}

// securityHeadersMiddleware enforces strict CSP, anti-MIME-sniffing, no-referrer, HSTS (on TLS), and anti-framing headers.
func securityHeadersMiddleware(trustProxy bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		if isHTTPSRequest(r, trustProxy) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if !strings.HasPrefix(r.URL.Path, "/api/v1/vault/offline-decryptor") {
			// 'wasm-unsafe-eval' allows WebAssembly compilation for browser-side Argon2id (hash-wasm) without permitting JS eval().
			h.Set("Content-Security-Policy",
				"default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none';")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/memorial") || strings.HasPrefix(r.URL.Path, "/p/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// isTrustedProxyPeer verifies that the immediate TCP peer (r.RemoteAddr) is a loopback or RFC1918/Docker private address
// before honoring forwarded proxy headers, preventing direct internet callers from spoofing X-Forwarded-For / X-Forwarded-Proto.
func isTrustedProxyPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func isHTTPSRequest(r *http.Request, trustProxy bool) bool {
	if r.TLS != nil {
		return true
	}
	if trustProxy && isTrustedProxyPeer(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

// ipRateLimiter implements a bounded fixed-window limiter with IPv6 /64 normalization and hard memory cap.
type ipRateLimiter struct {
	mu          sync.Mutex
	buckets     map[string]*rateBucket
	globalCount int
	globalReset time.Time
	perKeyLimit int
	globalLimit int
	window      time.Duration
}

type rateBucket struct {
	count   int
	resetAt time.Time
}

func newIPRateLimiter(perKeyLimit, globalLimit int, window time.Duration) *ipRateLimiter {
	return &ipRateLimiter{
		buckets:     make(map[string]*rateBucket),
		perKeyLimit: perKeyLimit,
		globalLimit: globalLimit,
		window:      window,
	}
}

// Allow uses REAL wall-clock time (never debug-adjustable clock!) so debug time shifts cannot bypass rate limits.
func (l *ipRateLimiter) Allow(key string) bool {
	now := time.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.globalLimit > 0 {
		if now.After(l.globalReset) {
			l.globalCount = 0
			l.globalReset = now.Add(l.window)
		}
		if l.globalCount >= l.globalLimit {
			return false
		}
	}

	b, ok := l.buckets[key]
	if ok && !now.After(b.resetAt) && b.count >= l.perKeyLimit {
		return false
	}

	if !ok {
		if len(l.buckets) >= maxRateLimitKeys {
			// Evict expired first; if still full, evict oldest resetAt to maintain strict memory bound.
			for k, existing := range l.buckets {
				if now.After(existing.resetAt) {
					delete(l.buckets, k)
				}
			}
			if len(l.buckets) >= maxRateLimitKeys {
				var oldestKey string
				var oldestTime time.Time
				for k, existing := range l.buckets {
					if oldestKey == "" || existing.resetAt.Before(oldestTime) {
						oldestKey = k
						oldestTime = existing.resetAt
					}
				}
				if oldestKey != "" {
					delete(l.buckets, oldestKey)
				}
			}
		}
		l.buckets[key] = &rateBucket{count: 1, resetAt: now.Add(l.window)}
	} else if now.After(b.resetAt) {
		l.buckets[key] = &rateBucket{count: 1, resetAt: now.Add(l.window)}
	} else {
		b.count++
	}

	if l.globalLimit > 0 {
		l.globalCount++
	}
	return true
}

// normalizedClientKey extracts client IP (respecting X-Forwarded-For ONLY when TrustProxy is enabled)
// and collapses IPv6 addresses to /64 prefixes to prevent trivial IPv6 rotation bypasses.
func normalizedClientKey(r *http.Request, trustProxy bool) string {
	rawIP := ""
	if trustProxy && isTrustedProxyPeer(r) {
		xffVals := r.Header.Values("X-Forwarded-For")
		// Scan from the last header value and rightmost hop appended by the trusted immediate reverse proxy
		// (prevents client-spoofed leftmost or extra X-Forwarded-For headers from bypassing rate limits).
		for v := len(xffVals) - 1; v >= 0 && rawIP == ""; v-- {
			parts := strings.Split(xffVals[v], ",")
			for i := len(parts) - 1; i >= 0; i-- {
				candidate := strings.TrimSpace(parts[i])
				if candidate != "" {
					rawIP = candidate
					break
				}
			}
		}
	}
	if rawIP == "" {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			rawIP = r.RemoteAddr
		} else {
			rawIP = host
		}
	}
	parsed := net.ParseIP(rawIP)
	if parsed == nil {
		return rawIP
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	// Collapse IPv6 to /64 network prefix
	mask := net.CIDRMask(64, 128)
	return parsed.Mask(mask).String() + "/64"
}

func maskIP(ip string) string {
	if idx := strings.IndexByte(ip, '/'); idx >= 0 {
		ip = ip[:idx]
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return "unknown"
	}
	if v4 := parsed.To4(); v4 != nil {
		return net.IPv4(v4[0], v4[1], v4[2], 0).String() + "/24"
	}
	mask := net.CIDRMask(48, 128)
	return parsed.Mask(mask).String() + "/48"
}

func constantTimeStringEqual(a, b string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

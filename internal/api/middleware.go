package api

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/agent-chat/agent-chat/internal/profile"
)

// AuthDecision represents the outcome of evaluating a non-owner request against AccessPolicy.
type AuthDecision int

const (
	AuthUnauthorized AuthDecision = iota
	AuthForbidden
	AuthAllowed
)

// AccessResult carries the authorization decision and optional enriched request or error message.
type AccessResult struct {
	Decision AuthDecision
	Request  *http.Request // Optional replacement request carrying auth scope context when Decision == AuthAllowed.
	Message  string        // Optional error message for 401/403 responses.
}

// AccessPolicy authorizes non-owner credentials on protected HTTP, WebSocket, and MCP routes.
type AccessPolicy interface {
	Authorize(r *http.Request, token string) AccessResult
}

// AccessPolicyFunc adapts an authorization function to AccessPolicy.
type AccessPolicyFunc func(r *http.Request, token string) AccessResult

func (f AccessPolicyFunc) Authorize(r *http.Request, token string) AccessResult {
	return f(r, token)
}

type SecurityConfig struct {
	Token            string
	AllowNonLoopback bool
	AllowedOrigins   []string
	AccessPolicy     AccessPolicy
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	}
	h = strings.Trim(strings.ToLower(h), "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

// IsOriginAllowed checks whether an HTTP/WebSocket Origin matches at least one configured
// allowed origin pattern (full scheme://host[:port], bare host[:port], wildcard *., or *).
func IsOriginAllowed(origin string, allowed []string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return false
	}
	for _, raw := range allowed {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if p == "*" {
			return true
		}
		if strings.Contains(p, "://") {
			pScheme, pRest, _ := strings.Cut(p, "://")
			scheme := strings.TrimSpace(pScheme)
			if !strings.EqualFold(u.Scheme, scheme) {
				continue
			}
			hostPort := strings.SplitN(pRest, "/", 2)[0]
			if matchOriginHostPort(u, scheme, hostPort) {
				return true
			}
			continue
		}
		hostPort := strings.SplitN(p, "/", 2)[0]
		if matchOriginHostPort(u, "", hostPort) {
			return true
		}
	}
	return false
}

func canonicalOriginPort(scheme, rawPort string) string {
	p := strings.TrimSpace(rawPort)
	if (strings.EqualFold(scheme, "https") && p == "443") ||
		(strings.EqualFold(scheme, "http") && p == "80") {
		return ""
	}
	return p
}

func matchOriginHostPort(u *url.URL, patScheme, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	patHost := pattern
	patPort := ""
	if h, port, err := net.SplitHostPort(pattern); err == nil {
		patHost = h
		patPort = port
	} else if !strings.HasPrefix(pattern, "[") && strings.Count(pattern, ":") == 1 {
		h, port, _ := strings.Cut(pattern, ":")
		patHost = h
		patPort = port
	}

	if patPort != "*" {
		effectiveScheme := patScheme
		if effectiveScheme == "" {
			effectiveScheme = u.Scheme
		}
		if canonicalOriginPort(u.Scheme, u.Port()) != canonicalOriginPort(effectiveScheme, patPort) {
			return false
		}
	}

	actualHost := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	targetHost := strings.Trim(strings.ToLower(patHost), "[]")
	if targetHost == "" {
		return false
	}
	if actualHost == targetHost {
		return true
	}
	if strings.HasPrefix(targetHost, "*.") {
		suffix := targetHost[1:]
		return strings.HasSuffix(actualHost, suffix) && len(actualHost) > len(suffix)
	}
	return false
}

// NormalizeWSOriginPatterns converts configured AllowedOrigins entries into
// host[:port] patterns accepted by github.com/coder/websocket, plus skipVerify when "*" is set.
func NormalizeWSOriginPatterns(allowed []string) ([]string, bool) {
	patterns := []string{"127.0.0.1:*", "localhost:*", "[::1]:*"}
	for _, raw := range allowed {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if p == "*" {
			return nil, true
		}
		scheme := ""
		if pScheme, rest, ok := strings.Cut(p, "://"); ok {
			scheme = strings.ToLower(strings.TrimSpace(pScheme))
			p = rest
		}
		p = strings.SplitN(p, "/", 2)[0]
		if p != "" {
			patterns = append(patterns, p)
			hasExplicitPort := false
			if _, _, err := net.SplitHostPort(p); err == nil {
				hasExplicitPort = true
			} else if !strings.HasPrefix(p, "[") && strings.Count(p, ":") == 1 {
				hasExplicitPort = true
			}
			if scheme == "https" {
				if strings.HasSuffix(p, ":443") {
					patterns = append(patterns, strings.TrimSuffix(p, ":443"))
				} else if !hasExplicitPort {
					patterns = append(patterns, p+":443")
				}
			} else if scheme == "http" {
				if strings.HasSuffix(p, ":80") {
					patterns = append(patterns, strings.TrimSuffix(p, ":80"))
				} else if !hasExplicitPort {
					patterns = append(patterns, p+":80")
				}
			} else if !hasExplicitPort {
				patterns = append(patterns, p+":80", p+":443")
			}
		}
	}
	return patterns, false
}

func requiresAuthPath(path string) bool {
	return strings.HasPrefix(path, "/api/") ||
		strings.HasPrefix(path, "/mcp") ||
		path == "/ws"
}

func extractToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if q := r.URL.Query().Get("token"); q != "" {
		return q
	}
	for _, hdr := range profile.Current.TokenHeaders() {
		if h := r.Header.Get(hdr); h != "" {
			return h
		}
	}
	return ""
}

func allowHeadersValue() string {
	parts := append([]string{"Authorization", "Content-Type", "Mcp-Session-Id"}, profile.Current.TokenHeaders()...)
	return strings.Join(parts, ", ")
}

// SecurityMiddleware enforces DNS-rebinding Host checks, browser Origin checks,
// CORS for local loopback origins, and optional Bearer token authentication.
func SecurityMiddleware(cfg SecurityConfig, next http.Handler) http.Handler {
	allowHeaders := allowHeadersValue()
	authRealm := fmt.Sprintf("Bearer realm=%q", profile.Current.AppName)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !cfg.AllowNonLoopback {
			if r.Host != "" && !isLoopbackHost(r.Host) {
				http.Error(w, "forbidden host: loopback only", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				if !isLoopbackOrigin(origin) {
					http.Error(w, "forbidden origin: loopback only", http.StatusForbidden)
					return
				}
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
			}
		} else if origin := r.Header.Get("Origin"); origin != "" {
			if len(cfg.AllowedOrigins) > 0 && !isLoopbackOrigin(origin) && !IsOriginAllowed(origin, cfg.AllowedOrigins) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			appendVaryHeader(w.Header(), "Origin")
			w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if cfg.Token != "" && requiresAuthPath(r.URL.Path) {
			got := extractToken(r)
			w.Header().Set("Cache-Control", "private, no-store")
			if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.Token)) != 1 {
				if cfg.AccessPolicy != nil {
					res := cfg.AccessPolicy.Authorize(r, got)
					switch res.Decision {
					case AuthAllowed:
						if res.Request != nil {
							r = res.Request
						}
					case AuthForbidden:
						msg := strings.TrimSpace(res.Message)
						if msg == "" {
							msg = "You do not have access to this action."
						}
						writeAPIError(w, http.StatusForbidden, "FORBIDDEN", msg, "")
						return
					default:
						msg := strings.TrimSpace(res.Message)
						if msg == "" {
							msg = "valid bearer token required"
						}
						w.Header().Set("WWW-Authenticate", authRealm)
						writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", msg, "")
						return
					}
				} else {
					w.Header().Set("WWW-Authenticate", authRealm)
					writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "valid bearer token required", "")
					return
				}
			}
		}

		next.ServeHTTP(w, r)
	})
}

package browser

import (
	"encoding/json"
	"regexp"
	"strings"
)

const redactedMarker = "[REDACTED]"

var (
	// Secret-looking token formats.
	secretJWTRE       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}\b`)
	secretBearerRE    = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	secretPrefixRE    = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{20,}|AKIA[0-9A-Z]{16})\b`)
	secretQueryRE     = regexp.MustCompile(`(?i)([?&][A-Za-z0-9_-]*(?:token|secret|signature|sig|api[_-]?key|key|auth|authorization|session|credential|password|passwd|passcode|code)[A-Za-z0-9_-]*=)[^&#\s"']+`)
	secretAssignRE    = regexp.MustCompile(`(?i)\b(password|passwd|passcode|secret|token|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|auth[_-]?token|authorization|session[_-]?id|csrf[_-]?token|xsrf[_-]?token|cookie)\b(\s*[:=]\s*)(["']?)[^\s"',;&}]+`)
	secretJSONFieldRE = regexp.MustCompile(`(?i)("(?:authorization|password|passwd|passcode|token|access_token|refresh_token|id_token|secret|api[_-]?key|client_secret|cookie|session[_-]?secret)"\s*:\s*)"(?:[^"\\]|\\.)*"`)
	secretPEMRE       = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
	secretFormValueRE = regexp.MustCompile(`(?i)\b(card[_-]?number|credit[_-]?card|cvv|cvc|ssn|social[_-]?security)\b(\s*[:=]\s*)(["']?)[0-9-]{6,}`)
)

func redactSecrets(text string) string {
	if text == "" {
		return text
	}
	text = secretPEMRE.ReplaceAllString(text, redactedMarker)
	text = secretJWTRE.ReplaceAllString(text, redactedMarker)
	text = secretBearerRE.ReplaceAllString(text, "${1}"+redactedMarker)
	text = secretPrefixRE.ReplaceAllString(text, redactedMarker)
	text = secretQueryRE.ReplaceAllString(text, "${1}"+redactedMarker)
	text = secretAssignRE.ReplaceAllString(text, "${1}${2}${3}"+redactedMarker)
	text = secretJSONFieldRE.ReplaceAllString(text, `${1}"`+redactedMarker+`"`)
	text = secretFormValueRE.ReplaceAllString(text, "${1}${2}${3}"+redactedMarker)
	return text
}

func sensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "-", "_")
	switch normalized {
	case "password", "passwd", "passcode", "pwd", "secret", "token", "access_token", "refresh_token", "id_token", "auth_token", "authorization", "api_key", "apikey", "client_secret", "cookie", "set_cookie", "cookie_header", "cookieheader", "session_secret", "sessionid", "session_id", "private_key", "credit_card", "card_number", "cvv", "cvc", "ssn", "csrf", "xsrf", "csrf_token", "xsrf_token", "otp", "auth_code", "verification_code", "auth", "session", "jwt", "credentials", "credential":
		return true
	}
	compact := strings.NewReplacer("_", "", "-", "").Replace(normalized)
	if strings.Contains(compact, "privatekey") || strings.Contains(compact, "credential") {
		return true
	}
	if strings.Contains(normalized, "jwt") || strings.HasSuffix(normalized, "_auth") || strings.HasPrefix(normalized, "auth_") {
		return true
	}
	if strings.HasSuffix(normalized, "_password") || strings.HasSuffix(normalized, "_secret") ||
		strings.HasSuffix(normalized, "_token") || strings.HasPrefix(normalized, "password_") ||
		strings.HasSuffix(normalized, "password") || strings.HasSuffix(normalized, "secret") ||
		strings.HasSuffix(normalized, "token") || strings.HasSuffix(normalized, "apikey") ||
		strings.HasSuffix(normalized, "api_key") || strings.HasSuffix(normalized, "sessionid") ||
		strings.HasSuffix(normalized, "session_id") || strings.HasPrefix(normalized, "secret_") ||
		strings.HasPrefix(normalized, "token_") {
		return true
	}
	return false
}

// redactValue recursively masks sensitive fields and secret-looking strings in
// decoded JSON tool results. It is used by browser_evaluate, where arbitrary JS
// results may accidentally contain credentials.
func redactValue(value any) any {
	switch typed := value.(type) {
	case string:
		return redactSecrets(typed)
	case []any:
		for i, item := range typed {
			typed[i] = redactValue(item)
		}
		return typed
	case []map[string]any:
		for i, item := range typed {
			typed[i] = redactValue(item).(map[string]any)
		}
		return typed
	case map[string]any:
		// Cookie-like records (name + value) must never expose the value even
		// if a caller builds them outside the dedicated cookie tools.
		if _, hasName := typed["name"]; hasName {
			if _, hasValue := typed["value"]; hasValue {
				if _, hasKey := typed["key"]; !hasKey {
					_, hasDomain := typed["domain"]
					_, hasPath := typed["path"]
					_, hasHTTPOnly := typed["httpOnly"]
					_, hasSecure := typed["secure"]
					_, hasSameSite := typed["sameSite"]
					if hasDomain || hasPath || hasHTTPOnly || hasSecure || hasSameSite || len(typed) <= 3 {
						typed["value"] = redactedMarker
					}
				}
			}
		}
		for key, item := range typed {
			if sensitiveKey(key) {
				switch item.(type) {
				case string, float64, bool, json.Number, nil:
					typed[key] = redactedMarker
				default:
					typed[key] = redactedMarker
				}
				continue
			}
			typed[key] = redactValue(item)
		}
		return typed
	default:
		return value
	}
}

func maskSecretValue(value string) map[string]any {
	out := map[string]any{
		"redacted": true,
		"length":   len(value),
	}
	if value == "" {
		out["redacted"] = false
		out["length"] = 0
	}
	return out
}

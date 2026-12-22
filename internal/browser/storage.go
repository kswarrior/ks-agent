package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"ks-agent/internal/fsx"
)

type browserCookie struct {
	Name         string  `json:"name"`
	Value        string  `json:"value,omitempty"`
	Domain       string  `json:"domain"`
	Path         string  `json:"path"`
	Expires      float64 `json:"expires,omitempty"`
	Size         int     `json:"size,omitempty"`
	HttpOnly     bool    `json:"httpOnly,omitempty"`
	Secure       bool    `json:"secure,omitempty"`
	Session      bool    `json:"session,omitempty"`
	SameSite     string  `json:"sameSite,omitempty"`
	Priority     string  `json:"priority,omitempty"`
	SourceScheme string  `json:"sourceScheme,omitempty"`
	SourcePort   int     `json:"sourcePort,omitempty"`
}

type storageEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func maskCookieOutput(cookie browserCookie) map[string]any {
	out := map[string]any{
		"name":     cookie.Name,
		"domain":   cookie.Domain,
		"path":     cookie.Path,
		"httpOnly": cookie.HttpOnly,
		"secure":   cookie.Secure,
		"session":  cookie.Session || cookie.Expires <= 0,
		"redacted": true,
		"hasValue": cookie.Value != "",
	}
	if cookie.Expires > 0 {
		out["expires"] = cookie.Expires
	}
	if cookie.Size > 0 {
		out["size"] = cookie.Size
	}
	if cookie.SameSite != "" {
		out["sameSite"] = cookie.SameSite
	}
	if cookie.Priority != "" {
		out["priority"] = cookie.Priority
	}
	return out
}

func (m *Manager) currentHTTPURL(ctx context.Context, t *tab) (string, error) {
	if t == nil {
		return "", errors.New("no active tab")
	}
	brief := m.pageBrief(ctx, t)
	parsed, err := url.Parse(brief.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("current page %q has no http(s) origin; provide url/domain explicitly", brief.URL)
	}
	return brief.URL, nil
}

func (m *Manager) allCookies(ctx context.Context, t *tab) ([]browserCookie, error) {
	var out struct {
		Cookies []browserCookie `json:"cookies"`
	}
	if err := m.browserCall(ctx, "Storage.getCookies", map[string]any{}, &out); err == nil {
		return out.Cookies, nil
	}
	if t == nil {
		var err error
		t, err = m.ensureTab(ctx)
		if err != nil {
			return nil, err
		}
	}
	out.Cookies = nil
	if err := m.tabCall(ctx, t, "Network.getAllCookies", nil, &out); err != nil {
		return nil, err
	}
	return out.Cookies, nil
}

func cookieMatchesDomain(cookieDomain, needle string) bool {
	needle = strings.ToLower(strings.TrimSpace(needle))
	needle = strings.TrimPrefix(needle, ".")
	if needle == "" {
		return true
	}
	domain := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cookieDomain), "."))
	return domain == needle || strings.HasSuffix(domain, "."+needle)
}

func (m *Manager) toolCookiesGet(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	urls := argStringSlice(args, "urls")
	if single := firstNonEmpty(argString(args, "url"), argString(args, "site")); single != "" {
		urls = append(urls, single)
	}
	var cookies []browserCookie
	if len(urls) > 0 {
		normalized := make([]string, 0, len(urls))
		for _, raw := range urls {
			u, err := m.normalizeURL(raw, "")
			if err != nil {
				return nil, err
			}
			normalized = append(normalized, u)
		}
		var out struct {
			Cookies []browserCookie `json:"cookies"`
		}
		if err := m.tabCall(ctx, t, "Network.getCookies", map[string]any{"urls": normalized}, &out); err != nil {
			return nil, err
		}
		cookies = out.Cookies
	} else {
		cookies, err = m.allCookies(ctx, t)
		if err != nil {
			return nil, err
		}
	}
	domainFilter := firstNonEmpty(argString(args, "domain"), argString(args, "host"))
	names := map[string]bool{}
	for _, name := range argStringSlice(args, "names") {
		names[name] = true
	}
	if name := argString(args, "name"); name != "" {
		names[name] = true
	}
	limit := argInt(args, "limit", 200, 1, 1000)
	filtered := make([]map[string]any, 0, len(cookies))
	for _, cookie := range cookies {
		if domainFilter != "" && !cookieMatchesDomain(cookie.Domain, domainFilter) {
			continue
		}
		if len(names) > 0 && !names[cookie.Name] {
			continue
		}
		filtered = append(filtered, maskCookieOutput(cookie))
		if len(filtered) >= limit {
			break
		}
	}
	return map[string]any{
		"cookieCount": len(cookies),
		"returned":    len(filtered),
		"cookies":     filtered,
		"note":        "Cookie values are always masked and never exposed.",
	}, nil
}

func normalizedSameSite(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "strict":
		return "Strict", nil
	case "lax":
		return "Lax", nil
	case "none", "no_restriction", "norestriction":
		return "None", nil
	default:
		return "", fmt.Errorf("unsupported same_site value %q (use Strict, Lax, or None)", raw)
	}
}

func (m *Manager) setCookieFromArgs(ctx context.Context, t *tab, entry map[string]any) (map[string]any, error) {
	name := argRawString(entry, "name")
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("cookie name is required")
	}
	value := argRawString(entry, "value")
	params := map[string]any{
		"name":  name,
		"value": value,
	}
	rawURL := firstNonEmpty(argString(entry, "url"), argString(entry, "site"))
	domain := argString(entry, "domain")
	if rawURL != "" {
		normalized, err := m.normalizeURL(rawURL, "")
		if err != nil {
			return nil, err
		}
		parsed, _ := url.Parse(normalized)
		if parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, errors.New("cookie url must be an http(s) URL")
		}
		// If the caller passed a full page URL, reduce it to the origin so the
		// cookie default path still works. An explicit path cannot be sent
		// together with url in CDP, so use the domain+path form for it.
		if explicitPath := argString(entry, "path"); explicitPath != "" {
			params["domain"] = parsed.Hostname()
			params["path"] = explicitPath
		} else if parsed.Path == "" {
			params["url"] = normalized
		} else {
			params["url"] = parsed.Scheme + "://" + parsed.Host + "/"
		}
	} else if domain == "" {
		current, err := m.currentHTTPURL(ctx, t)
		if err != nil {
			return nil, err
		}
		parsed, _ := url.Parse(current)
		params["url"] = parsed.Scheme + "://" + parsed.Host + "/"
	} else {
		params["domain"] = domain
		path := firstNonEmpty(argString(entry, "path"), "/")
		params["path"] = path
	}
	if path := argString(entry, "path"); path != "" && params["domain"] != nil {
		params["path"] = path
	}
	if _, ok := entry["secure"]; ok {
		params["secure"] = argBool(entry, "secure", false)
	}
	if _, ok := entry["http_only"]; ok {
		params["httpOnly"] = argBool(entry, "http_only", false)
	} else if _, ok := entry["httpOnly"]; ok {
		params["httpOnly"] = argBool(entry, "httpOnly", false)
	}
	if raw := firstNonEmpty(argString(entry, "same_site"), argString(entry, "sameSite")); raw != "" {
		sameSite, err := normalizedSameSite(raw)
		if err != nil {
			return nil, err
		}
		params["sameSite"] = sameSite
	}
	if raw, ok := entry["expires"]; ok && raw != nil {
		expires := argFloat(entry, "expires", 0)
		if expires > 0 {
			params["expires"] = expires
		}
	}
	if days := argFloat(entry, "days", 0); days > 0 {
		params["expires"] = float64(time.Now().Add(time.Duration(days*24) * time.Hour).Unix())
	} else if maxAge := argFloat(entry, "max_age", 0); maxAge > 0 {
		params["expires"] = float64(time.Now().Add(time.Duration(maxAge) * time.Second).Unix())
	}
	var result struct {
		Success bool `json:"success"`
	}
	if err := m.tabCall(ctx, t, "Network.setCookie", params, &result); err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, errors.New("browser rejected the cookie")
	}
	meta := map[string]any{
		"name":     name,
		"set":      true,
		"value":    redactedMarker,
		"redacted": true,
	}
	if domain != "" {
		meta["domain"] = domain
	}
	if path := argString(entry, "path"); path != "" {
		meta["path"] = path
	}
	return meta, nil
}

func (m *Manager) toolCookiesSet(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	entries := argSlice(args, "cookies")
	if len(entries) == 0 {
		entries = []any{args}
	}
	if len(entries) > 100 {
		return nil, errors.New("too many cookies (limit 100)")
	}
	// Setting auth-like cookies can impersonate the user on a site; require
	// confirmation when any cookie name looks credential-bearing.
	sensitiveNames := []string{}
	for _, raw := range entries {
		if entry, ok := raw.(map[string]any); ok {
			if n := argString(entry, "name"); n != "" && sensitiveKey(n) {
				sensitiveNames = append(sensitiveNames, n)
			}
		}
	}
	if len(sensitiveNames) > 0 {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm setting authentication cookies",
			Question: fmt.Sprintf("The assistant wants to set authentication-like cookie(s) %s. This can sign the browser in as another identity on the affected site(s). Allow setting these cookies? (values are never shown to you here)", strings.Join(sensitiveNames, ", ")),
			Options:  []string{"Allow", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"setCount": 0, "cancelled": true, "message": "User declined setting authentication-like cookies."}, nil
		}
	}
	results := make([]map[string]any, 0, len(entries))
	failures := make([]map[string]any, 0)
	for i, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			failures = append(failures, map[string]any{"index": i, "error": "cookie entry must be an object"})
			continue
		}
		meta, err := m.setCookieFromArgs(ctx, t, entry)
		if err != nil {
			name := argRawString(entry, "name")
			if name == "" {
				name = fmt.Sprintf("cookies[%d]", i)
			}
			failures = append(failures, map[string]any{"name": name, "error": err.Error()})
			continue
		}
		results = append(results, meta)
	}
	out := map[string]any{
		"setCount": len(results),
		"cookies":  results,
		"failed":   len(failures),
	}
	if len(failures) > 0 {
		out["failures"] = failures
	}
	if len(results) == 0 && len(failures) > 0 {
		return nil, fmt.Errorf("no cookies were set: %v", failures[0]["error"])
	}
	return out, nil
}

func (m *Manager) toolCookiesClear(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	name := argString(args, "name")
	rawURL := firstNonEmpty(argString(args, "url"), argString(args, "site"))
	domain := argString(args, "domain")
	scope := "all cookies in the browser profile"
	if name != "" || domain != "" || rawURL != "" {
		parts := []string{}
		if name != "" {
			parts = append(parts, "name="+name)
		}
		if domain != "" {
			parts = append(parts, "domain="+domain)
		}
		if rawURL != "" {
			parts = append(parts, "url="+rawURL)
		}
		scope = "matching cookies (" + strings.Join(parts, ", ") + ")"
	}
	approved, err := requireConfirmation(ctx, opts, UserPrompt{
		Header:   "Confirm clearing cookies",
		Question: fmt.Sprintf("The assistant wants to delete %s. This can sign you out of websites. Allow this deletion?", scope),
		Options:  []string{"Delete cookies", "Cancel"},
	})
	if err != nil {
		return nil, err
	}
	if !approved {
		return map[string]any{"cleared": false, "cancelled": true, "message": "User declined clearing cookies."}, nil
	}
	if name != "" || domain != "" || rawURL != "" {
		params := map[string]any{}
		if name != "" {
			params["name"] = name
		}
		if rawURL != "" {
			normalized, err := m.normalizeURL(rawURL, "")
			if err != nil {
				return nil, err
			}
			parsed, _ := url.Parse(normalized)
			if parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return nil, errors.New("cookie url must be an http(s) URL")
			}
			params["url"] = parsed.Scheme + "://" + parsed.Host + "/"
			if domain != "" {
				params["domain"] = domain
			}
		} else if domain != "" {
			params["domain"] = domain
		}
		if path := argString(args, "path"); path != "" {
			params["path"] = path
		}
		if name != "" {
			if err := m.tabCall(ctx, t, "Network.deleteCookies", params, nil); err != nil {
				return nil, err
			}
			return map[string]any{"cleared": true, "scope": scope, "message": "Matching cookie deleted."}, nil
		}
		// Domain/url-only deletion: find matching cookies and delete each.
		cookies, err := m.allCookies(ctx, t)
		if err != nil {
			return nil, err
		}
		host := domain
		if host == "" && rawURL != "" {
			// Use the normalized URL: the raw argument may be a bare host
			// ("example.com") whose Hostname() is empty, which would match
			// (and delete) every cookie in the profile.
			if rawParamsURL, _ := params["url"].(string); rawParamsURL != "" {
				if parsed, err := url.Parse(rawParamsURL); err == nil {
					host = parsed.Hostname()
				}
			}
		}
		if host == "" {
			return nil, errors.New("could not determine the cookie scope host; specify a domain or a full http(s) url")
		}
		deleted := 0
		failures := 0
		for _, cookie := range cookies {
			if !cookieMatchesDomain(cookie.Domain, host) {
				continue
			}
			if p := argString(args, "path"); p != "" && cookie.Path != p {
				continue
			}
			delParams := map[string]any{"name": cookie.Name, "domain": cookie.Domain, "path": cookie.Path}
			if err := m.tabCall(ctx, t, "Network.deleteCookies", delParams, nil); err != nil {
				failures++
				continue
			}
			deleted++
		}
		return map[string]any{"cleared": true, "scope": scope, "deleted": deleted, "failed": failures}, nil
	}
	var result struct {
		Success bool `json:"success"`
	}
	if err := m.browserCall(ctx, "Storage.clearCookies", map[string]any{}, &result); err != nil {
		if fallbackErr := m.tabCall(ctx, t, "Network.clearBrowserCookies", nil, nil); fallbackErr != nil {
			return nil, err
		}
	}
	return map[string]any{"cleared": true, "scope": scope, "message": "All browser cookies deleted."}, nil
}

// ---------------------------------------------------------------------------
// Web storage (localStorage / sessionStorage)
// ---------------------------------------------------------------------------

const jsCollectStorage = `
const collect = (store) => {
  const out = [];
  try {
    for (let i = 0; i < store.length; i++) {
      const key = store.key(i);
      if (key == null) continue;
      out.push({key: String(key), value: String(store.getItem(key) || '')});
    }
  } catch (e) {}
  return out;
};
return {
  url: location.href || '',
  origin: location.origin || '',
  local: collect(localStorage),
  session: collect(sessionStorage)
};
`

func normalizeStorageType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "local", "localstorage", "local_storage":
		return "local", nil
	case "session", "sessionstorage", "session_storage":
		return "session", nil
	case "both", "all":
		return "both", nil
	default:
		return "", fmt.Errorf("unsupported storage type %q (use local or session)", raw)
	}
}

func maskStorageEntries(kind string, entries []storageEntry, prefix string, keys map[string]bool, limit int) ([]map[string]any, int) {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if prefix != "" && !strings.HasPrefix(entry.Key, prefix) {
			continue
		}
		if len(keys) > 0 && !keys[entry.Key] {
			continue
		}
		if len(out) >= limit {
			break
		}
		item := map[string]any{"key": entry.Key, "storage": kind}
		if sensitiveKey(entry.Key) || entry.Key == "" {
			item["value"] = redactedMarker
			item["redacted"] = true
			item["hasValue"] = entry.Value != ""
		} else {
			value := redactSecrets(entry.Value)
			if len(value) > 4000 {
				value = value[:4000] + "…"
				item["truncated"] = true
			}
			item["value"] = value
		}
		out = append(out, item)
	}
	return out, len(out)
}

func (m *Manager) toolStorageGet(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	kind, err := normalizeStorageType(argString(args, "type"))
	if err != nil {
		return nil, err
	}
	if argString(args, "type") == "" && !argBool(args, "session", false) && !argBool(args, "local", false) {
		// Most callers want both when unspecified; include both.
		kind = "both"
	} else if argBool(args, "session", false) && !argBool(args, "local", false) {
		kind = "session"
	} else if argBool(args, "local", false) && !argBool(args, "session", false) {
		kind = "local"
	}
	var raw struct {
		URL     string         `json:"url"`
		Origin  string         `json:"origin"`
		Local   []storageEntry `json:"local"`
		Session []storageEntry `json:"session"`
	}
	if err := m.evalScript(ctx, t, nil, jsCollectStorage, &raw); err != nil {
		return nil, err
	}
	prefix := argString(args, "prefix")
	keys := map[string]bool{}
	for _, key := range argStringSlice(args, "keys") {
		keys[key] = true
	}
	if key := argString(args, "key"); key != "" {
		keys[key] = true
	}
	limit := argInt(args, "limit", 200, 1, 2000)
	items := make([]map[string]any, 0)
	if kind == "local" || kind == "both" {
		masked, _ := maskStorageEntries("local", raw.Local, prefix, keys, limit-len(items))
		items = append(items, masked...)
	}
	if kind == "session" || kind == "both" {
		masked, _ := maskStorageEntries("session", raw.Session, prefix, keys, limit-len(items))
		items = append(items, masked...)
	}
	return map[string]any{
		"url":          raw.URL,
		"origin":       raw.Origin,
		"localCount":   len(raw.Local),
		"sessionCount": len(raw.Session),
		"returned":     len(items),
		"entries":      items,
	}, nil
}

func (m *Manager) toolStorageSet(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	kind, err := normalizeStorageType(argString(args, "type"))
	if err != nil {
		return nil, err
	}
	// Honor the session/local boolean shorthand documented in the tool
	// schema when no explicit type was given (mirrors toolStorageGet).
	if argString(args, "type") == "" {
		if argBool(args, "session", false) && !argBool(args, "local", false) {
			kind = "session"
		} else if argBool(args, "local", false) && !argBool(args, "session", false) {
			kind = "local"
		}
	}
	if kind == "both" {
		return nil, errors.New("choose one storage type: local or session")
	}
	clearStore := argBool(args, "clear", false)
	removeKeys := argStringSlice(args, "remove")
	if remove := argString(args, "remove_key"); remove != "" {
		removeKeys = append(removeKeys, remove)
	}
	if clearStore || len(removeKeys) > 0 {
		action := "remove keys " + strings.Join(removeKeys, ", ")
		if clearStore {
			action = "clear all " + kind + " storage"
		}
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm deleting site storage",
			Question: fmt.Sprintf("The assistant wants to %s for %s. This can remove saved preferences or sign-in data for the site. Allow this deletion?", action, kind),
			Options:  []string{"Delete storage", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"updated": false, "cancelled": true, "message": "User declined deleting site storage."}, nil
		}
		body := `
const store = args.kind === 'session' ? sessionStorage : localStorage;
if (args.clear) {
  store.clear();
  return {cleared: true, origin: location.origin || '', count: 0};
}
let removed = 0;
for (const key of (args.remove || [])) {
  try { store.removeItem(String(key)); removed++; } catch (e) {}
}
return {cleared: false, removed, origin: location.origin || ''};
`
		var out map[string]any
		if err := m.evalScript(ctx, t, map[string]any{"kind": kind, "clear": clearStore, "remove": removeKeys}, body, &out); err != nil {
			return nil, err
		}
		out["storage"] = kind
		out["updated"] = true
		return out, nil
	}
	items := map[string]string{}
	if mapItems := argMap(args, "items"); len(mapItems) > 0 {
		for key, raw := range mapItems {
			switch typed := raw.(type) {
			case string:
				items[key] = typed
			case nil:
				items[key] = ""
			case float64, bool, json.Number:
				items[key] = fmt.Sprint(typed)
			default:
				data, _ := json.Marshal(typed)
				items[key] = string(data)
			}
		}
	}
	if key := argRawString(args, "key"); strings.TrimSpace(key) != "" {
		items[key] = argRawString(args, "value")
	}
	if len(items) == 0 {
		return nil, errors.New("provide key/value or items")
	}
	if len(items) > 200 {
		return nil, errors.New("too many items (limit 200)")
	}
	sensitiveWriteKeys := []string{}
	for key := range items {
		if sensitiveKey(key) {
			sensitiveWriteKeys = append(sensitiveWriteKeys, key)
		}
	}
	if len(sensitiveWriteKeys) > 0 {
		sort.Strings(sensitiveWriteKeys)
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm writing authentication-like storage keys",
			Question: fmt.Sprintf("The assistant wants to write %s key(s) %s on this site. Authentication-like storage can change who the browser appears signed in as. Allow this write? (values are never shown to you here)", kind, strings.Join(sensitiveWriteKeys, ", ")),
			Options:  []string{"Allow", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"storage": kind, "stored": 0, "cancelled": true, "message": "User declined writing authentication-like storage keys."}, nil
		}
	}
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	body := `
const store = args.kind === 'session' ? sessionStorage : localStorage;
let stored = 0;
const failed = [];
for (const item of (args.items || [])) {
  try {
    store.setItem(String(item.key), String(item.value));
    stored++;
  } catch (e) {
    failed.push({key: String(item.key), error: String(e && e.message || e)});
  }
}
return {stored, failed, origin: location.origin || '', url: location.href || ''};
`
	list := make([]map[string]any, 0, len(items))
	for _, key := range keys {
		list = append(list, map[string]any{"key": key, "value": items[key]})
	}
	var res struct {
		Stored int              `json:"stored"`
		Failed []map[string]any `json:"failed"`
		Origin string           `json:"origin"`
		URL    string           `json:"url"`
	}
	if err := m.evalScript(ctx, t, map[string]any{"kind": kind, "items": list}, body, &res); err != nil {
		return nil, err
	}
	entriesOut := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		entry := map[string]any{"key": key, "stored": true}
		if sensitiveKey(key) {
			entry["value"] = redactedMarker
			entry["redacted"] = true
		} else {
			entry["value"] = redactSecrets(items[key])
		}
		entriesOut = append(entriesOut, entry)
	}
	for _, failure := range res.Failed {
		key := fmt.Sprint(failure["key"])
		for i := range entriesOut {
			if entriesOut[i]["key"] == key {
				entriesOut[i]["stored"] = false
				entriesOut[i]["error"] = fmt.Sprint(failure["error"])
			}
		}
	}
	if res.Stored == 0 && len(res.Failed) > 0 {
		return nil, fmt.Errorf("storage write failed: %v", res.Failed[0]["error"])
	}
	return map[string]any{
		"storage": kind,
		"origin":  res.Origin,
		"url":     res.URL,
		"stored":  res.Stored,
		"entries": entriesOut,
		"failed":  len(res.Failed),
	}, nil
}

// ---------------------------------------------------------------------------
// Session save / restore
// ---------------------------------------------------------------------------

type savedTab struct {
	URL            string         `json:"url"`
	Title          string         `json:"title,omitempty"`
	Active         bool           `json:"active,omitempty"`
	LocalStorage   []storageEntry `json:"localStorage,omitempty"`
	SessionStorage []storageEntry `json:"sessionStorage,omitempty"`
}

type savedSession struct {
	Version    int             `json:"version"`
	SavedAt    int64           `json:"savedAt"`
	ProfileDir string          `json:"profileDir,omitempty"`
	Name       string          `json:"name,omitempty"`
	Cookies    []browserCookie `json:"cookies"`
	Tabs       []savedTab      `json:"tabs"`
}

var sessionNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func sanitizeSessionName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "default"
	}
	name = strings.TrimSuffix(name, ".json")
	if !sessionNameRE.MatchString(name) {
		return "", errors.New("session name must contain only letters, numbers, dot, dash and underscore (max 64 chars)")
	}
	return name, nil
}

func (m *Manager) sessionDir() string {
	return filepath.Join(m.cfg.ConfigDir, "browser", "sessions")
}

func (m *Manager) sessionSavePath(ctx context.Context, args map[string]any, opts ToolOptions) (string, error) {
	dir := m.sessionDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create session directory: %w", err)
	}
	rawPath := argString(args, "path")
	name := argString(args, "name")
	if rawPath == "" {
		safe, err := sanitizeSessionName(name)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, safe+".json"), nil
	}
	var candidate string
	if filepath.IsAbs(rawPath) {
		candidate = filepath.Clean(rawPath)
	} else if !strings.ContainsAny(rawPath, `/\`) {
		safe, err := sanitizeSessionName(rawPath)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, safe+".json"), nil
	} else if strings.TrimSpace(opts.ProjectRoot) != "" {
		clean, err := fsx.CleanRelative(rawPath)
		if err != nil {
			return "", fmt.Errorf("invalid session path %q: %w", rawPath, err)
		}
		candidate = filepath.Join(opts.ProjectRoot, filepath.FromSlash(clean))
	} else {
		return "", fmt.Errorf("relative session path %q requires a project root", rawPath)
	}
	if !strings.HasSuffix(strings.ToLower(candidate), ".json") {
		candidate += ".json"
	}
	if inside, _ := pathWithinRoot(candidate, dir); !inside {
		if insideProfile, _ := pathWithinRoot(candidate, m.cfg.ConfigDir); !insideProfile {
			approved, err := requireConfirmation(ctx, opts, UserPrompt{
				Header:   "Confirm session file location",
				Question: fmt.Sprintf("The assistant wants to write a browser session file (which contains authentication cookies and site storage) to:\n%s\n\nAllow writing this file there?", candidate),
				Options:  []string{"Allow", "Cancel"},
			})
			if err != nil {
				return "", err
			}
			if !approved {
				return "", errors.New("session save cancelled: the user did not approve the session file location")
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(candidate), 0o700); err != nil {
		return "", err
	}
	return candidate, nil
}

func (m *Manager) sessionLoadPath(args map[string]any, opts ToolOptions) (string, error) {
	dir := m.sessionDir()
	rawPath := argString(args, "path")
	name := argString(args, "name")
	candidates := []string{}
	if rawPath == "" {
		safe, err := sanitizeSessionName(name)
		if err != nil {
			return "", err
		}
		candidates = append(candidates, filepath.Join(dir, safe+".json"))
	} else if filepath.IsAbs(rawPath) {
		candidates = append(candidates, filepath.Clean(rawPath))
	} else if !strings.ContainsAny(rawPath, `/\`) {
		safe, err := sanitizeSessionName(rawPath)
		if err != nil {
			return "", err
		}
		candidates = append(candidates, filepath.Join(dir, safe+".json"))
		if strings.TrimSpace(opts.ProjectRoot) != "" {
			if clean, err := fsx.CleanRelative(rawPath); err == nil {
				candidates = append(candidates, filepath.Join(opts.ProjectRoot, filepath.FromSlash(clean))+".json")
			}
		}
	} else {
		if strings.TrimSpace(opts.ProjectRoot) != "" {
			clean, err := fsx.CleanRelative(rawPath)
			if err != nil {
				return "", fmt.Errorf("invalid session path %q: %w", rawPath, err)
			}
			candidates = append(candidates, filepath.Join(opts.ProjectRoot, filepath.FromSlash(clean)))
		}
		candidates = append(candidates, filepath.Join(dir, filepath.Base(rawPath)))
	}
	for _, candidate := range candidates {
		if !strings.HasSuffix(strings.ToLower(candidate), ".json") {
			candidate += ".json"
		}
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			if info.Size() > 10<<20 {
				return "", errors.New("session file is too large (limit 10 MB)")
			}
			return candidate, nil
		}
	}
	return "", fmt.Errorf("session file not found (looked for %q)", strings.Join(candidates, ", "))
}

func originOf(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func (m *Manager) collectTabStorage(ctx context.Context, t *tab) ([]storageEntry, []storageEntry) {
	var raw struct {
		Local   []storageEntry `json:"local"`
		Session []storageEntry `json:"session"`
	}
	if err := m.evalScript(ctx, t, nil, jsCollectStorage, &raw); err != nil {
		return nil, nil
	}
	return raw.Local, raw.Session
}

func (m *Manager) toolSessionSave(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	target, err := m.sessionSavePath(ctx, args, opts)
	if err != nil {
		return nil, err
	}
	cookies, err := m.allCookies(ctx, t)
	if err != nil {
		return nil, err
	}
	m.syncTabs(ctx)
	tabs := m.allTabsLocked()
	saved := savedSession{
		Version:    1,
		SavedAt:    time.Now().UnixMilli(),
		ProfileDir: m.cfg.BrowserProfileDir,
		Cookies:    cookies,
	}
	name := argString(args, "name")
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(target), ".json")
	}
	saved.Name = name
	active := m.activeTab()
	localCount, sessionCount := 0, 0
	for _, tab := range tabs {
		brief := m.safeBrief(ctx, tab)
		if brief.URL == "" || brief.URL == "about:blank" {
			continue
		}
		if _, perr := url.Parse(brief.URL); perr != nil {
			continue
		}
		local, session := m.collectTabStorage(ctx, tab)
		localCount += len(local)
		sessionCount += len(session)
		saved.Tabs = append(saved.Tabs, savedTab{
			URL:            brief.URL,
			Title:          brief.Title,
			Active:         active != nil && tab.id == active.id,
			LocalStorage:   local,
			SessionStorage: session,
		})
	}
	if len(saved.Tabs) == 0 && t != nil {
		brief := m.safeBrief(ctx, t)
		if brief.URL != "" {
			local, session := m.collectTabStorage(ctx, t)
			localCount += len(local)
			sessionCount += len(session)
			saved.Tabs = append(saved.Tabs, savedTab{
				URL: brief.URL, Title: brief.Title, Active: true,
				LocalStorage: local, SessionStorage: session,
			})
		}
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return nil, err
	}
	tempPath := target + ".tmp"
	if err := os.WriteFile(tempPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("write session file: %w", err)
	}
	if err := os.Chmod(tempPath, 0o600); err != nil {
		_ = os.Remove(tempPath)
		return nil, err
	}
	if err := os.Rename(tempPath, target); err != nil {
		_ = os.Remove(tempPath)
		return nil, err
	}
	out := map[string]any{
		"saved":          true,
		"name":           saved.Name,
		"path":           target,
		"cookieCount":    len(saved.Cookies),
		"tabCount":       len(saved.Tabs),
		"localStorage":   localCount,
		"sessionStorage": sessionCount,
		"savedAt":        saved.SavedAt,
		"size":           len(data),
		"profileDir":     saved.ProfileDir,
		"note":           "Session files contain authentication cookies and site storage. File contents are never returned in tool output and the file is readable only by the current user.",
	}
	return out, nil
}

func restoreStorageOnTab(ctx context.Context, m *Manager, t *tab, saved savedTab) (int, error) {
	if len(saved.LocalStorage) == 0 && len(saved.SessionStorage) == 0 {
		return 0, nil
	}
	wantOrigin := originOf(saved.URL)
	if wantOrigin == "" {
		return 0, nil
	}
	brief := m.safeBrief(ctx, t)
	if originOf(brief.URL) != wantOrigin {
		return 0, nil
	}
	body := `
const setAll = (store, entries) => {
  let count = 0;
  for (const entry of (entries || [])) {
    try {
      if (!entry || typeof entry.key !== 'string' || typeof entry.value !== 'string') continue;
      store.setItem(entry.key, entry.value);
      count++;
    } catch (e) {}
  }
  return count;
};
return {
  origin: location.origin || '',
  local: setAll(localStorage, args.local),
  session: setAll(sessionStorage, args.session)
};
`
	var out struct {
		Origin  string `json:"origin"`
		Local   int    `json:"local"`
		Session int    `json:"session"`
	}
	if err := m.evalScript(ctx, t, map[string]any{"local": saved.LocalStorage, "session": saved.SessionStorage}, body, &out); err != nil {
		return 0, err
	}
	return out.Local + out.Session, nil
}

func (m *Manager) toolSessionRestore(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	path, err := m.sessionLoadPath(args, opts)
	if err != nil {
		return nil, err
	}
	// A session file carries authentication cookies/storage, so restoring
	// one from outside the app's own session/profile/project locations
	// requires explicit user approval.
	insideApproved := false
	for _, root := range []string{m.sessionDir(), m.cfg.ConfigDir, opts.ProjectRoot} {
		if root != "" {
			if inside, _ := pathWithinRoot(path, root); inside {
				insideApproved = true
				break
			}
		}
	}
	if !insideApproved {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm restoring browser session",
			Question: fmt.Sprintf("The assistant wants to restore cookies and site storage from this session file:\n%s\n\nRestoring it can sign the browser in as whoever owns that session. Allow this restore?", path),
			Options:  []string{"Allow", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"restored": false, "cancelled": true, "message": "User declined restoring the session file."}, nil
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var saved savedSession
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("invalid session file: %w", err)
	}
	if saved.Version != 1 {
		return nil, fmt.Errorf("unsupported session file version %d", saved.Version)
	}
	if len(saved.Cookies) > 5000 || len(saved.Tabs) > 100 {
		return nil, errors.New("session file contains too many cookies or tabs")
	}
	t, err := m.ensureTab(ctx)
	if err != nil {
		return nil, err
	}
	// Honor an explicit tab_id: restore storage onto that tab instead of
	// the active tab.
	if explicit := argString(args, "tab_id"); explicit != "" {
		m.mu.Lock()
		found := m.tabsByID[explicit]
		m.mu.Unlock()
		if found == nil || found.closing {
			return nil, fmt.Errorf("tab_id %q not found", explicit)
		}
		t = found
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	restoreCookies := argBool(args, "cookies", true)
	restoreTabs := argBool(args, "tabs", true)
	restoreStorage := argBool(args, "storage", true)

	cookiesSet, cookiesFailed := 0, 0
	cookieErrors := []string{}
	if restoreCookies {
		for _, cookie := range saved.Cookies {
			params := map[string]any{
				"name":     cookie.Name,
				"value":    cookie.Value,
				"path":     firstNonEmpty(cookie.Path, "/"),
				"httpOnly": cookie.HttpOnly,
				"secure":   cookie.Secure,
			}
			if cookie.Domain != "" {
				params["domain"] = cookie.Domain
			}
			if cookie.Expires > 0 {
				params["expires"] = cookie.Expires
			}
			if cookie.SameSite != "" {
				params["sameSite"] = cookie.SameSite
			}
			if cookie.Priority != "" {
				params["priority"] = cookie.Priority
			}
			if cookie.SourceScheme != "" {
				params["sourceScheme"] = cookie.SourceScheme
			}
			if cookie.SourcePort > 0 {
				params["sourcePort"] = cookie.SourcePort
			}
			var result struct {
				Success bool `json:"success"`
			}
			// SetCookie requires either url or domain; cookies without a domain
			// cannot be restored safely.
			if cookie.Domain == "" {
				cookiesFailed++
				if len(cookieErrors) < 5 {
					cookieErrors = append(cookieErrors, cookie.Name+": missing domain")
				}
				continue
			}
			if err := m.tabCall(ctx, t, "Network.setCookie", params, &result); err != nil || !result.Success {
				cookiesFailed++
				if len(cookieErrors) < 5 {
					msg := "rejected"
					if err != nil {
						msg = err.Error()
					}
					cookieErrors = append(cookieErrors, cookie.Name+": "+msg)
				}
				continue
			}
			cookiesSet++
		}
	}

	tabsRestored := 0
	storageRestored := 0
	activeTarget := t
	createdTabs := make([]*tab, 0)
	usedExisting := map[string]bool{}
	if restoreTabs {
		m.syncTabs(ctx)
		existing := m.allTabsLocked()
		existingByURL := map[string]*tab{}
		for _, tab := range existing {
			brief := m.safeBrief(ctx, tab)
			if brief.URL != "" && !usedExisting[tab.id] {
				existingByURL[brief.URL] = tab
			}
		}
		for _, savedTab := range saved.Tabs {
			normalized, nerr := m.normalizeURL(savedTab.URL, opts.ProjectRoot)
			if nerr != nil {
				continue
			}
			var tab *tab
			if found := existingByURL[normalized]; found != nil && !usedExisting[found.id] {
				usedExisting[found.id] = true
				tab = found
			} else {
				created, cerr := m.createTabLocked(ctx, normalized, false, false)
				if cerr != nil {
					continue
				}
				usedExisting[created.id] = true
				tab = created
				createdTabs = append(createdTabs, created)
				_ = m.waitSettle(ctx, tab, 20*time.Second, false)
			}
			tabsRestored++
			if savedTab.Active {
				activeTarget = tab
			}
			if restoreStorage {
				count, serr := restoreStorageOnTab(ctx, m, tab, savedTab)
				if serr == nil {
					storageRestored += count
				}
			}
		}
	} else if restoreStorage && t != nil {
		for _, savedTab := range saved.Tabs {
			brief := m.safeBrief(ctx, t)
			if originOf(brief.URL) == originOf(savedTab.URL) {
				count, serr := restoreStorageOnTab(ctx, m, t, savedTab)
				if serr == nil {
					storageRestored += count
				}
				break
			}
		}
	}
	if activeTarget != nil {
		m.mu.Lock()
		m.activeID = activeTarget.id
		m.mu.Unlock()
		_ = m.tabCall(ctx, activeTarget, "Page.bringToFront", nil, nil)
	}
	if len(createdTabs) > 0 {
		brief := m.safeBrief(ctx, t)
		if brief.URL == "about:blank" {
			keep := false
			for _, savedTab := range saved.Tabs {
				if originOf(savedTab.URL) == "" && savedTab.URL == "about:blank" {
					keep = true
				}
			}
			if !keep && t.id != activeTarget.id {
				_ = m.closeTabLocked(ctx, t)
			}
		}
	}
	m.syncTabs(ctx)
	brief := m.safeBrief(ctx, activeTarget)
	out := map[string]any{
		"restored":             true,
		"path":                 path,
		"savedAt":              saved.SavedAt,
		"name":                 saved.Name,
		"cookiesRestored":      cookiesSet,
		"cookiesFailed":        cookiesFailed,
		"tabsRestored":         tabsRestored,
		"storageKeysRestored":  storageRestored,
		"activeTabId":          activeTarget.id,
		"url":                  brief.URL,
		"title":                brief.Title,
		"cookieValuesReturned": false,
	}
	if len(cookieErrors) > 0 {
		out["cookieErrors"] = cookieErrors
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Clear browsing data
// ---------------------------------------------------------------------------

func normalizeDataTypes(args map[string]any) ([]string, error) {
	raw := argStringSlice(args, "types")
	if len(raw) == 0 {
		if single := argString(args, "type"); single != "" {
			raw = append(raw, single)
		}
	}
	if len(raw) == 0 {
		raw = []string{"all"}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		key := strings.ToLower(strings.TrimSpace(item))
		key = strings.ReplaceAll(key, "-", "_")
		var canonical string
		switch key {
		case "all", "everything":
			canonical = "all"
		case "cookies", "cookie":
			canonical = "cookies"
		case "cache", "http_cache", "cache_storage":
			canonical = "cache"
		case "local_storage", "localstorage", "local":
			canonical = "local_storage"
		case "session_storage", "sessionstorage", "session":
			canonical = "session_storage"
		case "indexeddb", "indexed_db", "idb":
			canonical = "indexeddb"
		case "service_workers", "serviceworker", "serviceworkers":
			canonical = "service_workers"
		case "history":
			canonical = "history"
		default:
			return nil, fmt.Errorf("unsupported data type %q (use cookies, cache, local_storage, session_storage, indexeddb, service_workers, history, or all)", item)
		}
		if !seen[canonical] {
			seen[canonical] = true
			out = append(out, canonical)
		}
	}
	return out, nil
}

func dataTypeIncludes(types []string, wanted string) bool {
	for _, item := range types {
		if item == "all" || item == wanted {
			return true
		}
	}
	return false
}

func (m *Manager) clearCookiesForOrigin(ctx context.Context, t *tab, host string) (int, error) {
	cookies, err := m.allCookies(ctx, t)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, cookie := range cookies {
		if host != "" && !cookieMatchesDomain(cookie.Domain, host) {
			continue
		}
		if err := m.tabCall(ctx, t, "Network.deleteCookies", map[string]any{
			"name": cookie.Name, "domain": cookie.Domain, "path": cookie.Path,
		}, nil); err != nil {
			continue
		}
		deleted++
	}
	return deleted, nil
}

func (m *Manager) clearTabWebStorage(ctx context.Context, tabs []*tab, kind string, origin string) int {
	cleared := 0
	body := `
const which = args.kind === 'session' ? sessionStorage : localStorage;
which.clear();
return {origin: location.origin || ''};
`
	for _, tab := range tabs {
		if origin != "" && originOf(m.safeBrief(ctx, tab).URL) != origin {
			continue
		}
		if err := m.evalScript(ctx, tab, map[string]any{"kind": kind}, body, nil); err == nil {
			cleared++
		}
	}
	return cleared
}

func (m *Manager) toolClearData(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	types, err := normalizeDataTypes(args)
	if err != nil {
		return nil, err
	}
	rawOrigin := argString(args, "origin")
	if rawOrigin == "" {
		rawOrigin = argString(args, "url")
	}
	origin := ""
	if rawOrigin != "" {
		n := rawOrigin
		if !strings.Contains(n, "://") {
			n = "https://" + n
		}
		parsed, perr := url.Parse(n)
		if perr != nil || parsed.Host == "" {
			return nil, fmt.Errorf("invalid origin %q", rawOrigin)
		}
		origin = parsed.Scheme + "://" + parsed.Host
	}
	scope := "all sites in this browser profile"
	if origin != "" {
		scope = "site " + origin
	}
	approved, err := requireConfirmation(ctx, opts, UserPrompt{
		Header:   "Confirm clearing browsing data",
		Question: fmt.Sprintf("The assistant wants to delete browser data (%s) for %s. This can sign you out and permanently remove local site data. Allow this deletion?", strings.Join(types, ", "), scope),
		Options:  []string{"Delete data", "Cancel"},
	})
	if err != nil {
		return nil, err
	}
	if !approved {
		return map[string]any{"cleared": false, "cancelled": true, "message": "User declined clearing browsing data."}, nil
	}
	m.syncTabs(ctx)
	tabs := m.allTabsLocked()
	result := map[string]any{}
	host := ""
	if origin != "" {
		if parsed, perr := url.Parse(origin); perr == nil {
			host = parsed.Hostname()
		}
	}
	// Cookies
	if dataTypeIncludes(types, "cookies") {
		if origin != "" {
			deleted, cerr := m.clearCookiesForOrigin(ctx, t, host)
			if cerr != nil {
				return nil, cerr
			}
			result["cookies"] = map[string]any{"deleted": deleted, "scope": origin}
		} else {
			if cerr := m.browserCall(ctx, "Storage.clearCookies", map[string]any{}, nil); cerr != nil {
				if fallbackErr := m.tabCall(ctx, t, "Network.clearBrowserCookies", nil, nil); fallbackErr != nil {
					return nil, cerr
				}
			}
			result["cookies"] = map[string]any{"cleared": true}
		}
	}
	// Cache
	if dataTypeIncludes(types, "cache") {
		clearedTabs := 0
		for _, tab := range tabs {
			if origin != "" && originOf(m.safeBrief(ctx, tab).URL) != origin {
				continue
			}
			if m.tabCall(ctx, tab, "Network.clearBrowserCache", nil, nil) == nil {
				clearedTabs++
			}
		}
		result["cache"] = map[string]any{"clearedTabs": clearedTabs}
	}
	// Local and session storage
	if dataTypeIncludes(types, "local_storage") {
		cleared := 0
		if origin != "" {
			cleared = m.clearTabWebStorage(ctx, tabs, "local", origin)
			_ = m.browserCall(ctx, "Storage.clearDataForOrigin", map[string]any{"origin": origin, "storageTypes": "local_storage"}, nil)
		} else {
			cleared = m.clearTabWebStorage(ctx, tabs, "local", "")
		}
		result["local_storage"] = map[string]any{"clearedTabs": cleared}
	}
	if dataTypeIncludes(types, "session_storage") {
		cleared := m.clearTabWebStorage(ctx, tabs, "session", origin)
		result["session_storage"] = map[string]any{"clearedTabs": cleared}
	}
	// IndexedDB and service workers
	storageTypes := []string{}
	if dataTypeIncludes(types, "indexeddb") {
		storageTypes = append(storageTypes, "indexeddb")
	}
	if dataTypeIncludes(types, "service_workers") {
		storageTypes = append(storageTypes, "service_workers")
	}
	if dataTypeIncludes(types, "all") {
		storageTypes = append(storageTypes, "all")
	}
	if len(storageTypes) > 0 {
		if origin != "" {
			if err := m.browserCall(ctx, "Storage.clearDataForOrigin", map[string]any{
				"origin": origin, "storageTypes": strings.Join(storageTypes, ","),
			}, nil); err != nil {
				return nil, err
			}
			result["siteData"] = map[string]any{"origin": origin, "storageTypes": storageTypes}
		} else {
			dataTypes := []string{}
			for _, item := range storageTypes {
				switch item {
				case "indexeddb":
					dataTypes = append(dataTypes, "indexedDB")
				case "service_workers":
					dataTypes = append(dataTypes, "serviceWorkers")
				case "all":
					dataTypes = []string{"cookies", "cache", "fileSystems", "indexedDB", "localStorage", "shaderCache", "websql", "serviceWorkers", "cacheStorage", "interestGroups", "attributionReporting", "sharedStorage", "storageBuckets"}
				}
			}
			if len(dataTypes) > 0 {
				if err := m.browserCall(ctx, "Browser.clearBrowsingData", map[string]any{"dataTypes": dataTypes}, nil); err != nil {
					return nil, err
				}
				result["siteData"] = map[string]any{"dataTypes": dataTypes}
			}
		}
	}
	// History is tracked in tab state; also clear search state.
	if dataTypeIncludes(types, "history") {
		clearedTabs := 0
		for _, tab := range tabs {
			tab.mu.Lock()
			tab.history = nil
			tab.search = nil
			tab.mu.Unlock()
			clearedTabs++
		}
		result["history"] = map[string]any{"clearedTabs": clearedTabs}
	}
	m.mu.Lock()
	if m.verification != nil && (origin == "" || originOf(m.verification.URL) == origin) {
		m.verification = nil
		m.verificationTab = ""
	}
	m.mu.Unlock()
	if dataTypeIncludes(types, "all") {
		for _, tab := range tabs {
			_ = m.tabCall(ctx, tab, "Network.clearBrowserCache", nil, nil)
		}
		m.clearTabWebStorage(ctx, tabs, "local", origin)
		m.clearTabWebStorage(ctx, tabs, "session", origin)
	}
	return map[string]any{
		"cleared": true,
		"types":   types,
		"origin":  origin,
		"results": result,
		"secrets": "No cookies, tokens, or storage values are included in this output.",
	}, nil
}

package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Web search through the controlled Chromium browser (no API keys).
// ---------------------------------------------------------------------------

const jsExtractSearchResults = `
const clean = __ks.clean;
const engine = String(args.engine || 'google').toLowerCase();
const limit = Math.max(1, Math.min(Number(args.limit) || 10, 30));
const results = [];
const seen = new Set();
const absUrl = (href) => {
  try { return new URL(String(href || ''), location.href).href; } catch (e) { return ''; }
};
const isHttp = (u) => /^https?:\/\//i.test(String(u || ''));
const hostOf = (u) => { try { return new URL(u).hostname.replace(/^www\./i, ''); } catch (e) { return ''; } };
const isGoogleHost = (host) => /(^|\.)google\.[a-z]{2,}(\.[a-z]{2,})?$/i.test(host);
const decodeGoogle = (href) => {
  const u = absUrl(href);
  if (!isHttp(u)) return '';
  let parsed;
  try { parsed = new URL(u); } catch (e) { return ''; }
  const host = parsed.hostname.toLowerCase();
  if (/(^|\.)(googleadservices\.com|doubleclick\.net|googlesyndication\.com)$/.test(host)) return '';
  if (isGoogleHost(host)) {
    if (parsed.pathname === '/url' || parsed.pathname === '/url/') {
      const target = parsed.searchParams.get('q') || parsed.searchParams.get('url') || '';
      return isHttp(target) ? target : '';
    }
    if (host === 'accounts.google.com' || host === 'support.google.com' || host === 'policies.google.com' || host === 'consent.google.com' || /^consent\./.test(host)) return '';
    if (/^\/(search|preferences|setprefs|sorry|webhp|advanced_search|url)\b/i.test(parsed.pathname)) return '';
    return '';
  }
  if (/(^|\.)googleusercontent\.com$/.test(host) || /(^|\.)gstatic\.com$/.test(host)) return '';
  return u;
};
const decodeBing = (href) => {
  const u = absUrl(href);
  if (!isHttp(u)) return '';
  let parsed;
  try { parsed = new URL(u); } catch (e) { return ''; }
  const host = parsed.hostname.toLowerCase();
  if (/(^|\.)(bing\.com|bing\.net)$/.test(host)) {
    if (parsed.pathname.toLowerCase().indexOf('/ck/a') >= 0) {
      const rawU = parsed.searchParams.get('u') || '';
      if (rawU.indexOf('a1') === 0) {
        const b64 = rawU.slice(2).replace(/-/g, '+').replace(/_/g, '/');
        const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
        try {
          const decoded = atob(padded);
          if (isHttp(decoded)) return decoded;
        } catch (e) {}
      }
      return '';
    }
    if (/\/(search|aclick|msnredirect)\b/i.test(parsed.pathname)) return '';
    const path = parsed.pathname.toLowerCase();
    if (host === 'go.microsoft.com' && path.indexOf('/fwlink') >= 0) return '';
    if (host === 'www.bing.com' && path === '/') return '';
  }
  if (/(^|\.)(doubleclick\.net|bat\.bing\.com)$/.test(host)) return '';
  return u;
};
const decodeDuckDuckGo = (href) => {
  const u = absUrl(href);
  if (!isHttp(u)) return '';
  let parsed;
  try { parsed = new URL(u); } catch (e) { return ''; }
  const host = parsed.hostname.toLowerCase();
  if (host === 'duckduckgo.com' || host.endsWith('.duckduckgo.com')) {
    if (parsed.pathname.toLowerCase().indexOf('/l/') === 0) {
      const target = parsed.searchParams.get('uddg') || '';
      try {
        const decoded = decodeURIComponent(target);
        return isHttp(decoded) ? decoded : '';
      } catch (e) { return isHttp(target) ? target : ''; }
    }
    return '';
  }
  return u;
};
const displayFor = (u) => {
  try {
    const parsed = new URL(u);
    const path = parsed.pathname && parsed.pathname !== '/' ? parsed.pathname.replace(/\/$/, '') : '';
    return parsed.hostname.replace(/^www\./i, '') + path;
  } catch (e) { return ''; }
};
const push = (title, href, display, snippet, source) => {
  if (results.length >= limit) return;
  const url = engine === 'bing' ? decodeBing(href) : engine === 'google' ? decodeGoogle(href) : engine === 'duckduckgo' ? decodeDuckDuckGo(href) : absUrl(href);
  if (!url || !isHttp(url)) return;
  const cleanTitle = clean(title).slice(0, 300);
  if (!cleanTitle) return;
  const key = url.replace(/#.*$/, '');
  if (seen.has(key)) return;
  seen.add(key);
  const cleanSnippet = clean(snippet).replace(/^(sponsored|ad|advertisement)\s+/i, '').slice(0, 700);
  const cleanDisplay = clean(display).slice(0, 200) || displayFor(url);
  results.push({
    title: cleanTitle,
    url: url,
    displayUrl: cleanDisplay,
    snippet: cleanSnippet,
    source: source || hostOf(url),
  });
};

if (engine === 'google') {
  const scope = document.querySelector('#search, #rso, #res') || document;
  const headings = Array.from(scope.querySelectorAll('a[href] h3, h3')).filter(__ks.visible);
  for (const heading of headings) {
    if (results.length >= limit) break;
    let container = heading.closest('div.g, div.MjjYud, div[data-hveid], div[data-snc], div[data-attrid], li, article');
    if (!container) {
      let node = heading.parentElement;
      for (let i = 0; i < 6 && node; i++) {
        if (node.querySelector && node.querySelector('.VwiC3b, .lEBKkf, .aCOpRe, .yXK7lf, cite')) { container = node; break; }
        node = node.parentElement;
      }
    }
    if (!container) container = heading.parentElement;
    if (!container) continue;
    const cls = String(container.className || '');
    if (container.getAttribute('data-text-ad') === '1' || /(^|\s)(uEierd|commercial-unit-desktop-top|ads-ad|cu-container)(\s|$)/.test(cls)) continue;
    if (container.querySelector('.uEierd, [data-text-ad="1"], .commercial-unit-desktop-top')) continue;
    const link = heading.closest('a[href]') || container.querySelector('a[href]');
    if (!link) continue;
    const title = clean(heading.innerText || heading.textContent || '');
    if (!title) continue;
    const cite = container.querySelector('cite, .qLRx3b, .tjvcx, .iUh30, .byrV5b');
    const display = cite ? clean(cite.innerText || cite.textContent || '') : '';
    const snippetEl = container.querySelector('.VwiC3b, .lEBKkf, .aCOpRe, .IsZvec, .yXK7lf, div[data-sncf], [style*="-webkit-line-clamp"]');
    let snippet = snippetEl ? clean(snippetEl.innerText || snippetEl.textContent || '') : '';
    if (!snippet) {
      const skip = {};
      skip[title] = true;
      if (display) skip[display] = true;
      const lines = String(container.innerText || container.textContent || '').split(/\n+/).map(clean)
        .filter((line) => line && !skip[line] && !/^(sponsored|ad)$/i.test(line));
      snippet = lines.slice(0, 4).join(' ');
    }
    push(title, link.href || link.getAttribute('href') || '', display, snippet);
  }
}

if (engine === 'bing') {
  let items = Array.from(document.querySelectorAll('#b_results > li.b_algo, #b_results li.b_algo, ol#b_results > li.b_algo')).filter(__ks.visible);
  if (!items.length) {
    items = Array.from(document.querySelectorAll('#b_results > li')).filter((li) => {
      return __ks.visible(li) && !li.classList.contains('b_ad') && !li.classList.contains('b_pag') && !!li.querySelector('h2 a[href]');
    });
  }
  for (const li of items) {
    if (results.length >= limit) break;
    if (li.classList.contains('b_ad') || li.querySelector('.b_adLabel, .b_adSlug, .b_ad')) continue;
    const heading = li.querySelector('h2');
    const link = li.querySelector('h2 a[href]') || li.querySelector('a[href]');
    if (!link) continue;
    const title = clean((heading || link).innerText || (heading || link).textContent || '');
    if (!title) continue;
    const cite = li.querySelector('cite, .tptt, .b_attribution cite, .b_attribution');
    const display = cite ? clean(cite.innerText || cite.textContent || '') : '';
    const snippetEl = li.querySelector('.b_caption p, .b_snippet, .b_lineclamp2, .b_lineclamp3, .b_lineclamp4, .b_caption, p');
    let snippet = snippetEl ? clean(snippetEl.innerText || snippetEl.textContent || '') : '';
    if (!snippet) {
      const lines = String(li.innerText || '').split(/\n+/).map(clean).filter(Boolean)
        .filter((line) => line !== title && line !== display);
      snippet = lines.slice(0, 4).join(' ');
    }
    push(title, link.href || link.getAttribute('href') || '', display, snippet);
  }
}

if (engine === 'duckduckgo') {
  // html.duckduckgo.com/html results: a.result__a title links (href via
  // /l/?uddg= redirect), .result__snippet text, .result__url display URL.
  const anchors = Array.from(document.querySelectorAll('a.result__a, a.result-link, .result h2 a[href], .links_main a[href]')).filter(__ks.visible);
  for (const a of anchors) {
    if (results.length >= limit) break;
    const title = clean(a.innerText || a.textContent || '');
    if (!title) continue;
    const container = a.closest('.result, .links_main, tr, li, div') || a.parentElement;
    const urlEl = container ? container.querySelector('.result__url') : null;
    const display = urlEl ? clean(urlEl.innerText || urlEl.textContent || '') : '';
    const snippetEl = container ? container.querySelector('.result__snippet, .result__snippet, [class*="snippet"]') : null;
    let snippet = snippetEl ? clean(snippetEl.innerText || snippetEl.textContent || '') : '';
    if (!snippet && container) {
      const lines = String(container.innerText || container.textContent || '').split(/\n+/).map(clean)
        .filter((line) => line && line !== title && line !== display);
      snippet = lines.slice(0, 3).join(' ');
    }
    push(title, a.href || a.getAttribute('href') || '', display, snippet);
  }
}

if (!results.length) {
  const anchors = Array.from(document.querySelectorAll('main a[href], article a[href], #search a[href], #rso a[href], #b_results a[href], [role="main"] a[href]')).filter(__ks.visible);
  for (const a of anchors) {
    if (results.length >= limit) break;
    const heading = a.querySelector('h2, h3, h4, [role="heading"]');
    if (!heading) continue;
    const title = clean(heading.innerText || heading.textContent || '');
    if (!title || title.length < 3) continue;
    const container = a.closest('article, li, .result, .search-result, .g, .MjjYud, div') || a.parentElement;
    const cite = container ? container.querySelector('cite') : null;
    const display = cite ? clean(cite.innerText || cite.textContent || '') : '';
    const snippetEl = container ? container.querySelector('p, .snippet, .description, .b_caption') : null;
    let snippet = snippetEl ? clean(snippetEl.innerText || snippetEl.textContent || '') : '';
    if (!snippet && container) {
      snippet = clean(container.innerText || container.textContent || '').replace(title, '').slice(0, 500);
    }
    push(title, a.href || a.getAttribute('href') || '', display, snippet);
  }
}

const allLinks = Array.from(document.querySelectorAll('a[href]')).filter(__ks.visible);
const linkText = (a) => clean(a.innerText || a.textContent || '').toLowerCase();
const linkLabel = (a) => ((a.getAttribute('aria-label') || '') + ' ' + (a.getAttribute('title') || '')).toLowerCase();
let nextUrl = '';
let prevUrl = '';
if (engine === 'google') {
  const next = allLinks.find((a) => a.id === 'pnnext' || /next page/i.test(a.getAttribute('aria-label') || '') || ['next', 'next page', 'next ›', 'next >', 'next »'].indexOf(linkText(a)) >= 0);
  if (next) nextUrl = absUrl(next.href || next.getAttribute('href'));
  const prev = allLinks.find((a) => a.id === 'pnprev' || /previous page/i.test(a.getAttribute('aria-label') || '') || ['previous', 'previous page', 'prev', '‹ previous', '< previous'].indexOf(linkText(a)) >= 0);
  if (prev) prevUrl = absUrl(prev.href || prev.getAttribute('href'));
}
if (engine === 'bing') {
  const pag = document.querySelector('.b_pag');
  const pool = pag ? Array.from(pag.querySelectorAll('a[href]')) : allLinks;
  const next = pool.find((a) => a.classList.contains('sb_pagN') || /next/i.test(a.getAttribute('title') || '') || /next/i.test(a.getAttribute('aria-label') || '') || linkText(a) === 'next');
  if (next) nextUrl = absUrl(next.href || next.getAttribute('href'));
  const prev = pool.find((a) => a.classList.contains('sb_pagP') || /prev/i.test(a.getAttribute('title') || '') || /prev/i.test(a.getAttribute('aria-label') || '') || linkText(a) === 'previous' || linkText(a) === 'prev');
  if (prev) prevUrl = absUrl(prev.href || prev.getAttribute('href'));
}
if (engine === 'duckduckgo' && results.length) {
  // The html endpoint paginates with an `s` offset submitted by its
  // "More results" form; mirror it as a GET URL.
  try {
    const qp = new URL(location.href).searchParams;
    const q = qp.get('q') || '';
    const offset = parseInt(qp.get('s') || '0', 10) || 0;
    const hasMoreForm = Array.from(document.querySelectorAll('form')).some((f) => f.querySelector('input[name="s"]'));
    if (q && hasMoreForm) {
      nextUrl = location.origin + '/html/?q=' + encodeURIComponent(q) + '&s=' + String(offset + 10);
      if (offset >= 10) prevUrl = location.origin + '/html/?q=' + encodeURIComponent(q) + '&s=' + String(offset - 10);
    }
  } catch (e) {}
}
if (!nextUrl) {
  const relNext = allLinks.find((a) => (a.getAttribute('rel') || '').toLowerCase().split(/\s+/).indexOf('next') >= 0);
  if (relNext) nextUrl = absUrl(relNext.href || relNext.getAttribute('href'));
}
if (!prevUrl) {
  const relPrev = allLinks.find((a) => (a.getAttribute('rel') || '').toLowerCase().split(/\s+/).indexOf('prev') >= 0);
  if (relPrev) prevUrl = absUrl(relPrev.href || relPrev.getAttribute('href'));
}

const bodyText = clean((document.body && (document.body.innerText || document.body.textContent)) || '');
const noResultRE = /did not match any documents|did not match any results|there are no results for|no results found for|your search[^.]*did not match|we couldn't find any|we did not find any|check if all words are spelled correctly|search returned no results/i;
const noResultsMatch = bodyText.match(/.{0,80}(?:did not match any documents|did not match any results|there are no results for|no results found for|we couldn't find any|we did not find any|check if all words are spelled correctly|search returned no results).{0,160}/i);
const noResults = results.length === 0 && noResultRE.test(bodyText);
const statsEl = document.querySelector('#result-stats, .sb_count');
const resultStats = statsEl ? clean(statsEl.innerText || statsEl.textContent || '').slice(0, 200) : '';
return {
  url: location.href || '',
  title: document.title || '',
  results: results,
  nextUrl: nextUrl || '',
  prevUrl: prevUrl || '',
  noResults: noResults,
  noResultsText: noResultsMatch ? clean(noResultsMatch[0]) : '',
  resultStats: resultStats,
  pageTextLength: bodyText.length,
  captchaLike: /unusual traffic|not a robot|verify you are human|just a moment|access denied|automated queries|bots use duckduckgo|anomaly-modal/i.test(((document.title || '') + ' ' + bodyText.slice(0, 3000)))
};
`

const jsSearchContentState = `
const clean = __ks.clean;
const bodyText = clean((document.body && (document.body.innerText || document.body.textContent)) || '');
const noResults = /did not match any documents|did not match any results|there are no results for|no results found for|your search[^.]*did not match|we couldn't find any|we did not find any|check if all words are spelled correctly|search returned no results/i.test(bodyText);
const visible = (el) => {
  if (!el) return false;
  const style = getComputedStyle(el);
  if (style.display === 'none' || style.visibility === 'hidden') return false;
  const r = el.getBoundingClientRect();
  return r.width >= 1 && r.height >= 1;
};
const countVisible = (selector) => Array.from(document.querySelectorAll(selector)).filter(visible).length;
let count = 0;
if (args.engine === 'duckduckgo') {
  count = countVisible('a.result__a, a.result-link') || countVisible('.result');
} else if (args.engine === 'bing') {
  count = countVisible('#b_results li.b_algo') || countVisible('#b_results > li h2 a[href]');
} else {
  count = countVisible('#search a[href] h3, #rso a[href] h3, #search h3 a[href], #rso h3 a[href]');
  if (!count) count = countVisible('#search h3, #rso h3');
}
return {count: count, noResults: noResults, bodyLength: bodyText.length, title: document.title || '', url: location.href || ''};
`

const jsSearchConsent = `
const clean = __ks.clean;
const url = (location.href || '').toLowerCase();
const title = (document.title || '').toLowerCase();
const text = clean((document.body && (document.body.innerText || document.body.textContent)) || '').slice(0, 1800).toLowerCase();
const isConsent = url.indexOf('consent.google.') >= 0 || url.indexOf('consent.bing.') >= 0
  || (/before you continue|manage your consent|privacy consent|cookie consent|consent/i.test(title + ' ' + text)
      && /accept all|reject all|i agree|only necessary|accept cookies|decline all/i.test(text));
if (!isConsent) return {consent: false, clicked: ''};
const buttons = Array.from(document.querySelectorAll('button, input[type="submit"], input[type="button"], a[role="button"], [role="button"]')).filter(__ks.visible);
const labels = ['reject all', 'decline all', 'only necessary', 'only essential', 'accept all', 'i agree', 'agree', 'accept cookies', 'got it'];
for (const wanted of labels) {
  const btn = buttons.find((b) => {
    const textValue = clean((b.innerText || b.textContent || b.value || '') + ' ' + (b.getAttribute('aria-label') || '')).toLowerCase();
    return textValue === wanted || textValue.indexOf(wanted) >= 0;
  });
  if (btn) {
    btn.click();
    return {consent: true, clicked: wanted};
  }
}
return {consent: true, clicked: ''};
`

const jsSubmitSearchInPage = `
const clean = __ks.clean;
const selectors = [
  'textarea[name="q"]', 'input[name="q"]', 'input[type="search"]', 'input[name="query"]',
  'input[name="search_query"]', 'input[name="search"]', 'input[name="p"]',
  'input[aria-label*="Search" i]', 'input[placeholder*="Search" i]', 'textarea[aria-label*="Search" i]'
];
let field = null;
for (const selector of selectors) {
  const list = Array.from(document.querySelectorAll(selector)).filter(__ks.visible);
  if (list.length) { field = list[0]; break; }
}
if (!field) return {submitted: false, method: '', reason: 'no visible search field found'};
__ks.fillField(field, {value: args.query, clear: true});
const form = field.form || field.closest('form');
if (form) {
  const buttons = Array.from(form.querySelectorAll('button[type="submit"], input[type="submit"], button:not([type])')).filter(__ks.visible);
  if (buttons.length) {
    buttons[0].click();
    return {submitted: true, method: 'button', reason: ''};
  }
  if (typeof form.requestSubmit === 'function') {
    form.requestSubmit();
    return {submitted: true, method: 'requestSubmit', reason: ''};
  }
  form.submit();
  return {submitted: true, method: 'form.submit', reason: ''};
}
field.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true}));
field.dispatchEvent(new KeyboardEvent('keyup', {key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true}));
return {submitted: true, method: 'enter', reason: ''};
`

type rawSearchResult struct {
	Title      string `json:"title"`
	URL        string `json:"url"`
	DisplayURL string `json:"displayUrl"`
	Snippet    string `json:"snippet"`
	Source     string `json:"source"`
}

type rawSearchPage struct {
	URL           string            `json:"url"`
	Title         string            `json:"title"`
	Results       []rawSearchResult `json:"results"`
	NextURL       string            `json:"nextUrl"`
	PrevURL       string            `json:"prevUrl"`
	NoResults     bool              `json:"noResults"`
	NoResultsText string            `json:"noResultsText"`
	ResultStats   string            `json:"resultStats"`
	PageTextLen   int               `json:"pageTextLength"`
	CaptchaLike   bool              `json:"captchaLike"`
}

func searchEngineForTool(name string, args map[string]any) (string, error) {
	raw := ""
	switch name {
	case "browser_search_google":
		raw = "google"
	case "browser_search_bing":
		raw = "bing"
	case "browser_search_duckduckgo":
		raw = "duckduckgo"
	}
	if raw == "" {
		raw = firstNonEmpty(argString(args, "engine"), argString(args, "provider"), argString(args, "search_engine"))
	}
	if raw == "" {
		// Bing is the default engine: Google aggressively blocks many
		// server/datacenter IPs with "unusual traffic" CAPTCHAs, while
		// Bing and DuckDuckGo usually serve automated Chromium searches.
		// Google remains available via browser_search_google / engine=google.
		raw = "bing"
	}
	lower := strings.ToLower(strings.TrimSpace(raw))
	lower = strings.TrimPrefix(lower, "https://")
	lower = strings.TrimPrefix(lower, "http://")
	lower = strings.TrimPrefix(lower, "www.")
	switch {
	case lower == "google" || strings.HasPrefix(lower, "google."):
		return "google", nil
	case lower == "bing" || strings.HasPrefix(lower, "bing."):
		return "bing", nil
	case lower == "duckduckgo" || lower == "ddg" || lower == "duck" || strings.HasPrefix(lower, "duckduckgo."):
		return "duckduckgo", nil
	default:
		return "", fmt.Errorf("unsupported search engine %q (use bing, duckduckgo or google)", raw)
	}
}

func buildSearchURL(engine, query string, limit int) string {
	values := url.Values{}
	values.Set("q", query)
	switch engine {
	case "bing":
		values.Set("count", strconv.Itoa(limit))
		values.Set("setlang", "en-us")
		values.Set("cc", "us")
		return "https://www.bing.com/search?" + values.Encode()
	case "duckduckgo":
		// The html endpoint ignores result-count params; extraction
		// applies the limit. kl pins the region/language like gl/hl do.
		values.Set("kl", "us-en")
		return "https://html.duckduckgo.com/html/?" + values.Encode()
	default:
		values.Set("num", strconv.Itoa(limit))
		values.Set("hl", "en")
		values.Set("gl", "us")
		values.Set("pws", "0")
		return "https://www.google.com/search?" + values.Encode()
	}
}

func looksLikeSearchURL(engine, rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(parsed.Path)
	q := strings.TrimSpace(parsed.Query().Get("q"))
	if q == "" {
		return false
	}
	switch engine {
	case "bing":
		return (host == "bing.com" || strings.HasSuffix(host, ".bing.com")) && strings.HasPrefix(path, "/search")
	case "duckduckgo":
		return (host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com")) && (path == "/html" || strings.HasPrefix(path, "/html/"))
	default:
		return strings.Contains(host, "google.") && strings.HasPrefix(path, "/search")
	}
}

func searchPageNumber(engine, rawURL string, fallback int) int {
	if fallback < 1 {
		fallback = 1
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fallback
	}
	values := parsed.Query()
	switch engine {
	case "duckduckgo":
		if offsetRaw := strings.TrimSpace(values.Get("s")); offsetRaw != "" {
			if offset, err := strconv.Atoi(offsetRaw); err == nil && offset >= 0 {
				return offset/10 + 1
			}
		}
	case "bing":
		if firstRaw := strings.TrimSpace(values.Get("first")); firstRaw != "" {
			if first, err := strconv.Atoi(firstRaw); err == nil && first > 0 {
				return (first-1)/10 + 1
			}
		}
		if pageRaw := strings.TrimSpace(values.Get("page")); pageRaw != "" {
			if page, err := strconv.Atoi(pageRaw); err == nil && page > 0 {
				return page
			}
		}
	default:
		if startRaw := strings.TrimSpace(values.Get("start")); startRaw != "" {
			if start, err := strconv.Atoi(startRaw); err == nil && start >= 0 {
				return start/10 + 1
			}
		}
		if pageRaw := strings.TrimSpace(values.Get("page")); pageRaw != "" {
			if page, err := strconv.Atoi(pageRaw); err == nil && page > 0 {
				return page
			}
		}
	}
	return fallback
}

func validPaginationURL(engine, rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	switch engine {
	case "bing":
		if host != "bing.com" && !strings.HasSuffix(host, ".bing.com") {
			return ""
		}
	case "duckduckgo":
		if host != "duckduckgo.com" && !strings.HasSuffix(host, ".duckduckgo.com") {
			return ""
		}
	default:
		if !isGoogleHostname(host) {
			return ""
		}
	}
	parsed.Fragment = ""
	return parsed.String()
}

func isGoogleHostname(host string) bool {
	host = strings.ToLower(host)
	if host == "" {
		return false
	}
	if !strings.HasPrefix(host, "google.") && !strings.Contains(host, ".google.") {
		return false
	}
	return true
}

func cleanSearchResults(raw []rawSearchResult, limit int) []SearchResult {
	if limit < 1 {
		limit = 10
	}
	out := make([]SearchResult, 0, minInt(len(raw), limit))
	seen := map[string]bool{}
	for _, item := range raw {
		if len(out) >= limit {
			break
		}
		rawURL := strings.TrimSpace(item.URL)
		if len(rawURL) > 4096 {
			continue
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" {
			continue
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			continue
		}
		parsed.Fragment = ""
		canonical := parsed.String()
		if seen[canonical] {
			continue
		}
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = strings.TrimPrefix(parsed.Hostname(), "www.")
		}
		if len([]rune(title)) > 300 {
			title = string([]rune(title)[:300])
		}
		snippet := strings.TrimSpace(item.Snippet)
		if len([]rune(snippet)) > 700 {
			snippet = string([]rune(snippet)[:700])
		}
		display := strings.TrimSpace(item.DisplayURL)
		if display == "" {
			display = strings.TrimPrefix(parsed.Hostname(), "www.")
			if parsed.Path != "" && parsed.Path != "/" {
				display += strings.TrimRight(parsed.Path, "/")
			}
		}
		if len([]rune(display)) > 200 {
			display = string([]rune(display)[:200])
		}
		source := strings.TrimSpace(item.Source)
		if source == "" {
			source = strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
		}
		seen[canonical] = true
		out = append(out, SearchResult{
			Rank:       len(out) + 1,
			Title:      redactSecrets(title),
			URL:        canonical,
			DisplayURL: redactSecrets(display),
			Snippet:    redactSecrets(snippet),
			Source:     redactSecrets(source),
		})
	}
	return out
}

func publicSearchResults(results []SearchResult) []map[string]any {
	out := make([]map[string]any, 0, len(results))
	for _, item := range results {
		entry := map[string]any{
			"rank":       item.Rank,
			"title":      item.Title,
			"url":        redactSecrets(item.URL),
			"displayUrl": item.DisplayURL,
		}
		if item.Snippet != "" {
			entry["snippet"] = item.Snippet
		}
		if item.Source != "" {
			entry["source"] = item.Source
		}
		if item.PublishedAt != "" {
			entry["publishedAt"] = item.PublishedAt
		}
		out = append(out, entry)
	}
	return out
}

func pendingVerificationForTab(m *Manager, t *tab) *Verification {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.verification == nil || !m.verification.Detected {
		return nil
	}
	if t != nil && m.verificationTab != "" && m.verificationTab != t.id {
		return nil
	}
	copied := *m.verification
	return &copied
}

func verificationToolResult(v *Verification, extra map[string]any) map[string]any {
	out := map[string]any{
		"verificationRequired": true,
		"paused":               true,
		"verification":         v,
		"message":              v.Message,
	}
	if v != nil {
		out["url"] = v.URL
		out["title"] = v.Title
	}
	for key, value := range extra {
		if value != nil {
			out[key] = value
		}
	}
	return out
}

func verificationSearchResult(v *Verification, engine, query string, extra map[string]any) map[string]any {
	base := map[string]any{
		"engine":      engine,
		"query":       query,
		"results":     []map[string]any{},
		"resultCount": 0,
	}
	if extra != nil {
		for key, value := range extra {
			if value != nil {
				base[key] = value
			}
		}
	}
	return verificationToolResult(v, base)
}

func (m *Manager) handleSearchConsent(ctx context.Context, t *tab) bool {
	clickedAny := false
	for attempt := 0; attempt < 2; attempt++ {
		var raw struct {
			Consent bool   `json:"consent"`
			Clicked string `json:"clicked"`
		}
		if err := m.evalScript(ctx, t, nil, jsSearchConsent, &raw); err != nil {
			return clickedAny
		}
		if !raw.Consent || raw.Clicked == "" {
			return clickedAny
		}
		clickedAny = true
		if !sleepCtx(ctx, 250*time.Millisecond) {
			return clickedAny
		}
		_ = m.waitSettle(ctx, t, 10*time.Second, false)
	}
	return clickedAny
}

func (m *Manager) waitForSearchContent(ctx context.Context, t *tab, engine string, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		var raw struct {
			Count      int  `json:"count"`
			NoResults  bool `json:"noResults"`
			BodyLength int  `json:"bodyLength"`
		}
		if err := m.evalScript(ctx, t, map[string]any{"engine": engine}, jsSearchContentState, &raw); err == nil {
			if raw.Count > 0 || raw.NoResults {
				return
			}
		}
		if time.Now().After(deadline) {
			return
		}
		if !sleepCtx(ctx, 180*time.Millisecond) {
			return
		}
	}
}

func (m *Manager) extractSearchPage(ctx context.Context, t *tab, engine string, limit int) (rawSearchPage, error) {
	var raw rawSearchPage
	err := m.evalScript(ctx, t, map[string]any{"engine": engine, "limit": limit}, jsExtractSearchResults, &raw)
	if err != nil {
		return raw, err
	}
	return raw, nil
}

func (m *Manager) submitSearchInPage(ctx context.Context, t *tab, query string) (bool, string, error) {
	beforeURL := m.safeBrief(ctx, t).URL
	var raw struct {
		Submitted bool   `json:"submitted"`
		Method    string `json:"method"`
		Reason    string `json:"reason"`
	}
	err := m.evalScript(ctx, t, map[string]any{"query": query}, jsSubmitSearchInPage, &raw)
	if err != nil {
		if !sleepCtx(ctx, 350*time.Millisecond) {
			return false, "", err
		}
		after := m.safeBrief(ctx, t).URL
		if after != "" && after != beforeURL {
			_ = m.waitSettle(ctx, t, 20*time.Second, false)
			return true, "navigation", nil
		}
		return false, "", err
	}
	if !raw.Submitted {
		return false, raw.Reason, nil
	}
	if !sleepCtx(ctx, 250*time.Millisecond) {
		return true, raw.Method, nil
	}
	_ = m.waitSettle(ctx, t, 20*time.Second, false)
	return true, raw.Method, nil
}

func searchStateResponse(state *SearchState, raw rawSearchPage) map[string]any {
	out := map[string]any{
		"engine":      state.Engine,
		"query":       state.Query,
		"url":         redactSecrets(state.URL),
		"page":        state.Page,
		"resultCount": len(state.Results),
		"results":     publicSearchResults(state.Results),
		"hasNextPage": state.HasNextPage,
		"updatedAt":   state.UpdatedAt,
	}
	if state.NextURL != "" {
		out["nextPageUrl"] = redactSecrets(state.NextURL)
	}
	if state.PrevURL != "" {
		out["previousPageUrl"] = redactSecrets(state.PrevURL)
	}
	if raw.Title != "" {
		out["pageTitle"] = redactSecrets(raw.Title)
	}
	if raw.ResultStats != "" {
		out["stats"] = redactSecrets(raw.ResultStats)
	}
	if len(state.Results) == 0 && raw.NoResults {
		out["noResults"] = true
		out["message"] = "The search engine returned no results for this query."
		if raw.NoResultsText != "" {
			out["noResultsText"] = redactSecrets(raw.NoResultsText)
		}
	}
	return out
}

func (m *Manager) searchOnce(ctx context.Context, t *tab, engine, query string, limit int, timeout time.Duration) (map[string]any, *SearchState, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil, errors.New("query is required")
	}
	if len([]rune(query)) > 1000 {
		return nil, nil, errors.New("query is too long (limit 1000 characters)")
	}
	if v := pendingVerificationForTab(m, t); v != nil {
		return verificationSearchResult(v, engine, query, map[string]any{
			"message": v.Message + "\nComplete the verification in the browser, call browser_verification_resume, then retry the search.",
		}), nil, nil
	}
	searchURL := buildSearchURL(engine, query, limit)
	navOut, err := m.navigateTo(ctx, t, searchURL, "load", timeout)
	if err != nil {
		return nil, nil, err
	}
	if v := pendingVerificationForTab(m, t); v != nil {
		return verificationSearchResult(v, engine, query, map[string]any{
			"url":     firstNonEmpty(redactSecrets(fmt.Sprint(navOut["url"])), redactSecrets(searchURL)),
			"page":    1,
			"message": v.Message + "\nComplete the verification in the browser, call browser_verification_resume, then retry the search.",
		}), nil, nil
	}
	m.handleSearchConsent(ctx, t)
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		return verificationSearchResult(v, engine, query, map[string]any{
			"url":     redactSecrets(v.URL),
			"page":    1,
			"message": v.Message,
		}), nil, nil
	}
	m.waitForSearchContent(ctx, t, engine, 5*time.Second)
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		return verificationSearchResult(v, engine, query, map[string]any{
			"url":     redactSecrets(v.URL),
			"page":    1,
			"message": v.Message,
		}), nil, nil
	}
	raw, err := m.extractSearchPage(ctx, t, engine, limit)
	if err != nil {
		return nil, nil, err
	}
	// Some engines finish DOMContentLoaded before rendering the result list.
	// If the page clearly is a results page but extraction is still empty, give
	// it a couple more settle/extract cycles before reporting zero results.
	for attempt := 0; attempt < 3 && len(raw.Results) == 0 && !raw.NoResults && !raw.CaptchaLike &&
		(raw.ResultStats != "" || looksLikeSearchURL(engine, raw.URL)); attempt++ {
		if !sleepCtx(ctx, 500*time.Millisecond) {
			break
		}
		m.waitForSearchContent(ctx, t, engine, 3*time.Second)
		if v := m.detectAndStoreVerification(ctx, t); v != nil {
			return verificationSearchResult(v, engine, query, map[string]any{
				"url":     redactSecrets(v.URL),
				"page":    1,
				"message": v.Message,
			}), nil, nil
		}
		if refreshed, rerr := m.extractSearchPage(ctx, t, engine, limit); rerr == nil {
			raw = refreshed
		}
	}
	if len(raw.Results) == 0 && !raw.NoResults && !looksLikeSearchURL(engine, raw.URL) {
		if submitted, _, serr := m.submitSearchInPage(ctx, t, query); serr == nil && submitted {
			_ = sleepCtx(ctx, 200*time.Millisecond)
			m.waitForSearchContent(ctx, t, engine, 6*time.Second)
			if v := m.detectAndStoreVerification(ctx, t); v != nil {
				return verificationSearchResult(v, engine, query, map[string]any{
					"url":     redactSecrets(v.URL),
					"page":    1,
					"message": v.Message,
				}), nil, nil
			}
			if refreshed, rerr := m.extractSearchPage(ctx, t, engine, limit); rerr == nil {
				raw = refreshed
			}
		}
	}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		return verificationSearchResult(v, engine, query, map[string]any{
			"url":     redactSecrets(v.URL),
			"page":    1,
			"message": v.Message,
		}), nil, nil
	}
	if raw.CaptchaLike && len(raw.Results) == 0 && !raw.NoResults {
		return map[string]any{
			"engine":               engine,
			"query":                query,
			"url":                  redactSecrets(raw.URL),
			"page":                 1,
			"results":              []map[string]any{},
			"resultCount":          0,
			"verificationRequired": true,
			"paused":               true,
			"message":              "The search engine appears to be showing a bot or human-verification challenge. Complete it in the browser window if needed, then call browser_verification_resume and retry the search. Do not attempt to bypass it.",
		}, nil, nil
	}
	results := cleanSearchResults(raw.Results, limit)
	pageNum := searchPageNumber(engine, raw.URL, 1)
	nextURL := validPaginationURL(engine, raw.NextURL)
	prevURL := validPaginationURL(engine, raw.PrevURL)
	state := &SearchState{
		Engine:      engine,
		Query:       query,
		URL:         raw.URL,
		Page:        pageNum,
		Results:     results,
		HasNextPage: nextURL != "",
		NextURL:     nextURL,
		PrevURL:     prevURL,
		UpdatedAt:   time.Now().UnixMilli(),
	}
	if state.URL == "" {
		state.URL = searchURL
	}
	t.mu.Lock()
	t.search = state
	t.mu.Unlock()
	out := searchStateResponse(state, raw)
	out["tabId"] = t.id
	return out, state, nil
}

func (m *Manager) toolSearch(ctx context.Context, name string, args map[string]any, opts ToolOptions) (any, error) {
	engine, err := searchEngineForTool(name, args)
	if err != nil {
		return nil, err
	}
	query := firstNonEmpty(argString(args, "query"), argString(args, "q"))
	queries := argStringSlice(args, "queries")
	if query != "" {
		merged := []string{query}
		for _, item := range queries {
			if item != query {
				merged = append(merged, item)
			}
		}
		queries = merged
	}
	if len(queries) == 0 {
		return nil, errors.New("query is required (or provide a queries array for multiple queries)")
	}
	if len(queries) > 10 {
		return nil, errors.New("too many queries (limit 10)")
	}
	limit := argInt(args, "limit", 10, 1, 30)
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 120000)
	var t *tab
	if argBool(args, "new_tab", false) {
		t, err = m.createTabLocked(ctx, "about:blank", true, false)
	} else {
		t, err = m.tabForArgs(ctx, args)
	}
	if err != nil {
		return nil, err
	}
	if len(queries) == 1 {
		out, _, err := m.searchOnce(ctx, t, engine, queries[0], limit, timeout)
		if err != nil {
			return nil, err
		}
		if out["tabId"] == nil {
			out["tabId"] = t.id
		}
		return out, nil
	}
	searches := make([]map[string]any, 0, len(queries))
	totalResults := 0
	completed := 0
	var verification *Verification
	for i, item := range queries {
		out, state, err := m.searchOnce(ctx, t, engine, item, limit, timeout)
		if err != nil {
			if i == 0 {
				return nil, err
			}
			searches = append(searches, map[string]any{"query": item, "error": redactSecrets(err.Error())})
			break
		}
		if out["tabId"] == nil {
			out["tabId"] = t.id
		}
		searches = append(searches, out)
		completed++
		if state != nil {
			totalResults += len(state.Results)
		}
		if required, _ := out["verificationRequired"].(bool); required {
			if v, ok := out["verification"].(*Verification); ok {
				verification = v
			}
			break
		}
	}
	result := map[string]any{
		"engine":       engine,
		"multi":        true,
		"queryCount":   len(queries),
		"completed":    completed,
		"totalResults": totalResults,
		"searches":     searches,
		"tabId":        t.id,
	}
	if verification != nil {
		result["verificationRequired"] = true
		result["paused"] = true
		result["verification"] = verification
		result["message"] = verification.Message
	}
	return result, nil
}

func (m *Manager) reconstructSearchState(ctx context.Context, t *tab, limit int) (*SearchState, error) {
	brief := m.safeBrief(ctx, t)
	parsed, err := url.Parse(brief.URL)
	if err != nil || parsed.Host == "" {
		return nil, errors.New("no active search on this tab; call browser_search first")
	}
	host := strings.ToLower(parsed.Hostname())
	engine := ""
	if host == "bing.com" || strings.HasSuffix(host, ".bing.com") {
		if strings.HasPrefix(strings.ToLower(parsed.Path), "/search") {
			engine = "bing"
		}
	} else if host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com") {
		if path := strings.ToLower(parsed.Path); path == "/html" || strings.HasPrefix(path, "/html/") {
			engine = "duckduckgo"
		}
	} else if isGoogleHostname(host) {
		if strings.HasPrefix(strings.ToLower(parsed.Path), "/search") {
			engine = "google"
		}
	}
	if engine == "" {
		return nil, errors.New("no active search on this tab; call browser_search first")
	}
	query := strings.TrimSpace(parsed.Query().Get("q"))
	if query == "" {
		return nil, errors.New("the current page is not a search results page with a query; call browser_search first")
	}
	raw, err := m.extractSearchPage(ctx, t, engine, limit)
	if err != nil {
		return nil, err
	}
	results := cleanSearchResults(raw.Results, limit)
	pageNum := searchPageNumber(engine, raw.URL, 1)
	nextURL := validPaginationURL(engine, raw.NextURL)
	prevURL := validPaginationURL(engine, raw.PrevURL)
	state := &SearchState{
		Engine:      engine,
		Query:       query,
		URL:         raw.URL,
		Page:        pageNum,
		Results:     results,
		HasNextPage: nextURL != "",
		NextURL:     nextURL,
		PrevURL:     prevURL,
		UpdatedAt:   time.Now().UnixMilli(),
	}
	if state.URL == "" {
		state.URL = brief.URL
	}
	t.mu.Lock()
	t.search = state
	t.mu.Unlock()
	return state, nil
}

func (m *Manager) toolSearchStep(ctx context.Context, args map[string]any, opts ToolOptions, delta int) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if v := pendingVerificationForTab(m, t); v != nil {
		return verificationSearchResult(v, "", "", map[string]any{
			"message": v.Message + "\nComplete the verification, call browser_verification_resume, then retry.",
		}), nil
	}
	limit := argInt(args, "limit", 10, 1, 30)
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 120000)
	t.mu.Lock()
	var state *SearchState
	if t.search != nil {
		copied := *t.search
		state = &copied
	}
	t.mu.Unlock()
	if state == nil {
		reconstructed, rerr := m.reconstructSearchState(ctx, t, limit)
		if rerr != nil {
			return nil, rerr
		}
		copied := *reconstructed
		state = &copied
	}
	direction := "next"
	targetURL := state.NextURL
	if delta < 0 {
		direction = "previous"
		targetURL = state.PrevURL
	}
	if strings.TrimSpace(targetURL) == "" {
		return nil, fmt.Errorf("no %s page is available for this search (page %d of %q)", direction, state.Page, state.Query)
	}
	previousState := *state
	previousState.Results = append([]SearchResult(nil), state.Results...)
	previousPage := state.Page
	if _, err := m.navigateTo(ctx, t, targetURL, "load", timeout); err != nil {
		t.mu.Lock()
		t.search = &previousState
		t.mu.Unlock()
		return nil, err
	}
	restorePrevious := func() {
		t.mu.Lock()
		t.search = &previousState
		t.mu.Unlock()
	}
	if v := pendingVerificationForTab(m, t); v != nil {
		restorePrevious()
		return verificationSearchResult(v, state.Engine, state.Query, map[string]any{
			"page":      maxInt(1, previousPage+delta),
			"direction": direction,
			"message":   v.Message + "\nComplete the verification, call browser_verification_resume, then retry browser_search_" + direction + ".",
		}), nil
	}
	m.handleSearchConsent(ctx, t)
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		restorePrevious()
		return verificationSearchResult(v, state.Engine, state.Query, map[string]any{
			"page":      maxInt(1, previousPage+delta),
			"direction": direction,
			"message":   v.Message,
		}), nil
	}
	m.waitForSearchContent(ctx, t, state.Engine, 5*time.Second)
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		restorePrevious()
		return verificationSearchResult(v, state.Engine, state.Query, map[string]any{
			"page":      maxInt(1, previousPage+delta),
			"direction": direction,
			"message":   v.Message,
		}), nil
	}
	raw, err := m.extractSearchPage(ctx, t, state.Engine, limit)
	if err != nil {
		restorePrevious()
		return nil, err
	}
	if raw.CaptchaLike && len(raw.Results) == 0 && !raw.NoResults {
		restorePrevious()
		return map[string]any{
			"verificationRequired": true,
			"paused":               true,
			"engine":               state.Engine,
			"query":                state.Query,
			"url":                  redactSecrets(raw.URL),
			"page":                 maxInt(1, previousPage+delta),
			"direction":            direction,
			"results":              []map[string]any{},
			"resultCount":          0,
			"message":              "The search engine appears to be showing a bot or human-verification challenge. Complete it in the browser window, then call browser_verification_resume and retry. Do not attempt to bypass it.",
		}, nil
	}
	results := cleanSearchResults(raw.Results, limit)
	nextURL := validPaginationURL(state.Engine, raw.NextURL)
	prevURL := validPaginationURL(state.Engine, raw.PrevURL)
	state.URL = raw.URL
	if state.URL == "" {
		state.URL = targetURL
	}
	state.Page = searchPageNumber(state.Engine, raw.URL, maxInt(1, previousPage+delta))
	state.Results = results
	state.NextURL = nextURL
	state.PrevURL = prevURL
	state.HasNextPage = nextURL != ""
	state.UpdatedAt = time.Now().UnixMilli()
	t.mu.Lock()
	t.search = state
	t.mu.Unlock()
	out := searchStateResponse(state, raw)
	out["direction"] = direction
	out["previousPage"] = previousPage
	out["tabId"] = t.id
	return out, nil
}

func (m *Manager) toolSearchNext(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	return m.toolSearchStep(ctx, args, opts, 1)
}

func (m *Manager) toolSearchPrev(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	return m.toolSearchStep(ctx, args, opts, -1)
}

func (m *Manager) toolOpenResult(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if v := pendingVerificationForTab(m, t); v != nil {
		return verificationToolResult(v, map[string]any{
			"message": v.Message + "\nComplete the verification, call browser_verification_resume, then retry.",
		}), nil
	}
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 180000)
	var selected *SearchResult
	explicitURL := firstNonEmpty(argString(args, "url"), argString(args, "href"))
	targetURL := explicitURL
	if targetURL == "" {
		t.mu.Lock()
		var state *SearchState
		if t.search != nil {
			copied := *t.search
			copied.Results = append([]SearchResult(nil), t.search.Results...)
			state = &copied
		}
		t.mu.Unlock()
		if state == nil {
			reconstructed, rerr := m.reconstructSearchState(ctx, t, 10)
			if rerr != nil {
				return nil, rerr
			}
			copied := *reconstructed
			copied.Results = append([]SearchResult(nil), reconstructed.Results...)
			state = &copied
		}
		if len(state.Results) == 0 {
			return nil, fmt.Errorf("the current search for %q has no results to open; run browser_search again or pass a url", state.Query)
		}
		index := -1
		if _, hasIndex := args["index"]; hasIndex {
			index = argInt(args, "index", 0, 0, len(state.Results)-1)
		} else {
			rank := argInt(args, "rank", 1, 1, len(state.Results))
			if rank > len(state.Results) {
				return nil, fmt.Errorf("rank %d is out of range (available ranks: 1-%d)", rank, len(state.Results))
			}
			index = rank - 1
		}
		if index < 0 || index >= len(state.Results) {
			return nil, fmt.Errorf("result index %d is out of range (available: 0-%d)", index, len(state.Results)-1)
		}
		copied := state.Results[index]
		selected = &copied
		targetURL = copied.URL
	}
	normalized, err := m.normalizeURL(targetURL, opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	meta := map[string]any{}
	if selected != nil {
		meta["rank"] = selected.Rank
		meta["title"] = selected.Title
		meta["url"] = redactSecrets(selected.URL)
		if selected.DisplayURL != "" {
			meta["displayUrl"] = selected.DisplayURL
		}
		if selected.Snippet != "" {
			meta["snippet"] = selected.Snippet
		}
	} else {
		meta["url"] = redactSecrets(normalized)
	}
	if argBool(args, "new_tab", false) {
		active := argBool(args, "active", true)
		created, cerr := m.createTabLocked(ctx, normalized, active, false)
		if cerr != nil {
			return nil, cerr
		}
		brief := m.safeBrief(ctx, created)
		out := map[string]any{
			"opened":      true,
			"newTab":      true,
			"tabId":       created.id,
			"tab":         m.findTabInfo(created),
			"url":         redactSecrets(brief.URL),
			"title":       redactSecrets(brief.Title),
			"result":      meta,
			"activeTabId": created.id,
		}
		if v := m.detectAndStoreVerification(ctx, created); v != nil {
			out["verificationRequired"] = true
			out["paused"] = true
			out["verification"] = v
			out["message"] = v.Message
		}
		return out, nil
	}
	out, err := m.navigateTo(ctx, t, normalized, "load", timeout)
	if err != nil {
		return nil, err
	}
	out["opened"] = true
	out["newTab"] = false
	out["tabId"] = t.id
	out["result"] = meta
	if v := pendingVerificationForTab(m, t); v != nil {
		out["verificationRequired"] = true
		out["paused"] = true
		out["verification"] = v
		out["message"] = v.Message
	}
	return out, nil
}

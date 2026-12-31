package web

import (
	"net/http"
	"strconv"
	"strings"
)

const (
	defaultLocale = "en"
	localeGerman  = "de"
	maxAcceptHdr  = 512
)

// ResolveRequestLocale determines the effective response locale ("en" or "de") using:
//  1. explicit override (e.g. JSON body field), if valid;
//  2. query-parameter override (?lang= or ?locale=), if valid;
//  3. HTTP Accept-Language header (respecting RFC 9110 q-values);
//  4. fallback to "en".
func ResolveRequestLocale(r *http.Request, explicit string) string {
	if loc, ok := normalizeSupportedLocale(explicit); ok {
		return loc
	}
	if r != nil && r.URL != nil {
		q := r.URL.Query()
		for _, key := range []string{"lang", "locale"} {
			if loc, ok := normalizeSupportedLocale(q.Get(key)); ok {
				return loc
			}
		}
	}
	if r != nil {
		if loc, ok := parseAcceptLanguage(r.Header.Get("Accept-Language")); ok {
			return loc
		}
	}
	return defaultLocale
}

func normalizeSupportedLocale(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "auto" {
		return "", false
	}
	if s == localeGerman || strings.HasPrefix(s, "de-") || strings.HasPrefix(s, "de_") {
		return localeGerman, true
	}
	if s == defaultLocale || strings.HasPrefix(s, "en-") || strings.HasPrefix(s, "en_") {
		return defaultLocale, true
	}
	return "", false
}

func parseAcceptLanguage(header string) (string, bool) {
	if len(header) > maxAcceptHdr {
		header = header[:maxAcceptHdr]
	}
	bestLocale := ""
	bestQ := 0.0

	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag, params, _ := strings.Cut(part, ";")
		loc, ok := normalizeSupportedLocale(tag)
		if !ok {
			continue
		}
		q := parseQuality(params)
		if q > bestQ {
			bestQ = q
			bestLocale = loc
		}
	}
	if bestLocale == "" {
		return "", false
	}
	return bestLocale, true
}

func parseQuality(params string) float64 {
	q := 1.0
	for p := range strings.SplitSeq(params, ";") {
		p = strings.TrimSpace(p)
		if len(p) >= 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
			val, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64)
			if err != nil || val < 0 || val > 1 {
				return 0
			}
			q = val
		}
	}
	return q
}

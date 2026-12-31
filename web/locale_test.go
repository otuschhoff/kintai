package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/otuschhoff/kintai/web"
)

func TestResolveRequestLocale(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		url      string
		accept   string
		explicit string
		want     string
	}{
		{name: "default_fallback", url: "/api/v1/reports/pdf", want: "en"},
		{name: "accept_language_de", url: "/api/v1/reports/pdf", accept: "de-DE,de;q=0.9,en;q=0.8", want: "de"},
		{name: "accept_language_quality_order", url: "/api/v1/reports/pdf", accept: "fr-FR;q=1.0, en-US;q=0.6, de-AT;q=0.9", want: "de"},
		{name: "accept_language_zero_quality_ignored", url: "/api/v1/reports/pdf", accept: "de;q=0, en;q=0.5", want: "en"},
		{name: "query_lang_overrides_accept", url: "/api/v1/reports/pdf?lang=de", accept: "en-US,en;q=0.9", want: "de"},
		{name: "query_locale_overrides_accept", url: "/api/v1/reports/pdf?locale=en", accept: "de-DE", want: "en"},
		{name: "explicit_overrides_query_and_accept", url: "/api/v1/reports/pdf?lang=en", accept: "en-US", explicit: "de-CH", want: "de"},
		{name: "explicit_auto_falls_back_to_accept", url: "/api/v1/reports/pdf", accept: "de-DE", explicit: "auto", want: "de"},
		{name: "unsupported_explicit_falls_back_to_accept", url: "/api/v1/reports/pdf", accept: "de", explicit: "ja-JP", want: "de"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
			if tc.accept != "" {
				req.Header.Set("Accept-Language", tc.accept)
			}
			got := web.ResolveRequestLocale(req, tc.explicit)
			if got != tc.want {
				t.Fatalf("ResolveRequestLocale(url=%q, accept=%q, explicit=%q) = %q, want %q",
					tc.url, tc.accept, tc.explicit, got, tc.want)
			}
		})
	}
}

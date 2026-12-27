package gemini

import (
	"net/http"
	"strings"
	"testing"
)

func r257yaEndpointParse(t *testing.T, raw string) *http.Request {
	t.Helper()
	if raw == "" {
		t.Fatal("Endpoint returned empty URL")
	}
	req, err := http.NewRequest(http.MethodPost, raw, nil)
	if err != nil {
		t.Fatalf("http.NewRequest(%q): %v", raw, err)
	}
	return req
}

func TestR257YABaseURLQueryPreservedAndAltMerged(t *testing.T) {
	raw, extra := outboundCodec{}.Endpoint("https://proxy.example.test/v1beta?key=abc123&tenant=t1", "gemini-2.5-flash", true)
	if len(extra) != 0 {
		t.Fatalf("extra headers = %v, want none", extra)
	}
	req := r257yaEndpointParse(t, raw)
	u := req.URL
	if u.Path != "/v1beta/models/gemini-2.5-flash:streamGenerateContent" {
		t.Fatalf("path = %q, want /v1beta/models/gemini-2.5-flash:streamGenerateContent (raw=%q)", u.Path, raw)
	}
	q := u.Query()
	if q.Get("alt") != "sse" {
		t.Fatalf("alt = %q, want sse (query=%q)", q.Get("alt"), u.RawQuery)
	}
	if q.Get("key") != "abc123" || q.Get("tenant") != "t1" {
		t.Fatalf("base query params lost: query=%q", u.RawQuery)
	}
}

func TestR257YAModelsResourceNamePrefixNormalized(t *testing.T) {
	for _, stream := range []bool{false, true} {
		raw, _ := outboundCodec{}.Endpoint("https://host/v1beta", "models/gemini-2.5-flash", stream)
		req := r257yaEndpointParse(t, raw)
		wantSuffix := ":generateContent"
		if stream {
			wantSuffix = ":streamGenerateContent"
		}
		if req.URL.Path != "/v1beta/models/gemini-2.5-flash"+wantSuffix {
			t.Fatalf("stream=%v path = %q", stream, req.URL.Path)
		}
		if stream && req.URL.Query().Get("alt") != "sse" {
			t.Fatalf("stream alt = %q, want sse", req.URL.Query().Get("alt"))
		}
		if !stream && req.URL.RawQuery != "" {
			t.Fatalf("non-stream query = %q, want empty", req.URL.RawQuery)
		}
	}
}

func TestR257YAEndpointBaseURLModelsSuffixBeforeQuery(t *testing.T) {
	for _, base := range []string{
		"https://host/v1beta/models/?key=k",
		"https://host/v1beta/models?key=k",
	} {
		raw, _ := outboundCodec{}.Endpoint(base, "gemini-2.5-flash", false)
		req := r257yaEndpointParse(t, raw)
		if req.URL.Path != "/v1beta/models/gemini-2.5-flash:generateContent" {
			t.Fatalf("base %q -> path %q (raw=%q)", base, req.URL.Path, raw)
		}
		if req.URL.Query().Get("key") != "k" {
			t.Fatalf("base %q -> query %q, want key=k", base, req.URL.RawQuery)
		}
	}
}

func TestR257YAPositivePlainBaseURLAndModel(t *testing.T) {
	got, _ := outboundCodec{}.Endpoint("https://host/v1beta/", "gemini-3-pro", true)
	if got != "https://host/v1beta/models/gemini-3-pro:streamGenerateContent?alt=sse" {
		t.Fatalf("stream = %q", got)
	}
	gotNS, _ := outboundCodec{}.Endpoint("https://host/v1beta", "gemini-3-pro", false)
	if gotNS != "https://host/v1beta/models/gemini-3-pro:generateContent" {
		t.Fatalf("non-stream = %q", gotNS)
	}
}

func TestR257YAPositivePathTraversalAndBadModelRejected(t *testing.T) {
	for _, m := range []string{"a/b", "../v1beta/models/other", "/leading", "trailing/", `a\b`, "..", ".", "", "models/"} {
		raw, _ := outboundCodec{}.Endpoint("https://host/v1beta", m, true)
		if raw != "" {
			t.Errorf("Endpoint(%q) = %q, want empty", m, raw)
		}
	}
}

func TestR257YAEndpointInvalidBaseURLRejected(t *testing.T) {
	for _, badBase := range []string{"", "not a url", "https://"} {
		raw, _ := outboundCodec{}.Endpoint(badBase, "gemini-3-pro", true)
		if raw != "" {
			t.Errorf("Endpoint base %q = %q, want empty", badBase, raw)
		}
	}
}

func TestR257YAPositiveSpecialModelCharsEscaped(t *testing.T) {
	for _, m := range []string{"gemini?x", "gemini#x", "gemini x"} {
		raw, _ := outboundCodec{}.Endpoint("https://host/v1beta", m, true)
		req := r257yaEndpointParse(t, raw)
		if !strings.HasSuffix(req.URL.Path, ":streamGenerateContent") {
			t.Errorf("%q -> path %q", m, req.URL.Path)
		}
		if req.URL.Query().Get("alt") != "sse" || req.URL.Fragment != "" {
			t.Errorf("%q -> query %q fragment %q", m, req.URL.RawQuery, req.URL.Fragment)
		}
	}
}

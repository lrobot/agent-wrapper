package gateway

import (
	"net/http"
	"strings"
)

var allowedRequestHeaders = map[string]bool{
	"content-type":        true,
	"accept":              true,
	"anthropic-version":   true,
	"anthropic-beta":      true,
	"openai-beta":         true,
	"openai-organization": true,
	"openai-project":      true,
	"user-agent":          true,
	"x-request-id":        true,
	"cache-control":       true,
}

var blockedResponseHeaders = map[string]bool{
	"connection":                       true,
	"keep-alive":                       true,
	"proxy-authenticate":               true,
	"proxy-authorization":              true,
	"te":                               true,
	"trailer":                          true,
	"transfer-encoding":                true,
	"upgrade":                          true,
	"content-length":                   true,
	"content-encoding":                 true,
	"set-cookie":                       true,
	"access-control-allow-origin":      true,
	"access-control-allow-methods":     true,
	"access-control-allow-headers":     true,
	"access-control-allow-credentials": true,
	"access-control-expose-headers":    true,
	"access-control-max-age":           true,
}

func copySafeRequestHeaders(dst, src http.Header) {
	for k, vals := range src {
		if !allowedRequestHeaders[strings.ToLower(k)] {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copySafeResponseHeaders(dst, src http.Header) {
	for k, vals := range src {
		if blockedResponseHeaders[strings.ToLower(k)] {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func redactSecret(s, apiKey string) string {
	if apiKey == "" || len(apiKey) < 4 {
		return s
	}
	return strings.ReplaceAll(s, apiKey, "***")
}

package svclog

import (
	"testing"
)

func TestQuoteTokenFormats(t *testing.T) {
	cases := map[string]string{
		"":           "-",
		"   ":        "-",
		"-":          "-",
		"kimi-1":     "kimi-1",
		"Kimi 官方 01": `"Kimi 官方 01"`,
		`a"b`:        `"a\"b"`,
		" 主力 分组 ":    `"主力 分组"`,
	}
	for in, want := range cases {
		if got := QuoteToken(in); got != want {
			t.Fatalf("QuoteToken(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestSensitiveAttrKeyExactSet(t *testing.T) {
	keys := []string{"authorization", "proxyauthorization", "xapikey", "apikey",
		"gatewaykey", "adminkey", "managementkey", "accesstoken", "refreshtoken",
		"xauthtoken", "authtoken", "token", "secret", "clientsecret", "password",
		"credential", "credentials", "privatekey", "cookie", "setcookie"}
	for _, k := range keys {
		if !IsSensitiveKey(k) || !IsSensitiveKey(" "+k[:len(k)/2]+"-"+k[len(k)/2:]+"_ ") {
			// note: inserting '-' or '_' anywhere keeps normalized form equal
			t.Fatalf("expected sensitive: %s", k)
		}
	}
	for _, k := range []string{"auth.token", "http.api_key", "config.api_key", "proxy.authorization", "http.cookie", "cfg.private-key"} {
		if !IsSensitiveKey(k) {
			t.Fatalf("expected dotted sensitive key to match: %s", k)
		}
	}
	for _, k := range []string{"key", "prompt_cache_key", "monkey", "tokens", "api_version", "keys", "config.prompt_cache_key"} {
		if IsSensitiveKey(k) {
			t.Fatalf("false positive sensitive: %s", k)
		}
	}
}

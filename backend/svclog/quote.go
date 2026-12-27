package svclog

import (
	"strconv"
	"strings"
	"unicode"
)

// QuoteToken encodes a k=v value: bare tokens without spaces/quotes stay bare,
// names with spaces or quotes use Go/JSON-compatible double-quoted strings,
// and empty or dash-only tokens normalize to "-".
func QuoteToken(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed == "-" {
		return "-"
	}
	if strings.IndexFunc(trimmed, unicode.IsSpace) < 0 && !strings.Contains(trimmed, `"`) {
		return trimmed
	}
	return strconv.Quote(trimmed)
}

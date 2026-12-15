package swagger2

import "strings"

// baseMime returns a media type without parameters, in lower case:
// "application/json;charset=utf-8" is application/json.
func baseMime(m string) string {
	m, _, _ = strings.Cut(m, ";")
	return strings.ToLower(strings.TrimSpace(m))
}

func isJSONMedia(m string) bool {
	b := baseMime(m)
	return b == "application/json" || strings.HasSuffix(b, "+json")
}

func isFormMedia(m string) bool {
	b := baseMime(m)
	return b == "application/x-www-form-urlencoded" || b == "multipart/form-data"
}

// unescapeRef decodes a JSON pointer token: ~1 is "/" and ~0 is "~".
func unescapeRef(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
}

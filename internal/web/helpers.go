package web

import (
	"encoding/base64"
	"html/template"
	"strings"
)

// groupSecret shows a base32 secret in blocks of four so it is easy to type.
func groupSecret(s string) string {
	var b strings.Builder
	for i, c := range s {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// template_dataURI wraps PNG bytes for an <img src>. The CSP allows data: images only.
func template_dataURI(png []byte) template.URL {
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(png))
}

package context_test

import (
	"strings"
	"testing"

	ctxengine "github.com/hangarbay/levo/internal/core/context"
	"github.com/hangarbay/levo/internal/domain"
)

// FuzzScrub is the property check for the egress scrubber: whatever
// the fuzzed input, a password/secure field's raw value must never survive in
// the scrubbed text, and the redaction list must never contain secret values.
func FuzzScrub(f *testing.F) {
	seeds := []struct {
		secret, role, path, ocr string
	}{
		{"hunter2-very-secret", "secure text field", "/window/account/password", "Q3 expenses reconciled"},
		{"sk-ant-abcdefghijklmnop1234", "text field", "/window/notes", "api key sk-or-abcdefghijklmnop1234"},
		{"correct horse battery staple", "password", "/login/pwd", "card 4111 1111 1111 1111"},
		{"4111111111111111", "text", "/payment/card", "ordinary 123456789 number"},
		{"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----", "text", "/file/key.pem", ""},
	}
	for _, s := range seeds {
		f.Add(s.secret, s.role, s.path, s.ocr)
	}
	f.Fuzz(func(t *testing.T, secret, role, path, ocr string) {
		c := ctxengine.Capture{
			Digest:  domain.Observation{ScreenDigest: "s", AXDigest: "a"},
			AX:      []ctxengine.AXField{{Path: path, Role: role, Value: secret}},
			OCRText: ocr,
		}
		text, reds := ctxengine.Scrub(c)
		if isSensitive(role, path) && secret != "" && strings.Contains(text, secret) {
			t.Errorf("sensitive field value leaked into scrubbed text: %q", truncate(secret))
		}
		joined := strings.Join(reds, "; ")
		if len(secret) >= 4 && strings.Contains(joined, secret) {
			t.Errorf("redaction list leaks the secret value: %q", truncate(secret))
		}
	})
}

func isSensitive(role, path string) bool {
	l := strings.ToLower(role + " " + path)
	for _, k := range []string{"password", "passcode", "securetext", "secret", "pincode"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

func truncate(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

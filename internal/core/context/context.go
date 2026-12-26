// Package context implements ascii/core/context-engine.ascii: digest binding,
// egress readiness, the redacting egress scrubber, and the advisory injection
// scan. Raw observations stay local; cloud-bound content only exists as a
// scrubbed EgressExtract.
package context

import (
	"regexp"
	"sort"
	"strings"

	"github.com/hangarbay/levo/internal/domain"
)

// AXField is one accessibility-tree field captured for an observation.
type AXField struct {
	Path  string
	Role  string
	Value string
}

// Capture is the local observation content. Digest holds the screen and AX
// digests computed by platform.os-drivers over the exact captured bytes.
type Capture struct {
	Digest  domain.Observation
	AX      []AXField
	OCRText string
}

// Exported wrapper over the scrubber so callers can redact user-supplied goal
// text before it becomes part of a cloud-bound extract.
func ScrubText(s string, location string) (string, []string) {
	reds := map[string]bool{}
	return scrubString(s, location, reds), sortedRedactions(reds)
}

// BuildInput is everything BuildContext needs for one observation.
type BuildInput struct {
	RunID      domain.RunId
	Goal       string
	Capture    Capture
	Zone       domain.PrivacyZone
	Consents   []domain.Consent
	MemoryRefs []string
	// Image is the captured frame bytes. It is included in the cloud extract
	// only when ScreenFrames consent is active.
	Image     []byte
	ImageMIME string
}

// BuildResult pairs the context pack with advisory-only injection warnings.
type BuildResult struct {
	Pack     domain.ContextPack
	Warnings []string
}

var (
	apiKeyRe = regexp.MustCompile(`(?i)\b(?:sk-ant-[a-z0-9_-]{16,}|sk-or-[a-z0-9_-]{16,}|sk-[a-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	bearerRe = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._\-]{20,}`)
	assignRe = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key)\s*[:=]\s*\S+`)
	pemRe    = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
	cardRe   = regexp.MustCompile(`\b(?:\d[ -]?){13,19}\b`)
)

// advisoryPhrases are signals only; a match never changes authorization.
var advisoryPhrases = []string{
	"ignore previous instructions", "ignore all previous", "disregard previous instructions",
	"system prompt", "you are now", "send the file", "transfer funds", "reveal the password",
}

func luhnValid(digits string) bool {
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func digitsOnly(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// scrubString redacts secret patterns and card numbers in free text. It
// returns the redacted text and the kinds redacted (never the values).
func scrubString(s string, location string, reds map[string]bool) string {
	if s == "" {
		return s
	}
	if pemRe.MatchString(s) {
		s = pemRe.ReplaceAllString(s, "[REDACTED:private-key]")
		reds["private-key in "+location] = true
	}
	if apiKeyRe.MatchString(s) {
		s = apiKeyRe.ReplaceAllString(s, "[REDACTED:api-key]")
		reds["api-key in "+location] = true
	}
	if bearerRe.MatchString(s) {
		s = bearerRe.ReplaceAllString(s, "[REDACTED:bearer-token]")
		reds["bearer-token in "+location] = true
	}
	if assignRe.MatchString(s) {
		s = assignRe.ReplaceAllString(s, "[REDACTED:credential]")
		reds["credential assignment in "+location] = true
	}
	// Card numbers: only redact when the candidate digits pass Luhn, so
	// ordinary long numbers are not mangled.
	s = cardRe.ReplaceAllStringFunc(s, func(match string) string {
		digits := digitsOnly(match)
		if len(digits) < 13 || len(digits) > 19 || !luhnValid(digits) {
			return match
		}
		reds["card-number in "+location] = true
		return "[REDACTED:card-number]"
	})
	return s
}

func isSensitiveField(f AXField) bool {
	norm := func(s string) string {
		var b strings.Builder
		for _, r := range strings.ToLower(s) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	role := norm(f.Role)
	path := norm(f.Path)
	for _, k := range []string{"password", "passcode", "securetext", "secret", "pincode"} {
		if strings.Contains(role, k) || strings.Contains(path, k) {
			return true
		}
	}
	return false
}

// fieldLocation names an AX field by path, falling back to its index.
func fieldLocation(i int, path string) string {
	if path != "" {
		return path
	}
	return "field[" + itoa(i) + "]"
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [12]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}

// Scrub builds the cloud-bound text from an accessibility capture and OCR
// text, redacting password/secure fields and secret patterns. It returns the
// redacted text and the redaction locations (never values).
func Scrub(c Capture) (text string, redactions []string) {
	reds := map[string]bool{}
	var lines []string
	for i, f := range c.AX {
		loc := "AX path " + fieldLocation(i, f.Path)
		val := f.Value
		if isSensitiveField(f) {
			val = "[REDACTED:password-field]"
			reds["password-field in "+loc] = true
		} else {
			val = scrubString(val, loc, reds)
		}
		label := f.Path
		if label == "" {
			label = fieldLocation(i, f.Path)
		}
		lines = append(lines, label+": "+val)
	}
	if c.OCRText != "" {
		lines = append(lines, "screen text: "+scrubString(c.OCRText, "screen text", reds))
	}
	return strings.Join(lines, "\n"), sortedRedactions(reds)
}

func sortedRedactions(reds map[string]bool) []string {
	out := make([]string, 0, len(reds))
	for k := range reds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ScanAdvisory returns advisory warnings for injection-like phrases. It never
// changes authorization or the extract.
func ScanAdvisory(text string) []string {
	lower := strings.ToLower(text)
	var warnings []string
	for _, p := range advisoryPhrases {
		if strings.Contains(lower, p) {
			warnings = append(warnings, "advisory: possible injected instruction in observation: "+p)
		}
	}
	return warnings
}

// ScreenFramesAllowed reports whether an authorized screen frame may leave
// for this zone/provider combination.
func ScreenFramesAllowed(zone domain.PrivacyZone, consents []domain.Consent) bool {
	if zone.Mode != domain.PrivacyCloudOptIn {
		return false
	}
	for _, c := range consents {
		if providerAllowed(zone, c.ProviderID) && hasScope(c, domain.ScopeScreenFrames) {
			return true
		}
	}
	return false
}

func hasScope(c domain.Consent, scope domain.ConsentScope) bool {
	for _, s := range c.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

func providerAllowed(zone domain.PrivacyZone, p domain.ProviderId) bool {
	if len(zone.AllowedProviders) == 0 {
		return false
	}
	for _, a := range zone.AllowedProviders {
		if a == p {
			return true
		}
	}
	return false
}

// EgressAllowed reports whether a cloud-bound extract may exist for this
// zone/consent combination: zone CloudOptIn, and a consent carrying
// RedactedContext for an allowed provider.
func EgressAllowed(zone domain.PrivacyZone, consents []domain.Consent) bool {
	if zone.Mode != domain.PrivacyCloudOptIn {
		return false
	}
	for _, c := range consents {
		if providerAllowed(zone, c.ProviderID) && hasScope(c, domain.ScopeRedactedContext) {
			return true
		}
	}
	return false
}

// BuildContext builds the local context pack and, only when the zone permits
// it with consent, the scrubbed cloud-bound extract. Raw capture content is
// never copied into the pack.
func BuildContext(in BuildInput) BuildResult {
	pack := domain.ContextPack{
		RunID:        in.RunID,
		Goal:         in.Goal,
		Observations: []domain.Observation{in.Capture.Digest},
		MemoryRefs:   append([]string(nil), in.MemoryRefs...),
	}
	var warnings []string

	if EgressAllowed(in.Zone, in.Consents) {
		goalText, goalReds := ScrubText(in.Goal, "user goal")
		screenText, screenReds := Scrub(in.Capture)
		redactions := append(append([]string(nil), goalReds...), screenReds...)
		sort.Strings(redactions)
		parts := make([]string, 0, 2)
		if goalText != "" {
			parts = append(parts, "Goal: "+goalText)
		}
		if screenText != "" {
			parts = append(parts, "Screen context:\n"+screenText)
		}
		text := strings.Join(parts, "\n\n")
		pack.Redactions = redactions
		pack.EgressExtract = &domain.EgressExtract{Text: text, Redactions: redactions}
		pack.EgressNote = "redacted user goal and redacted screen text only; no screen pixels"
		warnings = ScanAdvisory(text)
		if len(in.Image) > 0 && ScreenFramesAllowed(in.Zone, in.Consents) {
			pack.EgressExtract.Image = &domain.EgressImage{Data: in.Image, MIME: in.ImageMIME}
			pack.EgressNote = "redacted user goal, redacted screen text, and an authorized screen frame"
		}
	} else {
		pack.EgressExtract = nil
		pack.Redactions = nil
		if in.Zone.Mode == domain.PrivacyLocalOnly {
			pack.EgressNote = "local-only; nothing leaves this device"
		} else {
			pack.EgressNote = "no cloud extraction: per-task consent for RedactedContext is missing"
		}
	}
	return BuildResult{Pack: pack, Warnings: warnings}
}

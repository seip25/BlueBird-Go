package ai

import "regexp"

var (
	reEmail = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	reCard  = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reSSN   = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reIPv4  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	rePhone = regexp.MustCompile(`(?:\+?\d{1,3}[\s\-.]?)?(?:\(\d{2,4}\)|\d{2,4})[\s\-.]?\d{3,4}[\s\-.]?\d{3,4}`)
)

// MaskPII redacts common personally identifiable information (emails, credit
// cards, SSNs, IPv4 addresses, phone numbers) before sending prompts to
// external AI providers.
func MaskPII(text string) string {
	if text == "" {
		return ""
	}
	text = reEmail.ReplaceAllString(text, "[REDACTED_EMAIL]")
	text = reSSN.ReplaceAllString(text, "[REDACTED_SSN]")
	text = reCard.ReplaceAllString(text, "[REDACTED_CARD]")
	text = reIPv4.ReplaceAllString(text, "[REDACTED_IP]")
	text = rePhone.ReplaceAllString(text, "[REDACTED_PHONE]")
	return text
}

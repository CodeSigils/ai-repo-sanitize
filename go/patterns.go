package sanitize

import (
	"bytes"
	"regexp"
)

// Keep these expressions aligned with src/ai_repo_sanitize/patterns.py.
const gitPattern = `co-authored-by:.*(sisyphus|claude|opencode|codex|copilot|cursor|devin)|(ultraworked|generated|assisted)[[:space:]]+with([^[:alnum:]_]|$)`
const pythonPattern = `(?i)(?:co-authored-by:[^\r\n]*(?:sisyphus|claude|opencode|codex|copilot|cursor|devin)|(?:ultraworked|generated|assisted)\s+with\b[^\r\n]*)`

var attribution = regexp.MustCompile(`co-authored-by:[^\r\n]*(sisyphus|claude|opencode|codex|copilot|cursor|devin)|(ultraworked|generated|assisted)[ \t\r\f\v]+with\b[^\r\n]*`)

// HasAttribution reports whether a commit message matches the attribution policy.
func HasAttribution(message []byte) bool { return hasAttribution(message) }

func hasAttribution(message []byte) bool {
	lower := bytes.Clone(message)
	for i, c := range lower {
		if c >= 'A' && c <= 'Z' {
			lower[i] = c + ('a' - 'A')
		}
	}
	for _, line := range bytes.Split(lower, []byte{'\n'}) {
		if attribution.Match(line) {
			return true
		}
	}
	return false
}

const callback = `import re
_PATTERN = re.compile(br'` + pythonPattern + `')
kept = [line for line in message.split(b"\n") if not _PATTERN.search(line)]
while kept and not kept[-1].strip():
    kept.pop()
return b"\n".join(kept) + (b"\n" if kept else b"")
`

package wxbridge

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

func safeOutputName(s string) bool {
	return len(s) > 0 && len(s) <= 200 && utf8.ValidString(s) && !strings.HasPrefix(s, ".") && !strings.ContainsAny(s, "/\\:") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func heldName(name string) bool {
	name = strings.ToLower(name)
	if strings.HasPrefix(name, "id_") {
		return true
	}
	for _, ending := range []string{".key", ".pem", ".env", ".kdbx", ".p12", ".pfx"} {
		if strings.HasSuffix(name, ending) {
			return true
		}
	}
	for _, marker := range []string{"password", "credential", "secret", "passwd", "token"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

// These checks are a conservative offline filter. They return a reason
// only, never a matching substring, and never inspect archive members.
var sensitiveHeader = regexp.MustCompile("(?i)(-----BEGIN [A-Z0-9 ]*PRIVATE KEY|orca://\\S+|[a-z][a-z0-9+.-]*://[^\\s/@:]+:[^\\s/@]{3,}@)")
var sensitiveValue = regexp.MustCompile("(^|[^a-zA-Z0-9])(?:sk-[-\\w]{16,}|gh[pours]_[a-zA-Z0-9]{20,}|github_pat_\\w{20,}|xox[abposr]-[-a-zA-Z0-9]{10,}|(?:AKIA|ASIA)[A-Z0-9]{16}|glpat-[-\\w]{20,}|AIza[-\\w]{35}|eyJ[-\\w]{8,}\\.eyJ[-\\w]{8,}\\.[-\\w]{8,})")

// The Chinese assignment rule can follow an ASCII letter. Keep separate
// captures so the English placeholder exemptions never hide a Chinese value.
// Preserve the extra quote after the key for JSON fields.
const (
	englishLabel = `pass(?:word|wd|phrase)|pwd|token|secret|(?:api|access|private)[_-]?key|client[_-]?secret`
	chineseLabel = `密码|口令|令牌|密钥|秘钥`
	// Python's Unicode whitespace also includes the four information separators.
	labelSpace = `[\x09-\x0d\x1c-\x20\x85\p{Z}]*`
)

var (
	legacySecretLabel = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(` + englishLabel + `|` + chineseLabel + `)["']?\s*[:=：为是]\s*["'“「]?`)
	// Python's case-insensitive ASCII i also includes U+0130 and U+0131.
	secretLabel = regexp.MustCompile(`(?i)(?:(?:^|[^a-z0-9İı])(` + strings.ReplaceAll(englishLabel, "i", "[iİı]") + `)|(` + chineseLabel + `))["']?` + labelSpace + `[:=：为是]` + labelSpace + `["'“「]?`)
)

// SensitiveAttachmentText applies the outbound policy to decoded UTF-8 text.
func SensitiveAttachmentText(data []byte) bool {
	return sensitiveAttachmentText(data, false)
}

func sensitiveAttachmentText(data []byte, legacy bool) bool {
	if sensitiveHeader.Match(data) || sensitiveValue.Match(data) {
		return true
	}
	labels := secretLabel
	if legacy {
		labels = legacySecretLabel
	}
	for len(data) > 0 {
		index := labels.FindSubmatchIndex(data)
		if index == nil {
			return false
		}
		chinese := index[2] < 0
		label := ""
		if !chinese {
			label = strings.ToLower(string(data[index[2]:index[3]]))
		}
		short := chinese || label[0] >= 128 || label == "pwd" || strings.HasPrefix(label, "pass")
		tail := data[index[1]:]
		if guardedAssignment(tail, chinese, short, "\"'”」*") {
			return true
		}
		// English assignments only delimit ASCII quotes in the reference.
		// Chinese assignments may also match with the optional leading
		// quote left in the value. Retain our stricter JSON rule above.
		if !legacy {
			raw := tail
			if r, n := utf8.DecodeLastRune(data[:index[1]]); r == '“' || r == '「' {
				raw = data[index[1]-n:]
				if chinese && guardedAssignment(raw, true, true, "\"'”」*") {
					return true
				}
			}
			if !chinese && guardedAssignment(raw, false, short, "\"'*") {
				return true
			}
		}
		data = tail
	}
	return false
}

func guardedAssignment(value []byte, chinese, short bool, delimiters string) bool {
	if len(value) == 0 || bytes.IndexByte([]byte("<[{"), value[0]) >= 0 || bytes.HasPrefix(value, []byte("...")) {
		return false
	}
	if !chinese && (value[0] == '$' || len(value) >= 4 && bytes.EqualFold(value[:4], []byte("xxxx"))) {
		return false
	}
	if i := bytes.IndexFunc(value, func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune(delimiters, c) }); i >= 0 {
		value = value[:i]
	}
	if short {
		return utf8.RuneCount(value) >= 4
	}
	return utf8.RuneCount(value) >= 8 && bytes.IndexFunc(bytes.TrimRight(value, ",;"), func(r rune) bool { return !unicode.IsDigit(r) }) >= 0
}

func checkOutput(f Attachment) (media, reason string, confirm bool) {
	return checkOutputVersion(f, false)
}

func checkOutputVersion(f Attachment, legacy bool) (media, reason string, confirm bool) {
	if len(f.Data) == 0 {
		return "", "empty", false
	}
	if len(f.Data) > 20<<20 {
		return "", "too-big", false
	}
	var kind string
	var text []byte
	if legacy {
		kind, text = legacyAttachment(f.Data)
		if len(f.Data) >= 12 && string(f.Data[:4]) == "RIFF" && string(f.Data[8:12]) == "WEBP" {
			kind = "webp"
		}
	} else {
		kind, text = inspectAttachment(f.Data)
	}
	if kind == "" {
		return "", "type", false
	}
	picture := kind == "png" || kind == "jpg" || kind == "gif" || kind == "webp"
	if picture && len(f.Data) > 10<<20 {
		return "", "too-big", false
	}
	i := strings.LastIndexByte(f.Name, '.')
	if i <= 0 {
		return "", "name-ext-mismatch", false
	}
	if !legacy && !asciiFileExtension(f.Name[i+1:]) {
		return "", "name-ext-mismatch", false
	}
	ext := strings.ToLower(f.Name[i+1:])
	if ext == "jpeg" || ext == "jpe" {
		ext = "jpg"
	}
	if kind == "text" {
		if !TextAttachmentExtension(ext) {
			return "", "name-ext-mismatch", false
		}
		if sensitiveAttachmentText(text, legacy) || !legacy && len(RedactFindings(string(text))) != 0 {
			return "", "secret", false
		}
	} else if kind != ext {
		return "", "name-ext-mismatch", false
	}
	if picture && kind != "gif" {
		return "image", "", false
	}
	return "file", "", kind == "zip" || kind == "docx" || kind == "xlsx" || kind == "pptx"
}

// EligibleOutput screens a candidate before staging. Delivery still checks
// peer permissions, confirmation, quotas and the final attachment bytes.
func EligibleOutput(f Attachment) bool {
	return EligibleRecordedOutput(f, false)
}

// EligibleRecordedOutput restores the original classifier for existing
// receipts. Outbound delivery still checks the live policy.
func EligibleRecordedOutput(f Attachment, legacy bool) bool {
	if !VisibleOutputName(f.Name) {
		return false
	}
	_, reason, _ := checkOutputVersion(f, legacy)
	return reason == ""
}

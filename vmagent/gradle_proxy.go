package vmagent

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// MergeGradleProxyProperties leaves invalid input untouched. The helper uses
// mergeGradle directly so it can also signal an invalid file to its caller.
func MergeGradleProxyProperties(existing string) string {
	out, _, err := mergeGradle([]byte(existing))
	if err != nil {
		return existing
	}
	return string(out)
}

var errGradleProperty = errors.New("invalid Gradle property")

func isGradleManaged(key string) bool {
	switch key {
	case "systemProp.http.proxyHost", "systemProp.http.proxyPort",
		"systemProp.https.proxyHost", "systemProp.https.proxyPort",
		"systemProp.http.nonProxyHosts":
		return true
	}
	return false
}

// gradleKey checks escapes through the entire logical property, including
// the value. Separators count only when they are not escaped.
func gradleKey(line string) (string, error) {
	var key strings.Builder
	value := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c != '\\' {
			if strings.IndexByte("=: \t\f", c) >= 0 {
				value = true
			}
			if !value {
				key.WriteByte(c)
			}
			continue
		}
		i++
		if i >= len(line) {
			return "", errGradleProperty
		}
		c = line[i]
		switch c {
		case 'u':
			if len(line)-i < 5 {
				return "", errGradleProperty
			}
			v, err := strconv.ParseUint(line[i+1:i+5], 16, 16)
			if err != nil {
				return "", errGradleProperty
			}
			i += 4
			if !value {
				key.WriteRune(rune(v))
			}
			continue
		case 't':
			c = '\t'
		case 'f':
			c = '\f'
		case 'n':
			c = '\n'
		case 'r':
			c = '\r'
		}
		if !value {
			key.WriteByte(c)
		}
	}
	return key.String(), nil
}

func gradlePropertyKey(line string) (string, bool) {
	line = strings.TrimLeft(strings.TrimRight(line, "\r\n"), " \t\f")
	if line == "" || line[0] == '#' || line[0] == '!' {
		return "", false
	}
	key, err := gradleKey(line)
	return key, err == nil && key != ""
}

func mergeGradle(existing []byte) ([]byte, bool, error) {
	if bytes.IndexByte(existing, 0) >= 0 {
		return nil, false, errGradleProperty
	}
	src := string(existing)
	var kept, logical strings.Builder
	removed := false
	for pos := 0; pos < len(src); {
		start := pos
		logical.Reset()
		for {
			first := pos == start
			line := src[pos:]
			if n := strings.IndexAny(line, "\r\n"); n >= 0 {
				pos += n + 1
				if line[n] == '\r' && pos < len(src) && src[pos] == '\n' {
					pos++
				}
				line = line[:n]
			} else {
				pos = len(src)
			}
			line = strings.TrimLeft(line, " \t\f")
			// A comment is only a comment on its first physical line.
			if first && (line == "" || line[0] == '#' || line[0] == '!') {
				break
			}
			if (len(line)-len(strings.TrimRight(line, "\\")))%2 == 0 {
				logical.WriteString(line)
				break
			}
			if pos == len(src) {
				return nil, false, errGradleProperty
			}
			logical.WriteString(line[:len(line)-1])
		}
		key, err := gradleKey(logical.String())
		if err != nil {
			return nil, false, err
		}
		if isGradleManaged(key) {
			removed = true
			continue
		}
		kept.WriteString(src[start:pos])
	}
	newline := "\n"
	if strings.Contains(src, "\r\n") {
		newline = "\r\n"
	}
	if s := kept.String(); len(s) > 0 && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, "\r") {
		kept.WriteString(newline)
	}
	kept.WriteString(strings.ReplaceAll(BuildToolProxyFiles().GradleProperties, "\n", newline))
	result := []byte(kept.String())
	return result, removed && !bytes.Equal(result, existing), nil
}

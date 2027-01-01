package vmagent

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

const mavenProxyIDPrefix = "wscompute-"

// The original XML generator uses the enclosing element's namespace prefix.
// Newlines delimit entries only when inserting missing elements.
func mavenProxyXML(prefix, protocol string) string {
	var out strings.Builder
	tag := func(name, text string) {
		out.WriteString("<" + prefix + name + ">" + text + "</" + prefix + name + ">")
	}
	out.WriteString("<" + prefix + "proxy>")
	tag("id", mavenProxyIDPrefix+protocol)
	tag("active", "true")
	tag("protocol", protocol)
	tag("host", ToolProxyHost)
	tag("port", ToolProxyPort)
	tag("nonProxyHosts", ToolProxyNoProxyJVM)
	out.WriteString("</" + prefix + "proxy>")
	return out.String()
}

// MavenProxyXML returns the two unqualified entries for a new document.
func MavenProxyXML(indent string) string {
	return MavenProxyXMLForProtocol(indent, "http") + MavenProxyXMLForProtocol(indent, "https")
}

// MavenProxyXMLForProtocol renders a single entry followed by a line feed.
func MavenProxyXMLForProtocol(indent, protocol string) string {
	if protocol != "http" && protocol != "https" {
		return ""
	}
	return indent + mavenProxyXML("", protocol) + "\n"
}

// MergeMavenProxySettings treats an empty string as a request for a new file.
// The on-disk helper distinguishes missing files from existing empty files.
func MergeMavenProxySettings(existing string) (string, error) {
	var data []byte
	if existing != "" {
		data = []byte(existing)
	}
	merged, _, err := mergeMaven(data)
	return string(merged), err
}

func (e *mavenElement) prefix() string {
	if i := strings.IndexByte(e.name, ':'); i >= 0 {
		return e.name[:i+1]
	}
	return ""
}

func (e *mavenElement) insert(value string) xmlEdit {
	if e.end == e.headEnd { // The decoder synthesizes the end of <tag/>.
		return xmlEdit{e.end - 2, e.end, ">" + value + "</" + e.name + ">"}
	}
	return xmlEdit{e.tail, e.tail, value}
}

type mavenDocument struct {
	settings *mavenElement
	proxies  *mavenElement
	entries  []mavenProxy
}

// scanMaven records byte ranges only on the direct settings/proxies/proxy
// path. Raw names preserve XML prefixes, while namespace URIs decide identity.
func scanMaven(data []byte) (*mavenDocument, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	// mavenSource already decoded the file and verified a lossless round trip.
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	var doc mavenDocument
	var stack []*mavenElement
	var space string
	bad := errors.New("invalid Maven settings structure")
	for {
		start := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid Maven settings XML: %w", err)
		}
		end := int(decoder.InputOffset())
		depth := len(stack)
		var parent *mavenElement
		if depth > 0 {
			parent = stack[depth-1]
		}
		switch t := token.(type) {
		case xml.StartElement:
			var slot **mavenElement
			if depth == 0 {
				if doc.settings != nil || t.Name.Local != "settings" {
					return nil, bad
				}
				space = t.Name.Space
				slot = &doc.settings
			} else if parent != nil {
				if depth == 4 {
					return nil, bad
				} // id and active are scalar.
				if t.Name.Space == space {
					switch {
					case depth == 1 && t.Name.Local == "proxies":
						slot = &doc.proxies
					case depth == 2 && t.Name.Local == "proxy":
						doc.entries = append(doc.entries, mavenProxy{})
						slot = &doc.entries[len(doc.entries)-1].tag
					case depth == 3 && t.Name.Local == "id":
						slot = &doc.entries[len(doc.entries)-1].id
					case depth == 3 && t.Name.Local == "active":
						slot = &doc.entries[len(doc.entries)-1].active
					}
				}
			}
			var element *mavenElement
			if slot != nil {
				if *slot != nil {
					return nil, bad
				}
				raw := data[start+1 : end]
				stop := bytes.IndexAny(raw, " \t\r\n/>")
				if stop < 1 {
					return nil, bad
				}
				element = &mavenElement{start: start, headEnd: end, name: string(raw[:stop])}
				*slot = element
			}
			stack = append(stack, element)
		case xml.EndElement:
			if depth == 0 {
				return nil, bad
			}
			if parent != nil {
				parent.tail = start
				parent.end = end
			}
			stack = stack[:depth-1]
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return nil, bad
			}
			if depth == 4 && parent != nil {
				parent.text.Write(t)
				parent.chars = append(parent.chars, xmlEdit{from: start, to: end})
			}
		case xml.Directive:
			return nil, bad
		}
	}
	if len(stack) != 0 || doc.settings == nil {
		return nil, bad
	}
	return &doc, nil
}

func (proxy mavenProxy) disable() []xmlEdit {
	active := proxy.active
	if active == nil {
		name := proxy.tag.prefix() + "active"
		return []xmlEdit{proxy.tag.insert("<" + name + ">false</" + name + ">")}
	}
	if strings.EqualFold(strings.TrimSpace(active.text.String()), "false") {
		return nil
	}
	if len(active.chars) == 0 {
		return []xmlEdit{active.insert("false")}
	}
	// Replace the first text run, remove subsequent text and keep comments
	// and processing instructions at their original positions.
	active.chars[0].value = "false"
	return active.chars
}

func mergeMaven(existing []byte) ([]byte, bool, error) {
	if existing == nil {
		existing = []byte("<settings>\n</settings>\n")
	}
	data, encode, err := mavenSource(existing)
	if err != nil {
		return nil, false, err
	}
	doc, err := scanMaven(data)
	if err != nil {
		return nil, false, err
	}
	var edits []xmlEdit
	present := make(map[string]bool, 2)
	prefix := doc.settings.prefix()
	if doc.proxies != nil {
		prefix = doc.proxies.prefix()
	}
	for _, p := range doc.entries {
		var id string
		if p.id != nil {
			id = strings.TrimSpace(p.id.text.String())
		}
		if id != "wscompute-http" && id != "wscompute-https" {
			edits = append(edits, p.disable()...)
			continue
		}
		if present[id] {
			return nil, false, errors.New("duplicate managed Maven proxy")
		}
		present[id] = true
		xmlText := mavenProxyXML(prefix, strings.TrimPrefix(id, mavenProxyIDPrefix))
		if string(data[p.tag.start:p.tag.end]) != xmlText {
			edits = append(edits, xmlEdit{p.tag.start, p.tag.end, xmlText})
		}
	}
	replaced := len(edits) > 0
	var missing strings.Builder
	for _, protocol := range []string{"http", "https"} {
		if !present[mavenProxyIDPrefix+protocol] {
			missing.WriteString(mavenProxyXML(prefix, protocol))
			missing.WriteByte('\n')
		}
	}
	if doc.proxies == nil {
		name := prefix + "proxies"
		edits = append(edits, doc.settings.insert("<"+name+">\n"+missing.String()+"</"+name+">\n"))
	} else if missing.Len() != 0 {
		edits = append(edits, doc.proxies.insert(missing.String()))
	}
	if len(edits) == 0 {
		return existing, false, nil
	}
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].from < edits[j].from })
	var out bytes.Buffer
	pos := 0
	for _, edit := range edits {
		if edit.from < pos || edit.to < edit.from || edit.to > len(data) {
			return nil, false, errors.New("overlapping Maven XML edits")
		}
		out.Write(data[pos:edit.from])
		out.WriteString(edit.value)
		pos = edit.to
	}
	out.Write(data[pos:])
	result, err := encode(out.Bytes())
	return result, replaced, err
}

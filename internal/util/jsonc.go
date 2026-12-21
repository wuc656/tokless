package util

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// OrderedMap preserves JSON object key order so we never reshuffle user config.
type OrderedMap struct {
	keys   []string
	values map[string]any
}

func NewOrderedMap() *OrderedMap {
	return &OrderedMap{values: map[string]any{}}
}

func (m *OrderedMap) Get(k string) (any, bool) { v, ok := m.values[k]; return v, ok }

func (m *OrderedMap) Set(k string, v any) {
	if _, ok := m.values[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.values[k] = v
}

func (m *OrderedMap) Delete(k string) {
	if _, ok := m.values[k]; !ok {
		return
	}
	delete(m.values, k)
	for i, kk := range m.keys {
		if kk == k {
			m.keys = append(m.keys[:i], m.keys[i+1:]...)
			break
		}
	}
}

func (m *OrderedMap) Keys() []string { return m.keys }
func (m *OrderedMap) Len() int       { return len(m.keys) }

// UnmarshalJSON decodes preserving key order via a streaming token reader.
func (m *OrderedMap) UnmarshalJSON(data []byte) error {
	m.values = map[string]any{}
	m.keys = nil
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		if err := json.Unmarshal(data, &m.values); err != nil {
			return err
		}
		if m.values == nil { // top-level null: an empty object, so Set does not panic
			m.values = map[string]any{}
		}
		return nil
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key := keyTok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		val, err := decodeOrdered(raw)
		if err != nil {
			return err
		}
		m.Set(key, val)
	}
	_, err = dec.Token() // closing }
	return err
}

func decodeOrdered(raw json.RawMessage) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		om := NewOrderedMap()
		if err := om.UnmarshalJSON(raw); err != nil {
			return nil, err
		}
		return om, nil
	}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, err
		}
		out := make([]any, len(arr))
		for i, el := range arr {
			v, err := decodeOrdered(el)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// marshalNoEscape is json.Marshal without HTML escaping, so hook commands
// containing && or < > survive byte-stable instead of churning to \u0026.
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// MarshalJSON writes object keys in preserved order.
func (m *OrderedMap) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range m.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := marshalNoEscape(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := marshalNoEscape(m.values[k])
		if err != nil {
			return nil, err
		}
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// maskJSONC blanks // and /* */ comments with spaces, so every byte offset still matches the raw text.
// blankTrailing also blanks trailing commas before } or ].
// ok=false on a comma with no preceding value (leading or doubled comma):
// blanking a trailing comma must not turn "[,]" or "[1,,]" into valid JSON.
func maskJSONC(s string, blankTrailing bool) (string, bool) {
	out := []byte(s)
	i, n := 0, len(s)
	inStr, esc := false, false
	var strCh byte
	prev, sig := byte(0), -1 // last significant byte outside strings/comments, and its offset
	for i < n {
		ch := s[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == strCh {
				inStr = false
				prev, sig = '"', i
			}
			i++
			continue
		}
		if ch == '"' || ch == '\'' {
			inStr, strCh = true, ch
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '/' {
			for i < n && s[i] != '\n' {
				out[i] = ' '
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			end := i + 2
			for end+1 < n && !(s[end] == '*' && s[end+1] == '/') {
				end++
			}
			end = min(end+2, n)
			for ; i < end; i++ {
				out[i] = ' '
			}
			continue
		}
		if ch == ',' && (prev == 0 || prev == ',' || prev == '{' || prev == '[' || prev == ':') {
			return "", false
		}
		if blankTrailing && (ch == '}' || ch == ']') && prev == ',' {
			out[sig] = ' '
		}
		if ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' {
			prev, sig = ch, i
		}
		i++
	}
	return string(out), true
}

// NormalizeJSONText strips a UTF-8 BOM and decodes UTF-16 text from Windows editors.
func NormalizeJSONText(s string) string {
	raw := []byte(s)
	switch {
	case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
		return s[3:]
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}):
		return decodeUTF16(raw[2:], binary.LittleEndian)
	case bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		return decodeUTF16(raw[2:], binary.BigEndian)
	case len(raw) >= 4 && raw[1] == 0 && raw[3] == 0:
		return decodeUTF16(raw, binary.LittleEndian)
	case len(raw) >= 4 && raw[0] == 0 && raw[2] == 0:
		return decodeUTF16(raw, binary.BigEndian)
	}
	return s
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, order.Uint16(b[i:]))
	}
	return string(utf16.Decode(u))
}

// ParseJsonc parses JSON-with-comments into an ordered map.
func ParseJsonc(text string) (*OrderedMap, error) {
	stripped, ok := maskJSONC(NormalizeJSONText(text), true)
	if !ok {
		return nil, errors.New("invalid comma in JSONC")
	}
	m := NewOrderedMap()
	if strings.TrimSpace(stripped) == "" {
		return m, nil
	}
	if err := json.Unmarshal([]byte(stripped), m); err != nil {
		return nil, err
	}
	return m, nil
}

// TryParseJsonc returns nil on any parse error.
func TryParseJsonc(text string) *OrderedMap {
	m, err := ParseJsonc(text)
	if err != nil {
		return nil
	}
	return m
}

// HasJSONCComments reports comment markers outside JSON strings.
func HasJSONCComments(raw string) bool {
	raw = NormalizeJSONText(raw)
	inString, escaped := false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '/' && i+1 < len(raw) && (raw[i+1] == '/' || raw[i+1] == '*') {
			return true
		}
	}
	return false
}

// StringifyJSON matches JSON.stringify(obj, null, 2) + "\n".
func StringifyJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return buf.String()
}

type jsoncTopProp struct {
	key      string
	keyStart int
	valStart int
	valEnd   int
	commaIdx int
}

func isJSONCWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func skipJSONCTrivia(s string, i int) (int, error) {
	n := len(s)
	for i < n {
		c := s[i]
		if isJSONCWhitespace(c) {
			i++
			continue
		}
		if c == '/' && i+1 < n {
			if s[i+1] == '/' {
				i += 2
				for i < n && s[i] != '\n' {
					i++
				}
				continue
			}
			if s[i+1] == '*' {
				end := strings.Index(s[i+2:], "*/")
				if end < 0 {
					return 0, fmt.Errorf("unterminated block comment")
				}
				i = i + 2 + end + 2
				continue
			}
		}
		break
	}
	return i, nil
}

func scanJSONCString(s string, start int) (string, int, error) {
	n := len(s)
	if start >= n || s[start] != '"' {
		return "", 0, fmt.Errorf("expected string at offset %d", start)
	}
	esc := false
	for i := start + 1; i < n; i++ {
		ch := s[i]
		if esc {
			esc = false
			continue
		}
		if ch == '\\' {
			esc = true
			continue
		}
		if ch == '"' {
			end := i + 1
			var decoded string
			if err := json.Unmarshal([]byte(s[start:end]), &decoded); err != nil {
				return "", 0, err
			}
			return decoded, end, nil
		}
	}
	return "", 0, fmt.Errorf("unterminated string literal")
}

func scanJSONCValueEnd(s string, start int) (int, error) {
	n := len(s)
	if start >= n {
		return 0, fmt.Errorf("unexpected EOF while scanning JSON value")
	}
	switch s[start] {
	case '"':
		_, end, err := scanJSONCString(s, start)
		return end, err
	case '{', '[':
		depth := 0
		for i := start; i < n; {
			switch c := s[i]; c {
			case '"':
				_, next, err := scanJSONCString(s, i)
				if err != nil {
					return 0, err
				}
				i = next
			case '/', ' ', '\t', '\r', '\n':
				if c == '/' && i+1 < n && (s[i+1] == '/' || s[i+1] == '*') {
					next, err := skipJSONCTrivia(s, i)
					if err != nil {
						return 0, err
					}
					i = next
				} else {
					i++
				}
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
				if depth == 0 {
					return i, nil
				}
			default:
				i++
			}
		}
		return 0, fmt.Errorf("unterminated composite JSON value")
	default:
		i := start
		for i < n {
			c := s[i]
			if isJSONCWhitespace(c) || c == ',' || c == '}' || c == ']' {
				break
			}
			if c == '/' && i+1 < n && (s[i+1] == '/' || s[i+1] == '*') {
				break
			}
			i++
		}
		if i == start {
			return 0, fmt.Errorf("invalid JSON value at offset %d", start)
		}
		return i, nil
	}
}

func scanTopLevelJSONCProps(s string) (openBrace, closeBrace int, props []jsoncTopProp, err error) {
	i, err := skipJSONCTrivia(s, 0)
	if err != nil {
		return 0, 0, nil, err
	}
	if i >= len(s) || s[i] != '{' {
		return 0, 0, nil, fmt.Errorf("expected top-level JSON object")
	}
	openBrace = i
	i++

	for {
		i, err = skipJSONCTrivia(s, i)
		if err != nil {
			return 0, 0, nil, err
		}
		if i >= len(s) {
			return 0, 0, nil, fmt.Errorf("unterminated top-level JSON object")
		}
		if s[i] == '}' {
			closeBrace = i
			break
		}
		keyStart := i
		key, keyEnd, err := scanJSONCString(s, keyStart)
		if err != nil {
			return 0, 0, nil, err
		}
		colonIdx, err := skipJSONCTrivia(s, keyEnd)
		if err != nil {
			return 0, 0, nil, err
		}
		if colonIdx >= len(s) || s[colonIdx] != ':' {
			return 0, 0, nil, fmt.Errorf("expected ':' after key %q", key)
		}
		valStart, err := skipJSONCTrivia(s, colonIdx+1)
		if err != nil {
			return 0, 0, nil, err
		}
		valEnd, err := scanJSONCValueEnd(s, valStart)
		if err != nil {
			return 0, 0, nil, err
		}
		afterVal, err := skipJSONCTrivia(s, valEnd)
		if err != nil {
			return 0, 0, nil, err
		}
		if afterVal >= len(s) {
			return 0, 0, nil, fmt.Errorf("unexpected EOF after value for key %q", key)
		}
		commaIdx := -1
		switch s[afterVal] {
		case ',':
			commaIdx = afterVal
			i = afterVal + 1
		case '}':
			i = afterVal
		default:
			return 0, 0, nil, fmt.Errorf("expected ',' or '}' after key %q", key)
		}
		props = append(props, jsoncTopProp{
			key:      key,
			keyStart: keyStart,
			valStart: valStart,
			valEnd:   valEnd,
			commaIdx: commaIdx,
		})
	}

	tail, err := skipJSONCTrivia(s, closeBrace+1)
	if err != nil {
		return 0, 0, nil, err
	}
	if tail != len(s) {
		return 0, 0, nil, fmt.Errorf("unexpected trailing content at offset %d", tail)
	}
	return openBrace, closeBrace, props, nil
}

func marshalJSONInline(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func lineIndentAt(s string, pos int) (indent string, lineStart int, onlySpaceBefore bool) {
	idx := strings.LastIndexByte(s[:pos], '\n')
	lineStart = 0
	if idx >= 0 {
		lineStart = idx + 1
	}
	prefix := s[lineStart:pos]
	for i := 0; i < len(prefix); i++ {
		if prefix[i] != ' ' && prefix[i] != '\t' {
			return "", lineStart, false
		}
	}
	return prefix, lineStart, true
}

func detectJSONCStyle(s string, props []jsoncTopProp) (indent, eol string) {
	eol = "\n"
	if strings.Contains(s, "\r\n") {
		eol = "\r\n"
	}
	indent = "  "
	for _, p := range props {
		if ind, _, ok := lineIndentAt(s, p.keyStart); ok && ind != "" {
			return ind, eol
		}
	}
	return indent, eol
}

// SetJSONCTopLevelValue updates or inserts a top-level key in JSON/JSONC text while
// preserving comments, key order, and formatting.
func SetJSONCTopLevelValue(raw, key string, value any) (string, error) {
	s := NormalizeJSONText(raw)
	valJSON, err := marshalJSONInline(value)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(s) == "" {
		keyJSON, err := marshalJSONInline(key)
		if err != nil {
			return "", err
		}
		out := "{\n  " + keyJSON + ": " + valJSON + "\n}\n"
		if _, perr := ParseJsonc(out); perr != nil {
			return "", perr
		}
		return out, nil
	}

	openBrace, closeBrace, props, err := scanTopLevelJSONCProps(s)
	if err != nil {
		return "", err
	}
	for _, p := range props {
		if p.key == key {
			out := s[:p.valStart] + valJSON + s[p.valEnd:]
			if _, perr := ParseJsonc(out); perr != nil {
				return "", perr
			}
			return out, nil
		}
	}

	keyJSON, err := marshalJSONInline(key)
	if err != nil {
		return "", err
	}
	indent, eol := detectJSONCStyle(s, props)

	var out string
	if len(props) == 0 {
		if !strings.Contains(s[openBrace:closeBrace], "\n") {
			out = s[:openBrace+1] + eol + indent + keyJSON + ": " + valJSON + eol + s[closeBrace:]
		} else {
			_, closeLineStart, _ := lineIndentAt(s, closeBrace)
			if closeLineStart <= openBrace {
				closeLineStart = closeBrace
			}
			out = s[:closeLineStart] + indent + keyJSON + ": " + valJSON + eol + s[closeLineStart:]
		}
	} else {
		last := props[len(props)-1]
		if !strings.Contains(s[openBrace:closeBrace], "\n") {
			prefix := s[:last.valEnd]
			suffix := s[last.valEnd:]
			if last.commaIdx >= 0 {
				prefix = s[:last.commaIdx+1]
				suffix = s[last.commaIdx+1:]
			} else {
				prefix += ","
			}
			out = prefix + " " + keyJSON + ": " + valJSON + suffix
		} else {
			work := s
			if last.commaIdx < 0 {
				work = work[:last.valEnd] + "," + work[last.valEnd:]
				closeBrace++
			}
			_, closeLineStart, _ := lineIndentAt(work, closeBrace)
			if closeLineStart <= openBrace {
				closeLineStart = closeBrace
			}
			out = work[:closeLineStart] + indent + keyJSON + ": " + valJSON + eol + work[closeLineStart:]
		}
	}

	if _, perr := ParseJsonc(out); perr != nil {
		return "", perr
	}
	return out, nil
}

// lineTailIfOwnProperty returns the byte offset immediately after the EOL following endPos
// if only horizontal whitespace or a // comment remains before EOL.
func lineTailIfOwnProperty(s string, endPos int) (int, bool) {
	i := endPos
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < len(s)-1 && s[i] == '/' && s[i+1] == '/' {
		for i < len(s) && s[i] != '\n' {
			i++
		}
	}
	if i < len(s) && s[i] == '\r' {
		i++
	}
	if i < len(s) && s[i] == '\n' {
		return i + 1, true
	}
	return endPos, false
}

// DeleteJSONCTopLevelKey removes a top-level key from JSON/JSONC text while preserving
// unrelated comments and formatting.
func DeleteJSONCTopLevelKey(raw, key string) (string, bool, error) {
	s := NormalizeJSONText(raw)
	if strings.TrimSpace(s) == "" {
		return raw, false, nil
	}
	_, _, props, err := scanTopLevelJSONCProps(s)
	if err != nil {
		return "", false, err
	}
	targetIdx := -1
	for i, p := range props {
		if p.key == key {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return raw, false, nil
	}

	p := props[targetIdx]
	endPos := p.valEnd
	if p.commaIdx >= 0 {
		endPos = p.commaIdx + 1
	}

	_, lineStart, soleOnLeft := lineIndentAt(s, p.keyStart)
	tailPos, soleOnRight := lineTailIfOwnProperty(s, endPos)

	delStart, delEnd := p.keyStart, endPos
	if soleOnLeft && soleOnRight {
		delStart = lineStart
		delEnd = tailPos
	} else if !soleOnLeft && delStart > 0 && s[delStart-1] == ' ' {
		for delStart > 0 && s[delStart-1] == ' ' {
			delStart--
		}
	}

	out := s[:delStart] + s[delEnd:]
	if p.commaIdx < 0 && targetIdx > 0 {
		prevComma := props[targetIdx-1].commaIdx
		if prevComma >= 0 && prevComma < delStart {
			out = out[:prevComma] + out[prevComma+1:]
		}
	}

	if _, perr := ParseJsonc(out); perr != nil {
		return "", false, perr
	}
	return out, true, nil
}

func locateJSONCPath(s string, path []string) (start, end int, found bool, err error) {
	curStart, curEnd := 0, len(s)
	for _, seg := range path {
		sub := s[curStart:curEnd]
		i, err := skipJSONCTrivia(sub, 0)
		if err != nil || i >= len(sub) || sub[i] != '{' {
			return 0, 0, false, nil
		}
		_, _, props, err := scanTopLevelJSONCProps(sub)
		if err != nil {
			return 0, 0, false, err
		}
		matched := false
		for _, p := range props {
			if p.key == seg {
				curStart, curEnd = curStart+p.valStart, curStart+p.valEnd
				matched = true
				break
			}
		}
		if !matched {
			return 0, 0, false, nil
		}
	}
	return curStart, curEnd, true, nil
}

// JSONCObjectHasComments reports whether the JSONC value at path exists and contains comments.
func JSONCObjectHasComments(raw string, path []string) bool {
	s := NormalizeJSONText(raw)
	if strings.TrimSpace(s) == "" {
		return false
	}
	start, end, found, err := locateJSONCPath(s, path)
	if err != nil || !found {
		return false
	}
	return HasJSONCComments(s[start:end])
}

// DeleteJSONCNestedKey removes a key at path (e.g. ["mcp", "servers", "codegraph"]) from
// JSON/JSONC text while preserving unrelated comments and formatting.
func DeleteJSONCNestedKey(raw string, path []string) (string, bool, error) {
	if len(path) == 0 {
		return raw, false, nil
	}
	if len(path) == 1 {
		return DeleteJSONCTopLevelKey(raw, path[0])
	}
	s := NormalizeJSONText(raw)
	if strings.TrimSpace(s) == "" {
		return raw, false, nil
	}

	curStart, curEnd, found, err := locateJSONCPath(s, path[:len(path)-1])
	if err != nil || !found {
		return raw, false, err
	}

	edited, deleted, err := DeleteJSONCTopLevelKey(s[curStart:curEnd], path[len(path)-1])
	if err != nil {
		return "", false, err
	}
	if !deleted {
		return raw, false, nil
	}

	out := s[:curStart] + edited + s[curEnd:]
	if _, perr := ParseJsonc(out); perr != nil {
		return "", false, perr
	}
	return out, true, nil
}

type jsoncArrElem struct {
	valStart int
	valEnd   int
	commaIdx int
}

func scanJSONCArrayElems(s string) ([]jsoncArrElem, error) {
	i, err := skipJSONCTrivia(s, 0)
	if err != nil {
		return nil, err
	}
	if i >= len(s) || s[i] != '[' {
		return nil, fmt.Errorf("expected JSON array")
	}
	i++

	var elems []jsoncArrElem
	closeBracket := -1
	for {
		i, err = skipJSONCTrivia(s, i)
		if err != nil {
			return nil, err
		}
		if i >= len(s) {
			return nil, fmt.Errorf("unterminated JSON array")
		}
		if s[i] == ']' {
			closeBracket = i
			break
		}
		valStart := i
		valEnd, err := scanJSONCValueEnd(s, valStart)
		if err != nil {
			return nil, err
		}
		afterVal, err := skipJSONCTrivia(s, valEnd)
		if err != nil {
			return nil, err
		}
		if afterVal >= len(s) {
			return nil, fmt.Errorf("unexpected EOF in JSON array")
		}
		commaIdx := -1
		switch s[afterVal] {
		case ',':
			commaIdx = afterVal
			i = afterVal + 1
		case ']':
			i = afterVal
		default:
			return nil, fmt.Errorf("expected ',' or ']' in JSON array")
		}
		elems = append(elems, jsoncArrElem{
			valStart: valStart,
			valEnd:   valEnd,
			commaIdx: commaIdx,
		})
	}
	tail, err := skipJSONCTrivia(s, closeBracket+1)
	if err != nil {
		return nil, err
	}
	if tail != len(s) {
		return nil, fmt.Errorf("unexpected trailing content after JSON array")
	}
	return elems, nil
}

func deleteJSONCArrayIndicesInSlice(arrSlice string, removeIdx map[int]bool) (string, bool, error) {
	elems, err := scanJSONCArrayElems(arrSlice)
	if err != nil {
		return "", false, err
	}
	lastKept := -1
	for i := len(elems) - 1; i >= 0; i-- {
		if !removeIdx[i] {
			lastKept = i
			break
		}
	}
	out := arrSlice
	deleted := false
	for i := len(elems) - 1; i >= 0; i-- {
		if !removeIdx[i] {
			if deleted && i == lastKept && elems[i].commaIdx >= 0 && elems[len(elems)-1].commaIdx < 0 {
				out = out[:elems[i].commaIdx] + out[elems[i].commaIdx+1:]
			}
			continue
		}
		deleted = true
		el := elems[i]
		endPos := el.valEnd
		if el.commaIdx >= 0 {
			endPos = el.commaIdx + 1
		}
		_, lineStart, soleOnLeft := lineIndentAt(out, el.valStart)
		tailPos, soleOnRight := lineTailIfOwnProperty(out, endPos)

		delStart, delEnd := el.valStart, endPos
		if soleOnLeft && soleOnRight {
			delStart = lineStart
			delEnd = tailPos
		} else if !soleOnLeft {
			for delStart > 0 && out[delStart-1] == ' ' {
				delStart--
			}
		}
		out = out[:delStart] + out[delEnd:]
	}
	return out, deleted, nil
}

// DeleteJSONCArrayIndices deletes elements at removeIdx from the JSON array at path while
// preserving surrounding comments and formatting.
func DeleteJSONCArrayIndices(raw string, path []string, removeIdx map[int]bool) (string, bool, error) {
	if len(removeIdx) == 0 {
		return raw, false, nil
	}
	s := NormalizeJSONText(raw)
	if strings.TrimSpace(s) == "" {
		return raw, false, nil
	}
	start, end, found, err := locateJSONCPath(s, path)
	if err != nil || !found {
		return raw, false, err
	}
	i, err := skipJSONCTrivia(s[start:end], 0)
	if err != nil || start+i >= end || s[start+i] != '[' {
		return raw, false, nil
	}

	edited, deleted, err := deleteJSONCArrayIndicesInSlice(s[start:end], removeIdx)
	if err != nil || !deleted {
		return raw, false, err
	}
	out := s[:start] + edited + s[end:]
	if _, perr := ParseJsonc(out); perr != nil {
		return "", false, perr
	}
	return out, true, nil
}

// DeleteJSONCSubArrayIndices deletes elements at removeIdx from subKey inside element elemIdx
// of the JSON array at arrPath while preserving surrounding comments and formatting.
func DeleteJSONCSubArrayIndices(raw string, arrPath []string, elemIdx int, subKey string, removeIdx map[int]bool) (string, bool, error) {
	if len(removeIdx) == 0 || elemIdx < 0 {
		return raw, false, nil
	}
	s := NormalizeJSONText(raw)
	if strings.TrimSpace(s) == "" {
		return raw, false, nil
	}
	arrStart, arrEnd, found, err := locateJSONCPath(s, arrPath)
	if err != nil || !found {
		return raw, false, err
	}
	arrSlice := s[arrStart:arrEnd]
	i, err := skipJSONCTrivia(arrSlice, 0)
	if err != nil || i >= len(arrSlice) || arrSlice[i] != '[' {
		return raw, false, nil
	}
	elems, err := scanJSONCArrayElems(arrSlice)
	if err != nil {
		return "", false, err
	}
	if elemIdx >= len(elems) {
		return raw, false, nil
	}

	elStart := arrStart + elems[elemIdx].valStart
	elEnd := arrStart + elems[elemIdx].valEnd
	edited, deleted, err := DeleteJSONCArrayIndices(s[elStart:elEnd], []string{subKey}, removeIdx)
	if err != nil || !deleted {
		return raw, false, err
	}
	out := s[:elStart] + edited + s[elEnd:]
	if _, perr := ParseJsonc(out); perr != nil {
		return "", false, perr
	}
	return out, true, nil
}

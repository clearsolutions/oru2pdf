package main

import (
	"bytes"
	"errors"
	"strings"
)

// Segment is one HL7 segment split on the field separator '|'.
// fields[0] holds the segment name.
type Segment struct {
	Name   string
	fields []string
}

// Message is a parsed HL7 v2 ER7 message.
type Message struct {
	Segments []*Segment
}

// Parse splits an ER7 message into segments and fields. It accepts \r (HL7),
// \n and \r\n as segment separators so messages copied from text files work too.
func Parse(raw []byte) (*Message, error) {
	raw = bytes.TrimRight(raw, "\r\n\x00 ")
	raw = bytes.TrimLeft(raw, "\r\n\x00 \x0b")
	if !bytes.HasPrefix(raw, []byte("MSH|")) {
		return nil, errors.New("message does not start with MSH|")
	}
	norm := strings.NewReplacer("\r\n", "\r", "\n", "\r").Replace(string(raw))
	m := &Message{}
	for _, line := range strings.Split(norm, "\r") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "|")
		m.Segments = append(m.Segments, &Segment{Name: f[0], fields: f})
	}
	return m, nil
}

// Segment returns the first segment with the given name, or nil.
func (m *Message) Segment(name string) *Segment {
	for _, s := range m.Segments {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// All returns every segment with the given name in message order.
func (m *Message) All(name string) []*Segment {
	var out []*Segment
	for _, s := range m.Segments {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

// Field returns HL7 field n (1-based). For MSH, field 1 is the separator
// itself and field 2 the encoding characters, matching HL7 numbering.
func (s *Segment) Field(n int) string {
	if s == nil || n < 1 {
		return ""
	}
	if s.Name == "MSH" {
		if n == 1 {
			return "|"
		}
		n--
	}
	if n >= len(s.fields) {
		return ""
	}
	return s.fields[n]
}

// Comp returns component n (1-based) of a field. Only the first repetition
// (before '~') is considered.
func Comp(field string, n int) string {
	if i := strings.IndexByte(field, '~'); i >= 0 {
		field = field[:i]
	}
	parts := strings.Split(field, "^")
	if n < 1 || n > len(parts) {
		return ""
	}
	return parts[n-1]
}

// Sub returns sub-component n (1-based) of a component.
func Sub(comp string, n int) string {
	parts := strings.Split(comp, "&")
	if n < 1 || n > len(parts) {
		return ""
	}
	return parts[n-1]
}

package main

import (
	"fmt"
	"strings"
	"time"
)

// BuildACK returns an HL7 ACK for the given message (manual §6.8 / §5.5.16).
// code is AA, AE or AR. m may be nil when the inbound message was unparsable.
func BuildACK(m *Message, code, text string) []byte {
	var app, fac, trigger, ctrl, version string
	if m != nil {
		if msh := m.Segment("MSH"); msh != nil {
			app = msh.Field(3)
			fac = msh.Field(4)
			trigger = Comp(msh.Field(9), 2)
			ctrl = msh.Field(10)
			version = msh.Field(12)
		}
	}
	if version == "" {
		version = "2.5"
	}
	now := time.Now().Format("20060102150405")
	msh := strings.Join([]string{
		"MSH", "^~\\&", "ORU2PDF", "ORU2PDF", app, fac, now, "",
		"ACK^" + trigger + "^ACK", "ORU2PDF-" + now, "P", version,
	}, "|")
	msa := fmt.Sprintf("MSA|%s|%s", code, ctrl)
	if text != "" {
		msa += "|" + sanitizeHL7(text)
	}
	return []byte(msh + "\r" + msa + "\r")
}

func sanitizeHL7(s string) string {
	return strings.NewReplacer("|", " ", "^", " ", "~", " ", "\\", " ", "&", " ", "\r", " ", "\n", " ").Replace(s)
}

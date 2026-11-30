package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

const (
	mllpStart = 0x0B
	mllpEnd1  = 0x1C
	mllpEnd2  = 0x0D
	// maxMessage guards against a stream that never sends the end block.
	// GW1 default is 15,360 bytes; waveform messages are larger (manual §4.7).
	maxMessage = 16 << 20
)

// ReadMLLP reads one MLLP-framed message (0x0B ... 0x1C 0x0D) and returns
// the payload without the frame bytes.
func ReadMLLP(r *bufio.Reader) ([]byte, error) {
	// Skip anything before the start block.
	for {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == mllpStart {
			break
		}
	}
	var buf []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errors.New("connection closed inside MLLP frame")
			}
			return nil, err
		}
		if b == mllpEnd1 {
			next, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			if next != mllpEnd2 {
				return nil, fmt.Errorf("bad MLLP trailer: 0x1C followed by 0x%02X", next)
			}
			return buf, nil
		}
		buf = append(buf, b)
		if len(buf) > maxMessage {
			return nil, errors.New("MLLP frame exceeds maximum size")
		}
	}
}

// WriteMLLP writes payload wrapped in an MLLP frame.
func WriteMLLP(w io.Writer, payload []byte) error {
	frame := make([]byte, 0, len(payload)+3)
	frame = append(frame, mllpStart)
	frame = append(frame, payload...)
	frame = append(frame, mllpEnd1, mllpEnd2)
	_, err := w.Write(frame)
	return err
}

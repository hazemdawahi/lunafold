// Package rpc is the JSON-RPC 2.0 that the adapters' proxies read from the runner and from their agent, and pass on: one
// message a line, of any length (agents.md §2.4).
package rpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Message is one message in either direction.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`

	// Line is the message as it came. Who changes the message leaves it out.
	Line []byte `json:"-"`
}

// Error is the error of an answer.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Read calls take with each line of r, which has no limit: a picture makes one of many megabytes. One that is no message has
// only its Line.
func Read(r io.Reader, take func(Message)) { _ = ReadUpTo(r, math.MaxInt, take) }

// ErrTooLong ends ReadUpTo.
var ErrTooLong = errors.New("a line is too long")

// ReadUpTo is Read for lines of at most so many bytes. A longer one is ErrTooLong, and nothing is read after it.
func ReadUpTo(r io.Reader, most int, take func(Message)) error {
	for br := bufio.NewReaderSize(r, 64<<10); ; {
		var line []byte
		err := bufio.ErrBufferFull
		for err == bufio.ErrBufferFull {
			var part []byte
			part, err = br.ReadSlice('\n')
			if line = append(line, part...); len(line) > most {
				return ErrTooLong
			}
		}
		if len(bytes.TrimSpace(line)) > 0 {
			take(parse(line))
		}
		if err != nil {
			return nil
		}
	}
}

// parse is the message of a line. The end of a banner or a colour code can stand before it, and a line of a log can be JSON too.
func parse(line []byte) Message {
	from := line[max(0, bytes.IndexByte(line, '{')):]
	var m Message
	if json.Unmarshal(from, &m) != nil || m.JSONRPC != "2.0" {
		return Message{Line: line}
	}
	m.Line = from
	return m
}

// Bytes is the message as a line.
func (m Message) Bytes() []byte {
	if m.Line != nil {
		return m.Line
	}
	m.JSONRPC = "2.0"
	line, _ := contract.Marshal(m) // of parts that were JSON when they came
	return append(line, '\n')
}

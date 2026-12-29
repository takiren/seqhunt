package mysql

import (
	"encoding/binary"
	"errors"
	"net"
)

// recorder keeps what the server sends. MySQL works out the type of every
// parameter when it prepares a statement, but the driver throws that away.
type recorder struct {
	net.Conn
	recording bool
	data      []byte
}

func (r *recorder) Read(b []byte) (int, error) {
	n, err := r.Conn.Read(b)
	if r.recording {
		r.data = append(r.data, b[:n]...)
	}
	return n, err
}

func (r *recorder) start() { r.recording, r.data = true, nil }

func (r *recorder) stop() []byte {
	r.recording = false
	return r.data
}

// fieldType is a column type of the MySQL protocol.
type fieldType byte

const (
	typeDecimal    fieldType = 0
	typeTiny       fieldType = 1
	typeShort      fieldType = 2
	typeLong       fieldType = 3
	typeFloat      fieldType = 4
	typeDouble     fieldType = 5
	typeTimestamp  fieldType = 7
	typeLongLong   fieldType = 8
	typeInt24      fieldType = 9
	typeDate       fieldType = 10
	typeTime       fieldType = 11
	typeDateTime   fieldType = 12
	typeYear       fieldType = 13
	typeBit        fieldType = 16
	typeJSON       fieldType = 245
	typeNewDecimal fieldType = 246
	typeGeometry   fieldType = 255
)

var errProtocol = errors.New("unexpected answer to a prepared statement")

// parameterTypes reads the types from the answer to COM_STMT_PREPARE: a header
// packet, and then a packet for each parameter.
func parameterTypes(data []byte) ([]fieldType, error) {
	// Every packet starts with its length in 3 bytes and a sequence number.
	next := func() ([]byte, bool) {
		if len(data) < 4 {
			return nil, false
		}
		end := 4 + int(data[0]) + int(data[1])<<8 + int(data[2])<<16
		if len(data) < end {
			return nil, false
		}
		packet := data[4:end]
		data = data[end:]
		return packet, true
	}

	header, ok := next()
	if !ok || len(header) < 9 || header[0] != 0 {
		return nil, errProtocol
	}
	types := make([]fieldType, binary.LittleEndian.Uint16(header[7:]))
	for i := range types {
		packet, ok := next()
		if !ok {
			return nil, errProtocol
		}
		// Skip six strings, such as the name, and then the length of the rest,
		// the character set (2 bytes) and the column length (4 bytes).
		pos := 0
		for range 6 {
			if pos >= len(packet) || packet[pos] > 250 {
				return nil, errProtocol
			}
			pos += 1 + int(packet[pos])
		}
		pos += 1 + 2 + 4
		if pos >= len(packet) {
			return nil, errProtocol
		}
		types[i] = fieldType(packet[pos])
	}
	return types, nil
}

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	pduAssociateRQ = 0x01
	pduAssociateAC = 0x02
	pduAssociateRJ = 0x03
	pduPData       = 0x04
	pduReleaseRQ   = 0x05
	pduReleaseRP   = 0x06
	pduAbort       = 0x07
)

// maxPDUBody is a sanity bound for a single PDU. Peers announce their own
// maximum, but misbehaving ones exceed it, so we are lenient up to this bound.
const maxPDUBody = 64 << 20

const defaultFragmentSize = 16384

var errTruncated = errors.New("truncated PDU")

type pdu struct {
	typ  byte
	body []byte
}

func readPDU(r io.Reader) (pdu, error) {
	var header [6]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return pdu{}, err
	}
	n := binary.BigEndian.Uint32(header[2:])
	if n > maxPDUBody {
		return pdu{}, fmt.Errorf("PDU of %d bytes exceeds limit", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return pdu{}, err
	}
	return pdu{typ: header[0], body: body}, nil
}

func encodePDU(typ byte, body []byte) []byte {
	buf := make([]byte, 6+len(body))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[2:], uint32(len(body)))
	copy(buf[6:], body)
	return buf
}

func writePDU(w io.Writer, typ byte, body []byte) error {
	_, err := w.Write(encodePDU(typ, body))
	return err
}

type pdv struct {
	pcid    byte
	command bool
	last    bool
	data    []byte
}

func parsePDVs(body []byte) ([]pdv, error) {
	var out []pdv
	for len(body) > 0 {
		if len(body) < 4 {
			return nil, errTruncated
		}
		n := int(binary.BigEndian.Uint32(body[:4]))
		if n < 2 || len(body) < 4+n {
			return nil, errTruncated
		}
		item := body[4 : 4+n]
		out = append(out, pdv{
			pcid:    item[0],
			command: item[1]&0x01 != 0,
			last:    item[1]&0x02 != 0,
			data:    item[2:],
		})
		body = body[4+n:]
	}
	return out, nil
}

func encodePDV(pcid byte, command, last bool, data []byte) []byte {
	buf := make([]byte, 6+len(data))
	binary.BigEndian.PutUint32(buf, uint32(2+len(data)))
	buf[4] = pcid
	var header byte
	if command {
		header |= 0x01
	}
	if last {
		header |= 0x02
	}
	buf[5] = header
	copy(buf[6:], data)
	return buf
}

// fragmentPDVs splits a message into P-DATA-TF bodies that respect the peer's
// maximum PDU length (0 means unlimited and falls back to a safe default).
func fragmentPDVs(pcid byte, command bool, data []byte, maxPDU uint32) [][]byte {
	size := int(maxPDU) - 6
	if maxPDU == 0 || size < 1 {
		size = defaultFragmentSize - 6
	}
	if len(data) == 0 {
		return [][]byte{encodePDV(pcid, command, true, nil)}
	}
	var bodies [][]byte
	for offset := 0; offset < len(data); offset += size {
		end := offset + size
		if end > len(data) {
			end = len(data)
		}
		bodies = append(bodies, encodePDV(pcid, command, end == len(data), data[offset:end]))
	}
	return bodies
}

package main

import (
	"encoding/binary"
	"errors"
	"sort"
)

const (
	tagGroupLength        = 0x00000000
	tagAffectedSOPClass   = 0x00000002
	tagCommandField       = 0x00000100
	tagMessageID          = 0x00000110
	tagMessageIDResponded = 0x00000120
	tagDataSetType        = 0x00000800
	tagStatus             = 0x00000900
	tagAffectedSOPInst    = 0x00001000

	cmdCStoreRQ  = 0x0001
	cmdCStoreRSP = 0x8001
	cmdCEchoRQ   = 0x0030
	cmdCEchoRSP  = 0x8030

	dataSetNone = 0x0101

	statusSuccess          = 0x0000
	statusOutOfResources   = 0xA700
	statusCannotUnderstand = 0xC000
)

type commandSet map[uint32][]byte

// parseCommand decodes a command set (always implicit VR little endian).
func parseCommand(b []byte) (commandSet, error) {
	cmd := commandSet{}
	for len(b) > 0 {
		if len(b) < 8 {
			return nil, errors.New("truncated command element")
		}
		tag := uint32(binary.LittleEndian.Uint16(b[0:2]))<<16 | uint32(binary.LittleEndian.Uint16(b[2:4]))
		n := int(binary.LittleEndian.Uint32(b[4:8]))
		if n < 0 || len(b) < 8+n {
			return nil, errors.New("truncated command value")
		}
		cmd[tag] = b[8 : 8+n]
		b = b[8+n:]
	}
	return cmd, nil
}

func (c commandSet) uint16(tag uint32) (uint16, bool) {
	v, ok := c[tag]
	if !ok || len(v) < 2 {
		return 0, false
	}
	return binary.LittleEndian.Uint16(v), true
}

func (c commandSet) uid(tag uint32) string {
	return trimUID(c[tag])
}

type cmdElement struct {
	tag   uint32
	value []byte
}

func u16le(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

func uiValue(uid string) []byte {
	b := []byte(uid)
	if len(b)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

func encodeCommand(elements []cmdElement) []byte {
	sort.Slice(elements, func(i, j int) bool { return elements[i].tag < elements[j].tag })
	var body []byte
	for _, e := range elements {
		header := make([]byte, 8)
		binary.LittleEndian.PutUint16(header[0:2], uint16(e.tag>>16))
		binary.LittleEndian.PutUint16(header[2:4], uint16(e.tag))
		binary.LittleEndian.PutUint32(header[4:8], uint32(len(e.value)))
		body = append(body, header...)
		body = append(body, e.value...)
	}
	group := make([]byte, 12)
	binary.LittleEndian.PutUint16(group[0:2], 0)
	binary.LittleEndian.PutUint16(group[2:4], 0)
	binary.LittleEndian.PutUint32(group[4:8], 4)
	binary.LittleEndian.PutUint32(group[8:12], uint32(len(body)))
	return append(group, body...)
}

func storeResponse(sopClass, sopInstance string, messageID uint16, status uint16) []byte {
	return encodeCommand([]cmdElement{
		{tagAffectedSOPClass, uiValue(sopClass)},
		{tagCommandField, u16le(cmdCStoreRSP)},
		{tagMessageIDResponded, u16le(messageID)},
		{tagDataSetType, u16le(dataSetNone)},
		{tagStatus, u16le(status)},
		{tagAffectedSOPInst, uiValue(sopInstance)},
	})
}

func echoResponse(messageID uint16, status uint16) []byte {
	return encodeCommand([]cmdElement{
		{tagAffectedSOPClass, uiValue(uidVerification)},
		{tagCommandField, u16le(cmdCEchoRSP)},
		{tagMessageIDResponded, u16le(messageID)},
		{tagDataSetType, u16le(dataSetNone)},
		{tagStatus, u16le(status)},
	})
}

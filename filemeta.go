package main

import "encoding/binary"

func metaElement(element uint16, vr string, value []byte) []byte {
	if vr == "OB" {
		b := make([]byte, 12, 12+len(value))
		binary.LittleEndian.PutUint16(b[0:2], 2)
		binary.LittleEndian.PutUint16(b[2:4], element)
		copy(b[4:6], vr)
		binary.LittleEndian.PutUint32(b[8:12], uint32(len(value)))
		return append(b, value...)
	}
	b := make([]byte, 8, 8+len(value))
	binary.LittleEndian.PutUint16(b[0:2], 2)
	binary.LittleEndian.PutUint16(b[2:4], element)
	copy(b[4:6], vr)
	binary.LittleEndian.PutUint16(b[6:8], uint16(len(value)))
	return append(b, value...)
}

func evenUID(uid string) []byte {
	b := []byte(uid)
	if len(b)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

func evenText(text string) []byte {
	b := []byte(text)
	if len(b)%2 == 1 {
		b = append(b, ' ')
	}
	return b
}

// buildFileMeta returns the Part 10 file header: 128 byte preamble, "DICM"
// and the group 0002 file meta information (always explicit VR little endian).
func buildFileMeta(sopClass, sopInstance, transferSyntax string) []byte {
	var elements []byte
	elements = append(elements, metaElement(0x0001, "OB", []byte{0x00, 0x01})...)
	elements = append(elements, metaElement(0x0002, "UI", evenUID(sopClass))...)
	elements = append(elements, metaElement(0x0003, "UI", evenUID(sopInstance))...)
	elements = append(elements, metaElement(0x0010, "UI", evenUID(transferSyntax))...)
	elements = append(elements, metaElement(0x0012, "UI", evenUID(implementationClassUID))...)
	elements = append(elements, metaElement(0x0013, "SH", evenText(implementationVersionName))...)

	groupLength := make([]byte, 4)
	binary.LittleEndian.PutUint32(groupLength, uint32(len(elements)))

	out := make([]byte, 128, 132+12+len(elements))
	out = append(out, 'D', 'I', 'C', 'M')
	out = append(out, metaElement(0x0000, "UL", groupLength)...)
	return append(out, elements...)
}

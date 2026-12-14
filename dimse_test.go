package main

import (
	"encoding/binary"
	"testing"
)

func TestCommandEncodeParseRoundTrip(t *testing.T) {
	encoded := encodeCommand([]cmdElement{
		{tagStatus, u16le(0xA700)},
		{tagAffectedSOPInst, uiValue("1.2.3")},
		{tagCommandField, u16le(cmdCStoreRSP)},
	})
	if binary.LittleEndian.Uint32(encoded[8:12]) != uint32(len(encoded)-12) {
		t.Fatal("group length is wrong")
	}
	cmd, err := parseCommand(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if field, _ := cmd.uint16(tagCommandField); field != cmdCStoreRSP {
		t.Fatalf("command field %#x", field)
	}
	if status, _ := cmd.uint16(tagStatus); status != 0xA700 {
		t.Fatalf("status %#x", status)
	}
	if cmd.uid(tagAffectedSOPInst) != "1.2.3" {
		t.Fatalf("uid %q", cmd.uid(tagAffectedSOPInst))
	}
}

func TestEncodeCommandSortsTagsAscending(t *testing.T) {
	encoded := encodeCommand([]cmdElement{{tagStatus, u16le(0)}, {tagCommandField, u16le(1)}, {tagAffectedSOPClass, uiValue("1.2")}})
	var tags []uint32
	for pos := 12; pos < len(encoded); {
		tags = append(tags, uint32(binary.LittleEndian.Uint16(encoded[pos:]))<<16|uint32(binary.LittleEndian.Uint16(encoded[pos+2:])))
		pos += 8 + int(binary.LittleEndian.Uint32(encoded[pos+4:]))
	}
	for i := 1; i < len(tags); i++ {
		if tags[i-1] >= tags[i] {
			t.Fatalf("tags not ascending: %v", tags)
		}
	}
}

func TestParseCommandRejectsTruncated(t *testing.T) {
	good := encodeCommand([]cmdElement{{tagCommandField, u16le(1)}})
	for _, cut := range []int{3, 11, len(good) - 1} {
		if _, err := parseCommand(good[:cut]); err == nil {
			t.Fatalf("expected error at cut %d", cut)
		}
	}
}

func TestUIDValueIsEvenLength(t *testing.T) {
	if len(uiValue("1.2.3")) != 6 || len(uiValue("1.2")) != 4 {
		t.Fatal("UI values must be padded to even length")
	}
}

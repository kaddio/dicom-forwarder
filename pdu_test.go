package main

import (
	"bytes"
	"testing"
)

func TestPDURoundTrip(t *testing.T) {
	encoded := encodePDU(pduAbort, []byte{0, 0, 2, 0})
	p, err := readPDU(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if p.typ != pduAbort || !bytes.Equal(p.body, []byte{0, 0, 2, 0}) {
		t.Fatalf("unexpected PDU %+v", p)
	}
}

func TestReadPDURejectsTruncatedAndOversized(t *testing.T) {
	if _, err := readPDU(bytes.NewReader([]byte{1, 0, 0, 0, 0, 10, 1, 2})); err == nil {
		t.Fatal("expected error for a truncated body")
	}
	if _, err := readPDU(bytes.NewReader([]byte{4, 0, 0xFF, 0xFF, 0xFF, 0xFF})); err == nil {
		t.Fatal("expected error for an oversized PDU")
	}
}

func TestPDVEncodeDecode(t *testing.T) {
	body := append(encodePDV(1, true, false, []byte("ab")), encodePDV(3, false, true, []byte("cdef"))...)
	pdvs, err := parsePDVs(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(pdvs) != 2 {
		t.Fatalf("got %d PDVs", len(pdvs))
	}
	if !pdvs[0].command || pdvs[0].last || pdvs[0].pcid != 1 || string(pdvs[0].data) != "ab" {
		t.Fatalf("bad first PDV %+v", pdvs[0])
	}
	if pdvs[1].command || !pdvs[1].last || pdvs[1].pcid != 3 || string(pdvs[1].data) != "cdef" {
		t.Fatalf("bad second PDV %+v", pdvs[1])
	}
}

func TestParsePDVsRejectsMalformed(t *testing.T) {
	for _, body := range [][]byte{{0, 0, 0}, {0, 0, 0, 1, 1}, {0, 0, 0, 9, 1, 0, 1}} {
		if _, err := parsePDVs(body); err == nil {
			t.Fatalf("expected error for %v", body)
		}
	}
}

func TestFragmentationRespectsMaxPDUAndReassembles(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 5000)
	for _, max := range []uint32{0, 7, 100, 4096, 16384, 1 << 20} {
		bodies := fragmentPDVs(1, false, data, max)
		var joined []byte
		for i, body := range bodies {
			limit := int(max)
			if max == 0 {
				limit = defaultFragmentSize
			}
			if max > 6 && len(body) > limit {
				t.Fatalf("max %d: PDU %d has %d bytes", max, i, len(body))
			}
			pdvs, err := parsePDVs(body)
			if err != nil || len(pdvs) != 1 {
				t.Fatalf("max %d: %v", max, err)
			}
			if pdvs[0].last != (i == len(bodies)-1) {
				t.Fatalf("max %d: wrong last flag on fragment %d", max, i)
			}
			joined = append(joined, pdvs[0].data...)
		}
		if !bytes.Equal(joined, data) {
			t.Fatalf("max %d: reassembled data differs", max)
		}
	}
}

func TestFragmentEmptyMessageSendsOneLastPDV(t *testing.T) {
	bodies := fragmentPDVs(1, true, nil, 16384)
	if len(bodies) != 1 {
		t.Fatalf("got %d bodies", len(bodies))
	}
	pdvs, _ := parsePDVs(bodies[0])
	if len(pdvs) != 1 || !pdvs[0].last || len(pdvs[0].data) != 0 {
		t.Fatalf("bad PDV %+v", pdvs)
	}
}

package main

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func allSyntaxes() []string {
	return []string{uidImplicitLE, uidExplicitLE}
}

func TestEchoRoundTrip(t *testing.T) {
	_, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	resp := c.associate("ANYTHING", []pcRequest{{1, uidVerification, []string{uidImplicitLE}}})
	if resp.typ != pduAssociateAC {
		t.Fatalf("expected A-ASSOCIATE-AC, got %d", resp.typ)
	}
	if c.results[1] != resultAccepted {
		t.Fatalf("verification context rejected: %d", c.results[1])
	}
	if status := c.echo(1); status != statusSuccess {
		t.Fatalf("echo status %#x", status)
	}
	c.release()
}

func TestStoreImplicitAndExplicitLittleEndian(t *testing.T) {
	cases := []struct {
		name      string
		proposed  []string
		wantTrans string
	}{
		{"implicit only", []string{uidImplicitLE}, uidImplicitLE},
		{"explicit only", []string{uidExplicitLE}, uidExplicitLE},
		{"prefers explicit when both proposed", []string{uidImplicitLE, uidExplicitLE}, uidExplicitLE},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, sp, addr := startSCP(t)
			c := dialSCU(t, addr)
			c.associate("KADDIO", []pcRequest{{1, uidUSStorage, tc.proposed}})
			if c.transfers[1] != tc.wantTrans {
				t.Fatalf("transfer syntax %q, want %q", c.transfers[1], tc.wantTrans)
			}
			dataset := implicitDataset(uidUSStorage, "1.2.3.4.5", 100)
			if status := c.store(1, uidUSStorage, "1.2.3.4.5", dataset); status != statusSuccess {
				t.Fatalf("store status %#x", status)
			}
			c.release()
			files, _ := sp.queued()
			if len(files) != 1 {
				t.Fatalf("expected 1 spooled file, got %d", len(files))
			}
			f := readStoredFile(t, files[0])
			if f.meta[0x0002] != uidUSStorage || f.meta[0x0003] != "1.2.3.4.5" || f.meta[0x0010] != tc.wantTrans {
				t.Fatalf("unexpected file meta %v", f.meta)
			}
			if f.meta[0x0012] != implementationClassUID {
				t.Fatalf("implementation class UID missing: %v", f.meta)
			}
			if !bytes.Equal(f.dataset, dataset) {
				t.Fatal("stored dataset differs from the sent dataset")
			}
		})
	}
}

func TestStoreLargeDatasetSplitAcrossPDUs(t *testing.T) {
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.sendMaxPDU = 4096
	c.associate("KADDIO", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	dataset := implicitDataset(uidCTStorage, "1.2.3.9", 200*1024+1)
	if status := c.store(1, uidCTStorage, "1.2.3.9", dataset); status != statusSuccess {
		t.Fatalf("store status %#x", status)
	}
	files, _ := sp.queued()
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	if !bytes.Equal(readStoredFile(t, files[0]).dataset, dataset) {
		t.Fatal("large dataset was corrupted by fragmentation")
	}
}

func TestSeveralInstancesOnOneAssociation(t *testing.T) {
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{
		{1, uidUSStorage, []string{uidImplicitLE}},
		{3, uidCTStorage, []string{uidExplicitLE}},
	})
	for i, uid := range []string{"1.1.1", "1.1.2", "1.1.3"} {
		pcid, class := byte(1), uidUSStorage
		if i == 1 {
			pcid, class = 3, uidCTStorage
		}
		if status := c.store(pcid, class, uid, implicitDataset(class, uid, 10)); status != statusSuccess {
			t.Fatalf("store %d status %#x", i, status)
		}
	}
	if files, _ := sp.queued(); len(files) != 3 {
		t.Fatalf("expected 3 files, got %d", len(files))
	}
}

func TestToleratesExtendedNegotiationItems(t *testing.T) {
	_, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	resp := c.associate("WRONG_CALLED_AE", []pcRequest{{1, uidCTStorage, allSyntaxes()}}, extraItems()...)
	if resp.typ != pduAssociateAC || c.results[1] != resultAccepted {
		t.Fatalf("association with extra user items was not accepted (type %d)", resp.typ)
	}
}

func TestRejectsUnsupportedServicesPerContext(t *testing.T) {
	_, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{
		{1, uidCTStorage, allSyntaxes()},
		{3, "1.2.840.10008.5.1.4.1.2.2.1", allSyntaxes()},
		{5, "1.2.840.10008.5.1.4.31", allSyntaxes()},
		{7, "1.2.840.113619.4.26", []string{uidExplicitLE}},
	})
	want := map[byte]byte{1: resultAccepted, 3: resultAbstractNotSupported, 5: resultAbstractNotSupported, 7: resultAccepted}
	for id, result := range want {
		if c.results[id] != result {
			t.Errorf("context %d: result %d, want %d", id, c.results[id], result)
		}
	}
}

func TestRejectsWhenNothingAcceptable(t *testing.T) {
	_, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	resp := c.associate("KADDIO", []pcRequest{{1, "1.2.840.10008.5.1.4.31", allSyntaxes()}})
	if resp.typ != pduAssociateRJ {
		t.Fatalf("expected A-ASSOCIATE-RJ, got %d", resp.typ)
	}
}

func TestRejectsWrongApplicationContext(t *testing.T) {
	_, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	body := buildRQ("KADDIO", "SCU", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	body = bytes.Replace(body, []byte(uidAppContext), []byte("1.2.840.10008.3.1.1.9"), 1)
	_ = writePDU(c.conn, pduAssociateRQ, body)
	p, err := readPDU(c.conn)
	if err != nil || p.typ != pduAssociateRJ {
		t.Fatalf("expected reject, got %v %v", p.typ, err)
	}
}

func TestAbortsOnDataWithoutCommand(t *testing.T) {
	_, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	c.sendMessage(1, false, []byte{1, 2, 3})
	p, err := readPDU(c.conn)
	if err != nil || p.typ != pduAbort {
		t.Fatalf("expected A-ABORT, got %v %v", p.typ, err)
	}
}

func TestPartialStoreIsNotQueued(t *testing.T) {
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	c.sendMessage(1, true, encodeCommand([]cmdElement{
		{tagAffectedSOPClass, uiValue(uidCTStorage)},
		{tagCommandField, u16le(cmdCStoreRQ)},
		{tagMessageID, u16le(1)},
		{tagDataSetType, u16le(0x0102)},
		{tagAffectedSOPInst, uiValue("9.9.9")},
	}))
	_ = writePDU(c.conn, pduPData, encodePDV(1, false, false, []byte{1, 2, 3, 4}))
	c.conn.Close()
	time.Sleep(200 * time.Millisecond)
	if files, _ := sp.queued(); len(files) != 0 {
		t.Fatalf("a half received instance was queued: %v", files)
	}
}

func TestStoreWithoutDataSetIsRefused(t *testing.T) {
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	c.sendMessage(1, true, encodeCommand([]cmdElement{
		{tagAffectedSOPClass, uiValue(uidCTStorage)},
		{tagCommandField, u16le(cmdCStoreRQ)},
		{tagMessageID, u16le(1)},
		{tagDataSetType, u16le(dataSetNone)},
		{tagAffectedSOPInst, uiValue("9.9.8")},
	}))
	resp := c.readResponse()
	if status, _ := resp.uint16(tagStatus); status != statusCannotUnderstand {
		t.Fatalf("status %#x", status)
	}
	if files, _ := sp.queued(); len(files) != 0 {
		t.Fatal("nothing should be queued")
	}
}

func TestPreservesCompressedTransferSyntax(t *testing.T) {
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidUSStorage, []string{uidJPEGBase}}})
	if c.transfers[1] != uidJPEGBase {
		t.Fatalf("got %q", c.transfers[1])
	}
	if status := c.store(1, uidUSStorage, "1.5.5", implicitDataset(uidUSStorage, "1.5.5", 50)); status != statusSuccess {
		t.Fatalf("status %#x", status)
	}
	files, _ := sp.queued()
	if got := readStoredFile(t, files[0]).meta[0x0010]; got != uidJPEGBase {
		t.Fatalf("file meta transfer syntax %q", got)
	}
}

func TestShutdownClosesIdleAssociations(t *testing.T) {
	server, _, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	done := make(chan struct{})
	go func() { server.Shutdown(100 * time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not finish")
	}
}

func TestSilentConnectionDoesNotBlockOthers(t *testing.T) {
	_, _, addr := startSCP(t)
	idle, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidVerification, []string{uidImplicitLE}}})
	if c.echo(1) != statusSuccess {
		t.Fatal("echo failed while another connection was idle")
	}
}

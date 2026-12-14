package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"
)

const (
	uidCTStorage = "1.2.840.10008.5.1.4.1.1.2"
	uidUSStorage = "1.2.840.10008.5.1.4.1.1.6.1"
	uidJPEGBase  = "1.2.840.10008.1.2.4.50"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func buildRQ(called, calling string, contexts []pcRequest, extras ...[]byte) []byte {
	body := make([]byte, 68)
	binary.BigEndian.PutUint16(body[0:2], 1)
	copy(body[4:20], fmt.Sprintf("%-16s", called))
	copy(body[20:36], fmt.Sprintf("%-16s", calling))
	body = appendItem(body, 0x10, []byte(uidAppContext))
	for _, pc := range contexts {
		item := []byte{pc.id, 0, 0, 0}
		item = appendItem(item, 0x30, []byte(pc.abstractSyntax))
		for _, ts := range pc.transferSyntaxes {
			item = appendItem(item, 0x40, []byte(ts))
		}
		body = appendItem(body, 0x20, item)
	}
	var user []byte
	max := make([]byte, 4)
	binary.BigEndian.PutUint32(max, 16384)
	user = appendItem(user, 0x51, max)
	user = appendItem(user, 0x52, []byte("1.2.3.4.5.6.7"))
	for _, extra := range extras {
		user = append(user, extra...)
	}
	user = appendItem(user, 0x55, []byte("TEST_SCU"))
	return appendItem(body, 0x50, user)
}

func extraItems() [][]byte {
	asyncOps := appendItem(nil, 0x53, []byte{0, 1, 0, 1})
	role := appendItem(nil, 0x54, append([]byte{0, byte(len(uidCTStorage))}, append([]byte(uidCTStorage), 1, 0)...))
	identity := appendItem(nil, 0x58, []byte{1, 0, 0, 4, 'u', 's', 'e', 'r', 0, 0})
	extNeg := appendItem(nil, 0x56, append([]byte{0, byte(len(uidCTStorage))}, append([]byte(uidCTStorage), 1)...))
	return [][]byte{asyncOps, role, identity, extNeg}
}

type testSCU struct {
	t          *testing.T
	conn       net.Conn
	peerMax    uint32
	results    map[byte]byte
	transfers  map[byte]string
	messageID  uint16
	sendMaxPDU uint32
}

func dialSCU(t *testing.T, addr string) *testSCU {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	t.Cleanup(func() { conn.Close() })
	return &testSCU{t: t, conn: conn, messageID: 1, sendMaxPDU: 16384}
}

func (c *testSCU) associate(called string, contexts []pcRequest, extras ...[]byte) pdu {
	c.t.Helper()
	if err := writePDU(c.conn, pduAssociateRQ, buildRQ(called, "TESTSCU", contexts, extras...)); err != nil {
		c.t.Fatal(err)
	}
	resp, err := readPDU(c.conn)
	if err != nil {
		c.t.Fatal(err)
	}
	if resp.typ == pduAssociateAC {
		c.parseAC(resp.body)
	}
	return resp
}

func (c *testSCU) parseAC(body []byte) {
	c.results = map[byte]byte{}
	c.transfers = map[byte]string{}
	items := body[68:]
	for len(items) > 0 {
		n := int(binary.BigEndian.Uint16(items[2:4]))
		data := items[4 : 4+n]
		switch items[0] {
		case 0x21:
			id, result := data[0], data[2]
			c.results[id] = result
			c.transfers[id] = trimUID(data[8:])
		case 0x50:
			sub := data
			for len(sub) > 0 {
				m := int(binary.BigEndian.Uint16(sub[2:4]))
				if sub[0] == 0x51 {
					c.peerMax = binary.BigEndian.Uint32(sub[4 : 4+m])
				}
				sub = sub[4+m:]
			}
		}
		items = items[4+n:]
	}
}

func (c *testSCU) sendMessage(pcid byte, command bool, data []byte) {
	c.t.Helper()
	for _, body := range fragmentPDVs(pcid, command, data, c.sendMaxPDU) {
		if err := writePDU(c.conn, pduPData, body); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *testSCU) readResponse() commandSet {
	c.t.Helper()
	var buf bytes.Buffer
	for {
		p, err := readPDU(c.conn)
		if err != nil {
			c.t.Fatal(err)
		}
		if p.typ != pduPData {
			c.t.Fatalf("unexpected PDU type %d", p.typ)
		}
		pdvs, err := parsePDVs(p.body)
		if err != nil {
			c.t.Fatal(err)
		}
		for _, v := range pdvs {
			buf.Write(v.data)
			if v.last {
				cmd, err := parseCommand(buf.Bytes())
				if err != nil {
					c.t.Fatal(err)
				}
				return cmd
			}
		}
	}
}

func (c *testSCU) echo(pcid byte) uint16 {
	c.t.Helper()
	id := c.messageID
	c.messageID++
	c.sendMessage(pcid, true, encodeCommand([]cmdElement{
		{tagAffectedSOPClass, uiValue(uidVerification)},
		{tagCommandField, u16le(cmdCEchoRQ)},
		{tagMessageID, u16le(id)},
		{tagDataSetType, u16le(dataSetNone)},
	}))
	resp := c.readResponse()
	field, _ := resp.uint16(tagCommandField)
	if field != cmdCEchoRSP {
		c.t.Fatalf("expected C-ECHO-RSP, got %#x", field)
	}
	status, _ := resp.uint16(tagStatus)
	return status
}

func (c *testSCU) store(pcid byte, sopClass, sopInstance string, dataset []byte) uint16 {
	c.t.Helper()
	id := c.messageID
	c.messageID++
	c.sendMessage(pcid, true, encodeCommand([]cmdElement{
		{tagAffectedSOPClass, uiValue(sopClass)},
		{tagCommandField, u16le(cmdCStoreRQ)},
		{tagMessageID, u16le(id)},
		{0x00000700, u16le(0)},
		{tagDataSetType, u16le(0x0102)},
		{tagAffectedSOPInst, uiValue(sopInstance)},
	}))
	c.sendMessage(pcid, false, dataset)
	resp := c.readResponse()
	field, _ := resp.uint16(tagCommandField)
	if field != cmdCStoreRSP {
		c.t.Fatalf("expected C-STORE-RSP, got %#x", field)
	}
	if got, _ := resp.uint16(tagMessageIDResponded); got != id {
		c.t.Fatalf("response is for message %d, expected %d", got, id)
	}
	status, _ := resp.uint16(tagStatus)
	return status
}

func (c *testSCU) release() {
	c.t.Helper()
	_ = writePDU(c.conn, pduReleaseRQ, []byte{0, 0, 0, 0})
	p, err := readPDU(c.conn)
	if err != nil || p.typ != pduReleaseRP {
		c.t.Fatalf("expected release response, got %v %v", p.typ, err)
	}
}

func startSCP(t *testing.T) (*scp, *spool, string) {
	t.Helper()
	sp, err := openSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := newSCP("KADDIO", sp, quietLogger())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve(ln)
	t.Cleanup(func() {
		ln.Close()
		server.Shutdown(time.Second)
	})
	return server, sp, ln.Addr().String()
}

func implicitDataset(sopClass, sopInstance string, padding int) []byte {
	var b []byte
	element := func(group, elem uint16, value []byte) {
		h := make([]byte, 8)
		binary.LittleEndian.PutUint16(h[0:2], group)
		binary.LittleEndian.PutUint16(h[2:4], elem)
		binary.LittleEndian.PutUint32(h[4:8], uint32(len(value)))
		b = append(b, h...)
		b = append(b, value...)
	}
	element(0x0008, 0x0016, uiValue(sopClass))
	element(0x0008, 0x0018, uiValue(sopInstance))
	if padding > 0 {
		element(0x7fe0, 0x0010, bytes.Repeat([]byte{0xAB}, padding))
	}
	return b
}

type parsedFile struct {
	meta    map[uint16]string
	dataset []byte
}

func readStoredFile(t *testing.T, path string) parsedFile {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 140 || string(b[128:132]) != "DICM" {
		t.Fatal("missing preamble or DICM prefix")
	}
	b = b[132:]
	out := parsedFile{meta: map[uint16]string{}}
	var groupEnd int
	pos := 0
	for pos < len(b) {
		group := binary.LittleEndian.Uint16(b[pos:])
		if group != 2 {
			break
		}
		elem := binary.LittleEndian.Uint16(b[pos+2:])
		vr := string(b[pos+4 : pos+6])
		var n, header int
		if vr == "OB" {
			n = int(binary.LittleEndian.Uint32(b[pos+8:]))
			header = 12
		} else {
			n = int(binary.LittleEndian.Uint16(b[pos+6:]))
			header = 8
		}
		value := b[pos+header : pos+header+n]
		if elem == 0 {
			groupEnd = pos + header + n + int(binary.LittleEndian.Uint32(value))
		}
		out.meta[elem] = trimUID(value)
		pos += header + n
	}
	if groupEnd != pos {
		t.Fatalf("group length says meta ends at %d but it ends at %d", groupEnd, pos)
	}
	out.dataset = b[pos:]
	return out
}

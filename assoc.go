package main

import (
	"encoding/binary"
	"strings"
)

const (
	uidVerification = "1.2.840.10008.1.1"
	uidAppContext   = "1.2.840.10008.3.1.1.1"
	uidImplicitLE   = "1.2.840.10008.1.2"
	uidExplicitLE   = "1.2.840.10008.1.2.1"

	uidStoragePrefix = "1.2.840.10008.5.1.4.1.1."
	uidDicomRoot     = "1.2.840.10008."

	implementationClassUID    = "2.25.188747290114432156310457835019884526107"
	implementationVersionName = "KADDIO_FWD"
)

const (
	resultAccepted             = 0
	resultAbstractNotSupported = 3
	resultTransferNotSupported = 4
)

type pcRequest struct {
	id               byte
	abstractSyntax   string
	transferSyntaxes []string
}

type associateRQ struct {
	protocolVersion  uint16
	calledRaw        [16]byte
	callingRaw       [16]byte
	appContext       string
	contexts         []pcRequest
	maxPDU           uint32
	implClassUID     string
	implVersion      string
	hasUserIdentity  bool
	hasAsyncOps      bool
	hasRoleSelection bool
}

func (a *associateRQ) calledAE() string  { return strings.TrimSpace(string(a.calledRaw[:])) }
func (a *associateRQ) callingAE() string { return strings.TrimSpace(string(a.callingRaw[:])) }

func trimUID(b []byte) string {
	return strings.TrimRight(string(b), "\x00 ")
}

func parseAssociateRQ(body []byte) (*associateRQ, error) {
	if len(body) < 68 {
		return nil, errTruncated
	}
	a := &associateRQ{protocolVersion: binary.BigEndian.Uint16(body[0:2])}
	copy(a.calledRaw[:], body[4:20])
	copy(a.callingRaw[:], body[20:36])
	items := body[68:]
	for len(items) > 0 {
		if len(items) < 4 {
			return nil, errTruncated
		}
		typ := items[0]
		n := int(binary.BigEndian.Uint16(items[2:4]))
		if len(items) < 4+n {
			return nil, errTruncated
		}
		data := items[4 : 4+n]
		items = items[4+n:]
		switch typ {
		case 0x10:
			a.appContext = trimUID(data)
		case 0x20:
			pc, err := parsePCRequest(data)
			if err != nil {
				return nil, err
			}
			a.contexts = append(a.contexts, pc)
		case 0x50:
			if err := parseUserInfo(a, data); err != nil {
				return nil, err
			}
		}
	}
	return a, nil
}

func parsePCRequest(data []byte) (pcRequest, error) {
	if len(data) < 4 {
		return pcRequest{}, errTruncated
	}
	pc := pcRequest{id: data[0]}
	sub := data[4:]
	for len(sub) > 0 {
		if len(sub) < 4 {
			return pcRequest{}, errTruncated
		}
		typ := sub[0]
		n := int(binary.BigEndian.Uint16(sub[2:4]))
		if len(sub) < 4+n {
			return pcRequest{}, errTruncated
		}
		value := trimUID(sub[4 : 4+n])
		sub = sub[4+n:]
		switch typ {
		case 0x30:
			pc.abstractSyntax = value
		case 0x40:
			pc.transferSyntaxes = append(pc.transferSyntaxes, value)
		}
	}
	return pc, nil
}

func parseUserInfo(a *associateRQ, data []byte) error {
	for len(data) > 0 {
		if len(data) < 4 {
			return errTruncated
		}
		typ := data[0]
		n := int(binary.BigEndian.Uint16(data[2:4]))
		if len(data) < 4+n {
			return errTruncated
		}
		value := data[4 : 4+n]
		data = data[4+n:]
		switch typ {
		case 0x51:
			if n == 4 {
				a.maxPDU = binary.BigEndian.Uint32(value)
			}
		case 0x52:
			a.implClassUID = trimUID(value)
		case 0x53:
			a.hasAsyncOps = true
		case 0x54:
			a.hasRoleSelection = true
		case 0x55:
			a.implVersion = trimUID(value)
		case 0x58:
			a.hasUserIdentity = true
		}
	}
	return nil
}

func isAcceptableAbstractSyntax(uid string) bool {
	if uid == "" {
		return false
	}
	if uid == uidVerification || strings.HasPrefix(uid, uidStoragePrefix) {
		return true
	}
	return !strings.HasPrefix(uid, uidDicomRoot)
}

func chooseTransferSyntax(proposed []string) (string, bool) {
	if len(proposed) == 0 {
		return "", false
	}
	for _, preferred := range []string{uidExplicitLE, uidImplicitLE} {
		for _, ts := range proposed {
			if ts == preferred {
				return ts, true
			}
		}
	}
	return proposed[0], true
}

type contextResult struct {
	id       byte
	result   byte
	transfer string
}

func negotiate(rq *associateRQ) []contextResult {
	results := make([]contextResult, 0, len(rq.contexts))
	for _, pc := range rq.contexts {
		switch {
		case !isAcceptableAbstractSyntax(pc.abstractSyntax):
			results = append(results, contextResult{pc.id, resultAbstractNotSupported, uidImplicitLE})
		default:
			ts, ok := chooseTransferSyntax(pc.transferSyntaxes)
			if !ok {
				results = append(results, contextResult{pc.id, resultTransferNotSupported, uidImplicitLE})
				continue
			}
			results = append(results, contextResult{pc.id, resultAccepted, ts})
		}
	}
	return results
}

func appendItem(dst []byte, typ byte, data []byte) []byte {
	dst = append(dst, typ, 0, 0, 0)
	binary.BigEndian.PutUint16(dst[len(dst)-2:], uint16(len(data)))
	return append(dst, data...)
}

func buildAssociateAC(rq *associateRQ, results []contextResult, maxPDU uint32) []byte {
	body := make([]byte, 68)
	binary.BigEndian.PutUint16(body[0:2], 1)
	copy(body[4:20], rq.calledRaw[:])
	copy(body[20:36], rq.callingRaw[:])
	body = appendItem(body, 0x10, []byte(uidAppContext))
	for _, r := range results {
		var item []byte
		item = append(item, r.id, 0, r.result, 0)
		item = appendItem(item, 0x40, padUID(r.transfer, false))
		body = appendItem(body, 0x21, item)
	}
	var user []byte
	var max [4]byte
	binary.BigEndian.PutUint32(max[:], maxPDU)
	user = appendItem(user, 0x51, max[:])
	user = appendItem(user, 0x52, []byte(implementationClassUID))
	user = appendItem(user, 0x55, []byte(implementationVersionName))
	body = appendItem(body, 0x50, user)
	return body
}

func buildAssociateRJ(result, source, reason byte) []byte {
	return []byte{0, result, source, reason}
}

func padUID(uid string, nulPad bool) []byte {
	b := []byte(uid)
	if len(b)%2 == 1 && nulPad {
		b = append(b, 0)
	}
	return b
}

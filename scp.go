package main

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

type scp struct {
	aet             string
	maxPDU          uint32
	spool           *spool
	log             *slog.Logger
	artimTimeout    time.Duration
	idleTimeout     time.Duration
	maxAssociations int
	allowedNets     []*net.IPNet
	allowedAETs     map[string]bool

	sem   chan struct{}
	wg    sync.WaitGroup
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func newSCP(aet string, sp *spool, log *slog.Logger) *scp {
	s := &scp{
		aet:             aet,
		maxPDU:          65536,
		spool:           sp,
		log:             log,
		artimTimeout:    30 * time.Second,
		idleTimeout:     2 * time.Minute,
		maxAssociations: 16,
		conns:           map[net.Conn]struct{}{},
	}
	s.sem = make(chan struct{}, s.maxAssociations)
	return s
}

func (s *scp) setAccess(nets []*net.IPNet, aets []string) {
	s.allowedNets = nets
	s.allowedAETs = map[string]bool{}
	for _, aet := range aets {
		s.allowedAETs[strings.ToUpper(aet)] = true
	}
}

func (s *scp) ipAllowed(addr net.Addr) bool {
	if len(s.allowedNets) == 0 {
		return true
	}
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return false
	}
	for _, network := range s.allowedNets {
		if network.Contains(tcp.IP) {
			return true
		}
	}
	return false
}

func (s *scp) aetAllowed(calling string) bool {
	return len(s.allowedAETs) == 0 || s.allowedAETs[strings.ToUpper(calling)]
}

func (s *scp) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if !s.ipAllowed(conn.RemoteAddr()) {
			s.log.Warn("connection refused, address not allowed", "remote", conn.RemoteAddr().String())
			_ = conn.Close()
			continue
		}
		select {
		case s.sem <- struct{}{}:
		default:
			s.log.Warn("too many associations, refusing connection", "remote", conn.RemoteAddr().String())
			_ = conn.Close()
			continue
		}
		s.track(conn, true)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-s.sem }()
			defer s.track(conn, false)
			s.handle(conn)
		}()
	}
}

func (s *scp) track(conn net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[conn] = struct{}{}
	} else {
		delete(s.conns, conn)
	}
}

// Shutdown waits for running associations, then closes the remaining ones.
func (s *scp) Shutdown(grace time.Duration) {
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return
	case <-time.After(grace):
	}
	s.mu.Lock()
	for conn := range s.conns {
		_ = conn.Close()
	}
	s.mu.Unlock()
	<-done
}

type pendingStore struct {
	pcid        byte
	messageID   uint16
	sopClass    string
	sopInstance string
	writer      *storeWriter
	err         error
}

type association struct {
	scp        *scp
	conn       net.Conn
	log        *slog.Logger
	peerMaxPDU uint32
	transfers  map[byte]string
	cmdBuf     bytes.Buffer
	pending    *pendingStore
}

func (s *scp) handle(conn net.Conn) {
	defer conn.Close()
	remote := conn.RemoteAddr().String()
	_ = conn.SetReadDeadline(time.Now().Add(s.artimTimeout))
	first, err := readPDU(conn)
	if err != nil {
		s.log.Debug("no association request", "remote", remote, "err", err)
		return
	}
	if first.typ != pduAssociateRQ {
		_ = writePDU(conn, pduAbort, []byte{0, 0, 2, 2})
		return
	}
	rq, err := parseAssociateRQ(first.body)
	if err != nil {
		_ = writePDU(conn, pduAssociateRJ, buildAssociateRJ(1, 2, 1))
		s.log.Warn("malformed association request", "remote", remote, "err", err)
		return
	}
	if rq.protocolVersion&0x0001 == 0 {
		_ = writePDU(conn, pduAssociateRJ, buildAssociateRJ(1, 2, 2))
		return
	}
	if rq.appContext != uidAppContext {
		_ = writePDU(conn, pduAssociateRJ, buildAssociateRJ(1, 1, 2))
		s.log.Warn("unsupported application context", "remote", remote, "context", rq.appContext)
		return
	}
	if !s.aetAllowed(rq.callingAE()) {
		_ = writePDU(conn, pduAssociateRJ, buildAssociateRJ(1, 1, 3))
		s.log.Warn("association refused, calling AE title not allowed", "remote", remote, "calling", rq.callingAE())
		return
	}
	results := negotiate(rq)
	accepted := map[byte]string{}
	for _, r := range results {
		if r.result == resultAccepted {
			accepted[r.id] = r.transfer
		}
	}
	if len(accepted) == 0 {
		_ = writePDU(conn, pduAssociateRJ, buildAssociateRJ(1, 1, 1))
		s.log.Warn("no acceptable presentation context", "remote", remote, "calling", rq.callingAE())
		return
	}
	if err := writePDU(conn, pduAssociateAC, buildAssociateAC(rq, results, s.maxPDU)); err != nil {
		return
	}
	log := s.log.With("remote", remote, "calling", rq.callingAE(), "called", rq.calledAE())
	log.Info("association established", "contexts", len(accepted), "peerMaxPDU", rq.maxPDU)
	a := &association{scp: s, conn: conn, log: log, peerMaxPDU: rq.maxPDU, transfers: accepted}
	a.run()
	a.discardPending()
}

func (a *association) run() {
	for {
		_ = a.conn.SetReadDeadline(time.Now().Add(a.scp.idleTimeout))
		p, err := readPDU(a.conn)
		if err != nil {
			a.log.Debug("association closed", "err", err)
			return
		}
		switch p.typ {
		case pduPData:
			if err := a.onPData(p.body); err != nil {
				a.log.Warn("aborting association", "err", err)
				_ = writePDU(a.conn, pduAbort, []byte{0, 0, 2, 0})
				return
			}
		case pduReleaseRQ:
			_ = writePDU(a.conn, pduReleaseRP, []byte{0, 0, 0, 0})
			a.log.Debug("association released")
			return
		case pduAbort:
			a.log.Debug("association aborted by peer")
			return
		default:
			_ = writePDU(a.conn, pduAbort, []byte{0, 0, 2, 2})
			return
		}
	}
}

func (a *association) onPData(body []byte) error {
	pdvs, err := parsePDVs(body)
	if err != nil {
		return err
	}
	for _, v := range pdvs {
		if _, ok := a.transfers[v.pcid]; !ok {
			return errors.New("PDV for a presentation context that was not accepted")
		}
		if v.command {
			if a.pending != nil {
				return errors.New("command received while a data set is expected")
			}
			a.cmdBuf.Write(v.data)
			if !v.last {
				continue
			}
			raw := append([]byte(nil), a.cmdBuf.Bytes()...)
			a.cmdBuf.Reset()
			cmd, err := parseCommand(raw)
			if err != nil {
				return err
			}
			if err := a.onCommand(v.pcid, cmd); err != nil {
				return err
			}
			continue
		}
		if err := a.onData(v); err != nil {
			return err
		}
	}
	return nil
}

func (a *association) send(pcid byte, command bool, data []byte) error {
	for _, body := range fragmentPDVs(pcid, command, data, a.peerMaxPDU) {
		if err := writePDU(a.conn, pduPData, body); err != nil {
			return err
		}
	}
	return nil
}

func (a *association) onCommand(pcid byte, cmd commandSet) error {
	field, _ := cmd.uint16(tagCommandField)
	messageID, _ := cmd.uint16(tagMessageID)
	switch field {
	case cmdCEchoRQ:
		return a.send(pcid, true, echoResponse(messageID, statusSuccess))
	case cmdCStoreRQ:
		return a.beginStore(pcid, messageID, cmd)
	default:
		return errors.New("unsupported DIMSE command")
	}
}

func (a *association) beginStore(pcid byte, messageID uint16, cmd commandSet) error {
	sopClass := cmd.uid(tagAffectedSOPClass)
	sopInstance := cmd.uid(tagAffectedSOPInst)
	dataSetType, _ := cmd.uint16(tagDataSetType)
	if sopClass == "" || sopInstance == "" || dataSetType == dataSetNone {
		return a.send(pcid, true, storeResponse(sopClass, sopInstance, messageID, statusCannotUnderstand))
	}
	p := &pendingStore{pcid: pcid, messageID: messageID, sopClass: sopClass, sopInstance: sopInstance}
	writer, err := a.scp.spool.newStore(sopClass, sopInstance, a.transfers[pcid])
	if err != nil {
		p.err = err
		a.log.Error("cannot open spool file", "err", err)
	} else {
		p.writer = writer
	}
	a.pending = p
	return nil
}

func (a *association) onData(v pdv) error {
	p := a.pending
	if p == nil {
		return errors.New("data set received without a command")
	}
	if v.pcid != p.pcid {
		return errors.New("data set on a different presentation context than the command")
	}
	if p.writer != nil && p.err == nil {
		if _, err := p.writer.Write(v.data); err != nil {
			p.err = err
			p.writer.Abort()
			p.writer = nil
			a.log.Error("spool write failed", "err", err)
		}
	}
	if !v.last {
		return nil
	}
	a.pending = nil
	status := uint16(statusSuccess)
	if p.err != nil || p.writer == nil {
		status = statusOutOfResources
	} else if path, err := p.writer.Commit(); err != nil {
		a.log.Error("spool commit failed", "err", err)
		status = statusOutOfResources
	} else {
		a.log.Info("instance received", "sopInstanceUid", p.sopInstance, "sopClassUid", p.sopClass, "file", path)
	}
	return a.send(p.pcid, true, storeResponse(p.sopClass, p.sopInstance, p.messageID, status))
}

func (a *association) discardPending() {
	if a.pending != nil && a.pending.writer != nil {
		a.pending.writer.Abort()
	}
	a.pending = nil
}

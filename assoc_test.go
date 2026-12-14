package main

import "testing"

func TestParseAssociateRQ(t *testing.T) {
	body := buildRQ("KADDIO", "MODALITY1", []pcRequest{
		{1, uidUSStorage, []string{uidImplicitLE, uidExplicitLE}},
		{3, uidVerification, []string{uidImplicitLE}},
	}, extraItems()...)
	rq, err := parseAssociateRQ(body)
	if err != nil {
		t.Fatal(err)
	}
	if rq.calledAE() != "KADDIO" || rq.callingAE() != "MODALITY1" {
		t.Fatalf("AE titles %q %q", rq.calledAE(), rq.callingAE())
	}
	if rq.appContext != uidAppContext || rq.maxPDU != 16384 || rq.implClassUID != "1.2.3.4.5.6.7" || rq.implVersion != "TEST_SCU" {
		t.Fatalf("unexpected RQ %+v", rq)
	}
	if !rq.hasAsyncOps || !rq.hasRoleSelection || !rq.hasUserIdentity {
		t.Fatalf("extra items not detected: %+v", rq)
	}
	if len(rq.contexts) != 2 || rq.contexts[0].id != 1 || len(rq.contexts[0].transferSyntaxes) != 2 || rq.contexts[1].id != 3 {
		t.Fatalf("contexts %+v", rq.contexts)
	}
}

func TestParseAssociateRQTruncated(t *testing.T) {
	body := buildRQ("KADDIO", "SCU", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	for _, cut := range []int{10, 67, 70, len(body) - 3} {
		if _, err := parseAssociateRQ(body[:cut]); err == nil {
			t.Fatalf("expected error when cut at %d", cut)
		}
	}
}

func TestUIDsWithNulOrSpacePaddingAreTrimmed(t *testing.T) {
	body := buildRQ("KADDIO", "SCU", []pcRequest{{1, uidCTStorage + "\x00", []string{uidImplicitLE + " "}}})
	rq, err := parseAssociateRQ(body)
	if err != nil {
		t.Fatal(err)
	}
	if rq.contexts[0].abstractSyntax != uidCTStorage || rq.contexts[0].transferSyntaxes[0] != uidImplicitLE {
		t.Fatalf("padding was not trimmed: %+v", rq.contexts[0])
	}
}

func TestNegotiateAbstractSyntaxes(t *testing.T) {
	accepted := []string{
		uidVerification,
		"1.2.840.10008.5.1.4.1.1.2",
		"1.2.840.10008.5.1.4.1.1.3.1",
		"1.2.840.10008.5.1.4.1.1.6.1",
		"1.2.840.10008.5.1.4.1.1.88.11",
		"1.2.840.113619.4.26",
		"1.2.276.0.7230010.3.1.0.1",
	}
	rejected := []string{
		"",
		"1.2.840.10008.5.1.4.1.2.1.1",
		"1.2.840.10008.5.1.4.1.2.2.2",
		"1.2.840.10008.5.1.4.31",
		"1.2.840.10008.3.1.2.3.3",
		"1.2.840.10008.1.20.1",
		"1.2.840.10008.5.1.1.9",
	}
	for _, uid := range accepted {
		if !isAcceptableAbstractSyntax(uid) {
			t.Errorf("%q should be accepted", uid)
		}
	}
	for _, uid := range rejected {
		if isAcceptableAbstractSyntax(uid) {
			t.Errorf("%q should be rejected", uid)
		}
	}
}

func TestChooseTransferSyntax(t *testing.T) {
	cases := []struct {
		proposed []string
		want     string
		ok       bool
	}{
		{[]string{uidImplicitLE, uidExplicitLE}, uidExplicitLE, true},
		{[]string{uidImplicitLE}, uidImplicitLE, true},
		{[]string{"1.2.840.10008.1.2.4.50", uidImplicitLE}, uidImplicitLE, true},
		{[]string{"1.2.840.10008.1.2.4.50", "1.2.840.10008.1.2.4.70"}, "1.2.840.10008.1.2.4.50", true},
		{[]string{"1.2.840.10008.1.2.2"}, "1.2.840.10008.1.2.2", true},
		{[]string{"1.2.840.10008.1.2.1.99"}, "1.2.840.10008.1.2.1.99", true},
		{nil, "", false},
	}
	for _, tc := range cases {
		got, ok := chooseTransferSyntax(tc.proposed)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%v: got %q %v, want %q %v", tc.proposed, got, ok, tc.want, tc.ok)
		}
	}
}

func TestNegotiateRejectsContextWithoutTransferSyntax(t *testing.T) {
	rq := &associateRQ{contexts: []pcRequest{{1, uidCTStorage, nil}}}
	results := negotiate(rq)
	if len(results) != 1 || results[0].result != resultTransferNotSupported {
		t.Fatalf("results %+v", results)
	}
}

func TestBuildAssociateACEchoesAETitlesAndAdvertisesMaxPDU(t *testing.T) {
	rq, _ := parseAssociateRQ(buildRQ("CALLED", "CALLING", []pcRequest{{1, uidCTStorage, allSyntaxes()}}))
	ac := buildAssociateAC(rq, negotiate(rq), 65536)
	if string(ac[4:20]) != "CALLED          " || string(ac[20:36]) != "CALLING         " {
		t.Fatalf("AE titles not echoed: %q %q", ac[4:20], ac[20:36])
	}
	scu := &testSCU{}
	scu.parseAC(ac)
	if scu.peerMax != 65536 || scu.results[1] != resultAccepted || scu.transfers[1] != uidExplicitLE {
		t.Fatalf("unexpected AC: %+v", scu)
	}
}

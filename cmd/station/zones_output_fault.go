package main

import (
	"errors"
	"strings"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

func (t *zoneTurn) offerText() string {
	return offerText(*t.decision, t.legacyOffer)
}

func offerText(d wxbridge.FileDecision, legacy bool) string {
	if legacy {
		return "如需领取文件，请回复 /取 " + d.Name
	}
	return wxbridge.OutputOffer(d)
}

func transferFailureCode(code string) bool {
	switch xfer.Error(code) {
	case xfer.ErrBadRequest, xfer.ErrBadName, xfer.ErrBadSize, xfer.ErrBadHash, xfer.ErrTooBig, xfer.ErrFull, xfer.ErrNotFound, xfer.ErrExistsDifferent, xfer.ErrBusy, xfer.ErrUnavailable, xfer.ErrTimeout, xfer.ErrUnreachable, xfer.ErrBadReply, xfer.ErrNotConfigured:
		return true
	}
	return false
}

// Bare transfer codes affect get only. A list fault can separately
// describe why the directory isn't available. Faults carry no user text.
func validOutputFault(fault string, legacy bool) bool {
	if fault == "" || fault == "list" || fault == "fetch" {
		return true
	}
	if legacy {
		return false
	}
	return fault == "stage" || transferFailureCode(strings.TrimPrefix(fault, "list:"))
}

func (z *zoneSession) outputCode(err error, fallback string) string {
	if z.legacyOutput || err == nil {
		return fallback
	}
	var code xfer.Error
	if errors.As(err, &code) && transferFailureCode(string(code)) {
		return string(code)
	}
	return fallback
}

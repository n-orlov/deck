package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/n-orlov/deck/internal/audit"
)

// CtlVerbEventPrefix starts the kind of the events row each changing `-ctl`
// verb writes: ctl.new, ctl.send, ctl.resume, ctl.stop, ctl.rename, ctl.delete.
const CtlVerbEventPrefix = "ctl."

// DigestMessage describes a message by its byte length and the first 12 hex
// digits of its SHA-256: all that is ever recorded of it.
func DigestMessage(message string) audit.MessageDigest {
	sum := sha256.Sum256([]byte(message))
	return audit.MessageDigest{Bytes: len(message), SHA256: hex.EncodeToString(sum[:])[:12]}
}

// RecordCtl writes the record of one changing `-ctl` verb for sessionID: one
// ctl.<verb> events row and one audit line. message is the text the verb
// carried, if any (new, send); only its digest is stored. Read-only verbs never
// call it.
func (s Service) RecordCtl(ctx context.Context, sessionID, verb string, message *string) error {
	if s.Store == nil || s.Audit == nil || s.Clock == nil {
		return errors.New("ctl record requires store, audit logger, and clock")
	}
	var digest *audit.MessageDigest
	payload := ""
	if message != nil {
		d := DigestMessage(*message)
		digest = &d
		encoded, err := json.Marshal(d)
		if err != nil {
			return fmt.Errorf("encode ctl.%s payload: %w", verb, err)
		}
		payload = string(encoded)
	}
	if err := s.Store.RecordSessionEventPayload(ctx, sessionID, CtlVerbEventPrefix+verb, "", payload, s.Clock.Now().UnixMilli()); err != nil {
		return err
	}
	return s.Audit.Ctl(sessionID, verb, digest)
}

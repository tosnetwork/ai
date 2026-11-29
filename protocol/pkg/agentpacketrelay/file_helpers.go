package agentpacketrelay

import (
	"encoding/hex"
	"errors"
	"os"
)

var errEnvelopeAbsent = errors.New("agentpacketrelay: envelope absent")

func keyFileName(key entryKey) string {
	return hex.EncodeToString(key.agent[:]) + "-" + hex.EncodeToString(key.id[:])
}

func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := handle.Sync()
	if closeErr := handle.Close(); syncErr == nil {
		syncErr = closeErr
	}
	return syncErr
}

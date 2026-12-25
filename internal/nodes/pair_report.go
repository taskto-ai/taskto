package nodes

import (
	"bytes"
	"errors"
	"fmt"
)

const pairOutcomeUnknownText = "pairing failed or its outcome is unknown: if Settings shows this computer waiting, remove it there and make a new code; if this computer says it is already paired, run taskto node uninstall first"

const pairBusyText = "another pairing is in progress, or another program is using the pairing record: try again in a moment"

var ErrPairUnreachable = errors.New("the node supervisor could not be reached")

func reportPair(status pairStatus, phrase string, out func(string)) error {
	switch status {
	case pairPaired:
		out(fmt.Sprintf("Paired. Confirm the computer in Settings when it shows this phrase: %s", phrase))
		return nil
	case pairRefused:
		return errors.New("the server refused the code: it may be used, expired or wrong")
	case pairAlreadyPaired:
		return errors.New("this computer is already paired: run taskto node uninstall first")
	case pairBusy:
		return errors.New(pairBusyText)
	case pairNotRunning:
		return errors.New("the node is not running")
	}
	return errors.New(pairOutcomeUnknownText)
}

func PairThrough(send func(request []byte) ([]byte, error), server, code, name string, out func(string)) error {
	body, err := encodePairRequest(pairRequest{Server: server, Code: code, Name: name})
	if err != nil {
		return err
	}
	var frame bytes.Buffer
	if err := writePairFrame(&frame, body); err != nil {
		return err
	}
	reply, err := send(frame.Bytes())
	if errors.Is(err, ErrPairUnreachable) {
		return errors.New("the node supervisor did not answer")
	}
	if err != nil {
		return errors.New(pairOutcomeUnknownText)
	}
	reader := bytes.NewReader(reply)
	status, phrase, err := readPairReply(reader)
	if err != nil || reader.Len() != 0 {
		return errors.New(pairOutcomeUnknownText)
	}
	return reportPair(status, phrase, out)
}

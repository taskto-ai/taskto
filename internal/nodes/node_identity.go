package nodes

import (
	"bytes"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	pinMarker   = "taskto-pin"
	pinVersion  = 2
	pinIdentity = len(pinMarker) + 1 + 8
	pinMark     = pinIdentity + 32
	pinFrameLen = pinMark + pairingMarkLen
)

const pinCompleteWithin = 20 * time.Second

var errPinFrame = errors.New("the gate sent a pairing pin the node cannot use")

func encodePinFrame(account cliowner.Account, mark pairingMark) []byte {
	frame := bytes.NewBuffer(make([]byte, 0, pinFrameLen))
	frame.WriteString(pinMarker)
	frame.WriteByte(pinVersion)
	_ = binary.Write(frame, binary.BigEndian, account.User)
	frame.WriteString(account.Identity)
	frame.Write(mark[:])
	return frame.Bytes()
}

func readPinFrame(c net.Conn, within time.Duration) (cliowner.Account, pairingMark, error) {
	frame := make([]byte, pinFrameLen)
	if _, err := io.ReadFull(c, frame[:1]); err != nil {
		return cliowner.Account{}, pairingMark{}, err
	}
	if err := c.SetReadDeadline(time.Now().Add(within)); err != nil {
		return cliowner.Account{}, pairingMark{}, err
	}
	if _, err := io.ReadFull(c, frame[1:]); err != nil {
		return cliowner.Account{}, pairingMark{}, err
	}
	if err := c.SetReadDeadline(time.Time{}); err != nil {
		return cliowner.Account{}, pairingMark{}, err
	}
	if string(frame[:len(pinMarker)]) != pinMarker || frame[len(pinMarker)] != pinVersion {
		return cliowner.Account{}, pairingMark{}, errPinFrame
	}
	account := cliowner.Account{Identity: string(frame[pinIdentity:pinMark])}
	if binary.Read(bytes.NewReader(frame[len(pinMarker)+1:pinIdentity]), binary.BigEndian, &account.User) != nil || !account.Valid() {
		return cliowner.Account{}, pairingMark{}, errPinFrame
	}
	return account, pairingMark(frame[pinMark:]), nil
}

func requireIdentity(account cliowner.Account, next http.Handler) http.Handler {
	pinned := []byte(account.Identity)
	valid := account.Valid()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values(IdentityHeader)
		if !valid || len(values) != 1 || subtle.ConstantTimeCompare([]byte(values[0]), pinned) != 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

package winpipe

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"

	"golang.org/x/sys/windows"
)

const bootstrapLimit = 512

type bootstrap struct {
	PID     uint32
	Created windows.Filetime
	SID     string
	Session uint32
}

func validNode(id Identity) bool {
	return id.PID != 0 && id.Created != (windows.Filetime{}) && id.SID != nil && id.SID.IsValid() &&
		strings.HasPrefix(id.SID.String(), "S-1-5-21-") && id.Session != 0 && id.Session != ^uint32(0)
}

func WriteBootstrap(w io.Writer, id Identity) error {
	body, err := encodeBody(id)
	if err != nil {
		return err
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...))
	return err
}

func encodeBody(id Identity) ([]byte, error) {
	if !validNode(id) {
		return nil, ErrPeer
	}
	body, err := json.Marshal(bootstrap{id.PID, id.Created, id.SID.String(), id.Session})
	if err != nil || len(body) > bootstrapLimit {
		return nil, ErrPeer
	}
	return body, nil
}

func ReadBootstrap(r io.Reader) (Identity, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return Identity{}, err
	}
	n := binary.BigEndian.Uint16(size[:])
	if n == 0 || n > bootstrapLimit {
		return Identity{}, ErrPeer
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return Identity{}, err
	}
	return decodeBootstrap(body)
}

func decodeBootstrap(body []byte) (Identity, error) {
	var b bootstrap
	if json.Unmarshal(body, &b) != nil {
		return Identity{}, ErrPeer
	}
	sid, err := windows.StringToSid(b.SID)
	if err != nil {
		return Identity{}, ErrPeer
	}
	id := Identity{b.PID, b.Created, sid, b.Session}
	want, err := encodeBody(id)
	if err != nil || string(want) != string(body) {
		return Identity{}, ErrPeer
	}
	return id, nil
}

func WriteName(w io.Writer, name string) error {
	if !ValidName(name) {
		return ErrPeer
	}
	_, err := w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(name))), name...))
	return err
}

func ReadName(r io.Reader) (string, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return "", err
	}
	n := binary.BigEndian.Uint16(size[:])
	if n == 0 || n > bootstrapLimit {
		return "", ErrPeer
	}
	name := make([]byte, n)
	if _, err := io.ReadFull(r, name); err != nil {
		return "", err
	}
	if !ValidName(string(name)) {
		return "", ErrPeer
	}
	return string(name), nil
}

package homewire

import (
	"encoding/binary"
	"errors"
	"math"
)

const (
	Magic      = "TTHR"
	Version    = 1
	SecretSize = 32
	MaxHost    = 253
)

const (
	StatusOK          byte = 0
	StatusOff         byte = 1
	StatusNodeOffline byte = 2
	StatusRefused     byte = 3
	StatusBusy        byte = 4
	StatusFailed      byte = 5
)

func AppendPreface(dst []byte, secret [SecretSize]byte, host string, port int) ([]byte, error) {
	if len(host) < 1 || len(host) > MaxHost {
		return nil, errors.New("homewire: invalid host")
	}
	if port < 1 || port > math.MaxUint16 {
		return nil, errors.New("homewire: invalid port")
	}
	dst = append(dst, Magic...)
	dst = append(dst, Version)
	dst = append(dst, secret[:]...)
	dst = binary.BigEndian.AppendUint16(dst, uint16(port))
	dst = append(dst, byte(len(host)&math.MaxUint8))
	return append(dst, host...), nil
}

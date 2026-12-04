package nodes

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	pairRequestLimit = 2048
	pairNameLimit    = 200
	pairPhraseWords  = 3
)

type pairStatus byte

const (
	pairPaired pairStatus = iota
	pairRefused
	pairAlreadyPaired
	pairBusy
	pairNotRunning
	pairFailed
)

var errPairRequest = errors.New("invalid pairing request")

type pairRequest struct {
	Server string `json:"server"`
	Code   string `json:"code"`
	Name   string `json:"name"`
}

func (r pairRequest) validate() error {
	if !validPairCode(r.Code) || !validPairName(r.Name) {
		return errPairRequest
	}
	return validPairServer(r.Server)
}

func validPairServer(server string) error {
	if strings.Contains(server, "#") || len(server) > gateRecordLimit-pairCredentialLength-2-gateRecordAccountBytes {
		return errPairRequest
	}
	u, err := url.Parse(server)
	if err != nil || u.User != nil || u.Host == "" || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") {
		return errPairRequest
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname())) {
		return errPairRequest
	}
	return nil
}

func loopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validPairCode(code string) bool {
	if len(code) != 39 {
		return false
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if i%5 == 4 {
			if c != '-' {
				return false
			}
			continue
		}
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

func validPairName(name string) bool {
	if name == "" || len(name) > pairNameLimit || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func encodePairRequest(r pairRequest) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(r)
	if err != nil || len(body) > pairRequestLimit {
		return nil, errPairRequest
	}
	return body, nil
}

func decodePairRequest(body []byte) (pairRequest, error) {
	var r pairRequest
	if len(body) > pairRequestLimit || !utf8.Valid(body) {
		return r, errPairRequest
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return pairRequest{}, errPairRequest
	}
	if _, err := d.Token(); err != io.EOF {
		return pairRequest{}, errPairRequest
	}
	if err := r.validate(); err != nil {
		return pairRequest{}, err
	}
	return r, nil
}

func writePairFrame(w io.Writer, body []byte) error {
	if len(body) == 0 || len(body) > pairRequestLimit {
		return errPairRequest
	}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(body)), uint32(len(body)&0xffff))
	_, err := w.Write(append(frame, body...))
	return err
}

func readPairFrame(r io.Reader) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > pairRequestLimit {
		return nil, errPairRequest
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return body, nil
}

func encodePairReply(status pairStatus, phrase string) ([]byte, error) {
	if status > pairFailed || (status == pairPaired) != (phrase != "") || (phrase != "" && !validPairPhrase(phrase)) {
		return nil, errPairRequest
	}
	return append([]byte{byte(status), byte(len(phrase) & 0xff)}, phrase...), nil
}

func readPairReply(r io.Reader) (pairStatus, string, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, "", err
	}
	phrase := make([]byte, head[1])
	if _, err := io.ReadFull(r, phrase); err != nil {
		return 0, "", err
	}
	status := pairStatus(head[0])
	if status > pairFailed || (status == pairPaired) != (len(phrase) > 0) || (len(phrase) > 0 && !validPairPhrase(string(phrase))) {
		return 0, "", errPairRequest
	}
	return status, string(phrase), nil
}

var pairVocabulary = func() map[string]bool {
	vocabulary := make(map[string]bool, len(words))
	for _, w := range words {
		vocabulary[w] = true
	}
	return vocabulary
}()

func validPairPhrase(phrase string) bool {
	parts := strings.Split(phrase, " ")
	if len(parts) != pairPhraseWords {
		return false
	}
	for _, w := range parts {
		if !pairVocabulary[w] {
			return false
		}
	}
	return true
}

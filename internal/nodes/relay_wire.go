package nodes

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"unicode/utf8"
)

const (
	relayOpMCP       byte = 1
	relayOpApproval  byte = 2
	relayTokenMax         = 2048
	relayApprovalLen      = 35
	relayStatusLen        = 2
	relayReplyLimit       = requestBodyLimit - relayStatusLen
)

var (
	ErrRelayArgument = errors.New("the relay call is not well formed")
	ErrRelayReply    = errors.New("the gate's reply is not well formed")
)

type relayCall struct {
	token    string
	approval string
	message  []byte
}

func validRelayStatus(status int) bool {
	return status >= 200 && status <= 299 || status >= 400 && status <= 599
}

func validRelayToken(token string) bool {
	if token == "" || len(token) > relayTokenMax {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func validRelayApproval(approval string) bool {
	if len(approval) != relayApprovalLen || approval[:3] != "na_" {
		return false
	}
	for i := 3; i < len(approval); i++ {
		if c := approval[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validRelayMessage(message []byte) bool {
	trimmed := bytes.Trim(message, " \t\r\n")
	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && utf8.Valid(message) && json.Valid(message)
}

func encodeRelayHead(token string) []byte {
	head := binary.BigEndian.AppendUint16(nil, uint16(len(token)&math.MaxUint16))
	return append(head, token...)
}

func encodeMCPBody(token, approval string, message []byte) ([]byte, error) {
	if !validRelayToken(token) || (approval != "" && !validRelayApproval(approval)) || !validRelayMessage(message) {
		return nil, ErrRelayArgument
	}
	body := append(encodeRelayHead(token), byte(len(approval)&math.MaxUint8))
	body = append(body, approval...)
	return append(body, message...), nil
}

func encodePollBody(token, approval string) ([]byte, error) {
	if !validRelayToken(token) || !validRelayApproval(approval) {
		return nil, ErrRelayArgument
	}
	return append(encodeRelayHead(token), approval...), nil
}

func splitRelayToken(body []byte) (string, []byte, bool) {
	if len(body) < 2 {
		return "", nil, false
	}
	n := int(binary.BigEndian.Uint16(body))
	if len(body) < 2+n {
		return "", nil, false
	}
	token := string(body[2 : 2+n])
	return token, body[2+n:], validRelayToken(token)
}

func decodeMCPBody(body []byte) (relayCall, bool) {
	token, rest, ok := splitRelayToken(body)
	if !ok || len(rest) < 1 {
		return relayCall{}, false
	}
	n := int(rest[0])
	if len(rest) < 1+n {
		return relayCall{}, false
	}
	call := relayCall{token: token, approval: string(rest[1 : 1+n]), message: rest[1+n:]}
	if call.approval != "" && !validRelayApproval(call.approval) || !validRelayMessage(call.message) {
		return relayCall{}, false
	}
	return call, true
}

func decodePollBody(body []byte) (relayCall, bool) {
	token, rest, ok := splitRelayToken(body)
	if !ok || !validRelayApproval(string(rest)) {
		return relayCall{}, false
	}
	return relayCall{token: token, approval: string(rest)}, true
}

func encodeRelayReply(status int, body []byte) []byte {
	return append(binary.BigEndian.AppendUint16(nil, uint16(status&math.MaxUint16)), body...)
}

func decodeRelayReply(reply []byte) (RelayReply, error) {
	if len(reply) < relayStatusLen {
		return RelayReply{}, ErrRelayReply
	}
	status := int(binary.BigEndian.Uint16(reply))
	if !validRelayStatus(status) {
		return RelayReply{}, ErrRelayReply
	}
	return RelayReply{Status: status, Body: reply[relayStatusLen:]}, nil
}

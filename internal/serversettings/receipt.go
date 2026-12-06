package serversettings

import (
	"crypto/hmac"
	"encoding/binary"
	"encoding/hex"
	"strconv"
)

const receiptPurpose = "taskto server_setting receipt v1"

type Receipt struct {
	Setting string `json:"setting"`
	Count   int64  `json:"count"`
	Receipt string `json:"receipt"`
}

func (s *Service) receiptMAC(operator int64, setting, before, after string, count int64) []byte {
	var msg []byte
	for _, field := range []string{strconv.FormatInt(operator, 10), setting, before, after, strconv.FormatInt(count, 10)} {
		msg = binary.AppendUvarint(msg, uint64(len(field)))
		msg = append(msg, field...)
	}
	return s.key.MAC(receiptPurpose, msg)
}

func (s *Service) IssueReceipt(operator int64, setting, before, after string, count int64) Receipt {
	return Receipt{Setting: setting, Count: count, Receipt: hex.EncodeToString(s.receiptMAC(operator, setting, before, after, count))}
}

func (s *Service) ReceiptHolds(operator int64, setting, before, after string, r Receipt) bool {
	got, err := hex.DecodeString(r.Receipt)
	if err != nil || r.Setting != setting || r.Count < 0 {
		return false
	}
	return hmac.Equal(got, s.receiptMAC(operator, setting, before, after, r.Count))
}

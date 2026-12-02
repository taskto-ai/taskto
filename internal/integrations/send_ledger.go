package integrations

import (
	"database/sql"

	"taskto.ai/taskto/internal/sendledger"
)

type SendState = sendledger.SendState
type SendReservation = sendledger.SendReservation
type SendLedger = sendledger.SendLedger

const (
	SendReserved = sendledger.SendReserved
	SendInFlight = sendledger.SendInFlight
	SendSent     = sendledger.SendSent
	SendUnknown  = sendledger.SendUnknown
	SendFailed   = sendledger.SendFailed
)

func NewSendLedger(db *sql.DB) *SendLedger { return sendledger.NewSendLedger(db) }

package recordstore

import (
	"time"

	"taskto.ai/taskto/internal/retention"
)

func cutBefore(stamp string) retention.Cutoffs {
	at, err := time.Parse(retention.StampFormat, stamp)
	if err != nil {
		panic(err)
	}
	return retention.Before(at)
}

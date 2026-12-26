package nodeactivity

type Hold string

const (
	Free          Hold = ""
	Paused        Hold = "paused"
	UnsafeAccount Hold = "unsafe_account"
)

type Holding struct{ paused, unsafe func() bool }

func NewHolding(paused, unsafe func() bool) Holding { return Holding{paused: paused, unsafe: unsafe} }

func (h Holding) Now() Hold {
	if h.Paused() {
		return Paused
	}
	if h.AccountUnsafe() {
		return UnsafeAccount
	}
	return Free
}

func (h Holding) Paused() bool { return h.paused != nil && h.paused() }

func (h Holding) AccountUnsafe() bool { return h.unsafe != nil && h.unsafe() }

func (h Hold) While(on func() bool) Holding {
	switch h {
	case Paused:
		return NewHolding(on, nil)
	case UnsafeAccount:
		return NewHolding(nil, on)
	}
	return Holding{}
}

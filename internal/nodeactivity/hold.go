package nodeactivity

type Hold string

const (
	Free          Hold = ""
	Paused        Hold = "paused"
	UnsafeAccount Hold = "unsafe_account"
)

type Holding struct {
	paused, unsafe func() bool
	held           func() bool
	why            func() Refusal
	restricted     func() bool
}

func NewHolding(paused, unsafe func() bool) Holding { return Holding{paused: paused, unsafe: unsafe} }

func (h Holding) Now() Hold {
	if h.Paused() {
		return Paused
	}
	if h.AccountUnsafe() {
		return UnsafeAccount
	}
	if h.held != nil && h.held() {
		return Paused
	}
	return Free
}

func (h Holding) Paused() bool { return h.paused != nil && h.paused() }

func (h Holding) AccountUnsafe() bool { return h.unsafe != nil && h.unsafe() }

func (h Holding) OrWhile(held func() bool) Holding {
	h.held = held
	return h
}

func (h Holding) Restricting(restricted func() bool) Holding {
	h.restricted = restricted
	return h
}

func (h Holding) Restricted() bool { return h.restricted != nil && h.restricted() }

func (h Holding) Because(why func() Refusal) Holding {
	h.why = why
	return h
}

func (h Holding) Refusal() Refusal {
	if h.why != nil {
		return h.why()
	}
	if h.AccountUnsafe() {
		return RefusesOther
	}
	return RefusesNothing
}

func (h Hold) While(on func() bool) Holding {
	switch h {
	case Paused:
		return NewHolding(on, nil)
	case UnsafeAccount:
		return NewHolding(nil, on)
	}
	return Holding{}
}

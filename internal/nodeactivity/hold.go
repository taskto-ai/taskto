package nodeactivity

type Hold string

const (
	Free          Hold = ""
	Paused        Hold = "paused"
	UnsafeAccount Hold = "unsafe_account"
)

type Holding func() Hold

func (h Holding) Now() Hold {
	if h == nil {
		return Free
	}
	return h()
}

func (h Hold) While(on func() bool) Holding {
	return func() Hold {
		if on() {
			return h
		}
		return Free
	}
}

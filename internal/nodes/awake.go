package nodes

import (
	"errors"
	"sync"
	"time"
)

var errAwakeUnsupported = errors.New("keeping the computer awake is not supported here")

const awakeRanLongEnough = time.Second

type awakeStarter func(exited func(ran time.Duration)) (stop func(), err error)

type Awake struct {
	on     bool
	start  awakeStarter
	report func(string)

	mu          sync.Mutex
	holds       int
	stop        func()
	unavailable bool
	reported    bool
}

func NewAwake(on bool, report func(string)) *Awake {
	return newAwakeWith(on, startAwake, report)
}

func newAwakeWith(on bool, start awakeStarter, report func(string)) *Awake {
	return &Awake{on: on, start: start, report: report}
}

func (a *Awake) Hold() func() {
	if a == nil || !a.on {
		return func() {}
	}
	a.mu.Lock()
	a.holds++
	if a.holds == 1 {
		a.begin()
	}
	a.mu.Unlock()
	return sync.OnceFunc(a.drop)
}

func (a *Awake) Unavailable() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.unavailable
}

func (a *Awake) begin() {
	if a.stop != nil {
		return
	}
	var stop func()
	var once sync.Once
	var err error
	stop, err = a.start(func(ran time.Duration) { once.Do(func() { a.exited(ran) }) })
	if err != nil {
		a.fail(err)
		return
	}
	a.unavailable = false
	a.stop = stop
}

func (a *Awake) fail(err error) {
	a.unavailable = true
	if a.report != nil && !a.reported {
		a.reported = true
		a.report("keep-awake unavailable: " + err.Error())
	}
}

func (a *Awake) exited(ran time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stop = nil
	if a.holds == 0 {
		return
	}
	if ran < awakeRanLongEnough {
		a.fail(errors.New("the system refused to hold the computer awake"))
		return
	}
	a.begin()
}

func (a *Awake) drop() {
	a.mu.Lock()
	a.holds--
	var stop func()
	if a.holds == 0 {
		stop, a.stop = a.stop, nil
	}
	a.mu.Unlock()
	if stop != nil {
		stop()
	}
}

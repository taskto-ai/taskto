package main

type trayLook struct {
	state    trayState
	line     string
	tooltip  string
	pause    string
	canPause bool
	canStart bool
	canStop  bool
	shown    bool
}

func (w words) look(f trayFacts, shown bool) trayLook {
	state, reason := f.state()
	line := w.say(string(state))
	if reason != "" {
		line += ": " + w.say(reason)
	}
	if running := atWork(f.doing); running > 0 {
		line += " · " + w.say("running", "{count}", countText(running))
	}
	pause := "pause"
	if f.doing != nil && f.doing.Paused {
		pause = "resume"
	}
	active := f.client == clientRunning || f.client == clientStopping
	return trayLook{
		state: state, line: line, tooltip: "taskto · " + line, pause: w.say(pause),
		canPause: f.doing != nil, canStart: f.paired && !active, canStop: f.client == clientRunning, shown: shown,
	}
}

func (w words) quitQuestion(running int) string {
	if running == 1 {
		return w.say("quit_one")
	}
	return w.say("quit_many", "{count}", countText(running))
}

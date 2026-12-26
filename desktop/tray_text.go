package main

import (
	"strconv"

	"taskto.ai/taskto/internal/nodeactivity"
)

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

func (w words) quitQuestion(doing *nodeactivity.Report) string {
	jobs := jobsOf(doing)
	ending := atWork(doing) - jobs
	if ending == 0 {
		return w.counted("quit_job", "quit_jobs", jobs, strconv.Itoa(jobs))
	}
	count := strconv.Itoa(ending)
	if atWork(doing) >= nodeactivity.MaxItems {
		count += "+"
	}
	question := w.counted("quit_one", "quit_many", ending, count)
	if jobs > 0 {
		question += "\n\n" + w.counted("quit_also_job", "quit_also_jobs", jobs, strconv.Itoa(jobs))
	}
	return question
}

func (w words) counted(one, many string, number int, count string) string {
	if number == 1 {
		return w.say(one)
	}
	return w.say(many, "{count}", count)
}

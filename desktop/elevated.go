package main

import "taskto.ai/taskto/internal/privcheck"

func refuseElevated(elevated bool, tell func(string)) bool {
	if elevated {
		tell(systemWords().say("elevated"))
	}
	return elevated
}

func startedElevated() bool { return refuseElevated(privcheck.Elevated(), tellPerson) }

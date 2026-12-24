package main

import "taskto.ai/taskto/internal/privcheck"

const elevatedText = "taskto doesn't run as an administrator, as root or with sudo: agents it starts would have the same rights. Close this and open taskto normally, from your own account."

func refuseElevated(elevated bool, tell func(string)) bool {
	if elevated {
		tell(elevatedText)
	}
	return elevated
}

func startedElevated() bool { return refuseElevated(privcheck.Elevated(), tellPerson) }

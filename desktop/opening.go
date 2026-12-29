package main

type opening struct{ panel, taskto bool }

func atStart(hidden bool, after *trial, asked bool, server string, link bool) opening {
	switch {
	case link:
		return opening{panel: true}
	case after != nil && !after.journal.AsStart:
		return opening{panel: !hidden, taskto: asked || after.journal.Window}
	case hidden:
		return opening{taskto: asked}
	case server == "":
		return opening{panel: true}
	}
	return opening{taskto: true}
}

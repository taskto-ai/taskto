package speech

import "os"

const speechChildArg = "--taskto-speech-child"

func init() {
	if len(os.Args) > 1 && os.Args[1] == speechChildArg {
		os.Exit(runSpeechChild(os.Args[2:]))
	}
}

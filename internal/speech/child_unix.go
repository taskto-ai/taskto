//go:build unix

package speech

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

type childOpts struct {
	runtime    string
	lib        string
	out        string
	textFile   string
	lang       string
	numSteps   int32
	numThreads int32
	duration   string
	textEnc    string
	vector     string
	vocoder    string
	ttsJSON    string
	indexer    string
	voice      string
	args       []string
}

func runSpeechChild(args []string) int {
	opts, ok := parseChildArgs(args)
	if !ok {
		return 1
	}
	text, err := os.ReadFile(opts.textFile)
	if err != nil {
		return 1
	}
	if handled, code := speakLibrary(opts, string(text)); handled {
		return code
	}
	return execRuntime(opts)
}

func parseChildArgs(args []string) (childOpts, bool) {
	o := childOpts{numSteps: 8, numThreads: 2, args: args}
	for _, a := range args {
		key, val, ok := strings.Cut(a, "=")
		if !ok || !strings.HasPrefix(key, "--") || strings.Contains(val, "\x00") {
			return childOpts{}, false
		}
		switch key {
		case "--runtime":
			o.runtime = val
		case "--lib":
			o.lib = val
		case "--output-filename":
			o.out = val
		case "--text-file":
			o.textFile = val
		case "--lang":
			o.lang = val
		case "--num-steps":
			n, err := strconv.ParseInt(val, 10, 32)
			if err != nil || n < 1 || n > 64 {
				return childOpts{}, false
			}
			o.numSteps = int32(n)
		case "--num-threads":
			n, err := strconv.ParseInt(val, 10, 32)
			if err != nil || n < 1 || n > 32 {
				return childOpts{}, false
			}
			o.numThreads = int32(n)
		case "--supertonic-duration-predictor":
			o.duration = val
		case "--supertonic-text-encoder":
			o.textEnc = val
		case "--supertonic-vector-estimator":
			o.vector = val
		case "--supertonic-vocoder":
			o.vocoder = val
		case "--supertonic-tts-json":
			o.ttsJSON = val
		case "--supertonic-unicode-indexer":
			o.indexer = val
		case "--supertonic-voice-style":
			o.voice = val
		default:
			return childOpts{}, false
		}
	}
	if o.runtime == "" || o.lib == "" || o.out == "" || o.textFile == "" || o.lang == "" || o.duration == "" || o.textEnc == "" || o.vector == "" || o.vocoder == "" || o.ttsJSON == "" || o.indexer == "" || o.voice == "" {
		return childOpts{}, false
	}
	return o, true
}

func execRuntime(opts childOpts) int {
	argv := append([]string{opts.runtime}, opts.args...)
	if err := syscall.Exec(opts.runtime, argv, os.Environ()); err != nil {
		return 1
	}
	return 1
}

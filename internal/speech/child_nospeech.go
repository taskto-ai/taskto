//go:build (darwin || linux) && nospeechlib

package speech

func speakLibrary(childOpts, string) (bool, int) { return false, 0 }

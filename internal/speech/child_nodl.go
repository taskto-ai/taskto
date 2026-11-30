//go:build unix && !darwin && !linux

package speech

func speakLibrary(childOpts, string) (bool, int) { return false, 0 }

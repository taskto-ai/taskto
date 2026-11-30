//go:build !unix

package speech

func runSpeechChild([]string) int { return 1 }

package nodeactivity

import (
	"regexp"
	"strconv"
)

const (
	holdOrder   = "hold "
	ResumeOrder = "resume"
	EndOrder    = "end"
	MaxOrder    = 32
)

var (
	orderShape = regexp.MustCompile(`^hold ([1-9][0-9]{0,8})$`)
	replyShape = regexp.MustCompile(`^taskto-held ([1-9][0-9]{0,8}) (yes|no)$`)
)

type HoldReply struct {
	Number int
	Quiet  bool
}

func HoldOrder(number int) string { return holdOrder + strconv.Itoa(number) }

func ParseHoldOrder(line string) (number int, found bool) {
	groups := orderShape.FindStringSubmatch(line)
	if groups == nil {
		return 0, false
	}
	number, err := strconv.Atoi(groups[1])
	return number, err == nil
}

func (r HoldReply) Line() []byte {
	answer := "no"
	if r.Quiet {
		answer = "yes"
	}
	return []byte("taskto-held " + strconv.Itoa(r.Number) + " " + answer + "\n")
}

func ParseHoldReply(line string) (HoldReply, bool) {
	groups := replyShape.FindStringSubmatch(line)
	if groups == nil {
		return HoldReply{}, false
	}
	number, err := strconv.Atoi(groups[1])
	return HoldReply{Number: number, Quiet: groups[2] == "yes"}, err == nil
}

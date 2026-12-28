package nodeactivity

import "strings"

type Refusal string

const (
	RefusesNothing      Refusal = ""
	RefusesPasswordless Refusal = "passwordless"
	RefusesRules        Refusal = "rules"
	RefusesUAC          Refusal = "uac"
	RefusesAccount      Refusal = "account"
	RefusesUnchecked    Refusal = "unchecked"
	RefusesOther        Refusal = "other"
)

var Refusals = []Refusal{RefusesPasswordless, RefusesRules, RefusesUAC, RefusesAccount, RefusesUnchecked, RefusesOther}

const (
	refusalPrefix  = "taskto-refuses-work "
	refusesNothing = "nothing"
)

func (r Refusal) Line() []byte {
	word := string(r)
	if r == RefusesNothing {
		word = refusesNothing
	}
	return []byte(refusalPrefix + word + "\n")
}

func ParseRefusal(line string) (Refusal, bool) {
	word, found := strings.CutPrefix(line, refusalPrefix)
	if !found || word == "" || !nameShape.MatchString(word) {
		return RefusesNothing, false
	}
	if word == refusesNothing {
		return RefusesNothing, true
	}
	for _, known := range Refusals {
		if word == string(known) {
			return known, true
		}
	}
	return RefusesOther, true
}

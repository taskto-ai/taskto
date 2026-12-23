package shellterm

import (
	"errors"
	"slices"
	"strconv"
)

const maxSignInAccount = 9

var ErrCommand = errors.New("a sign-in needs claude, codex or grok and an account number from 1 to 9")

var signInAgents = []string{"claude", "codex", "grok"}

type Command struct {
	agent   string
	account int
}

func SignIn(agent string, account int64) (Command, error) {
	at := slices.Index(signInAgents, agent)
	if at < 0 || account < 1 || account > maxSignInAccount {
		return Command{}, ErrCommand
	}
	return Command{agent: signInAgents[at], account: int(account)}, nil
}

func (c Command) args() []string {
	if c.agent == "" {
		return nil
	}
	return []string{"node", "login", c.agent, "--account", strconv.Itoa(c.account)}
}

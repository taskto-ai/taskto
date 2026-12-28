//go:build linux || darwin || windows

package main

import (
	"context"
	"fmt"

	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

var modelCheckTexts = map[string]string{
	nodereport.ModelOff:    "off: no model address is set",
	nodereport.ModelSilent: "nothing answers at the address: start the program there, or set another address",
	nodereport.ModelKey:    "the program asks for a key, or refused the one set here",
	nodereport.ModelSlow:   "the program took too long to answer",
	nodereport.ModelFailed: "something answers at the address, but not as the program that is set here does",
}

func (c modelCommand) check(asJSON bool) error {
	return c.with(func(state *nodes.NodeState) error {
		found, err := checkModel(state)
		if err != nil {
			return err
		}
		if asJSON {
			return nodereport.Write(c.out, found)
		}
		text, failed := modelCheckTexts[found.State]
		if !failed {
			text = fmt.Sprintf("the program answers; models taskto can use: %d", found.Models)
		}
		_, err = fmt.Fprintln(c.out, text)
		return err
	})
}

func checkModel(state *nodes.NodeState) (nodereport.ModelCheck, error) {
	declared, on, err := nodes.DeclaredModel(state)
	if err != nil {
		return nodereport.ModelCheck{}, err
	}
	if !on {
		return nodereport.ModelCheck{State: nodereport.ModelOff}, nil
	}
	count, err := declared.Count(context.Background())
	if err != nil {
		return nodereport.ModelCheck{State: modelCheckState(nodemodels.Code(err))}, nil
	}
	return nodereport.ModelCheck{State: nodereport.ModelAnswers, Models: count}, nil
}

func modelCheckState(code string) string {
	switch code {
	case "program_unreachable":
		return nodereport.ModelSilent
	case "program_key":
		return nodereport.ModelKey
	case "program_timeout":
		return nodereport.ModelSlow
	}
	return nodereport.ModelFailed
}
